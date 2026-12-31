# Copyright 2026 The OpenAgent Authors. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0
"""Zero-dependency client for the OpenAgent Command Center external surfaces.

The client speaks the documented A2A draft (``a2a-draft/1.0``) and MCP
JSON-RPC 2.0 over one HTTP POST. It never mints records locally, never retries
a non-idempotent write, and never places the bearer token in an error message.
"""

from __future__ import annotations

import dataclasses
import ipaddress
import json
import secrets
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Callable, Dict, List, Mapping, Optional, Sequence

__all__ = [
    "A2A_PROTOCOL_VERSION",
    "CommandCenterClient",
    "CommandCenterError",
    "DEPENDENCY_CONDITIONS",
    "MCP_PROTOCOL_VERSION",
    "PROTOCOL_VERSION",
    "Request",
    "Response",
    "new_idempotency_key",
]

PROTOCOL_VERSION = "1.0"
A2A_PROTOCOL_VERSION = "a2a-draft/1.0"
MCP_PROTOCOL_VERSION = "2025-06-18"
DEPENDENCY_CONDITIONS = frozenset({"on_completed", "on_failed_terminal", "on_cancelled", "on_any_terminal"})

_MCP_PATH = "/mcp"
_A2A_PATH = "/a2a"

#: Client version reported in `initialize`. Bumped with the SDK release; see
#: `sdk/README.md` for the versioning policy.
SDK_VERSION = "0.1.0"
_WRITE_TOOLS = frozenset({"task.create", "message.send"})
_DEFAULT_ATTEMPTS = 3
_DEFAULT_TIMEOUT = 30.0
_MAX_BACKOFF_SECONDS = 5.0
_MAX_ATTENTION_ITEMS = 200
_MAX_RESPONSE_BYTES = 4 * 1024 * 1024
_TOKEN_PREFIX = "ccpat_"
_MISSING = object()

_TOOL_CATEGORIES = {
    "validation": "validation",
    "authorization": "authorization",
    "not_found": "unknown",
    "budget_exhausted": "policy_block",
    "conflict": "conflict",
    "token_limit": "policy_block",
    "timeout": "transient_transport",
    "unknown_tool": "validation",
    "internal": "runtime_failure",
}


class CommandCenterError(Exception):
    """A classified failure carrying the server's stable error vocabulary."""

    def __init__(
        self,
        message: str,
        *,
        category: str,
        status: int = 0,
        code: str = "",
        retryable: bool = False,
        attempts: int = 1,
        trace_id: str = "",
        rpc_code: Optional[int] = None,
        retry_after_ms: Optional[int] = None,
    ) -> None:
        super().__init__(message)
        self.category = category
        self.status = status
        self.code = code
        self.retryable = retryable
        self.attempts = attempts
        self.trace_id = trace_id
        self.rpc_code = rpc_code
        self.retry_after_ms = retry_after_ms


@dataclasses.dataclass
class Request:
    method: str
    url: str
    headers: Dict[str, str]
    body: Optional[bytes] = None
    timeout: float = _DEFAULT_TIMEOUT


@dataclasses.dataclass
class Response:
    status: int
    headers: Dict[str, str]
    body: bytes

    def header(self, name: str) -> Optional[str]:
        return self.headers.get(name.lower())


Transport = Callable[[Request], Response]


def _read_bounded_body(stream: Any) -> bytes:
    data = stream.read(_MAX_RESPONSE_BYTES + 1)
    if len(data) > _MAX_RESPONSE_BYTES:
        raise CommandCenterError(
            "response exceeds maximum size", category="unknown", code="response_too_large"
        )
    return data


def _urlopen_transport(request: Request) -> Response:
    http_request = urllib.request.Request(
        request.url,
        data=request.body,
        headers=request.headers,
        method=request.method,
    )
    try:
        # A bearer credential must never be copied to a redirect target. The
        # default opener follows 3xx responses, so use an opener that turns
        # every redirect into its own non-2xx response.
        with _NO_REDIRECT_OPENER.open(http_request, timeout=request.timeout) as response:
            headers = {key.lower(): value for key, value in response.headers.items()}
            length = headers.get("content-length")
            if length is not None and length.strip().isdigit() and int(length.strip()) > _MAX_RESPONSE_BYTES:
                raise CommandCenterError(
                    "response exceeds maximum size", category="unknown", code="response_too_large"
                )
            return Response(int(response.status), headers, _read_bounded_body(response))
    except urllib.error.HTTPError as error:
        with error:
            headers = {key.lower(): value for key, value in (error.headers or {}).items()}
            return Response(int(error.code), headers, _read_bounded_body(error))


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


_NO_REDIRECT_OPENER = urllib.request.build_opener(_NoRedirectHandler)


def _base36(value: int) -> str:
    digits = "0123456789abcdefghijklmnopqrstuvwxyz"
    if value <= 0:
        return "0"
    encoded = []
    while value:
        value, remainder = divmod(value, 36)
        encoded.append(digits[remainder])
    return "".join(reversed(encoded))


def new_idempotency_key(prefix: str = "sdk") -> str:
    """Return a correlation value; it is never a credential."""
    return "%s-%s-%s" % (prefix, _base36(int(time.time() * 1000)), secrets.token_hex(4))


def _new_trace_id() -> str:
    return "trace_" + secrets.token_hex(12)


def _is_loopback_host(hostname: str) -> bool:
    lower = hostname.lower()
    if lower == "localhost" or lower.endswith(".localhost"):
        return True
    try:
        return ipaddress.ip_address(lower).is_loopback
    except ValueError:
        return False


def _normalise_base_url(raw: str) -> str:
    if not isinstance(raw, str) or raw == "":
        raise CommandCenterError("baseUrl is required", category="validation", code="validation")
    parts = urllib.parse.urlsplit(raw)
    if parts.scheme not in ("http", "https") or not parts.netloc:
        raise CommandCenterError(
            "baseUrl must be an absolute http or https URL", category="validation", code="validation"
        )
    if parts.username is not None or parts.password is not None:
        raise CommandCenterError(
            "baseUrl must not contain userinfo", category="validation", code="validation"
        )
    if parts.scheme == "http" and not _is_loopback_host(parts.hostname or ""):
        raise CommandCenterError(
            "non-loopback baseUrl must use https", category="validation", code="validation"
        )
    if parts.query or parts.fragment:
        raise CommandCenterError(
            "baseUrl must not carry a query or fragment", category="validation", code="validation"
        )
    return urllib.parse.urlunsplit((parts.scheme, parts.netloc, parts.path.rstrip("/"), "", ""))


def _category_for_status(status: int) -> str:
    if status == 401:
        return "authentication"
    if status == 403:
        return "authorization"
    if status == 409:
        return "conflict"
    if status == 429:
        return "rate_limit"
    if status == 501:
        return "runtime_failure"
    if status >= 500:
        return "transient_transport"
    if status >= 400:
        return "validation"
    return "unknown"


def _category_for_rpc(code: int) -> str:
    if code == -32603:
        return "runtime_failure"
    return "validation"


def _backoff_seconds(attempt: int) -> float:
    base = min(0.2 * (2 ** (attempt - 1)), _MAX_BACKOFF_SECONDS)
    return base + base * 0.2 * (secrets.randbelow(1000) / 1000.0)


def _parse_retry_after(value: Optional[str]) -> Optional[int]:
    if value is None:
        return None
    try:
        seconds = float(value.strip())
    except ValueError:
        return None
    if seconds < 0:
        return None
    return min(int(seconds * 1000), 60_000)


def _invalid(what: str) -> CommandCenterError:
    return CommandCenterError("invalid %s response" % what, category="unknown", code="invalid_response")


def _as_object(value: Any, what: str) -> Dict[str, Any]:
    if not isinstance(value, dict):
        raise _invalid(what)
    return value


def _as_string(value: Any, what: str) -> str:
    if not isinstance(value, str) or value == "":
        raise _invalid(what)
    return value


def _as_number(value: Any, what: str) -> float:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise _invalid(what)
    return value


def _checked_attention(value: Dict[str, Any]) -> Dict[str, Any]:
    """Reject an attention feed that would make a phone show a partial list.

    Clients render this projection without a second source of truth, so a
    payload whose whole-set counts disagree with its rows is a defect, not a
    degraded success.
    """
    if value.get("side_effects") is not False:
        raise _invalid("attention")
    items = value.get("items")
    if not isinstance(items, list):
        raise _invalid("attention")
    counts = _as_object(value.get("counts"), "attention counts")
    total = _as_number(counts.get("total"), "attention total")
    parts = (
        _as_number(counts.get("approval"), "attention approval count"),
        _as_number(counts.get("takeover"), "attention takeover count"),
        _as_number(counts.get("alert"), "attention alert count"),
    )
    if sum(parts) != total:
        raise _invalid("attention counts")
    truncated = value.get("truncated")
    if not isinstance(truncated, bool):
        raise _invalid("attention truncation flag")
    if (truncated and len(items) >= total) or (not truncated and len(items) != total):
        raise _invalid("attention truncation flag")
    return value


_DIAGNOSTIC_STATES = frozenset({"draft", "blocked", "ready", "claimed", "running", "awaiting_review", "completed", "rejected", "failed_retryable", "failed_terminal", "cancel_requested", "cancelled", "handoff"})
_DIAGNOSTIC_AUTHORITY = "diagnostic_only_non_authoritative"


def _safe_integer(value: Any, minimum: int) -> bool:
    return type(value) is int and minimum <= value <= 9007199254740991


def _diagnostic_state(value: Any) -> bool:
    return isinstance(value, str) and value in _DIAGNOSTIC_STATES


def _evidence_hash(value: Any) -> bool:
    return isinstance(value, str) and len(value) == 64 and all(c in "0123456789abcdef" for c in value)


def _diagnostic_rows(value: Any, what: str) -> List[Dict[str, Any]]:
    if not isinstance(value, list):
        raise _invalid(what)
    return [_as_object(item, what) for item in value]


def _checked_task_facts(value: Dict[str, Any], project: str, task: str) -> Dict[str, Any]:
    if (value.get("side_effects") is not False or value.get("project_id") != project or value.get("task_id") != task
        or not _diagnostic_state(value.get("task_state")) or not _safe_integer(value.get("task_version"), 1)
        or not _safe_integer(value.get("generated_at"), 1)):
        raise _invalid("task facts")
    claims = _as_object(value.get("agent_claims"), "task facts agent_claims")
    harness = _as_object(value.get("harness_events"), "task facts harness_events")
    evidence = _as_object(value.get("objective_evidence"), "task facts objective_evidence")
    if claims.get("trust") != "untrusted_agent_claim" or harness.get("trust") != "platform_harness_event" or evidence.get("trust") != "verified_objective_evidence":
        raise _invalid("task fact trust tiers")
    flags = [claims.get("truncated", False), harness.get("truncated", False), evidence.get("truncated", False)]
    if any(not isinstance(flag, bool) for flag in [value.get("truncated", False), *flags]) or value.get("truncated", False) != any(flags):
        raise _invalid("task facts truncation")
    if any(item.get("trust") != claims["trust"] for item in _diagnostic_rows(claims.get("artifact_claims"), "artifact claims")):
        raise _invalid("artifact claims")
    for item in _diagnostic_rows(claims.get("message_claims"), "message claims"):
        if item.get("trust") != claims["trust"] or item.get("actor_kind") != "mock_harness" or (item.get("redacted") is True and (item.get("text") or "payload" in item)):
            raise _invalid("message claims")
    for item in _diagnostic_rows(harness.get("events"), "harness events"):
        if item.get("project_id") != project or item.get("task_id") != task or item.get("protocol_version") != PROTOCOL_VERSION or not _safe_integer(item.get("sequence"), 1):
            raise _invalid("harness events")
    for item in _diagnostic_rows(harness.get("executions"), "harness executions"):
        if item.get("trust") != harness["trust"] or ("termination_unconfirmed" in item and not isinstance(item["termination_unconfirmed"], bool)):
            raise _invalid("harness executions")
    for item in _diagnostic_rows(evidence.get("verified_artifacts"), "verified artifacts"):
        if item.get("trust") != evidence["trust"] or not isinstance(item.get("digest_matches"), bool) or not _evidence_hash(item.get("hash")):
            raise _invalid("verified artifacts")
    _diagnostic_rows(evidence.get("verifications"), "verification records")
    _diagnostic_rows(evidence.get("reviews"), "review records")
    return value


def _checked_capability_stats(value: Dict[str, Any], project: str) -> Dict[str, Any]:
    summary = _as_object(value.get("summary"), "capability summary")
    if (
        value.get("side_effects") is not False
        or value.get("authority") != _DIAGNOSTIC_AUTHORITY
        or value.get("untrusted_claims_excluded") is not True
        or value.get("project_id") != project
        or value.get("statistics_version") != "openagent.capability-stats/v1"
        or not _safe_integer(value.get("schema_version"), 1)
        or not _safe_integer(value.get("generated_at"), 1)
        or not _safe_integer(value.get("min_recommended_samples"), 1)
        or not _safe_integer(summary.get("total_tasks"), 0)
        or not isinstance(summary.get("insufficient_sample"), bool)
        or not isinstance(value.get("agents"), list)
        or not isinstance(value.get("advisories"), list)
    ):
        raise _invalid("capability stats")
    _as_string(value.get("workspace_id"), "capability stats workspace_id")
    return value


def _checked_recovery_evidence(value: Dict[str, Any], project: str, task: str) -> Dict[str, Any]:
    for forbidden in ("context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id", "control_lease_id", "lease_id"):
        if forbidden in value:
            raise _invalid("recovery evidence snapshot field")
    if (value.get("schema_version") != "openagent.recovery-evidence/v1" or value.get("project_id") != project or value.get("task_id") != task
        or value.get("side_effects") is not False or value.get("authority") != _DIAGNOSTIC_AUTHORITY
        or not _diagnostic_state(value.get("task_state")) or not _safe_integer(value.get("task_version"), 1)
        or not _safe_integer(value.get("artifact_version"), 0) or not isinstance(value.get("verified"), bool)
        or not isinstance(value.get("control_held"), bool) or not isinstance(value.get("quota_deferred"), bool)):
        raise _invalid("recovery evidence")
    if value["artifact_version"] == 0:
        if value.get("artifact_hash") or value["verified"]:
            raise _invalid("recovery artifact")
    elif not _evidence_hash(value.get("artifact_hash")):
        raise _invalid("recovery artifact")
    if value["control_held"]:
        _as_string(value.get("control_owner"), "recovery control owner")
    elif value.get("control_owner"):
        raise _invalid("recovery control owner")
    if not isinstance(value.get("audit_refs"), list) or any(not isinstance(ref, str) or not ref for ref in value["audit_refs"]):
        raise _invalid("recovery audit references")
    for key, status in (("verification", "passed"), ("review", "approved")):
        if key in value:
            ref = _as_object(value[key], key)
            if ref.get(status) is not True or ref.get("artifact_version") != value["artifact_version"] or ref.get("artifact_hash") != value.get("artifact_hash"):
                raise _invalid(key)
    return value


_FORBIDDEN_CHECKPOINT_FIELDS = (
    "context_text",
    "file_snapshot",
    "agent_claim_in_objective",
    "execution_lease_id",
    "control_lease_id",
    "lease_id",
)


def _checked_handoff_checkpoints(handoffs: Any, what: str) -> List[Dict[str, Any]]:
    rows = _diagnostic_rows(handoffs, what)
    for row in rows:
        checkpoint = _as_object(row.get("checkpoint"), what + " checkpoint")
        for forbidden in _FORBIDDEN_CHECKPOINT_FIELDS:
            if forbidden in checkpoint:
                raise _invalid("handoff checkpoint snapshot field")
    return rows


def _checked_ide_workspace(value: Dict[str, Any], project: str, task_id: Optional[str] = None) -> Dict[str, Any]:
    if value.get("side_effects") is not False or value.get("protocol_version") != PROTOCOL_VERSION:
        raise _invalid("IDE workspace")
    _as_string(value.get("workspace_id"), "IDE workspace workspace_id")
    proj = _as_object(value.get("project"), "IDE workspace project")
    if proj.get("id") != project:
        raise _invalid("IDE workspace project")
    if task_id is not None and value.get("task_id") != task_id:
        raise _invalid("IDE workspace task_id")
    graph = _as_object(value.get("graph"), "IDE workspace graph")
    if not isinstance(graph.get("tasks"), list) or not isinstance(graph.get("dependencies"), list):
        raise _invalid("IDE workspace graph")
    _diagnostic_rows(value.get("scoped_artifacts"), "IDE workspace artifacts")
    _diagnostic_rows(value.get("transcripts"), "IDE workspace transcripts")
    for adapter in _diagnostic_rows(value.get("adapters"), "IDE workspace adapters"):
        ref = adapter.get("credential_ref")
        if isinstance(ref, str) and ref != "":
            raise _invalid("IDE workspace adapter secret")
    for item in _diagnostic_rows(value.get("executions"), "IDE workspace executions"):
        if "termination_unconfirmed" in item and not isinstance(item["termination_unconfirmed"], bool):
            raise _invalid("IDE workspace executions")
    _checked_handoff_checkpoints(value.get("harness_handoffs"), "IDE workspace handoffs")
    return value


def _checked_team_matrix(value: Dict[str, Any]) -> Dict[str, Any]:
    if value.get("side_effects") is not False or value.get("authority") != "human_planning_non_authoritative":
        raise _invalid("team matrix")
    _as_string(value.get("workspace_id"), "team matrix workspace_id")
    _diagnostic_rows(value.get("teams"), "team matrix teams")
    _diagnostic_rows(value.get("assignments"), "team matrix assignments")
    return value


def _checked_tenant_policies(value: Dict[str, Any]) -> Dict[str, Any]:
    if value.get("side_effects") is not False:
        raise _invalid("policies")
    _as_string(value.get("workspace_id"), "policies workspace_id")
    for pol in _diagnostic_rows(value.get("policies"), "policies list"):
        _as_string(pol.get("id"), "policy id")
        _as_string(pol.get("action"), "policy action")
        if pol.get("effect") not in ("allow", "deny") or not isinstance(pol.get("active"), bool) or not _safe_integer(pol.get("version"), 1):
            raise _invalid("policy record")
    return value


def _checked_org_proposals(value: Dict[str, Any]) -> Dict[str, Any]:
    if value.get("side_effects") is not False:
        raise _invalid("org proposals")
    _as_string(value.get("workspace_id"), "org proposals workspace_id")
    for prop in _diagnostic_rows(value.get("proposals"), "org proposals list"):
        _as_string(prop.get("id"), "proposal id")
        _as_string(prop.get("kind"), "proposal kind")
        if prop.get("status") not in ("pending", "approved", "rejected") or not _safe_integer(prop.get("version"), 1):
            raise _invalid("org proposal record")
    return value


def _checked_harness_handoffs(value: Dict[str, Any], project: str, task_id: str) -> Dict[str, Any]:
    if value.get("side_effects") is not False or value.get("project_id") != project or value.get("task_id") != task_id:
        raise _invalid("harness handoffs")
    _checked_handoff_checkpoints(value.get("handoffs"), "harness handoffs list")
    return value


def _parse_json(text: str) -> Any:
    if text.strip() == "":
        return None
    try:
        return json.loads(text)
    except ValueError:
        raise _invalid("JSON") from None


class CommandCenterClient:
    """Client for one workspace token against one Command Center host."""

    def __init__(
        self,
        base_url: str,
        token: str,
        *,
        transport: Optional[Transport] = None,
        max_attempts: int = _DEFAULT_ATTEMPTS,
        timeout: float = _DEFAULT_TIMEOUT,
        sleeper: Optional[Callable[[float], None]] = None,
        on_deprecation: Optional[Callable[[Dict[str, Any]], None]] = None,
    ) -> None:
        if not isinstance(token, str) or not token.startswith(_TOKEN_PREFIX):
            raise CommandCenterError(
                "token must be a ccpat_ bearer token", category="validation", code="validation"
            )
        self._base_url = _normalise_base_url(base_url)
        self._token = token
        self._transport = transport or _urlopen_transport
        if not callable(self._transport):
            raise CommandCenterError(
                "transport must be callable", category="validation", code="validation"
            )
        self._max_attempts = min(max(int(max_attempts), 1), 10)
        self._timeout = max(float(timeout), 0.001)
        self._sleeper = sleeper or time.sleep
        self._on_deprecation = on_deprecation
        self._next_rpc_id = 1

    def _report_deprecation(self, path: str, response: Response) -> None:
        """Surface server deprecation and sunset markers to the caller."""
        if self._on_deprecation is None:
            return
        deprecation = response.header("Deprecation")
        sunset = response.header("Sunset")
        if deprecation is None and sunset is None:
            return
        notice: Dict[str, Any] = {"path": path}
        if deprecation is not None:
            notice["deprecation"] = deprecation
        if sunset is not None:
            notice["sunset"] = sunset
        try:
            self._on_deprecation(notice)
        except Exception:
            # A misbehaving callback must not turn a successful response into
            # an error for the caller.
            pass

    # -- A2A -------------------------------------------------------------

    def agent_card(self) -> Dict[str, Any]:
        """Return the composite-team card visible to this token."""
        body = _as_object(self._request("GET", _A2A_PATH + "/agent-card", True), "agent card")
        _as_string(body.get("protocol"), "agent card")
        _as_string(body.get("version"), "agent card")
        _as_string(body.get("workspace_id"), "agent card")
        return body

    def create_task(
        self,
        project: str,
        title: str,
        objective: str,
        acceptance: str,
        budget: int,
        *,
        task_id: Optional[str] = None,
        dependencies: Optional[List[str]] = None,
        dependency_gates: Optional[Sequence[Mapping[str, str]]] = None,
        max_rounds: Optional[int] = None,
        draft: bool = False,
        idempotency_key: Optional[str] = None,
    ) -> Dict[str, Any]:
        """Create a governed task. The key survives every transport retry."""
        normalized_gates: Optional[List[Dict[str, str]]] = None
        if dependency_gates is not None:
            if isinstance(dependency_gates, (str, bytes, Mapping)):
                raise CommandCenterError(
                    "dependency_gates must be a sequence of gate mappings",
                    category="validation",
                    code="validation",
                )
            normalized_gates = []
            for gate in dependency_gates:
                if not isinstance(gate, Mapping):
                    raise CommandCenterError(
                        "each dependency gate must be a mapping",
                        category="validation",
                        code="validation",
                    )
                depends_on = gate.get("depends_on")
                condition = gate.get("condition")
                if (
                    not isinstance(depends_on, str)
                    or not depends_on.strip()
                    or not isinstance(condition, str)
                    or condition not in DEPENDENCY_CONDITIONS
                ):
                    raise CommandCenterError(
                        "each dependency gate requires depends_on and condition",
                        category="validation",
                        code="validation",
                    )
                normalized_gates.append({"depends_on": depends_on, "condition": condition})
        if max_rounds is not None and (
            isinstance(max_rounds, bool) or not isinstance(max_rounds, int) or not 1 <= max_rounds <= 100
        ):
            raise CommandCenterError("max_rounds must be 1-100", category="validation", code="validation")
        if not isinstance(draft, bool):
            raise CommandCenterError("draft must be a boolean", category="validation", code="validation")
        key = idempotency_key or new_idempotency_key("sdk-task")
        payload: Dict[str, Any] = {
            "project": project,
            "title": title,
            "objective": objective,
            "acceptance": acceptance,
            "budget": budget,
            "idempotency_key": key,
        }
        if task_id is not None:
            payload["id"] = task_id
        if dependencies is not None:
            payload["dependencies"] = dependencies
        if normalized_gates is not None:
            payload["dependency_gates"] = normalized_gates
        if max_rounds is not None:
            payload["max_rounds"] = max_rounds
        if draft:
            payload["draft"] = True
        body = _as_object(
            self._request("POST", _A2A_PATH + "/tasks", True, payload, {"Idempotency-Key": key}),
            "task creation",
        )
        task = _as_object(body.get("task"), "task creation")
        _as_string(task.get("id"), "task creation")
        if draft and task.get("state") != "draft":
            raise _invalid("draft creation")
        return body

    def get_task(self, project: str, task_id: str) -> Dict[str, Any]:
        """Return one task and its deliverables."""
        path = "%s/tasks/%s/%s" % (
            _A2A_PATH,
            urllib.parse.quote(project, safe=""),
            urllib.parse.quote(task_id, safe=""),
        )
        body = _as_object(self._request("GET", path, True), "task read")
        task = _as_object(body.get("task"), "task read")
        _as_string(task.get("id"), "task read")
        _as_number(task.get("version"), "task read")
        return body

    # -- MCP -------------------------------------------------------------

    def initialize(self, client_info: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
        """Negotiate the MCP protocol version."""
        info = dict(client_info or {"name": "openagent-command-center-sdk", "version": SDK_VERSION})
        result = _as_object(
            self._rpc(
                "initialize",
                {"protocolVersion": MCP_PROTOCOL_VERSION, "capabilities": {}, "clientInfo": info},
            ),
            "initialize",
        )
        _as_string(result.get("protocolVersion"), "initialize")
        return result

    def ping(self) -> None:
        self._rpc("ping")

    def list_tools(self) -> List[Dict[str, Any]]:
        """Return only the tools covered by the token's scopes."""
        result = _as_object(self._rpc("tools/list"), "tool list")
        tools = result.get("tools")
        if not isinstance(tools, list):
            raise _invalid("tool list")
        parsed = []
        for tool in tools:
            record = _as_object(tool, "tool definition")
            parsed.append(
                {
                    "name": _as_string(record.get("name"), "tool definition"),
                    "description": record.get("description") if isinstance(record.get("description"), str) else "",
                    "inputSchema": record.get("inputSchema") or {},
                }
            )
        return parsed

    def call_tool(
        self,
        name: str,
        arguments: Optional[Mapping[str, Any]] = None,
        *,
        idempotency_key: Optional[str] = None,
    ) -> Dict[str, Any]:
        """Call one governed tool; write tools require a local idempotency key."""
        if not isinstance(name, str) or name.strip() == "":
            raise CommandCenterError("tool name is required", category="validation", code="validation")
        payload: Dict[str, Any] = dict(arguments or {})
        idempotent = name in _WRITE_TOOLS
        if idempotent:
            existing = payload.get("idempotency_key")
            if existing is not None and not isinstance(existing, str):
                raise CommandCenterError(
                    "idempotency_key must be a string", category="validation", code="validation"
                )
            if idempotency_key is not None and existing is not None and idempotency_key != existing:
                raise CommandCenterError(
                    "conflicting idempotency keys", category="validation", code="validation"
                )
            key = idempotency_key if idempotency_key is not None else existing
            if not key or not key.strip():
                raise CommandCenterError(
                    "%s requires an idempotency key" % name, category="validation", code="validation"
                )
            payload["idempotency_key"] = key
        result = _as_object(self._rpc("tools/call", {"name": name, "arguments": payload}), "tool call")
        content = result.get("content")
        if not isinstance(content, list):
            raise _invalid("tool result")
        if result.get("isError") is True:
            code = "internal"
            first = content[0] if content else None
            text = first.get("text") if isinstance(first, dict) else None
            if isinstance(text, str):
                try:
                    parsed = json.loads(text)
                except ValueError:
                    parsed = None
                if isinstance(parsed, dict) and isinstance(parsed.get("error"), str):
                    code = parsed["error"]
            category = _TOOL_CATEGORIES.get(code, "runtime_failure")
            raise CommandCenterError(
                "tool %s failed: %s" % (name, code),
                category=category,
                code=code,
                retryable=idempotent and category == "transient_transport",
            )
        return result.get("structuredContent") or {}

    def replay(
        self,
        project: str,
        *,
        task: Optional[str] = None,
        after: int = 0,
        through: int = 0,
        message_after: int = 0,
        message_through: int = 0,
        limit: Optional[int] = None,
    ) -> Dict[str, Any]:
        """Reconstruct a bounded historical window through the governed MCP tool.

        Replay is a pure read: the server creates no receipt, event, budget
        movement or execution, and always reports ``side_effects=False``.
        """
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        arguments: Dict[str, Any] = {"project": project}
        if task is not None:
            if not isinstance(task, str) or not task:
                raise CommandCenterError("task must be a non-empty string", category="validation", code="validation")
            arguments["task"] = task
        numbers = {
            "after": after,
            "through": through,
            "message_after": message_after,
            "message_through": message_through,
        }
        for name, value in numbers.items():
            if isinstance(value, bool) or not isinstance(value, int) or value < 0:
                raise CommandCenterError("%s must be a non-negative integer" % name, category="validation", code="validation")
            if value:
                arguments[name] = value
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 500:
                raise CommandCenterError("limit must be 1-500", category="validation", code="validation")
            arguments["limit"] = limit
        result = self.call_tool("replay.get", arguments)
        if result.get("side_effects") is not False or not isinstance(result.get("frames"), list) or not isinstance(result.get("states"), list):
            raise CommandCenterError("invalid replay result", category="unknown", code="invalid_response")
        return result

    def replay_a2a(
        self,
        project: str,
        *,
        task: Optional[str] = None,
        after: int = 0,
        through: int = 0,
        message_after: int = 0,
        message_through: int = 0,
        limit: Optional[int] = None,
    ) -> Dict[str, Any]:
        """Read the same bounded reconstruction through the A2A surface."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        query: Dict[str, str] = {}
        if task is not None:
            if not isinstance(task, str) or not task:
                raise CommandCenterError("task must be a non-empty string", category="validation", code="validation")
            query["task"] = task
        numbers = {
            "after": after,
            "through": through,
            "message_after": message_after,
            "message_through": message_through,
        }
        for name, value in numbers.items():
            if isinstance(value, bool) or not isinstance(value, int) or value < 0:
                raise CommandCenterError("%s must be non-negative" % name, category="validation", code="validation")
            if value:
                query[name] = str(value)
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 500:
                raise CommandCenterError("limit must be 1-500", category="validation", code="validation")
            query["limit"] = str(limit)
        suffix = "?" + urllib.parse.urlencode(query) if query else ""
        path = "%s/projects/%s/replay%s" % (_A2A_PATH, urllib.parse.quote(project, safe=""), suffix)
        result = _as_object(self._request("GET", path, True), "A2A replay")
        if result.get("side_effects") is not False or not isinstance(result.get("frames"), list) or not isinstance(result.get("states"), list):
            raise CommandCenterError("invalid replay result", category="unknown", code="invalid_response")
        return result

    def traces(
        self,
        project: str,
        *,
        after: int = 0,
        after_id: Optional[str] = None,
        limit: Optional[int] = None,
    ) -> Dict[str, Any]:
        """Export a bounded OTLP trace window through the governed MCP tool."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        args: Dict[str, Any] = {"project": project}
        if isinstance(after, bool) or not isinstance(after, int) or after < 0:
            raise CommandCenterError("after must be non-negative", category="validation", code="validation")
        if after:
            args["after"] = after
        if after_id is not None:
            if not isinstance(after_id, str) or not after_id:
                raise CommandCenterError("after_id must be non-empty", category="validation", code="validation")
            args["after_id"] = after_id
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 500:
                raise CommandCenterError("limit must be 1-500", category="validation", code="validation")
            args["limit"] = limit
        result = self.call_tool("traces.get", args)
        if result.get("side_effects") is not False or not result.get("otlp"):
            raise CommandCenterError("invalid trace export", category="unknown", code="invalid_response")
        return result

    def metrics(self, project: str) -> Dict[str, Any]:
        """Export point-in-time OTLP cost and resource gauges."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        result = self.call_tool("metrics.get", {"project": project})
        if result.get("side_effects") is not False or not result.get("otlp"):
            raise CommandCenterError("invalid metric export", category="unknown", code="invalid_response")
        return result

    def traces_a2a(
        self,
        project: str,
        *,
        after: int = 0,
        after_id: Optional[str] = None,
        limit: Optional[int] = None,
    ) -> Dict[str, Any]:
        """Read the same trace export through the A2A surface."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        query: Dict[str, str] = {}
        if isinstance(after, bool) or not isinstance(after, int) or after < 0:
            raise CommandCenterError("after must be non-negative", category="validation", code="validation")
        if after:
            query["after"] = str(after)
        if after_id is not None:
            if not isinstance(after_id, str) or not after_id:
                raise CommandCenterError("after_id must be non-empty", category="validation", code="validation")
            query["after_id"] = after_id
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 500:
                raise CommandCenterError("limit must be 1-500", category="validation", code="validation")
            query["limit"] = str(limit)
        suffix = "?" + urllib.parse.urlencode(query) if query else ""
        path = "%s/projects/%s/traces%s" % (_A2A_PATH, urllib.parse.quote(project, safe=""), suffix)
        result = _as_object(self._request("GET", path, True), "A2A trace export")
        if result.get("side_effects") is not False or not result.get("otlp"):
            raise CommandCenterError("invalid trace export", category="unknown", code="invalid_response")
        return result

    def metrics_a2a(self, project: str) -> Dict[str, Any]:
        """Read the same metric export through the A2A surface."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        path = "%s/projects/%s/metrics" % (_A2A_PATH, urllib.parse.quote(project, safe=""))
        result = _as_object(self._request("GET", path, True), "A2A metric export")
        if result.get("side_effects") is not False or not result.get("otlp"):
            raise CommandCenterError("invalid metric export", category="unknown", code="invalid_response")
        return result

    def attention(self, project: str, *, limit: Optional[int] = None) -> Dict[str, Any]:
        """List everything waiting for a human: approvals, takeovers and alerts."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        args: Dict[str, Any] = {"project": project}
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= _MAX_ATTENTION_ITEMS:
                raise CommandCenterError(
                    "limit must be 1-%d" % _MAX_ATTENTION_ITEMS, category="validation", code="validation"
                )
            args["limit"] = limit
        return _checked_attention(self.call_tool("attention.get", args))

    def attention_a2a(self, project: str, *, limit: Optional[int] = None) -> Dict[str, Any]:
        """Read the same attention projection through the A2A surface."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        query: Dict[str, str] = {}
        if limit is not None:
            if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= _MAX_ATTENTION_ITEMS:
                raise CommandCenterError(
                    "limit must be 1-%d" % _MAX_ATTENTION_ITEMS, category="validation", code="validation"
                )
            query["limit"] = str(limit)
        suffix = "?" + urllib.parse.urlencode(query) if query else ""
        path = "%s/projects/%s/attention%s" % (_A2A_PATH, urllib.parse.quote(project, safe=""), suffix)
        return _checked_attention(_as_object(self._request("GET", path, True), "A2A attention"))

    def task_facts(self, project: str, task_id: str) -> Dict[str, Any]:
        """Read the three-tier fact projection for one task (side-effect free)."""
        if not isinstance(project, str) or not project.strip() or not isinstance(task_id, str) or not task_id.strip():
            raise CommandCenterError("project and task_id are required", category="validation", code="validation")
        return _checked_task_facts(_as_object(self.call_tool("task.facts", {"project": project, "task": task_id}), "task facts"), project, task_id)

    def capability_stats(self, project: str) -> Dict[str, Any]:
        """Read non-authoritative capability statistics built from objective persisted facts."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        return _checked_capability_stats(_as_object(self.call_tool("capability_stats.get", {"project": project}), "capability stats"), project)

    def recovery_evidence(self, project: str, task_id: str) -> Dict[str, Any]:
        """Read portable objective recovery references for one task (no context or file snapshots)."""
        if not isinstance(project, str) or not project.strip() or not isinstance(task_id, str) or not task_id.strip():
            raise CommandCenterError("project and task_id are required", category="validation", code="validation")
        return _checked_recovery_evidence(
            _as_object(self.call_tool("recovery_evidence.get", {"project": project, "task": task_id}), "recovery evidence"), project, task_id
        )

    def ide_workspace(self, project: str, task_id: Optional[str] = None) -> Dict[str, Any]:
        """Read the read-only, secret-free IDE multi-panel projection for one project."""
        if not isinstance(project, str) or not project.strip():
            raise CommandCenterError("project is required", category="validation", code="validation")
        if task_id is not None and (not isinstance(task_id, str) or not task_id.strip()):
            raise CommandCenterError("task_id must be non-empty when provided", category="validation", code="validation")
        args: Dict[str, Any] = {"project": project, "task": task_id} if task_id is not None else {"project": project}
        return _checked_ide_workspace(
            _as_object(self.call_tool("ide_workspace.get", args), "IDE workspace"), project, task_id
        )

    def team_matrix(self) -> Dict[str, Any]:
        """Read the non-authoritative human planning team matrix for the token's workspace."""
        return _checked_team_matrix(_as_object(self.call_tool("team_matrix.get", {}), "team matrix"))

    def policies(self) -> Dict[str, Any]:
        """List tenant governance policies applicable to the token's workspace (read-only)."""
        return _checked_tenant_policies(_as_object(self.call_tool("policies.list", {}), "policies"))

    def org_proposals(self) -> Dict[str, Any]:
        """List organizational learning proposals for the token's workspace (read-only)."""
        return _checked_org_proposals(_as_object(self.call_tool("org_proposals.list", {}), "org proposals"))

    def harness_handoffs(self, project: str, task_id: str) -> Dict[str, Any]:
        """Read recorded cross-harness handoff checkpoints for one task (objective references only)."""
        if not isinstance(project, str) or not project.strip() or not isinstance(task_id, str) or not task_id.strip():
            raise CommandCenterError("project and task_id are required", category="validation", code="validation")
        return _checked_harness_handoffs(
            _as_object(self.call_tool("harness_handoffs.list", {"project": project, "task": task_id}), "harness handoffs"), project, task_id
        )

    # -- transport -------------------------------------------------------

    def _rpc(self, method: str, params: Any = _MISSING) -> Any:
        rpc_id = self._next_rpc_id
        self._next_rpc_id += 1
        payload: Dict[str, Any] = {"jsonrpc": "2.0", "id": rpc_id, "method": method}
        if params is not _MISSING:
            payload["params"] = params
        body = self._request("POST", _MCP_PATH, True, payload)
        envelope = _as_object(body, "JSON-RPC")
        if envelope.get("error") is not None:
            error = _as_object(envelope.get("error"), "JSON-RPC error")
            raw_code = _as_number(error.get("code"), "JSON-RPC error")
            if raw_code != int(raw_code):
                raise _invalid("JSON-RPC error")
            code = int(raw_code)
            message = error.get("message") if isinstance(error.get("message"), str) else "JSON-RPC error"
            raise CommandCenterError(
                message,
                category=_category_for_rpc(code),
                code=str(code),
                rpc_code=code,
            )
        if "result" not in envelope:
            raise _invalid("JSON-RPC")
        return envelope["result"]

    def _request(
        self,
        method: str,
        path: str,
        idempotent: bool,
        payload: Any = None,
        extra_headers: Optional[Mapping[str, str]] = None,
    ) -> Any:
        trace_id = _new_trace_id()
        last_error: Optional[CommandCenterError] = None
        for attempt in range(1, self._max_attempts + 1):
            try:
                return self._once(method, path, payload, extra_headers, trace_id, attempt)
            except CommandCenterError as error:
                error.attempts = attempt
                if not idempotent or not error.retryable or attempt >= self._max_attempts:
                    raise
                last_error = error
                delay_ms = error.retry_after_ms
                if delay_ms is None:
                    delay_ms = int(_backoff_seconds(attempt) * 1000)
                self._sleeper(delay_ms / 1000.0)
        if last_error is not None:
            raise last_error
        raise CommandCenterError("request failed", category="unknown", code="unknown", trace_id=trace_id)

    def _once(
        self,
        method: str,
        path: str,
        payload: Any,
        extra_headers: Optional[Mapping[str, str]],
        trace_id: str,
        attempt: int,
    ) -> Any:
        headers: Dict[str, str] = {
            "Accept": "application/json",
            "Authorization": "Bearer " + self._token,
            "X-Trace-Id": trace_id,
            "X-Attempt-No": str(attempt),
        }
        headers.update(extra_headers or {})
        body: Optional[bytes] = None
        if payload is not None:
            headers["Content-Type"] = "application/json"
            body = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        request = Request(method, self._base_url + path, headers, body, self._timeout)
        try:
            response = self._transport(request)
        except (OSError, urllib.error.URLError) as error:
            timed_out = isinstance(error, TimeoutError)
            raise CommandCenterError(
                "request timed out" if timed_out else "transport failure",
                category="transient_transport",
                code="timeout" if timed_out else "transport",
                retryable=True,
                trace_id=trace_id,
            ) from error
        if len(response.body) > _MAX_RESPONSE_BYTES:
            raise CommandCenterError(
                "response exceeds maximum size",
                category="unknown",
                status=response.status,
                code="response_too_large",
                trace_id=trace_id,
            )
        text = response.body.decode("utf-8", errors="replace")
        if response.status == 202:
            self._report_deprecation(path, response)
            return None
        if 200 <= response.status < 300:
            self._report_deprecation(path, response)
            return _parse_json(text)
        code = ""
        parsed: Any = None
        if text.strip():
            try:
                parsed = json.loads(text)
            except ValueError:
                parsed = None
        if isinstance(parsed, dict) and isinstance(parsed.get("error"), str):
            code = parsed["error"]
        raise CommandCenterError(
            "request failed with status %d%s" % (response.status, "" if code == "" else " (%s)" % code),
            category=_category_for_status(response.status),
            status=response.status,
            code=code,
            retryable=response.status == 429 or (response.status >= 500 and response.status != 501),
            trace_id=trace_id,
            retry_after_ms=_parse_retry_after(response.header("Retry-After")),
        )

# Copyright 2026 The OpenAgent Authors. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0

import io
import json
import pathlib
import sys
import threading
import unittest
import urllib.error
from unittest.mock import patch
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "src"))

import openagent_command_center as sdk  # noqa: E402
from openagent_command_center import (  # noqa: E402
    CommandCenterClient,
    CommandCenterError,
    Response,
    new_idempotency_key,
)

TOKEN = "ccpat_sdk_test_token_value_1234567890"


def agent_card():
    return {
        "protocol": "a2a-draft/1.0",
        "version": "1.0",
        "name": "Composite Team: Lab",
        "organization_id": "org-1",
        "workspace_id": "workspace",
        "capabilities": {"mcp": True, "webhooks": True, "async_tasks": True, "human_review_required": True},
        "authentication": {"schemes": ["bearer"], "token_prefix": "ccpat_"},
        "skills": [],
        "endpoints": {"mcp": "/mcp", "tasks": "/a2a/tasks", "agent_card": "/a2a/agent-card"},
    }


def task(state="ready"):
    return {
        "project_id": "sample",
        "id": "task-1",
        "title": "Task",
        "objective": "Do it",
        "acceptance": "Done",
        "state": state,
        "version": 1,
        "budget": 5,
        "usage": 0,
        "artifact_version": 0,
    }


def reply(status, body, headers=None):
    payload = body if isinstance(body, str) else json.dumps(body)
    return Response(status, {key.lower(): value for key, value in (headers or {}).items()}, payload.encode("utf-8"))


class Harness:
    def __init__(self, handler):
        self.calls = []
        self.sleeps = []
        self.handler = handler
        self.client = CommandCenterClient(
            "https://host.example/api/command-center/",
            TOKEN,
            transport=self.transport,
            sleeper=self.sleeps.append,
        )

    def transport(self, request):
        self.calls.append(request)
        return self.handler(len(self.calls) - 1, request)

    def body(self, index):
        return json.loads(self.calls[index].body.decode("utf-8"))


class ClientConstructionTests(unittest.TestCase):
    def test_rejects_non_ccpat_token(self):
        with self.assertRaises(CommandCenterError) as caught:
            CommandCenterClient("https://host.example/v1", "secret")
        self.assertEqual(caught.exception.category, "validation")

    def test_rejects_relative_or_dirty_base_url(self):
        for base in ("/v1", "https://host.example/v1?x=1", "ftp://host.example/v1"):
            with self.assertRaises(CommandCenterError):
                CommandCenterClient(base, TOKEN)

    def test_generated_keys_are_unique(self):
        self.assertEqual(len({new_idempotency_key("sdk-task") for _ in range(50)}), 50)


class RedirectTransportTests(unittest.TestCase):
    def test_http_error_stream_closed_on_success_and_oversize(self):
        request = sdk.Request("GET", "http://127.0.0.1/fixture", {})
        for body in (b"redirect", b"x" * (sdk._MAX_RESPONSE_BYTES + 1)):
            stream = io.BytesIO(body)
            error = urllib.error.HTTPError(request.url, 302, "redirect", {}, stream)
            with patch.object(sdk._NO_REDIRECT_OPENER, "open", side_effect=error):
                if len(body) > sdk._MAX_RESPONSE_BYTES:
                    with self.assertRaises(CommandCenterError) as caught:
                        sdk._urlopen_transport(request)
                    self.assertEqual(caught.exception.code, "response_too_large")
                else:
                    self.assertEqual(sdk._urlopen_transport(request).body, body)
            self.assertTrue(stream.closed)


    def test_default_transport_does_not_follow_redirect_or_forward_bearer(self):
        target_hits = []

        class TargetHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                target_hits.append(self.headers.get("Authorization"))
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"protocol":"a2a-draft/1.0"}')

            def log_message(self, format, *args):
                pass

        target = ThreadingHTTPServer(("127.0.0.1", 0), TargetHandler)
        target_url = "http://127.0.0.1:%d/a2a/agent-card" % target.server_port

        class RedirectHandler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(302)
                self.send_header("Location", target_url)
                self.end_headers()

            def log_message(self, format, *args):
                pass

        source = ThreadingHTTPServer(("127.0.0.1", 0), RedirectHandler)
        threads = [
            threading.Thread(target=server.serve_forever, daemon=True)
            for server in (target, source)
        ]
        for thread in threads:
            thread.start()
        try:
            client = CommandCenterClient(
                "http://127.0.0.1:%d" % source.server_port,
                TOKEN,
                max_attempts=1,
                timeout=2.0,
            )
            with self.assertRaises(CommandCenterError) as caught:
                client.agent_card()
            self.assertEqual(caught.exception.status, 302)
            self.assertEqual(target_hits, [])
        finally:
            for server in (source, target):
                server.shutdown()
                server.server_close()
            for thread in threads:
                thread.join(timeout=2.0)


class A2AClientTests(unittest.TestCase):
    def test_agent_card_uses_documented_path_and_bearer(self):
        harness = Harness(lambda index, request: reply(200, agent_card()))
        card = harness.client.agent_card()
        self.assertEqual(card["workspace_id"], "workspace")
        self.assertEqual(len(harness.calls), 1)
        self.assertEqual(harness.calls[0].url, "https://host.example/api/command-center/a2a/agent-card")
        self.assertEqual(harness.calls[0].headers["Authorization"], "Bearer " + TOKEN)
        self.assertEqual(harness.calls[0].headers["X-Attempt-No"], "1")
        self.assertRegex(harness.calls[0].headers["X-Trace-Id"], r"^trace_[0-9a-f]{24}$")

    def test_create_task_reuses_one_key_across_retries(self):
        harness = Harness(
            lambda index, request: reply(503, {"error": "unavailable"})
            if index == 0
            else reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "project_id": "sample",
                    "task": task(),
                },
            )
        )
        created = harness.client.create_task(
            "sample", "Task", "Do it", "Done", 5
        )
        self.assertEqual(created["task"]["id"], "task-1")
        self.assertEqual(len(harness.calls), 2)
        first = harness.body(0)["idempotency_key"]
        second = harness.body(1)["idempotency_key"]
        self.assertTrue(first.startswith("sdk-task-"))
        self.assertEqual(first, second)
        self.assertEqual(harness.calls[0].headers["Idempotency-Key"], first)
        self.assertEqual(harness.calls[1].headers["Idempotency-Key"], first)
        self.assertEqual(harness.calls[1].headers["X-Attempt-No"], "2")
        self.assertEqual(len(harness.sleeps), 1)
        self.assertGreaterEqual(harness.sleeps[0], 0.2)

    def test_rate_limit_honours_retry_after(self):
        harness = Harness(
            lambda index, request: reply(429, {"error": "rate_limit"}, {"Retry-After": "2"})
            if index == 0
            else reply(200, agent_card())
        )
        harness.client.agent_card()
        self.assertEqual(harness.sleeps, [2.0])

    def test_get_task_quotes_path_segments(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "project_id": "sample",
                    "task": task("running"),
                    "deliverables": {"artifacts": [], "reviews": [], "revisions": []},
                },
            )
        )
        status = harness.client.get_task("sample", "task-1")
        self.assertEqual(status["task"]["state"], "running")
        self.assertEqual(
            harness.calls[0].url, "https://host.example/api/command-center/a2a/tasks/sample/task-1"
        )


class ErrorMappingTests(unittest.TestCase):
    def test_authentication_is_not_retried_and_never_echoes_the_token(self):
        harness = Harness(lambda index, request: reply(401, {"error": "authentication_required"}))
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.agent_card()
        error = caught.exception
        self.assertEqual(error.category, "authentication")
        self.assertEqual(error.status, 401)
        self.assertEqual(error.attempts, 1)
        self.assertFalse(error.retryable)
        self.assertNotIn(TOKEN, str(error))
        self.assertEqual(len(harness.calls), 1)

    def test_status_categories(self):
        for status, category in ((403, "authorization"), (409, "conflict"), (400, "validation")):
            harness = Harness(lambda index, request, status=status: reply(status, {"error": "x"}))
            with self.assertRaises(CommandCenterError) as caught:
                harness.client.agent_card()
            self.assertEqual(caught.exception.category, category)
            self.assertEqual(caught.exception.status, status)

    def test_non_json_gateway_error_still_retries(self):
        harness = Harness(
            lambda index, request: reply(503, "<html>bad gateway</html>")
            if index == 0
            else reply(200, agent_card())
        )
        harness.client.agent_card()
        self.assertEqual(len(harness.calls), 2)

    def test_tool_failure_keeps_code_and_classifies_policy_block(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "result": {
                        "content": [{"type": "text", "text": json.dumps({"error": "budget_exhausted"})}],
                        "isError": True,
                    },
                },
            )
        )
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.call_tool("task.create", {"project": "sample"}, idempotency_key="k")
        self.assertEqual(caught.exception.code, "budget_exhausted")
        self.assertEqual(caught.exception.category, "policy_block")


class MCPClientTests(unittest.TestCase):
    def test_write_tools_require_a_local_key_before_any_request(self):
        harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": []}}))
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.call_tool("task.create", {"project": "sample"})
        self.assertEqual(caught.exception.category, "validation")
        with self.assertRaises(CommandCenterError):
            harness.client.call_tool("message.send", {"project": "sample", "text": "hi"})
        self.assertEqual(len(harness.calls), 0)
        harness.client.call_tool("task.create", {"project": "sample"}, idempotency_key="sdk-key")
        self.assertEqual(harness.body(0)["params"]["arguments"]["idempotency_key"], "sdk-key")
        self.assertEqual(harness.calls[0].url, "https://host.example/api/command-center/mcp")

    def test_jsonrpc_error_is_not_retried(self):
        harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "error": {"code": -32601, "message": "method not found"}}
            )
        )
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.initialize()
        self.assertEqual(caught.exception.category, "validation")
        self.assertEqual(caught.exception.rpc_code, -32601)
        self.assertEqual(len(harness.calls), 1)

    def test_malformed_payloads_fail_closed(self):
        missing_task = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "project_id": "sample",
                },
            )
        )
        with self.assertRaises(CommandCenterError) as caught:
            missing_task.client.get_task("sample", "task-1")
        self.assertEqual(caught.exception.code, "invalid_response")

        not_json = Harness(lambda index, request: reply(200, "not-json"))
        with self.assertRaises(CommandCenterError) as caught:
            not_json.client.agent_card()
        self.assertEqual(caught.exception.code, "invalid_response")

        bad_tools = Harness(
            lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"tools": "nope"}})
        )
        with self.assertRaises(CommandCenterError):
            bad_tools.client.list_tools()

    def test_initialize_and_list_tools(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": index + 1,
                    "result": {
                        "protocolVersion": "2025-06-18",
                        "capabilities": {},
                        "serverInfo": {"name": "openagent-command-center", "version": "1.0.0"},
                    },
                },
            )
            if index == 0
            else reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": index + 1,
                    "result": {
                        "tools": [
                            {
                                "name": "workspace.get",
                                "description": "Read workspace",
                                "inputSchema": {"type": "object"},
                            }
                        ]
                    },
                },
            )
        )
        self.assertEqual(harness.client.initialize()["protocolVersion"], "2025-06-18")
        tools = harness.client.list_tools()
        self.assertEqual([tool["name"] for tool in tools], ["workspace.get"])
        self.assertEqual(tools[0]["inputSchema"]["type"], "object")


class A2AReplayTests(unittest.TestCase):
    def test_a2a_replay_uses_composite_path_and_bounded_query(self):
        record = {
            "project_id": "sample", "protocol_version": "1.0", "after": 0,
            "through": 3, "latest": 3, "frames": [], "states": [],
            "truncated": False, "side_effects": False,
        }
        harness = Harness(lambda index, request: reply(200, record))
        result = harness.client.replay_a2a("sample", task="task-1", after=2, limit=5)
        self.assertFalse(result["side_effects"])
        request = harness.calls[0]
        self.assertEqual(request.method, "GET")
        self.assertEqual(
            request.url,
            "https://host.example/api/command-center/a2a/projects/sample/replay?task=task-1&after=2&limit=5",
        )

    def test_a2a_replay_rejects_invalid_bounds_before_any_request(self):
        harness = Harness(lambda index, request: reply(200, {}))
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.replay_a2a("sample", limit=501)
        self.assertEqual(caught.exception.category, "validation")
        self.assertEqual(harness.calls, [])


class ReplayTests(unittest.TestCase):
    def test_replay_is_a_bounded_read_only_tool_call(self):
        record = {
            "project_id": "sample", "protocol_version": "1.0", "after": 0,
            "through": 3, "latest": 3, "frames": [], "states": [],
            "truncated": False, "side_effects": False,
        }
        harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": record}}
            )
        )
        result = harness.client.replay("sample", task="task-1", after=1, through=3, limit=5)
        self.assertFalse(result["side_effects"])
        body = json.loads(harness.calls[0].body.decode("utf-8"))
        self.assertEqual(body["method"], "tools/call")
        self.assertEqual(
            body["params"]["arguments"],
            {"project": "sample", "task": "task-1", "after": 1, "through": 3, "limit": 5},
        )

    def test_replay_rejects_invalid_bounds_before_any_request(self):
        harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": []}}))
        for kwargs in ({"limit": 501}, {"after": -1}, {"task": ""}):
            with self.assertRaises(CommandCenterError) as caught:
                harness.client.replay("sample", **kwargs)
            self.assertEqual(caught.exception.category, "validation")
        self.assertEqual(harness.calls, [])


class ObservabilityTests(unittest.TestCase):
    def test_exports_are_read_only_and_bounded(self):
        document = {"side_effects": False, "otlp": {"resourceSpans": []}}
        harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": document}}
            )
        )
        traces = harness.client.traces("sample", after=2, limit=5)
        self.assertFalse(traces["side_effects"])
        body = json.loads(harness.calls[0].body.decode("utf-8"))
        self.assertEqual(body["params"]["arguments"], {"project": "sample", "after": 2, "limit": 5})
        self.assertFalse(harness.client.metrics("sample")["side_effects"])
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.traces("sample", limit=501)
        self.assertEqual(caught.exception.category, "validation")

    def test_a2a_exports_use_project_paths(self):
        document = {"side_effects": False, "otlp": {"resourceSpans": []}}
        harness = Harness(lambda index, request: reply(200, document))
        harness.client.traces_a2a("sample", after=3)
        self.assertEqual(
            harness.calls[0].url,
            "https://host.example/api/command-center/a2a/projects/sample/traces?after=3",
        )
        harness.client.metrics_a2a("sample")
        self.assertEqual(
            harness.calls[1].url,
            "https://host.example/api/command-center/a2a/projects/sample/metrics",
        )


def attention_feed(**overrides):
    feed = {
        "project_id": "sample",
        "protocol_version": "1.0",
        "generated_at": 1,
        "counts": {"approval": 1, "takeover": 0, "alert": 0, "total": 1},
        "truncated": False,
        "side_effects": False,
        "items": [
            {
                "id": "approval:task-1",
                "kind": "approval",
                "reason": "awaiting_review",
                "task_id": "task-1",
                "title": "Task",
                "state": "awaiting_review",
                "version": 2,
                "actions": ["review", "revision"],
                "updated_at": 1,
            }
        ],
    }
    feed.update(overrides)
    return feed


class AttentionTests(unittest.TestCase):
    def test_mcp_and_a2a_share_one_projection(self):
        harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": attention_feed()}}
            )
        )
        feed = harness.client.attention("sample", limit=50)
        self.assertEqual(feed["counts"]["total"], 1)
        body = json.loads(harness.calls[0].body.decode("utf-8"))
        self.assertEqual(body["params"]["name"], "attention.get")
        self.assertEqual(body["params"]["arguments"], {"project": "sample", "limit": 50})

        a2a = Harness(lambda index, request: reply(200, dict(attention_feed(), protocol="a2a-draft/1.0")))
        a2a.client.attention_a2a("sample", limit=20)
        self.assertEqual(
            a2a.calls[0].url,
            "https://host.example/api/command-center/a2a/projects/sample/attention?limit=20",
        )

    def test_partial_feeds_are_rejected_instead_of_rendered(self):
        for overrides in (
            {"counts": {"approval": 2, "takeover": 0, "alert": 0, "total": 1}},
            {"truncated": True},
            {"side_effects": True},
            {"items": "not-a-list"},
        ):
            harness = Harness(
                lambda index, request, payload=dict(attention_feed(), **overrides): reply(
                    200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": payload}}
                )
            )
            with self.assertRaises(CommandCenterError) as caught:
                harness.client.attention("sample")
            self.assertEqual(caught.exception.code, "invalid_response")

    def test_limit_bounds_are_enforced_before_the_call(self):
        harness = Harness(lambda index, request: reply(200, {}))
        for limit in (0, 201, True):
            with self.assertRaises(CommandCenterError) as caught:
                harness.client.attention("sample", limit=limit)
            self.assertEqual(caught.exception.category, "validation")
        self.assertEqual(harness.calls, [])


class DeprecationTests(unittest.TestCase):
    def _card_headers(self):
        return {"deprecation": "version=2", "sunset": "Wed, 01 Jan 2027 00:00:00 GMT"}

    def test_deprecation_markers_are_surfaced(self):
        notices = []
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "organization_id": "org-1",
                },
                headers=self._card_headers(),
            )
        )
        harness.client._on_deprecation = notices.append
        harness.client.agent_card()
        self.assertEqual(
            notices,
            [{"path": "/a2a/agent-card", "deprecation": "version=2", "sunset": "Wed, 01 Jan 2027 00:00:00 GMT"}],
        )

    def test_misbehaving_callback_does_not_fail_the_call(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "organization_id": "org-1",
                },
                headers={"deprecation": "version=2"},
            )
        )
        def boom(notice):
            raise RuntimeError("callback failure")

        harness.client._on_deprecation = boom
        card = harness.client.agent_card()
        self.assertEqual(card["workspace_id"], "workspace")

    def test_no_callback_ignores_headers(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "organization_id": "org-1",
                },
                headers=self._card_headers(),
            )
        )
        card = harness.client.agent_card()
        self.assertEqual(card["workspace_id"], "workspace")

    def test_501_is_runtime_failure_and_not_retried(self):
        harness = Harness(lambda index, request: reply(501, {"error": "unsupported"}))
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.agent_card()
        self.assertEqual(caught.exception.status, 501)
        self.assertEqual(caught.exception.category, "runtime_failure")
        self.assertFalse(caught.exception.retryable)
        self.assertEqual(caught.exception.attempts, 1)
        self.assertEqual(len(harness.calls), 1)

    def test_oversized_response_fails_explicitly(self):
        harness = Harness(lambda index, request: reply(200, "x" * (4 * 1024 * 1024 + 1)))
        with self.assertRaises(CommandCenterError) as caught:
            harness.client.agent_card()
        self.assertEqual(caught.exception.code, "response_too_large")
        self.assertFalse(caught.exception.retryable)

    def test_base_url_rejects_userinfo_and_non_loopback_http(self):
        for bad in (
            "https://user:pass@host.example/api/command-center",
            "http://host.example/api/command-center",
        ):
            with self.assertRaises(CommandCenterError) as caught:
                CommandCenterClient(bad, TOKEN)
            self.assertEqual(caught.exception.code, "validation")
        local = CommandCenterClient("http://localhost:14000/api/command-center", TOKEN)
        self.assertIsNotNone(local)

    def test_create_task_forwards_dependency_gates_and_max_rounds_and_validates(self):
        harness = Harness(
            lambda index, request: reply(
                200,
                {
                    "protocol": "a2a-draft/1.0",
                    "version": "1.0",
                    "workspace_id": "workspace",
                    "project_id": "sample",
                    "task": {**task("blocked"), "id": "fallback"},
                },
            )
        )
        harness.client.create_task(
            "sample",
            "Fallback",
            "Handle failure",
            "Done",
            5,
            task_id="fallback",
            dependency_gates=[{"depends_on": "root", "condition": "on_failed_terminal"}],
            max_rounds=4,
        )
        self.assertEqual(len(harness.calls), 1)
        body = harness.body(0)
        self.assertEqual(body["dependency_gates"], [{"depends_on": "root", "condition": "on_failed_terminal"}])
        self.assertEqual(body["max_rounds"], 4)

        with self.assertRaises(CommandCenterError) as caught:
            harness.client.create_task(
                "sample",
                "Bad",
                "Invalid",
                "Done",
                5,
                dependency_gates=[{"depends_on": "root", "condition": "on_bogus"}],
            )
        self.assertEqual(caught.exception.code, "validation")
        self.assertEqual(caught.exception.category, "validation")
        with self.assertRaises(CommandCenterError) as caught_rounds:
            harness.client.create_task(
                "sample",
                "Bad",
                "Invalid",
                "Done",
                5,
                max_rounds=101,
            )
        self.assertEqual(caught_rounds.exception.code, "validation")
        self.assertEqual(len(harness.calls), 1)

    def test_read_only_diagnostic_helpers_validate_and_fail_closed(self):
        facts_payload = {
            "project_id": "sample",
            "task_id": "task-1",
            "task_state": "awaiting_review",
            "task_version": 3,
            "generated_at": 1,
            "side_effects": False,
            "agent_claims": {"trust": "untrusted_agent_claim", "artifact_claims": [], "message_claims": []},
            "harness_events": {"trust": "platform_harness_event", "events": [], "executions": [{"id": "ex-1", "trust": "platform_harness_event", "termination_unconfirmed": True}]},
            "objective_evidence": {"trust": "verified_objective_evidence", "verified_artifacts": [], "verifications": [], "reviews": []},
        }
        stats_payload = {
            "schema_version": 30,
            "statistics_version": "openagent.capability-stats/v1",
            "project_id": "sample",
            "workspace_id": "workspace",
            "generated_at": 1,
            "min_recommended_samples": 5,
            "untrusted_claims_excluded": True,
            "side_effects": False,
            "authority": "diagnostic_only_non_authoritative",
            "summary": {"total_tasks": 1, "insufficient_sample": True},
            "agents": [],
            "advisories": [],
        }
        recovery_payload = {
            "schema_version": "openagent.recovery-evidence/v1",
            "project_id": "sample",
            "task_id": "task-1",
            "authority": "diagnostic_only_non_authoritative",
            "side_effects": False,
            "task_state": "awaiting_review",
            "task_version": 3,
            "artifact_version": 1,
            "artifact_hash": "a" * 64,
            "verified": True,
            "control_held": False,
            "quota_deferred": False,
            "audit_refs": ["evt-1"],
        }

        facts_harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": facts_payload}}
            )
        )
        facts = facts_harness.client.task_facts("sample", "task-1")
        self.assertEqual(facts["task_id"], "task-1")
        body = json.loads(facts_harness.calls[0].body.decode("utf-8"))
        self.assertEqual(body["params"]["name"], "task.facts")
        self.assertEqual(body["params"]["arguments"], {"project": "sample", "task": "task-1"})

        stats_harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": stats_payload}}
            )
        )
        stats = stats_harness.client.capability_stats("sample")
        self.assertEqual(stats["authority"], "diagnostic_only_non_authoritative")
        self.assertEqual(json.loads(stats_harness.calls[0].body.decode("utf-8"))["params"]["name"], "capability_stats.get")

        recovery_harness = Harness(
            lambda index, request: reply(
                200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": recovery_payload}}
            )
        )
        recovery = recovery_harness.client.recovery_evidence("sample", "task-1")
        self.assertTrue(recovery["verified"])
        self.assertEqual(json.loads(recovery_harness.calls[0].body.decode("utf-8"))["params"]["name"], "recovery_evidence.get")
        empty_point = {**recovery_payload, "task_state": "ready", "artifact_version": 0, "verified": False, "audit_refs": []}
        del empty_point["artifact_hash"]
        empty_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": empty_point}}))
        self.assertEqual(empty_harness.client.recovery_evidence("sample", "task-1")["artifact_version"], 0)

        with self.assertRaises(CommandCenterError) as empty_project:
            facts_harness.client.task_facts("", "task-1")
        self.assertEqual(empty_project.exception.code, "validation")

        tampered_facts = Harness(
            lambda index, request: reply(
                200,
                {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": {**facts_payload, "side_effects": True}}},
            )
        )
        with self.assertRaises(CommandCenterError) as caught_facts:
            tampered_facts.client.task_facts("sample", "task-1")
        self.assertEqual(caught_facts.exception.code, "invalid_response")

        bad_facts_term = Harness(
            lambda index, request: reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "result": {
                        "content": [],
                        "structuredContent": {
                            **facts_payload,
                            "harness_events": {"trust": "platform_harness_event", "events": [], "executions": [{"id": "ex-1", "trust": "platform_harness_event", "termination_unconfirmed": "yes"}]},
                        },
                    },
                },
            )
        )
        with self.assertRaises(CommandCenterError) as caught_bad_term:
            bad_facts_term.client.task_facts("sample", "task-1")
        self.assertEqual(caught_bad_term.exception.code, "invalid_response")

        authoritative_stats = Harness(
            lambda index, request: reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "result": {"content": [], "structuredContent": {**stats_payload, "authority": "authoritative"}},
                },
            )
        )
        with self.assertRaises(CommandCenterError) as caught_stats:
            authoritative_stats.client.capability_stats("sample")
        self.assertEqual(caught_stats.exception.code, "invalid_response")

        leaked_recovery = Harness(
            lambda index, request: reply(
                200,
                {
                    "jsonrpc": "2.0",
                    "id": 1,
                    "result": {"content": [], "structuredContent": {**recovery_payload, "context_text": "leak"}},
                },
            )
        )
        with self.assertRaises(CommandCenterError) as caught_recovery:
            leaked_recovery.client.recovery_evidence("sample", "task-1")
        self.assertEqual(caught_recovery.exception.code, "invalid_response")

    def test_phase7_read_only_governance_and_ide_fail_closed(self) -> None:
        handoff_item = {
            "tenant_id": "org-1",
            "project_id": "sample",
            "task_id": "task-1",
            "id": "hoff-1",
            "from_actor": "mock-1",
            "from_adapter_id": "adp-1",
            "to_actor": "mock-2",
            "to_adapter_id": "adp-2",
            "prior_state": "running",
            "reason": "Switch harness",
            "control_lease_cleared": True,
            "checkpoint": {
                "schema_version": "openagent.recovery-evidence/v1",
                "project_id": "sample",
                "task_id": "task-1",
                "authority": "diagnostic_only_non_authoritative",
                "side_effects": False,
                "task_state": "ready",
                "task_version": 2,
                "artifact_version": 0,
                "verified": False,
                "control_held": False,
                "quota_deferred": False,
                "audit_refs": ["evt-1"],
            },
            "task_version": 2,
            "created_by": "operator",
            "created_at": 100,
        }
        ide_payload = {
            "protocol_version": "1.0",
            "workspace_id": "default",
            "project": {"id": "sample", "workspace_id": "default", "name": "Sample", "state": "active", "version": 1, "created_at": 10},
            "task_id": "task-1",
            "graph": {"tasks": [], "dependencies": []},
            "scoped_artifacts": [],
            "transcripts": [],
            "adapters": [{"workspace_id": "default", "id": "adp-1", "kind": "local", "version": "1.0", "enabled": True, "health": "healthy"}],
            "executions": [{"id": "ex-1", "task_id": "task-1", "adapter_id": "adp-1", "state": "cancelled", "termination_unconfirmed": True, "created_at": 20}],
            "harness_handoffs": [handoff_item],
            "side_effects": False,
        }
        matrix_payload = {
            "workspace_id": "default",
            "authority": "human_planning_non_authoritative",
            "side_effects": False,
            "teams": [{"id": "team-1", "workspace_id": "default", "name": "Core", "active": True, "version": 1}],
            "assignments": [{"team_id": "team-1", "project_id": "sample", "agent_id": "mock-1", "role_id": "planner", "active": True, "available_for_planning": True, "version": 1}],
        }
        policies_payload = {
            "workspace_id": "default",
            "side_effects": False,
            "policies": [{"id": "pol-1", "workspace_id": "default", "action": "task.create", "effect": "allow", "max_budget_cents": 500, "active": True, "version": 1}],
        }
        proposals_payload = {
            "workspace_id": "default",
            "side_effects": False,
            "proposals": [{"id": "prop-1", "workspace_id": "default", "kind": "tenant_policy", "project_id": "sample", "target_id": "pol-1", "status": "pending", "version": 1}],
        }
        handoffs_payload = {
            "project_id": "sample",
            "task_id": "task-1",
            "side_effects": False,
            "handoffs": [handoff_item],
        }

        ide_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": ide_payload}}))
        ide = ide_harness.client.ide_workspace("sample", "task-1")
        self.assertEqual(ide["task_id"], "task-1")
        ide_body = json.loads(ide_harness.calls[0].body.decode("utf-8"))
        self.assertEqual(ide_body["params"]["name"], "ide_workspace.get")
        self.assertEqual(ide_body["params"]["arguments"], {"project": "sample", "task": "task-1"})

        ide_unfiltered_payload = {k: v for k, v in ide_payload.items() if k != "task_id"}
        ide_unfiltered = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": ide_unfiltered_payload}}))
        ide_unfiltered.client.ide_workspace("sample")
        self.assertEqual(json.loads(ide_unfiltered.calls[0].body.decode("utf-8"))["params"]["arguments"], {"project": "sample"})

        matrix_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": matrix_payload}}))
        matrix = matrix_harness.client.team_matrix()
        self.assertEqual(matrix["authority"], "human_planning_non_authoritative")
        self.assertEqual(json.loads(matrix_harness.calls[0].body.decode("utf-8"))["params"]["name"], "team_matrix.get")

        pol_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": policies_payload}}))
        self.assertEqual(len(pol_harness.client.policies()["policies"]), 1)
        self.assertEqual(json.loads(pol_harness.calls[0].body.decode("utf-8"))["params"]["name"], "policies.list")

        prop_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": proposals_payload}}))
        self.assertEqual(len(prop_harness.client.org_proposals()["proposals"]), 1)
        self.assertEqual(json.loads(prop_harness.calls[0].body.decode("utf-8"))["params"]["name"], "org_proposals.list")

        hoff_harness = Harness(lambda index, request: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": handoffs_payload}}))
        self.assertEqual(len(hoff_harness.client.harness_handoffs("sample", "task-1")["handoffs"]), 1)
        hoff_body = json.loads(hoff_harness.calls[0].body.decode("utf-8"))
        self.assertEqual(hoff_body["params"]["name"], "harness_handoffs.list")
        self.assertEqual(hoff_body["params"]["arguments"], {"project": "sample", "task": "task-1"})

        for invalid_call in (
            lambda: ide_harness.client.ide_workspace("", "task-1"),
            lambda: ide_harness.client.ide_workspace("sample", " "),
            lambda: hoff_harness.client.harness_handoffs("sample", " "),
        ):
            with self.assertRaises(CommandCenterError) as caught:
                invalid_call()
            self.assertEqual(caught.exception.code, "validation")
        self.assertEqual(len(ide_harness.calls), 1)
        self.assertEqual(len(hoff_harness.calls), 1)

        bad_cases = [
            ({**ide_payload, "side_effects": True}, lambda c: c.ide_workspace("sample", "task-1")),
            ({**ide_payload, "adapters": [{"id": "adp-1", "credential_ref": "secret-ref"}]}, lambda c: c.ide_workspace("sample", "task-1")),
            ({**ide_payload, "harness_handoffs": [{**handoff_item, "checkpoint": {"context_text": "leak"}}]}, lambda c: c.ide_workspace("sample", "task-1")),
            ({**ide_payload, "executions": [{"id": "ex-1", "termination_unconfirmed": 1}]}, lambda c: c.ide_workspace("sample", "task-1")),
            ({**matrix_payload, "authority": "authoritative"}, lambda c: c.team_matrix()),
            ({**matrix_payload, "side_effects": True}, lambda c: c.team_matrix()),
            ({**policies_payload, "side_effects": True}, lambda c: c.policies()),
            ({**policies_payload, "policies": [{"id": "pol-1", "action": "task.create", "effect": "grant", "active": True, "version": 1}]}, lambda c: c.policies()),
            ({**proposals_payload, "side_effects": True}, lambda c: c.org_proposals()),
            ({**proposals_payload, "proposals": [{"id": "prop-1", "kind": "tenant_policy", "status": "auto_applied", "version": 1}]}, lambda c: c.org_proposals()),
            ({**handoffs_payload, "side_effects": True}, lambda c: c.harness_handoffs("sample", "task-1")),
            ({**handoffs_payload, "handoffs": [{**handoff_item, "checkpoint": {"file_snapshot": ["a.go"]}}]}, lambda c: c.harness_handoffs("sample", "task-1")),
            ({**handoffs_payload, "handoffs": [{**handoff_item, "checkpoint": {"lease_id": "lease-1"}}]}, lambda c: c.harness_handoffs("sample", "task-1")),
        ]
        for bad_payload, invoke in bad_cases:
            bad_harness = Harness(lambda index, request, payload=bad_payload: reply(200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [], "structuredContent": payload}}))
            with self.assertRaises(CommandCenterError) as caught:
                invoke(bad_harness.client)
            self.assertEqual(caught.exception.code, "invalid_response")


if __name__ == "__main__":
    unittest.main()

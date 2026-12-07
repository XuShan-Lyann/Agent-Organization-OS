// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Zero-dependency client for the OpenAgent Command Center external surfaces.
 *
 * It speaks the two documented API-first protocols only:
 * - A2A draft (`a2a-draft/1.0`) composite-team discovery and tasks.
 * - MCP JSON-RPC 2.0 over a single HTTP POST.
 *
 * It never mints records locally, never retries a non-idempotent write and
 * never puts the bearer token into an error message or header other than
 * `Authorization`.
 */

export type ErrorCategory =
  | "validation"
  | "authentication"
  | "authorization"
  | "conflict"
  | "rate_limit"
  | "transient_transport"
  | "runtime_failure"
  | "policy_block"
  | "verification_failed"
  | "unknown";

export interface CommandCenterErrorInit {
  category: ErrorCategory;
  status?: number;
  code?: string;
  retryable?: boolean;
  attempts?: number;
  traceId?: string;
  rpcCode?: number;
  retryAfterMs?: number;
  cause?: unknown;
}

/** A classified failure. `code` keeps the server's stable vocabulary. */
export class CommandCenterError extends Error {
  readonly category: ErrorCategory;
  readonly status: number;
  readonly code: string;
  readonly retryable: boolean;
  attempts: number;
  readonly traceId: string;
  readonly rpcCode?: number;
  readonly retryAfterMs?: number;

  constructor(message: string, init: CommandCenterErrorInit) {
    super(message);
    this.name = "CommandCenterError";
    this.category = init.category;
    this.status = init.status ?? 0;
    this.code = init.code ?? "";
    this.retryable = init.retryable ?? false;
    this.attempts = init.attempts ?? 1;
    this.traceId = init.traceId ?? "";
    this.rpcCode = init.rpcCode;
    this.retryAfterMs = init.retryAfterMs;
    if (init.cause !== undefined) {
      (this as {cause?: unknown}).cause = init.cause;
    }
  }
}

export interface ToolDefinition {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

export interface ToolContent {
  type: string;
  text: string;
}

export interface ToolCallResult<T = unknown> {
  content: ToolContent[];
  structuredContent?: T;
  isError: boolean;
}

export interface AgentCardCapabilities {
  mcp: boolean;
  webhooks: boolean;
  async_tasks: boolean;
  human_review_required: boolean;
}

export interface AgentCard {
  protocol: string;
  version: string;
  name: string;
  organization_id: string;
  workspace_id: string;
  capabilities: AgentCardCapabilities;
  authentication: {schemes: string[]; token_prefix: string};
  skills: {id: string; name: string; kind: string}[];
  endpoints: {mcp: string; tasks: string; agent_card: string};
}

export interface TaskRecord {
  project_id: string;
  id: string;
  title: string;
  objective: string;
  acceptance: string;
  state: string;
  version: number;
  budget: number;
  usage: number;
  claimant?: string;
  lease_id?: string;
  lease_expires?: number;
  artifact_hash?: string;
  artifact_version: number;
  evidence?: string;
  review_reason?: string;
  control_owner?: string;
  control_lease_id?: string;
  control_expires?: number;
  prior_state?: string;
}

/** Artifact/review/revision fields are not frozen by the protocol draft. */
export type DeliverableRecord = Record<string, unknown>;

export interface Deliverables {
  artifacts: DeliverableRecord[];
  reviews: DeliverableRecord[];
  revisions: DeliverableRecord[];
}

export interface CompositeTaskCreated {
  protocol: string;
  version: string;
  workspace_id: string;
  project_id: string;
  task: TaskRecord;
}

export interface CompositeTaskStatus extends CompositeTaskCreated {
  deliverables: Deliverables;
}

export type DependencyCondition =
  | "on_completed"
  | "on_failed_terminal"
  | "on_cancelled"
  | "on_any_terminal";

export interface DependencyGate {
  depends_on: string;
  condition: DependencyCondition;
}

const DEPENDENCY_CONDITIONS = new Set<string>([
  "on_completed",
  "on_failed_terminal",
  "on_cancelled",
  "on_any_terminal",
]);

function validateDependencyGates(gates: DependencyGate[]): void {
  if (!Array.isArray(gates)) {
    throw new CommandCenterError("dependencyGates must be an array", {category: "validation", code: "validation"});
  }
  for (const gate of gates) {
    if (
      !gate ||
      typeof gate.depends_on !== "string" ||
      gate.depends_on.trim() === "" ||
      typeof gate.condition !== "string" ||
      !DEPENDENCY_CONDITIONS.has(gate.condition)
    ) {
      throw new CommandCenterError(
        "each dependency gate requires depends_on and condition (on_completed|on_failed_terminal|on_cancelled|on_any_terminal)",
        {category: "validation", code: "validation"},
      );
    }
  }
}

export interface NewTaskInput {
  project: string;
  title: string;
  objective: string;
  acceptance: string;
  budget: number;
  id?: string;
  dependencies?: string[];
  dependencyGates?: DependencyGate[];
  maxRounds?: number;
  draft?: boolean;
  /** Reused verbatim across transport retries; generated once when omitted. */
  idempotencyKey?: string;
}

export interface CallToolOptions {
  /** Required for `task.create` and `message.send`; injected into arguments. */
  idempotencyKey?: string;
}

export interface ReplayOptions {
  task?: string;
  after?: number;
  through?: number;
  messageAfter?: number;
  messageThrough?: number;
  limit?: number;
}

/** A bounded read-only reconstruction; `side_effects` is always false. */
export interface ReplayRecord {
  project_id: string;
  task_id?: string;
  protocol_version: string;
  after: number;
  through: number;
  latest: number;
  frames: Record<string, unknown>[];
  states: Record<string, unknown>[];
  next_after?: number;
  truncated: boolean;
  message_after?: number;
  message_through?: number;
  messages?: Record<string, unknown>[];
  next_message_after?: number;
  messages_truncated?: boolean;
  side_effects: boolean;
}

export interface ResponseLike {
  status: number;
  headers: {get(name: string): string | null};
  text(): Promise<string>;
  body?: {getReader(): {read(): Promise<{done: boolean; value?: Uint8Array}>; cancel(): Promise<unknown>}} | null;
}

export type FetchLike = (
  input: string,
  init: {
    method: string;
    headers: Record<string, string>;
    body?: string;
    signal?: AbortSignal;
    redirect?: "manual" | "follow" | "error";
  },
) => Promise<ResponseLike>;

export interface ClientOptions {
  /** Host prefix (`https://host/api/command-center`) or internal prefix (`/v1`). */
  baseUrl: string;
  token: string;
  fetch?: FetchLike;
  /** Total attempts per logical call, including the first. Default 3. */
  maxAttempts?: number;
  timeoutMs?: number;
  /** Test seam; defaults to a real timer. */
  sleep?: (ms: number) => Promise<void>;
  /** Invoked once per response that carries deprecation or sunset headers. */
  onDeprecation?: (notice: DeprecationNotice) => void;
}

/** Surfaced when the server marks a surface deprecated or announces removal. */
export interface DeprecationNotice {
  path: string;
  deprecation?: string;
  sunset?: string;
}

const MCP_PATH = "/mcp";
const A2A_PATH = "/a2a";
const WRITE_TOOLS = new Set(["task.create", "message.send"]);
const DEFAULT_ATTEMPTS = 3;
const DEFAULT_TIMEOUT_MS = 30_000;
export const MAX_RESPONSE_BYTES = 4 * 1024 * 1024;

/**
 * Client version reported to the server in `initialize`. Bumped together with
 * the SDK release version; see `sdk/README.md` for the versioning policy.
 */
export const SDK_VERSION = "0.1.0";
export const PROTOCOL_VERSION = "1.0";
const MAX_BACKOFF_MS = 5_000;

const TOOL_CATEGORIES: Record<string, ErrorCategory> = {
  validation: "validation",
  authorization: "authorization",
  not_found: "unknown",
  budget_exhausted: "policy_block",
  conflict: "conflict",
  token_limit: "policy_block",
  timeout: "transient_transport",
  unknown_tool: "validation",
  internal: "runtime_failure",
};

function categoryForStatus(status: number): ErrorCategory {
  if (status === 401) return "authentication";
  if (status === 403) return "authorization";
  if (status === 409) return "conflict";
  if (status === 429) return "rate_limit";
  if (status === 501) return "runtime_failure";
  if (status >= 500) return "transient_transport";
  if (status >= 400) return "validation";
  return "unknown";
}

function categoryForRPC(code: number): ErrorCategory {
  if (code === -32603) return "runtime_failure";
  return "validation";
}

async function readBoundedText(response: ResponseLike, traceID: string): Promise<string> {
  const contentLength = response.headers.get("content-length");
  if (contentLength !== null && /^\d+$/.test(contentLength.trim()) && Number(contentLength.trim()) > MAX_RESPONSE_BYTES) {
    throw new CommandCenterError("response exceeds maximum size", {
      category: "unknown",
      status: response.status,
      code: "response_too_large",
      traceId: traceID,
    });
  }
  if (response.body && typeof response.body.getReader === "function") {
    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let total = 0;
    for (;;) {
      const {done, value} = await reader.read();
      if (done) {break;}
      if (value) {
        total += value.byteLength;
        if (total > MAX_RESPONSE_BYTES) {
          await reader.cancel().catch(() => undefined);
          throw new CommandCenterError("response exceeds maximum size", {
            category: "unknown",
            status: response.status,
            code: "response_too_large",
            traceId: traceID,
          });
        }
        chunks.push(value);
      }
    }
    const merged = new Uint8Array(total);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    return new TextDecoder().decode(merged);
  }
  const text = await response.text();
  if (new TextEncoder().encode(text).byteLength > MAX_RESPONSE_BYTES) {
    throw new CommandCenterError("response exceeds maximum size", {
      category: "unknown",
      status: response.status,
      code: "response_too_large",
      traceId: traceID,
    });
  }
  return text;
}

function isLoopbackHost(hostname: string): boolean {
  const lower = hostname.toLowerCase();
  return lower === "localhost" || lower.endsWith(".localhost") || lower === "127.0.0.1" || lower === "[::1]" || lower === "::1" || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(lower);
}

function normalizeBaseUrl(raw: string): string {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new CommandCenterError("baseUrl is not a valid absolute URL", {category: "validation", code: "validation"});
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new CommandCenterError("baseUrl must use http or https", {category: "validation", code: "validation"});
  }
  if (url.username !== "" || url.password !== "") {
    throw new CommandCenterError("baseUrl must not contain userinfo", {category: "validation", code: "validation"});
  }
  if (url.protocol === "http:" && !isLoopbackHost(url.hostname)) {
    throw new CommandCenterError("non-loopback baseUrl must use https", {category: "validation", code: "validation"});
  }
  if (url.search !== "" || url.hash !== "") {
    throw new CommandCenterError("baseUrl must not carry a query or fragment", {category: "validation", code: "validation"});
  }
  return url.toString().replace(/\/+$/, "");
}

function randomSuffix(bytes: number): string {
  let out = "";
  for (let index = 0; index < bytes; index += 1) {
    out += Math.floor(Math.random() * 0x100).toString(16).padStart(2, "0");
  }
  return out;
}

/** Idempotency keys and trace ids are correlation values, not credentials. */
export function newIdempotencyKey(prefix = "sdk"): string {
  return `${prefix}-${Date.now().toString(36)}-${randomSuffix(8)}`;
}

function newTraceID(): string {
  return `trace_${randomSuffix(12)}`;
}

function backoffMs(attempt: number): number {
  const base = Math.min(200 * 2 ** (attempt - 1), MAX_BACKOFF_MS);
  const jitter = Math.floor(base * 0.2 * Math.random());
  return base + jitter;
}

function parseRetryAfterMs(value: string | null): number | undefined {
  if (value === null) return undefined;
  const seconds = Number(value.trim());
  if (!Number.isFinite(seconds) || seconds < 0) return undefined;
  return Math.min(Math.floor(seconds * 1000), 60_000);
}

function asObject(value: unknown, what: string): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new CommandCenterError(`invalid ${what} response`, {category: "unknown", code: "invalid_response"});
  }
  return value as Record<string, unknown>;
}

function asString(value: unknown, what: string): string {
  if (typeof value !== "string" || value === "") {
    throw new CommandCenterError(`invalid ${what} response`, {category: "unknown", code: "invalid_response"});
  }
  return value;
}

function asNumber(value: unknown, what: string): number {
  if (typeof value !== "number" || !Number.isFinite(value)) {
    throw new CommandCenterError(`invalid ${what} response`, {category: "unknown", code: "invalid_response"});
  }
  return value;
}

/**
 * The attention feed is the only shape a phone renders, so a truncated or
 * counts-less payload is treated as a protocol defect rather than a partial
 * success: clients must never guess how many items they are missing.
 */
function checkedAttention(value: Record<string, unknown>): Record<string, unknown> {
  if (value.side_effects !== false) {
    throw new CommandCenterError("attention must be side-effect free", {category: "unknown", code: "invalid_response"});
  }
  if (!Array.isArray(value.items)) {
    throw new CommandCenterError("invalid attention response", {category: "unknown", code: "invalid_response"});
  }
  const counts = asObject(value.counts, "attention counts");
  const total = asNumber(counts.total, "attention total");
  const approval = asNumber(counts.approval, "attention approval count");
  const takeover = asNumber(counts.takeover, "attention takeover count");
  const alert = asNumber(counts.alert, "attention alert count");
  if (approval + takeover + alert !== total) {
    throw new CommandCenterError("attention counts do not add up", {category: "unknown", code: "invalid_response"});
  }
  if (typeof value.truncated !== "boolean" || (value.truncated && value.items.length >= total) || (!value.truncated && value.items.length !== total)) {
    throw new CommandCenterError("invalid attention truncation flag", {category: "unknown", code: "invalid_response"});
  }
  return value;
}

const diagnosticStates = new Set(["draft", "blocked", "ready", "claimed", "running", "awaiting_review", "completed", "rejected", "failed_retryable", "failed_terminal", "cancel_requested", "cancelled", "handoff"]);
const diagnosticAuthority = "diagnostic_only_non_authoritative";
const evidenceHash = /^[0-9a-f]{64}$/;
const safeInteger = (value: unknown, minimum: number): value is number => typeof value === "number" && Number.isSafeInteger(value) && value >= minimum;
const diagnosticState = (value: unknown): boolean => typeof value === "string" && diagnosticStates.has(value);

function invalidDiagnostic(what: string): never {
  throw new CommandCenterError(`invalid ${what} response`, {category: "unknown", code: "invalid_response"});
}

function diagnosticRows(value: unknown, what: string): Record<string, unknown>[] {
  if (!Array.isArray(value)) return invalidDiagnostic(what);
  return value.map((item) => asObject(item, what));
}

function checkedTaskFacts(value: Record<string, unknown>, project: string, task: string): Record<string, unknown> {
  if (value.side_effects !== false || value.project_id !== project || value.task_id !== task ||
    !diagnosticState(value.task_state) || !safeInteger(value.task_version, 1) || !safeInteger(value.generated_at, 1)) return invalidDiagnostic("task facts");
  const claims = asObject(value.agent_claims, "task facts agent_claims");
  const harness = asObject(value.harness_events, "task facts harness_events");
  const evidence = asObject(value.objective_evidence, "task facts objective_evidence");
  if (claims.trust !== "untrusted_agent_claim" || harness.trust !== "platform_harness_event" || evidence.trust !== "verified_objective_evidence") return invalidDiagnostic("task fact trust tiers");
  const flags = [claims.truncated, harness.truncated, evidence.truncated];
  if ([value.truncated, ...flags].some((flag) => flag !== undefined && typeof flag !== "boolean") || Boolean(value.truncated) !== flags.some((flag) => flag === true)) return invalidDiagnostic("task facts truncation");
  if (diagnosticRows(claims.artifact_claims, "artifact claims").some((item) => item.trust !== claims.trust) ||
    diagnosticRows(claims.message_claims, "message claims").some((item) => item.trust !== claims.trust || item.actor_kind !== "mock_harness" || (item.redacted === true && (Boolean(item.text) || item.payload !== undefined))) ||
    diagnosticRows(harness.events, "harness events").some((item) => item.project_id !== project || item.task_id !== task || item.protocol_version !== PROTOCOL_VERSION || !safeInteger(item.sequence, 1)) ||
    diagnosticRows(harness.executions, "harness executions").some((item) => item.trust !== harness.trust || (item.termination_unconfirmed !== undefined && typeof item.termination_unconfirmed !== "boolean")) ||
    diagnosticRows(evidence.verified_artifacts, "verified artifacts").some((item) => item.trust !== evidence.trust || typeof item.digest_matches !== "boolean" || typeof item.hash !== "string" || !evidenceHash.test(item.hash))) return invalidDiagnostic("task fact contents");
  diagnosticRows(evidence.verifications, "verification records");
  diagnosticRows(evidence.reviews, "review records");
  return value;
}

function checkedCapabilityStats(value: Record<string, unknown>, project: string): Record<string, unknown> {
  const summary = asObject(value.summary, "capability summary");
  if (
    value.side_effects !== false ||
    value.authority !== diagnosticAuthority ||
    value.untrusted_claims_excluded !== true ||
    value.project_id !== project || value.statistics_version !== "openagent.capability-stats/v1" ||
    !safeInteger(value.schema_version, 1) || !safeInteger(value.generated_at, 1) || !safeInteger(value.min_recommended_samples, 1) ||
    !safeInteger(summary.total_tasks, 0) || typeof summary.insufficient_sample !== "boolean" ||
    !Array.isArray(value.agents) ||
    !Array.isArray(value.advisories)
  ) {
    throw new CommandCenterError("invalid capability stats response", {category: "unknown", code: "invalid_response"});
  }
  asString(value.workspace_id, "capability stats workspace_id");
  return value;
}

function checkedRecoveryEvidence(value: Record<string, unknown>, project: string, task: string): Record<string, unknown> {
  for (const forbidden of ["context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id", "control_lease_id", "lease_id"]) {
    if (forbidden in value) {
      throw new CommandCenterError(`forbidden snapshot field ${forbidden} in recovery evidence`, {
        category: "unknown",
        code: "invalid_response",
      });
    }
  }
  if (value.schema_version !== "openagent.recovery-evidence/v1" || value.project_id !== project || value.task_id !== task ||
    value.side_effects !== false || value.authority !== diagnosticAuthority || !diagnosticState(value.task_state) ||
    !safeInteger(value.task_version, 1) || !safeInteger(value.artifact_version, 0) ||
    typeof value.verified !== "boolean" || typeof value.control_held !== "boolean" || typeof value.quota_deferred !== "boolean" ||
    (value.artifact_version === 0 ? Boolean(value.artifact_hash) || value.verified : typeof value.artifact_hash !== "string" || !evidenceHash.test(value.artifact_hash)) ||
    (value.control_held ? typeof value.control_owner !== "string" || !value.control_owner : Boolean(value.control_owner)) ||
    !Array.isArray(value.audit_refs) || value.audit_refs.some((ref) => typeof ref !== "string" || !ref)) return invalidDiagnostic("recovery evidence");
  for (const [key, status] of [["verification", "passed"], ["review", "approved"]]) {
    if (value[key] !== undefined) {
      const ref = asObject(value[key], key);
      if (ref[status] !== true || ref.artifact_version !== value.artifact_version || ref.artifact_hash !== value.artifact_hash) return invalidDiagnostic(key);
    }
  }
  return value;
}

const FORBIDDEN_CHECKPOINT_FIELDS = [
  "context_text",
  "file_snapshot",
  "agent_claim_in_objective",
  "execution_lease_id",
  "control_lease_id",
  "lease_id",
];

function checkedHandoffCheckpoints(handoffs: unknown, what: string): Record<string, unknown>[] {
  const rows = diagnosticRows(handoffs, what);
  for (const row of rows) {
    const checkpoint = asObject(row.checkpoint, `${what} checkpoint`);
    for (const forbidden of FORBIDDEN_CHECKPOINT_FIELDS) {
      if (forbidden in checkpoint) {
        throw new CommandCenterError(`forbidden snapshot field ${forbidden} in handoff checkpoint`, {
          category: "unknown",
          code: "invalid_response",
        });
      }
    }
  }
  return rows;
}

function checkedIDEWorkspace(value: Record<string, unknown>, project: string, taskID?: string): Record<string, unknown> {
  if (value.side_effects !== false || value.protocol_version !== PROTOCOL_VERSION) return invalidDiagnostic("IDE workspace");
  asString(value.workspace_id, "IDE workspace workspace_id");
  const proj = asObject(value.project, "IDE workspace project");
  if (proj.id !== project) return invalidDiagnostic("IDE workspace project");
  if (taskID !== undefined && value.task_id !== taskID) return invalidDiagnostic("IDE workspace task_id");
  const graph = asObject(value.graph, "IDE workspace graph");
  if (!Array.isArray(graph.tasks) || !Array.isArray(graph.dependencies)) return invalidDiagnostic("IDE workspace graph");
  diagnosticRows(value.scoped_artifacts, "IDE workspace artifacts");
  diagnosticRows(value.transcripts, "IDE workspace transcripts");
  const adapters = diagnosticRows(value.adapters, "IDE workspace adapters");
  if (adapters.some((item) => typeof item.credential_ref === "string" && item.credential_ref !== "")) {
    return invalidDiagnostic("IDE workspace adapter secret");
  }
  if (diagnosticRows(value.executions, "IDE workspace executions").some((item) => item.termination_unconfirmed !== undefined && typeof item.termination_unconfirmed !== "boolean")) {
    return invalidDiagnostic("IDE workspace executions");
  }
  checkedHandoffCheckpoints(value.harness_handoffs, "IDE workspace handoffs");
  return value;
}

function checkedTeamMatrix(value: Record<string, unknown>): Record<string, unknown> {
  if (value.side_effects !== false || value.authority !== "human_planning_non_authoritative") {
    return invalidDiagnostic("team matrix");
  }
  asString(value.workspace_id, "team matrix workspace_id");
  diagnosticRows(value.teams, "team matrix teams");
  diagnosticRows(value.assignments, "team matrix assignments");
  return value;
}

function checkedTenantPolicies(value: Record<string, unknown>): Record<string, unknown> {
  if (value.side_effects !== false) return invalidDiagnostic("policies");
  asString(value.workspace_id, "policies workspace_id");
  for (const pol of diagnosticRows(value.policies, "policies list")) {
    asString(pol.id, "policy id");
    asString(pol.action, "policy action");
    if ((pol.effect !== "allow" && pol.effect !== "deny") || typeof pol.active !== "boolean" || !safeInteger(pol.version, 1)) {
      return invalidDiagnostic("policy record");
    }
  }
  return value;
}

function checkedOrgProposals(value: Record<string, unknown>): Record<string, unknown> {
  if (value.side_effects !== false) return invalidDiagnostic("org proposals");
  asString(value.workspace_id, "org proposals workspace_id");
  for (const prop of diagnosticRows(value.proposals, "org proposals list")) {
    asString(prop.id, "proposal id");
    asString(prop.kind, "proposal kind");
    if ((prop.status !== "pending" && prop.status !== "approved" && prop.status !== "rejected") || !safeInteger(prop.version, 1)) {
      return invalidDiagnostic("org proposal record");
    }
  }
  return value;
}

function checkedHarnessHandoffs(value: Record<string, unknown>, project: string, taskID: string): Record<string, unknown> {
  if (value.side_effects !== false || value.project_id !== project || value.task_id !== taskID) {
    return invalidDiagnostic("harness handoffs");
  }
  checkedHandoffCheckpoints(value.handoffs, "harness handoffs list");
  return value;
}

function parseJSON(text: string): unknown {
  if (text.trim() === "") return null;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    throw new CommandCenterError("invalid JSON response", {category: "unknown", code: "invalid_response"});
  }
}

export class CommandCenterClient {
  private readonly baseUrl: string;
  private readonly token: string;
  private readonly fetchImpl: FetchLike;
  private readonly maxAttempts: number;
  private readonly timeoutMs: number;
  private readonly sleep: (ms: number) => Promise<void>;
  private readonly onDeprecation?: (notice: DeprecationNotice) => void;
  private nextRPCID = 1;

  constructor(options: ClientOptions) {
    if (typeof options.token !== "string" || !options.token.startsWith("ccpat_")) {
      throw new CommandCenterError("token must be a ccpat_ bearer token", {category: "validation", code: "validation"});
    }
    this.baseUrl = normalizeBaseUrl(options.baseUrl);
    this.token = options.token;
    const fetchImpl = options.fetch ?? (globalThis.fetch as unknown as FetchLike | undefined);
    if (typeof fetchImpl !== "function") {
      throw new CommandCenterError("no fetch implementation available", {category: "transient_transport", code: "transport"});
    }
    this.fetchImpl = fetchImpl;
    this.maxAttempts = Math.min(Math.max(options.maxAttempts ?? DEFAULT_ATTEMPTS, 1), 10);
    this.timeoutMs = Math.max(options.timeoutMs ?? DEFAULT_TIMEOUT_MS, 1);
    this.sleep = options.sleep ?? ((ms: number) => new Promise((resolve) => setTimeout(resolve, ms)));
    this.onDeprecation = options.onDeprecation;
  }

  private reportDeprecation(path: string, headers: {get: (name: string) => string | null}): void {
    if (!this.onDeprecation) return;
    const deprecation = headers.get("Deprecation");
    const sunset = headers.get("Sunset");
    if (!deprecation && !sunset) return;
    const notice: DeprecationNotice = {path};
    if (deprecation) notice.deprecation = deprecation;
    if (sunset) notice.sunset = sunset;
    try {
      this.onDeprecation(notice);
    } catch {
      // A misbehaving callback must not turn a successful response into an
      // error for the caller.
    }
  }

  /** Read the composite-team card for the token's workspace. */
  async agentCard(): Promise<AgentCard> {
    const body = asObject(await this.request("GET", `${A2A_PATH}/agent-card`, true), "agent card");
    asString(body.protocol, "agent card");
    asString(body.version, "agent card");
    asString(body.workspace_id, "agent card");
    return body as unknown as AgentCard;
  }

  /** Create a governed task. The idempotency key survives every retry. */
  async createTask(input: NewTaskInput): Promise<CompositeTaskCreated> {
    if (input.dependencyGates !== undefined) {
      validateDependencyGates(input.dependencyGates);
    }
    if (input.maxRounds !== undefined && (!Number.isInteger(input.maxRounds) || input.maxRounds < 1 || input.maxRounds > 100)) {
      throw new CommandCenterError("maxRounds must be an integer between 1 and 100", {category: "validation", code: "validation"});
    }
    if (input.draft !== undefined && typeof input.draft !== "boolean") {
      throw new CommandCenterError("draft must be a boolean", {category: "validation", code: "validation"});
    }
    const key = input.idempotencyKey ?? newIdempotencyKey("sdk-task");
    const payload: Record<string, unknown> = {
      project: input.project,
      title: input.title,
      objective: input.objective,
      acceptance: input.acceptance,
      budget: input.budget,
      idempotency_key: key,
    };
    if (input.id !== undefined) payload.id = input.id;
    if (input.dependencies !== undefined) payload.dependencies = input.dependencies;
    if (input.dependencyGates !== undefined) {
      payload.dependency_gates = input.dependencyGates.map((gate) => ({
        depends_on: gate.depends_on,
        condition: gate.condition,
      }));
    }
    if (input.maxRounds !== undefined) payload.max_rounds = input.maxRounds;
    if (input.draft === true) payload.draft = true;
    const body = asObject(
      await this.request("POST", `${A2A_PATH}/tasks`, true, payload, {"Idempotency-Key": key}),
      "task creation",
    );
    const task = asObject(body.task, "task creation");
    asString(task.id, "task creation");
    if (input.draft === true && task.state !== "draft") return invalidDiagnostic("draft creation");
    return body as unknown as CompositeTaskCreated;
  }

  /** Read one task and its deliverables. */
  async getTask(project: string, taskID: string): Promise<CompositeTaskStatus> {
    const path = `${A2A_PATH}/tasks/${encodeURIComponent(project)}/${encodeURIComponent(taskID)}`;
    const body = asObject(await this.request("GET", path, true), "task read");
    const task = asObject(body.task, "task read");
    asString(task.id, "task read");
    asNumber(task.version, "task read");
    return body as unknown as CompositeTaskStatus;
  }

  /** Negotiate the MCP protocol version. */
  async initialize(clientInfo = {name: "openagent-command-center-sdk", version: SDK_VERSION}): Promise<{
    protocolVersion: string;
    capabilities: Record<string, unknown>;
    serverInfo: {name: string; version: string};
  }> {
    const result = asObject(
      await this.rpc("initialize", {protocolVersion: "2025-06-18", capabilities: {}, clientInfo}),
      "initialize",
    );
    asString(result.protocolVersion, "initialize");
    return result as unknown as {protocolVersion: string; capabilities: Record<string, unknown>; serverInfo: {name: string; version: string}};
  }

  async ping(): Promise<void> {
    await this.rpc("ping", undefined);
  }

  /** List only the tools covered by the token's scopes. */
  async listTools(): Promise<ToolDefinition[]> {
    const result = asObject(await this.rpc("tools/list", undefined), "tool list");
    if (!Array.isArray(result.tools)) {
      throw new CommandCenterError("invalid tool list response", {category: "unknown", code: "invalid_response"});
    }
    return result.tools.map((tool) => {
      const record = asObject(tool, "tool definition");
      return {
        name: asString(record.name, "tool definition"),
        description: typeof record.description === "string" ? record.description : "",
        inputSchema: (record.inputSchema ?? {}) as Record<string, unknown>,
      };
    });
  }

  /**
   * Call one governed tool. Write tools require an idempotency key, which is
   * checked locally before any request is sent.
   */
  async callTool<T = Record<string, unknown>>(name: string, args: Record<string, unknown> = {}, options: CallToolOptions = {}): Promise<T> {
    if (typeof name !== "string" || name.trim() === "") {
      throw new CommandCenterError("tool name is required", {category: "validation", code: "validation"});
    }
    const payload: Record<string, unknown> = {...args};
    const idempotent = WRITE_TOOLS.has(name);
    if (idempotent) {
      const explicit = options.idempotencyKey;
      const existing = payload.idempotency_key;
      if (existing !== undefined && typeof existing !== "string") {
        throw new CommandCenterError("idempotency_key must be a string", {category: "validation", code: "validation"});
      }
      if (explicit !== undefined && existing !== undefined && explicit !== existing) {
        throw new CommandCenterError("conflicting idempotency keys", {category: "validation", code: "validation"});
      }
      const key = explicit ?? (existing as string | undefined) ?? "";
      if (key.trim() === "") {
        throw new CommandCenterError(`${name} requires an idempotency key`, {category: "validation", code: "validation"});
      }
      payload.idempotency_key = key;
    }
    const result = asObject(
      await this.rpc("tools/call", {name, arguments: payload}),
      "tool call",
    );
    if (!Array.isArray(result.content)) {
      throw new CommandCenterError("invalid tool result", {category: "unknown", code: "invalid_response"});
    }
    if (result.isError === true) {
      const first = result.content[0];
      const text = typeof first === "object" && first !== null ? (first as Record<string, unknown>).text : undefined;
      let code = "internal";
      if (typeof text === "string") {
        try {
          const parsed = JSON.parse(text) as unknown;
          if (typeof parsed === "object" && parsed !== null && typeof (parsed as {error?: unknown}).error === "string") {
            code = (parsed as {error: string}).error;
          }
        } catch {
          code = "internal";
        }
      }
      const category = TOOL_CATEGORIES[code] ?? "runtime_failure";
      throw new CommandCenterError(`tool ${name} failed: ${code}`, {
        category,
        code,
        retryable: idempotent && category === "transient_transport",
      });
    }
    return (result.structuredContent ?? {}) as T;
  }

  /**
   * Reconstruct a historical window. This is a pure read: no idempotency key,
   * no task execution, no budget or cursor mutation on the server.
   */
  async replay(project: string, options: ReplayOptions = {}): Promise<ReplayRecord> {
    if (typeof project !== "string" || !project.trim()) {
      throw new CommandCenterError("project is required", {category: "validation", code: "validation"});
    }
    const args: Record<string, unknown> = {project};
    const fields: [keyof ReplayOptions, string][] = [
      ["task", "task"], ["after", "after"], ["through", "through"],
      ["messageAfter", "message_after"], ["messageThrough", "message_through"], ["limit", "limit"],
    ];
    for (const [source, target] of fields) {
      const value = options[source];
      if (value === undefined) {continue;}
      if (source === "task") {
        if (typeof value !== "string" || !value) {throw new CommandCenterError("task must be a non-empty string", {category: "validation", code: "validation"});}
      } else if (!Number.isSafeInteger(value) || (value as number) < 0) {
        throw new CommandCenterError(`${source} must be a non-negative integer`, {category: "validation", code: "validation"});
      }
      args[target] = value;
    }
    if (options.limit !== undefined && options.limit > 500) {
      throw new CommandCenterError("limit exceeds 500", {category: "validation", code: "validation"});
    }
    const result = await this.callTool<ReplayRecord>("replay.get", args);
    if (result.side_effects !== false || !Array.isArray(result.frames) || !Array.isArray(result.states)) {
      throw new CommandCenterError("invalid replay result", {category: "unknown", code: "invalid_response"});
    }
    return result;
  }

  /**
   * Read the same bounded reconstruction through the A2A composite-team
   * surface. No idempotency key is sent because the server starts no work.
   */
  async replayA2A(project: string, options: ReplayOptions = {}): Promise<ReplayRecord> {
    if (typeof project !== "string" || !project.trim()) {
      throw new CommandCenterError("project is required", {category: "validation", code: "validation"});
    }
    const query = new URLSearchParams();
    for (const [source, target] of [
      ["task", "task"], ["after", "after"], ["through", "through"],
      ["messageAfter", "message_after"], ["messageThrough", "message_through"], ["limit", "limit"],
    ] as [keyof ReplayOptions, string][]) {
      const value = options[source];
      if (value === undefined) {continue;}
      if (source === "task") {
        if (typeof value !== "string" || !value) {throw new CommandCenterError("task must be a non-empty string", {category: "validation", code: "validation"});}
      } else {
        if (!Number.isSafeInteger(value) || (value as number) < 0) {throw new CommandCenterError(`${source} must be non-negative`, {category: "validation", code: "validation"});}
        if (source === "limit" && (value as number) > 500) {throw new CommandCenterError("limit exceeds 500", {category: "validation", code: "validation"});}
      }
      query.set(target, String(value));
    }
    const encoded = query.toString();
    const path = `${A2A_PATH}/projects/${encodeURIComponent(project)}/replay${encoded ? `?${encoded}` : ""}`;
    const result = asObject(await this.request("GET", path, true), "A2A replay");
    if (result.side_effects !== false || !Array.isArray(result.frames) || !Array.isArray(result.states)) {
      throw new CommandCenterError("invalid replay result", {category: "unknown", code: "invalid_response"});
    }
    return result as unknown as ReplayRecord;
  }

  /** Export a bounded OTLP trace window. Read-only; no execution text. */
  async traces(project: string, options: {after?: number; afterId?: string; limit?: number} = {}): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const args: Record<string, unknown> = {project};
    if (options.after !== undefined) {
      if (!Number.isSafeInteger(options.after) || options.after < 0) {throw new CommandCenterError("after must be non-negative", {category: "validation", code: "validation"});}
      args.after = options.after;
    }
    if (options.afterId !== undefined) {
      if (typeof options.afterId !== "string" || !options.afterId) {throw new CommandCenterError("afterId must be non-empty", {category: "validation", code: "validation"});}
      args.after_id = options.afterId;
    }
    if (options.limit !== undefined) {
      if (!Number.isSafeInteger(options.limit) || options.limit < 1 || options.limit > 500) {throw new CommandCenterError("limit must be 1-500", {category: "validation", code: "validation"});}
      args.limit = options.limit;
    }
    const result = await this.callTool<Record<string, unknown>>("traces.get", args);
    if (result.side_effects !== false || !result.otlp) {throw new CommandCenterError("invalid trace export", {category: "unknown", code: "invalid_response"});}
    return result;
  }

  /** Export point-in-time OTLP cost and resource gauges. */
  async metrics(project: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const result = await this.callTool<Record<string, unknown>>("metrics.get", {project});
    if (result.side_effects !== false || !result.otlp) {throw new CommandCenterError("invalid metric export", {category: "unknown", code: "invalid_response"});}
    return result;
  }

  /** The same trace export through the A2A composite-team surface. */
  async tracesA2A(project: string, options: {after?: number; afterId?: string; limit?: number} = {}): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const query = new URLSearchParams();
    if (options.after !== undefined) {query.set("after", String(options.after));}
    if (options.afterId !== undefined) {query.set("after_id", options.afterId);}
    if (options.limit !== undefined) {query.set("limit", String(options.limit));}
    const encoded = query.toString();
    const path = `${A2A_PATH}/projects/${encodeURIComponent(project)}/traces${encoded ? `?${encoded}` : ""}`;
    const result = asObject(await this.request("GET", path, true), "A2A trace export");
    if (result.side_effects !== false || !result.otlp) {throw new CommandCenterError("invalid trace export", {category: "unknown", code: "invalid_response"});}
    return result;
  }

  /** The same metric export through the A2A composite-team surface. */
  async metricsA2A(project: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const path = `${A2A_PATH}/projects/${encodeURIComponent(project)}/metrics`;
    const result = asObject(await this.request("GET", path, true), "A2A metric export");
    if (result.side_effects !== false || !result.otlp) {throw new CommandCenterError("invalid metric export", {category: "unknown", code: "invalid_response"});}
    return result;
  }

  /** Everything waiting for a human: approvals, takeovers and alerts. */
  async attention(project: string, options: {limit?: number} = {}): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const args: Record<string, unknown> = {project};
    if (options.limit !== undefined) {
      if (!Number.isSafeInteger(options.limit) || options.limit < 1 || options.limit > 200) {throw new CommandCenterError("limit must be 1-200", {category: "validation", code: "validation"});}
      args.limit = options.limit;
    }
    const result = await this.callTool<Record<string, unknown>>("attention.get", args);
    return checkedAttention(result);
  }

  /** The same attention projection through the A2A composite-team surface. */
  async attentionA2A(project: string, options: {limit?: number} = {}): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {throw new CommandCenterError("project is required", {category: "validation", code: "validation"});}
    const query = new URLSearchParams();
    if (options.limit !== undefined) {query.set("limit", String(options.limit));}
    const encoded = query.toString();
    const path = `${A2A_PATH}/projects/${encodeURIComponent(project)}/attention${encoded ? `?${encoded}` : ""}`;
    const result = asObject(await this.request("GET", path, true), "A2A attention");
    return checkedAttention(result);
  }

  /** Read the three-tier fact projection for one task (side-effect free). */
  async taskFacts(project: string, taskID: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim() || typeof taskID !== "string" || !taskID.trim()) {
      throw new CommandCenterError("project and task are required", {category: "validation", code: "validation"});
    }
    const result = await this.callTool<Record<string, unknown>>("task.facts", {project, task: taskID});
    return checkedTaskFacts(asObject(result, "task facts"), project, taskID);
  }

  /** Read non-authoritative capability statistics built exclusively from persisted objective facts. */
  async capabilityStats(project: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {
      throw new CommandCenterError("project is required", {category: "validation", code: "validation"});
    }
    const result = await this.callTool<Record<string, unknown>>("capability_stats.get", {project});
    return checkedCapabilityStats(asObject(result, "capability stats"), project);
  }

  /** Read portable objective recovery references for one task (no context or file snapshots). */
  async recoveryEvidence(project: string, taskID: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim() || typeof taskID !== "string" || !taskID.trim()) {
      throw new CommandCenterError("project and task are required", {category: "validation", code: "validation"});
    }
    const result = await this.callTool<Record<string, unknown>>("recovery_evidence.get", {project, task: taskID});
    return checkedRecoveryEvidence(asObject(result, "recovery evidence"), project, taskID);
  }

  /** Read the read-only, secret-free IDE multi-panel projection for one project. */
  async ideWorkspace(project: string, taskID?: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim()) {
      throw new CommandCenterError("project is required", {category: "validation", code: "validation"});
    }
    if (taskID !== undefined && (typeof taskID !== "string" || !taskID.trim())) {
      throw new CommandCenterError("task must be non-empty when provided", {category: "validation", code: "validation"});
    }
    const args: Record<string, unknown> = taskID !== undefined ? {project, task: taskID} : {project};
    const result = await this.callTool<Record<string, unknown>>("ide_workspace.get", args);
    return checkedIDEWorkspace(asObject(result, "IDE workspace"), project, taskID);
  }

  /** Read the non-authoritative human planning team matrix for the token's workspace. */
  async teamMatrix(): Promise<Record<string, unknown>> {
    const result = await this.callTool<Record<string, unknown>>("team_matrix.get", {});
    return checkedTeamMatrix(asObject(result, "team matrix"));
  }

  /** List tenant governance policies applicable to the token's workspace (read-only). */
  async policies(): Promise<Record<string, unknown>> {
    const result = await this.callTool<Record<string, unknown>>("policies.list", {});
    return checkedTenantPolicies(asObject(result, "policies"));
  }

  /** List organizational learning proposals for the token's workspace (read-only). */
  async orgProposals(): Promise<Record<string, unknown>> {
    const result = await this.callTool<Record<string, unknown>>("org_proposals.list", {});
    return checkedOrgProposals(asObject(result, "org proposals"));
  }

  /** List recorded cross-harness handoff checkpoints for one task (objective references only). */
  async harnessHandoffs(project: string, taskID: string): Promise<Record<string, unknown>> {
    if (typeof project !== "string" || !project.trim() || typeof taskID !== "string" || !taskID.trim()) {
      throw new CommandCenterError("project and task are required", {category: "validation", code: "validation"});
    }
    const result = await this.callTool<Record<string, unknown>>("harness_handoffs.list", {project, task: taskID});
    return checkedHarnessHandoffs(asObject(result, "harness handoffs"), project, taskID);
  }

  private async rpc(method: string, params: unknown): Promise<unknown> {
    const id = this.nextRPCID;
    this.nextRPCID += 1;
    const request: Record<string, unknown> = {jsonrpc: "2.0", id, method};
    if (params !== undefined) request.params = params;
    const body = await this.request("POST", MCP_PATH, true, request);
    if (body === null) {
      throw new CommandCenterError(`${method} returned no body`, {category: "unknown", code: "invalid_response"});
    }
    const envelope = asObject(body, "JSON-RPC");
    if (envelope.error !== undefined) {
      const error = asObject(envelope.error, "JSON-RPC error");
      const code = asNumber(error.code, "JSON-RPC error");
      const message = typeof error.message === "string" ? error.message : "JSON-RPC error";
      throw new CommandCenterError(message, {
        category: categoryForRPC(code),
        code: String(code),
        rpcCode: code,
      });
    }
    if (!("result" in envelope)) {
      throw new CommandCenterError(`${method} returned no result`, {category: "unknown", code: "invalid_response"});
    }
    return envelope.result;
  }

  private async request(
    method: "GET" | "POST",
    path: string,
    idempotent: boolean,
    payload?: unknown,
    extraHeaders: Record<string, string> = {},
  ): Promise<unknown> {
    const traceID = newTraceID();
    let lastError: CommandCenterError | undefined;
    for (let attempt = 1; attempt <= this.maxAttempts; attempt += 1) {
      try {
        return await this.once(method, path, payload, extraHeaders, traceID, attempt);
      } catch (raw) {
        const error = raw instanceof CommandCenterError
          ? raw
          : new CommandCenterError("transport failure", {
            category: "transient_transport",
            code: "transport",
            retryable: true,
            traceId: traceID,
            cause: raw,
          });
        error.attempts = attempt;
        if (!idempotent || !error.retryable || attempt >= this.maxAttempts) throw error;
        lastError = error;
        await this.sleep(error.retryAfterMs ?? backoffMs(attempt));
      }
    }
    throw lastError ?? new CommandCenterError("request failed", {category: "unknown", code: "unknown", traceId: traceID});
  }

  private async once(
    method: "GET" | "POST",
    path: string,
    payload: unknown,
    extraHeaders: Record<string, string>,
    traceID: string,
    attempt: number,
  ): Promise<unknown> {
    const url = `${this.baseUrl}${path}`;
    const headers: Record<string, string> = {
      Accept: "application/json",
      Authorization: `Bearer ${this.token}`,
      "X-Trace-Id": traceID,
      "X-Attempt-No": String(attempt),
      ...extraHeaders,
    };
    const init: {method: string; headers: Record<string, string>; body?: string; signal?: AbortSignal; redirect: "manual"} = {
      method,
      headers,
      // Do not let fetch replay the bearer header to a redirect target. A
      // 3xx is surfaced as a failed response instead of being followed.
      redirect: "manual",
    };
    if (payload !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(payload);
    }
    const controller = new AbortController();
    init.signal = controller.signal;
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    try {
      const response = await this.fetchImpl(url, init);
      const text = await readBoundedText(response, traceID);
      if (response.status === 202) {
        this.reportDeprecation(path, response.headers);
        return null;
      }
      if (response.status >= 200 && response.status < 300) {
        this.reportDeprecation(path, response.headers);
        return parseJSON(text);
      }
      let code = "";
      if (text.trim() !== "") {
        try {
          const parsed = JSON.parse(text) as unknown;
          if (typeof parsed === "object" && parsed !== null && typeof (parsed as {error?: unknown}).error === "string") {
            code = (parsed as {error: string}).error;
          }
        } catch {
          // A proxy or gateway may return an HTML error page; keep the status.
          code = "";
        }
      }
      const category = categoryForStatus(response.status);
      throw new CommandCenterError(`request failed with status ${response.status}${code === "" ? "" : ` (${code})`}`, {
        category,
        status: response.status,
        code,
        retryable: response.status === 429 || (response.status >= 500 && response.status !== 501),
        traceId: traceID,
        retryAfterMs: parseRetryAfterMs(response.headers.get("Retry-After")),
      });
    } catch (raw) {
      if (raw instanceof CommandCenterError) throw raw;
      const aborted = typeof raw === "object" && raw !== null && (raw as {name?: unknown}).name === "AbortError";
      throw new CommandCenterError(aborted ? "request timed out" : "transport failure", {
        category: "transient_transport",
        code: aborted ? "timeout" : "transport",
        retryable: true,
        traceId: traceID,
        cause: raw,
      });
    } finally {
      clearTimeout(timer);
    }
  }
}

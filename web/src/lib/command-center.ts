// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

export type TaskState = "draft" | "blocked" | "ready" | "claimed" | "running" | "awaiting_review" | "completed" | "rejected" | "failed_retryable" | "failed_terminal" | "cancel_requested" | "handoff" | "cancelled";
export type TaskStateFilter = TaskState | "all";
export type WorkspaceRole = "owner" | "operator" | "reviewer" | "viewer";
export type LifecycleState = "active" | "paused" | "archived" | "cancelled";

export interface HostIdentity {
  actor_id: string;
  organization_id: string;
}

export interface HostCapabilities {
  secret_store: boolean;
}

export interface Organization {
  id: string;
  name: string;
  owner_id: string;
  created_at: number;
}

export interface Workspace {
  id: string;
  name: string;
  role: WorkspaceRole;
  state?: LifecycleState;
  version?: number;
  created_at: number;
}

export type AccessTokenScope = "read" | "task.create" | "message.send";

export interface AccessToken {
  id: string;
  workspace_id: string;
  actor_id: string;
  name: string;
  hint: string;
  scopes: AccessTokenScope[];
  created_at: number;
  expires_at: number;
  revoked_at?: number;
  last_used_at?: number;
  grace_until?: number;
  expires_in_days?: number;
  expiring_soon?: boolean;
}

export interface CreatedAccessToken {
  token: AccessToken;
  secret?: string;
}

export interface AccessTokenRotationBody {
  expires_in_days: number;
  grace_seconds?: number;
}

export interface MCPCall {
  sequence: number;
  token_id: string;
  workspace_id: string;
  actor_id: string;
  tool: string;
  project_id?: string;
  outcome: "started" | "ok" | "error";
  error_code?: string;
  created_at: number;
}

export interface MCPCallFilter {
  token_id?: string;
  actor_id?: string;
  tool?: string;
  project?: string;
  outcome?: MCPCall["outcome"];
  after?: number;
  before?: number;
  limit?: number;
}

// A freshly created token belongs at the top of the management list exactly
// once. An idempotent replay returns the same record, so the existing row is
// replaced instead of prepended a second time.
export function upsertAccessToken(items: AccessToken[], token: AccessToken): AccessToken[] {
  return [token, ...items.filter((item) => item.id !== token.id)];
}

// Rotation revokes the previous token at the server's rotation instant and
// inserts its replacement once. Keeping the local transition pure makes the
// optimistic state update and its fail-closed tests use the same rule.
export function applyAccessTokenRotation(items: AccessToken[], previousId: string, rotatedAt: number, graceSeconds: number, replacement: AccessToken): AccessToken[] {
  return upsertAccessToken(items.map((item) => item.id === previousId
    ? {...item, revoked_at: rotatedAt, grace_until: rotatedAt + graceSeconds}
    : item), replacement);
}

// Rotating another member's token mints a replacement secret that still
// authenticates as that member, so the workbench requires explicit confirmation.
export function isAdminTokenRotation(token: Pick<AccessToken, "actor_id">, currentActorId?: string): boolean {
  return Boolean(currentActorId && token.actor_id && token.actor_id !== currentActorId);
}

// Fail closed when an owner rotates a token without a verified caller actor id:
// without knowing who is logged in, we cannot rule out cross-actor minting.
export function requiresTokenRotationConfirmation(token: Pick<AccessToken, "actor_id">, owner: boolean, currentActorId?: string): boolean {
  if (currentActorId) {
    return Boolean(token.actor_id && token.actor_id !== currentActorId);
  }
  return owner;
}

export type WebhookAuthMode = "bearer_token" | "hmac_sha256";
export type WebhookAction = "task.create" | "message.send";

export interface Webhook {
  id: string;
  project_id: string;
  workspace_id: string;
  name: string;
  auth_mode: WebhookAuthMode;
  hint?: string;
  credential_ref?: string;
  allowed_actions: WebhookAction[];
  max_task_budget: number;
  created_by: string;
  enabled: boolean;
  created_at: number;
  disabled_at?: number;
  last_delivery_at?: number;
}

export interface NewWebhook {
  id?: string;
  name: string;
  auth_mode: WebhookAuthMode;
  credential_ref?: string;
  allowed_actions: WebhookAction[];
  max_task_budget: number;
}

export interface CreatedWebhook {
  webhook: Webhook;
  secret?: string;
}

export interface WebhookDelivery {
  sequence: number;
  webhook_id: string;
  project_id: string;
  delivery_id: string;
  event_type: string;
  outcome: "started" | "ok" | "error";
  action?: string;
  target_id?: string;
  error_code?: string;
  created_at: number;
}

export function idempotencyAttempt(prefix: string, scope: string, fingerprint: string, previous?: {fingerprint: string; key: string} | null): {fingerprint: string; key: string} {
  if (previous?.fingerprint === fingerprint) {return previous;}
  const nonce = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return {fingerprint, key: `${prefix}:${scope}:${nonce}`};
}

export interface Project {
  id: string;
  name: string;
  workspace_id: string;
  state?: LifecycleState;
  version?: number;
  created_at: number;
}

export interface VerifierAdapterCheck {
  adapter_id: string;
  argv: string[];
  timeout_seconds?: number;
  max_output_bytes?: number;
  expected_exit_code?: number;
  required_output_terms?: string[];
}

export interface VerifierSpec {
  require_artifact_content?: boolean;
  min_artifact_bytes?: number;
  required_evidence_terms?: string[];
  adapter_check?: VerifierAdapterCheck;
}

export interface VerificationCheckResult {
  name: string;
  passed: boolean;
  detail: string;
}

export interface VerificationRecord {
  sequence: number;
  id: string;
  task_version: number;
  artifact_version: number;
  artifact_hash: string;
  verifier_actor: string;
  passed: boolean;
  summary: string;
  checks: VerificationCheckResult[];
  adapter_id?: string;
  exit_code?: number;
  output?: string;
  output_truncated?: boolean;
  duration_ms?: number;
  created_at: number;
}

export interface Task {
  id: string;
  project_id: string;
  title: string;
  objective: string;
  acceptance: string;
  state: TaskState;
  version: number;
  budget: number;
  usage: number;
  claimant?: string;
  artifact_hash?: string;
  artifact_version: number;
  evidence?: string;
  review_reason?: string;
  control_owner?: string;
  control_lease_id?: string;
  control_expires?: number;
  prior_state?: TaskState;
  attempt_no?: number;
  max_attempts?: number;
  max_rounds?: number;
  idempotent?: boolean;
  assigned_claimant?: string;
  failure_reason?: string;
  quota_deferred?: boolean;
  deferred_until?: number;
  verifier?: VerifierSpec;
}

// Presentation-only filtering: dependency layers are computed from the full
// graph, then the visible records are selected. Filtering must not reinterpret
// dependencies, alter task state, or initiate work.
export function taskMatchesFilter(task: Task, query: string, state: TaskStateFilter): boolean {
  const keyword = query.trim().toLowerCase();
  return (state === "all" || task.state === state) && (!keyword || [task.id, task.title, task.objective].some((value) => value.toLowerCase().includes(keyword)));
}

export type DependencyCondition = "on_completed" | "on_failed_terminal" | "on_cancelled" | "on_any_terminal";

export interface DependencyGate {
  depends_on: string;
  condition: DependencyCondition;
}

export interface Dependency {
  task_id: string;
  depends_on: string;
  condition?: DependencyCondition;
}

export interface Graph {
  tasks: Task[];
  dependencies: Dependency[];
}

export interface Budget {
  workspace_id: string;
  limit: number;
  reserved: number;
  spent: number;
  available: number;
  version: number;
}

export interface AgentIdentity {
  id: string;
  name: string;
  workspace_id: string;
  active: boolean;
  created_at: number;
  active_adapter_id?: string;
  allowed_adapters?: string[];
  runtime_version?: number;
  runtime_updated_at?: number;
  role_id?: string;
  role_version?: number;
}

export interface AgentRuntimeBinding {
  workspace_id: string;
  agent_id: string;
  active_adapter_id?: string;
  allowed_adapters: string[];
  version: number;
  updated_by?: string;
  updated_at: number;
}

export interface RoleIOContract {
  required_input_terms?: string[];
  required_output_terms?: string[];
}

export interface AgentRole {
  workspace_id: string;
  id: string;
  name: string;
  objective: string;
  tools_allowlist: string[];
  max_budget: number;
  io_contract: RoleIOContract;
  active: boolean;
  version: number;
  created_by?: string;
  created_at: number;
  updated_at: number;
}

export interface NewAgentRole {
  id: string;
  name: string;
  objective: string;
  tools_allowlist?: string[];
  max_budget?: number;
  io_contract?: RoleIOContract;
}

export interface UpdateAgentRole {
  name: string;
  objective: string;
  tools_allowlist?: string[];
  max_budget?: number;
  io_contract?: RoleIOContract;
  active?: boolean;
  version: number;
}

export interface AgentRoleBinding {
  workspace_id: string;
  agent_id: string;
  role_id?: string;
  role?: AgentRole;
  version: number;
  reason?: string;
  bound_by?: string;
  bound_at?: number;
}

export interface ProjectEvent {
  sequence: number;
  event_id: string;
  trace_id: string;
  project_id: string;
  task_id?: string;
  actor: string;
  type: string;
  state?: TaskState;
  task_version?: number;
  created_at: number;
  protocol_version: string;
}

// Replay reconstructs history at an event cursor. `side_effects` is always
// false on the wire and is validated rather than assumed: a response claiming
// side effects is a contract violation, not a different replay mode.
export interface ReplayState {
  task_id: string;
  state: TaskState;
  task_version: number;
  sequence: number;
  event_type: string;
  updated_at: number;
}

// The event log and the message log keep independent cursors; they are never
// interleaved by timestamp.
export interface ReplayRequest {
  task?: string;
  after?: number;
  through?: number;
  message_after?: number;
  message_through?: number;
  limit?: number;
}

export interface Replay {
  project_id: string;
  task_id?: string;
  protocol_version: string;
  after: number;
  through: number;
  latest: number;
  frames: ProjectEvent[];
  states: ReplayState[];
  next_after?: number;
  truncated: boolean;
  message_after?: number;
  message_through?: number;
  messages?: ProjectMessage[];
  next_message_after?: number;
  messages_truncated?: boolean;
  side_effects: boolean;
}

// A mobile attention feed is a projection, not a queue: `actions` names the
// task verbs the current state already permits, so a narrow client renders
// buttons without re-implementing the state machine.
export type AttentionKind = "approval" | "takeover" | "alert";

// The OTLP payload stays nested so a rendered client never has to merge its
// own envelope into a document it may forward elsewhere unchanged. Only the
// fields a rendered surface needs are typed; everything else is ignored, so
// adding server-side attributes cannot break the workbench.
export interface OTLPAttribute {key?: string; value?: {as_string?: string; as_int?: number; as_double?: number}}
export interface OTLPMetricPoint {as_int?: number; as_double?: number; attributes?: OTLPAttribute[]}
export interface OTLPMetric {name?: string; sum?: {data_points?: OTLPMetricPoint[]}; gauge?: {data_points?: OTLPMetricPoint[]}}
export interface OTLPScopeMetrics {metrics?: OTLPMetric[]}
export interface OTLPResourceMetrics {scopeMetrics?: OTLPScopeMetrics[]}
export interface OTLPSpan {name?: string; status?: {code?: string}; attributes?: OTLPAttribute[]}
export interface OTLPScopeSpans {spans?: OTLPSpan[]}
export interface OTLPResourceSpans {scopeSpans?: OTLPScopeSpans[]}

export interface TraceExport {
  project_id: string;
  protocol_version: string;
  after: number;
  after_id?: string;
  next_after?: number;
  next_after_id?: string;
  truncated: boolean;
  side_effects: boolean;
  otlp: {resourceSpans?: OTLPResourceSpans[]};
}

export interface MetricExport {
  project_id: string;
  protocol_version: string;
  generated_at: number;
  side_effects: boolean;
  otlp: {resourceMetrics?: OTLPResourceMetrics[]};
}

export interface AttentionCounts {
  approval: number;
  takeover: number;
  alert: number;
  total: number;
}

export interface AttentionItem {
  id: string;
  kind: AttentionKind;
  reason: string;
  task_id: string;
  title: string;
  state: TaskState;
  version: number;
  actions: string[];
  claimant?: string;
  lease_expires?: number;
  task_budget?: number;
  task_usage?: number;
  execution_id?: string;
  message_id?: string;
  objection_count?: number;
  updated_at: number;
}

export interface Attention {
  project_id: string;
  protocol_version: string;
  generated_at: number;
  counts: AttentionCounts;
  items: AttentionItem[];
  truncated: boolean;
  side_effects: boolean;
}

export type DevicePlatform = "web" | "desktop" | "mobile";

// A device is a routing target for attention pointers, never a credential: the
// same session authorizes every delivery poll. Revocation stops new pointers;
// it does not grant or remove any task permission.
export interface Device {
  id: string;
  workspace_id: string;
  actor_id: string;
  label: string;
  platform: DevicePlatform;
  created_at: number;
  last_seen_at: number;
  revoked_at?: number;
}

export interface DeviceList {
  workspace_id: string;
  items: Device[];
}

export interface RegisterDevice {
  id: string;
  label: string;
  platform: DevicePlatform;
}

// A delivery points at an attention item. It deliberately carries no message
// body, review text or artifact bytes, so a push provider cannot become a
// second content path.
export interface Delivery {
  id: string;
  project_id: string;
  kind: AttentionKind;
  reason: string;
  task_id: string;
  title: string;
  state: TaskState;
  version: number;
  actions: string[];
  path: string;
  updated_at: number;
}

export interface DeviceDeliveries {
  workspace_id: string;
  device_id: string;
  generated_at: number;
  counts: AttentionCounts;
  items: Delivery[];
  truncated: boolean;
  side_effects: boolean;
}

export interface DeliveryAck {
  device_id: string;
  acknowledged: number;
}

export interface Subscription {
  id: string;
  project_id: string;
  cursor: number;
  delivered_through: number;
  version: number;
  created_at: number;
  updated_at: number;
}

export interface EventBatch {
  subscription: Subscription;
  events: ProjectEvent[];
  has_more: boolean;
}

export type MessageType = "message.send" | "request.help" | "request.tool" | "proposal.replan" | "observation" | "evidence.submit" | "approval.request" | "objection.raise";
export type RedactionReason = "privacy" | "confidential" | "inappropriate" | "retention";

export interface MessageActor {
  type: "human" | "mock_harness";
  id: string;
}

// A message is an append-only collaboration record. Its payload is shown to
// humans but is never applied as a task, budget or permission command.
export interface ProjectMessage {
  sequence: number;
  message_id: string;
  project_id: string;
  task_id?: string;
  message_type: MessageType;
  protocol_version: string;
  trace_id: string;
  causation_id?: string;
  actor: MessageActor;
  text?: string;
  payload?: Record<string, unknown>;
  created_at: number;
  redacted_at?: number;
  redacted_by?: string;
  redaction_reason?: RedactionReason;
}

export interface NewProjectMessage {
  message_type: MessageType;
  task_id?: string;
  text?: string;
  payload?: Record<string, unknown>;
}

export interface MessageReadState {
  project_id: string;
  task_id?: string;
  cursor: number;
  version: number;
  updated_at: number;
  latest_sequence: number;
  unread_count: number;
}

export interface MessageRetentionPolicy {
  project_id: string;
  retention_days: number;
  version: number;
  updated_by?: string;
  updated_at: number;
}

export interface RetentionCandidate {
  message_id: string;
  sequence: number;
  task_id?: string;
  message_type: MessageType;
  created_at: number;
}

export interface RetentionCandidates {
  policy: MessageRetentionPolicy;
  cutoff: number;
  items: RetentionCandidate[];
  next_after?: number;
}

export type NotificationMode = "all" | "requests" | "muted";

export interface NotificationPreference {
  project_id: string;
  mode: NotificationMode;
  version: number;
  updated_at: number;
}

export interface ProjectNotification extends NotificationPreference {
  project_name: string;
  unread_count: number;
  notification_count: number;
}

export interface WorkspaceNotifications {
  workspace_id: string;
  items: ProjectNotification[];
  next_after?: string;
}

export interface ArtifactVersion {
  version: number;
  task_version: number;
  hash: string;
  evidence: string;
  usage: number;
  submitted_by?: string;
  source: "mock_fixture" | "legacy_import";
  created_at: number;
  content_stored?: boolean;
  content_size?: number;
}

export interface ReviewRecord {
  artifact_version: number;
  task_version: number;
  artifact_hash: string;
  reviewer_id?: string;
  approved: boolean;
  reason: string;
  source: "human_review" | "legacy_import";
  created_at: number;
}

export interface RevisionRecord {
  task_version: number;
  artifact_version: number;
  requested_by: string;
  reason: string;
  created_at: number;
}

export interface Deliverables {
  artifacts: ArtifactVersion[];
  reviews: ReviewRecord[];
  revisions: RevisionRecord[];
  verifications?: VerificationRecord[];
}

export type FactTrustTier = "untrusted_agent_claim" | "platform_harness_event" | "verified_objective_evidence";

export interface AgentArtifactClaim {
  artifact_version: number;
  task_version: number;
  claimed_hash: string;
  evidence: string;
  usage: number;
  submitted_by: string;
  source: string;
  trust: "untrusted_agent_claim";
  created_at: number;
}

export interface AgentMessageClaim {
  sequence: number;
  message_id: string;
  message_type: MessageType;
  actor_id: string;
  actor_kind: "human" | "mock_harness";
  text?: string;
  payload?: unknown;
  redacted?: boolean;
  redacted_at?: number;
  redaction_reason?: RedactionReason;
  trust: "untrusted_agent_claim";
  created_at: number;
}

export interface AgentClaimsTier {
  trust: "untrusted_agent_claim";
  artifact_claims: AgentArtifactClaim[];
  message_claims: AgentMessageClaim[];
  truncated?: boolean;
}

export interface HarnessExecutionFact {
  id: string;
  adapter_id: string;
  state: string;
  termination_unconfirmed?: boolean;
  exit_code: number;
  output?: string;
  output_truncated?: boolean;
  duration_ms: number;
  error?: string;
  requested_by: string;
  trust: "platform_harness_event";
  created_at: number;
  started_at: number;
  finished_at?: number;
}

export interface HarnessEventsTier {
  trust: "platform_harness_event";
  events: ProjectEvent[];
  executions: HarnessExecutionFact[];
  truncated?: boolean;
}

export interface VerifiedArtifactFact {
  artifact_version: number;
  hash: string;
  size: number;
  content_type: string;
  digest_matches: boolean;
  trust: "verified_objective_evidence";
  created_at: number;
}

export interface ObjectiveEvidenceTier {
  trust: "verified_objective_evidence";
  verified_artifacts: VerifiedArtifactFact[];
  verifications: VerificationRecord[];
  reviews: ReviewRecord[];
  truncated?: boolean;
}

export interface TaskFactModel {
  project_id: string;
  task_id: string;
  task_state: TaskState;
  task_version: number;
  generated_at: number;
  side_effects: false;
  truncated?: boolean;
  agent_claims: AgentClaimsTier;
  harness_events: HarnessEventsTier;
  objective_evidence: ObjectiveEvidenceTier;
}

export interface ArtifactContent {
  version: number;
  hash: string;
  size: number;
  content_type: string;
  content: string;
  created_at: number;
  verified: boolean;
}

export interface ProjectSnapshot {
  graph: Graph;
  budget: Budget;
  agents: AgentIdentity[];
  events: ProjectEvent[];
}

// Kahn's algorithm keeps the display faithful to the actual DAG. Malformed
// input (unknown prerequisites or cycles) is surfaced, not silently flattened.
export function dependencyLayers(graph: Graph): {layers: Task[][]; unresolved: Task[]} {
  const byId = new Map(graph.tasks.map((task) => [task.id, task]));
  const degrees = new Map(graph.tasks.map((task) => [task.id, 0]));
  const successors = new Map<string, Set<string>>();
  const seen = new Set<string>();
  for (const edge of graph.dependencies) {
    if (!byId.has(edge.task_id)) {continue;}
    const dedupe = JSON.stringify([edge.depends_on, edge.task_id]);
    if (seen.has(dedupe)) {continue;}
    seen.add(dedupe);
    degrees.set(edge.task_id, (degrees.get(edge.task_id) ?? 0) + 1);
    const next = successors.get(edge.depends_on) ?? new Set<string>();
    next.add(edge.task_id);
    successors.set(edge.depends_on, next);
  }
  let frontier = graph.tasks.filter((task) => degrees.get(task.id) === 0);
  const visited = new Set<string>();
  const layers: Task[][] = [];
  while (frontier.length > 0) {
    layers.push(frontier);
    const next: Task[] = [];
    for (const task of frontier) {
      visited.add(task.id);
      for (const child of successors.get(task.id) ?? []) {
        const degree = (degrees.get(child) ?? 0) - 1;
        degrees.set(child, degree);
        if (degree === 0) {
          const item = byId.get(child);
          if (item) {next.push(item);}
        }
      }
    }
    frontier = next;
  }
  return {layers, unresolved: graph.tasks.filter((task) => !visited.has(task.id))};
}

export function summarizeTasks(tasks: Task[]) {
  return {
    total: tasks.length,
    completed: tasks.filter((task) => task.state === "completed").length,
    active: tasks.filter((task) => task.state === "claimed" || task.state === "running").length,
    waiting: tasks.filter((task) => task.state === "awaiting_review").length,
    blocked: tasks.filter((task) => task.state === "blocked").length,
    intervening: tasks.filter((task) => task.state === "handoff" || task.state === "cancel_requested").length,
  };
}

// Event ids, rather than timestamps or array indices, are the deduplication
// boundary when a subscription redelivers an unacknowledged batch.
export function mergeEvents(previous: ProjectEvent[], incoming: ProjectEvent[]): ProjectEvent[] {
  const byId = new Map(previous.map((event) => [event.event_id, event]));
  for (const event of incoming) {
    byId.set(event.event_id, event);
  }
  return [...byId.values()].sort((a, b) => a.sequence - b.sequence);
}

// Message sequence is independent from event sequence. Deduplicate by the
// server message id so a reconnect/reload cannot render the same note twice.
export function mergeMessages(previous: ProjectMessage[], incoming: ProjectMessage[]): ProjectMessage[] {
  const byId = new Map(previous.map((message) => [message.message_id, message]));
  for (const message of incoming) {
    // A delayed page from before a redaction must never restore the body.
    if (byId.get(message.message_id)?.redacted_at && !message.redacted_at) {continue;}
    byId.set(message.message_id, message);
  }
  return [...byId.values()].sort((a, b) => a.sequence - b.sequence);
}

export function eventCursor(events: ProjectEvent[]): number {
  let cursor = 0;
  for (const event of events) {
    if (!Number.isSafeInteger(event.sequence) || event.sequence < 0) {
      throw new Error("Event cursor is outside the client integer range");
    }
    cursor = Math.max(cursor, event.sequence);
  }
  return cursor;
}

// Coalesce invalidations without postponing a read on every incoming event.
// Only one read may run at a time; invalidations during it produce one follow-
// up. stop aborts the in-flight read and removes the pending timer.
export function createCoalescedRefresh(read: (signal: AbortSignal) => Promise<void>, delay = 400, onError?: (error: unknown) => void) {
  let stopped = false;
  let pending = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let active: AbortController | undefined;
  const schedule = () => {
    if (stopped || !pending || active || timer !== undefined) {return;}
    timer = setTimeout(() => {
      timer = undefined;
      if (stopped || !pending) {return;}
      pending = false;
      const controller = new AbortController();
      active = controller;
      void (async () => {
        try {await read(controller.signal);}
        catch (error) {if (!controller.signal.aborted) {onError?.(error);}}
        finally {
          if (active === controller) {active = undefined;}
          schedule();
        }
      })();
    }, delay);
  };
  return {
    request() {if (!stopped) {pending = true; schedule();}},
    stop() {
      stopped = true; pending = false;
      if (timer !== undefined) {clearTimeout(timer); timer = undefined;}
      active?.abort(); active = undefined;
    },
  };
}

export function budgetFractions(budget: Budget): {spent: number; reserved: number} {
  if (!Number.isFinite(budget.limit) || budget.limit <= 0) {
    return {spent: 0, reserved: 0};
  }
  const spent = Math.min(100, Math.max(0, budget.spent * 100 / budget.limit));
  const reserved = Math.min(100 - spent, Math.max(0, budget.reserved * 100 / budget.limit));
  return {spent, reserved};
}

/**
 * Count how many blocked downstream tasks in `graph` will be automatically
 * cascade-cancelled if `taskId` transitions to `cancelled`.
 */
export function countCascadeCancelDependents(taskId: string, graph: Graph): number {
  if (!taskId || !graph.tasks.length || !graph.dependencies.length) {
    return 0;
  }
  const blockedIds = new Set<string>();
  for (const task of graph.tasks) {
    if (task.state === "blocked") {
      blockedIds.add(task.id);
    }
  }
  const dependentsByPrereq = new Map<string, Dependency[]>();
  for (const dep of graph.dependencies) {
    const list = dependentsByPrereq.get(dep.depends_on);
    if (list) {
      list.push(dep);
    } else {
      dependentsByPrereq.set(dep.depends_on, [dep]);
    }
  }
  const cascadeCancelled = new Set<string>();
  const queue = [taskId];
  for (let head = 0; head < queue.length; head += 1) {
    const current = queue[head];
    for (const dep of dependentsByPrereq.get(current) ?? []) {
      const condition = dep.condition ?? "on_completed";
      if (condition !== "on_completed" && condition !== "on_failed_terminal") {
        continue;
      }
      if (!blockedIds.has(dep.task_id) || dep.task_id === taskId || cascadeCancelled.has(dep.task_id)) {
        continue;
      }
      cascadeCancelled.add(dep.task_id);
      queue.push(dep.task_id);
    }
  }
  return cascadeCancelled.size;
}

export type DiagnosticAuthority = "diagnostic_only_non_authoritative";

export interface CapabilityAdvisory {
  code: string;
  severity: string;
  subject_id: string;
  message: string;
  requires_human_approval: boolean;
}

export interface AgentCapabilityStats {
  agent_id: string;
  workspace_id: string;
  active: boolean;
  active_role_id?: string;
  active_role_version?: number;
  active_adapter_id?: string;
  runtime_version?: number;
  sample_tasks: number;
  completed_tasks: number;
  failed_terminal_tasks: number;
  cancelled_tasks: number;
  in_flight_or_waiting_tasks: number;
  submitted_artifacts: number;
  digest_verified_artifacts: number;
  digest_mismatched_or_absent: number;
  missing_objective_records: number;
  verifier_passed: number;
  verifier_failed: number;
  approved_reviews: number;
  rejected_reviews: number;
  rework_cycles: number;
  executions: number;
  succeeded_executions: number;
  failed_executions: number;
  execution_total_ms: number;
  execution_avg_ms?: number;
  total_budget_used: number;
  task_completion_rate?: number;
  objective_verified_rate?: number;
  insufficient_sample: boolean;
}

export interface ProjectCapabilitySummary {
  total_tasks: number;
  sampled_terminal_tasks: number;
  unattributed_terminal_tasks: number;
  completed_tasks: number;
  failed_terminal_tasks: number;
  cancelled_tasks: number;
  in_flight_or_waiting_tasks: number;
  digest_verified_artifacts: number;
  mock_fixture_artifact_versions: number;
  legacy_imported_artifact_versions: number;
  missing_objective_records: number;
  verifier_passed: number;
  verifier_failed: number;
  approved_reviews: number;
  rejected_reviews: number;
  rework_cycles: number;
  executions: number;
  succeeded_executions: number;
  failed_executions: number;
  execution_total_ms: number;
  total_budget_used: number;
  task_completion_rate?: number;
  objective_verified_rate?: number;
  insufficient_sample: boolean;
}

export interface ProjectCapabilityReport {
  schema_version: number;
  statistics_version: string;
  project_id: string;
  workspace_id: string;
  generated_at: number;
  min_recommended_samples: number;
  untrusted_claims_excluded: true;
  side_effects: false;
  authority: DiagnosticAuthority;
  summary: ProjectCapabilitySummary;
  agents: AgentCapabilityStats[];
  advisories: CapabilityAdvisory[];
}

export interface RecoveryVerificationRef {
  verification_id?: string;
  artifact_version: number;
  artifact_hash: string;
  passed: boolean;
}

export interface RecoveryReviewRef {
  reviewer_id?: string;
  artifact_version: number;
  artifact_hash: string;
  approved: boolean;
}

export interface RecoveryEvidencePoint {
  schema_version: string;
  project_id: string;
  task_id: string;
  side_effects: false;
  authority: DiagnosticAuthority;
  task_state: TaskState;
  task_version: number;
  artifact_version: number;
  artifact_hash?: string;
  verified: boolean;
  verification?: RecoveryVerificationRef;
  review?: RecoveryReviewRef;
  control_held: boolean;
  control_owner?: string;
  quota_deferred: boolean;
  audit_refs: string[];
}

export interface RecoveryFinding {
  code: string;
  message: string;
}

export interface RecoveryEvidenceReport {
  schema: string;
  passed: boolean;
  comparable: boolean;
  objective_ready: boolean;
  side_effects: false;
  authority: DiagnosticAuthority;
  findings: RecoveryFinding[];
}

export interface RecoveryCompareRequest {
  before: RecoveryEvidencePoint;
  after?: RecoveryEvidencePoint;
}

export interface SourceIdentity {
  artifact_version?: number;
  artifact_hash?: string;
  commit_sha?: string;
  pull_request_url?: string;
}

export interface AcceptanceCheckItem {
  id: string;
  description?: string;
}

export interface CommandEvidence {
  command: string;
  exit_code: number | null;
}

export interface TestCaseEvidence {
  name: string;
  command_index: number;
  passed: boolean;
}

export interface WorkerEvidenceReport {
  source: SourceIdentity;
  commands: CommandEvidence[];
  test_cases: TestCaseEvidence[];
  acceptance_mapping: Record<string, string[]>;
}

export interface ReviewEvidenceReport {
  protocol: string;
  source: SourceIdentity;
  review_goals: boolean;
  diff_reviewed: boolean;
  tests_rerun: boolean;
  coverage_checked: boolean;
  acceptance_mapping: Record<string, string[]>;
}

export interface TaskEvidenceDiagnosticRequest {
  expected_source?: SourceIdentity;
  acceptance_items: AcceptanceCheckItem[];
  worker_report: WorkerEvidenceReport | null;
  review_report?: ReviewEvidenceReport;
}

export interface EvidenceFinding {
  code: string;
  field?: string;
  message: string;
}

export interface EvidenceDiagnosticReport {
  passed: boolean;
  claims_consistent: boolean;
  objective_ready: boolean;
  side_effects: false;
  authority: DiagnosticAuthority;
  expected_source: SourceIdentity;
  covered_acceptance: string[];
  uncovered_acceptance: string[];
  stale_review_versions?: number[];
  findings: EvidenceFinding[];
}

export interface CanonicalRepoIdentity {
  verified: boolean;
  namespace?: string;
  common_dir?: string;
  canonical_key?: string;
  fallback_path?: string;
}

export interface TaskWorkspaceSnapshot {
  task_id: string;
  active: boolean;
  repo_identity: CanonicalRepoIdentity;
  base_commit: string;
  head_commit?: string;
  review_bound_commit?: string;
  declared_paths?: string[];
  porcelain_v1?: string;
}

export interface ProjectConflictDiagnosticRequest {
  snapshots: TaskWorkspaceSnapshot[];
  require_clean_untracked?: boolean;
}

export interface PathOverlap {
  path: string;
  task_ids: string[];
}

export interface ConflictFinding {
  code: string;
  task_id?: string;
  other_task_id?: string;
  path?: string;
  message: string;
}

export interface ConflictDiagnosticReport {
  clean: boolean;
  side_effects: false;
  authority: DiagnosticAuthority;
  overlapping_paths: PathOverlap[];
  stale_review_tasks?: string[];
  findings: ConflictFinding[];
}

export const ROLE_TEMPLATE_SCHEMA = "openagent.role-templates/v1" as const;

export interface RoleTemplateBundle {
  schema: typeof ROLE_TEMPLATE_SCHEMA;
  workspace_id?: string;
  exported_at?: number;
  side_effects: false;
  roles: NewAgentRole[];
  has_more?: boolean;
  next_after?: string;
}

export interface RoleTemplateImportResult {
  schema: typeof ROLE_TEMPLATE_SCHEMA;
  workspace_id: string;
  imported_count: number;
  roles: AgentRole[];
}

export type TenantPolicyEffect = "allow" | "deny";
export type TenantPolicyAction = "*" | "task.create" | "adapter.register" | "execution.start" | "webhook.deliver" | "artifact.publish";

export interface TenantPolicy {
  tenant_id: string;
  id: string;
  workspace_id: string;
  action: TenantPolicyAction;
  effect: TenantPolicyEffect;
  max_budget_cents: number;
  max_rate_per_minute: number;
  allowed_adapter_kinds?: string[];
  priority: number;
  active: boolean;
  version: number;
  updated_by: string;
  updated_at: number;
}

export interface NewTenantPolicy {
  id: string;
  workspace_id?: string;
  action: TenantPolicyAction;
  effect: TenantPolicyEffect;
  max_budget_cents?: number;
  max_rate_per_minute?: number;
  allowed_adapter_kinds?: string[];
  priority?: number;
  active?: boolean;
  version?: number;
}

export type OrgProposalKind = "role_update" | "tenant_policy";
export type OrgProposalStatus = "pending" | "approved" | "rejected";

export interface OrgProposal {
  tenant_id: string;
  workspace_id: string;
  id: string;
  kind: OrgProposalKind;
  project_id: string;
  advisory_code: string;
  statistics_version: string;
  target_id: string;
  summary: string;
  role_update?: UpdateAgentRole;
  policy?: NewTenantPolicy;
  evidence_refs: string[];
  status: OrgProposalStatus;
  version: number;
  proposed_by: string;
  decided_by?: string;
  decision_reason?: string;
  created_at: number;
  decided_at?: number;
}

export interface NewOrgProposal {
  id: string;
  kind: OrgProposalKind;
  project_id: string;
  advisory_code: string;
  statistics_version: string;
  target_id: string;
  summary: string;
  role_update?: UpdateAgentRole;
  policy?: NewTenantPolicy;
  evidence_refs?: string[];
}

export interface HarnessHandoffInput {
  version: number;
  target_actor: string;
  target_adapter_id: string;
  reason: string;
  control_lease_id?: string;
}

// ADR-0038 M2: a structured objection against a recorded human decision and
// its one explicit human disposition. Neither field changes task flow.
export type ObjectionDecisionKind = "review_reject" | "request_revision" | "reassignment" | "cancel_request";
export type ObjectionStatus = "pending" | "accepted" | "rejected";

export interface Objection {
  project_id: string;
  task_id: string;
  message_id: string;
  message_sequence: number;
  // Redacting the source message clears its payload, leaving both fields empty.
  decision_kind: ObjectionDecisionKind | "";
  decision_version: number;
  reason?: string;
  evidence_refs: string[];
  raised_by: string;
  raised_by_kind: "human" | "mock_harness";
  created_at: number;
  status: ObjectionStatus;
  disposition_version: number;
  decided_by?: string;
  decision_reason?: string;
  decided_at?: number;
  redacted?: boolean;
}

// ADR-0038 M3: an immutable, redacted note a human promoted from task chat.
export interface TaskContextNote {
  project_id: string;
  task_id: string;
  id: string;
  message_id: string;
  message_version: number;
  content: string;
  truncated?: boolean;
  promoted_by: string;
  created_at: number;
  redacted_at?: number;
  redaction_reason?: RedactionReason;
}

// ADR-0038 M4: a versioned, human-reviewed knowledge entry. Published entries
// are read-only data and are never injected into prompts automatically.
export type KnowledgeKind = "task_summary" | "role_playbook" | "code_convention";
export type KnowledgeStatus = "draft" | "published" | "rejected" | "deprecated" | "revoked";

export interface NewKnowledgeDraft {
  id: string;
  kind: KnowledgeKind;
  title: string;
  content: string;
  evidence_refs: string[];
}

export interface KnowledgeEntry {
  workspace_id: string;
  id: string;
  kind: KnowledgeKind;
  project_id: string;
  title: string;
  content: string;
  truncated?: boolean;
  evidence_refs: string[];
  status: KnowledgeStatus;
  version: number;
  published_version?: number;
  proposed_by: string;
  proposed_by_kind: "human" | "mock_harness";
  proposed_at: number;
  decided_by?: string;
  decision_reason?: string;
  decided_at?: number;
  updated_at: number;
  redacted_at?: number;
  redacted_by?: string;
  redaction_reason?: KnowledgePrivacyReason;
}

export type KnowledgePrivacyReason = "privacy" | "confidential";

export interface KnowledgeEntryVersion {
  workspace_id: string;
  entry_id: string;
  version: number;
  kind: KnowledgeKind;
  title: string;
  content: string;
  evidence_refs: string[];
  published_by: string;
  published_at: number;
  revoked_at?: number;
  revoke_reason?: string;
  redacted_at?: number;
  redacted_by?: string;
  redaction_reason?: KnowledgePrivacyReason;
}

export interface HarnessHandoffRecord {
  tenant_id: string;
  project_id: string;
  task_id: string;
  id: string;
  from_actor?: string;
  from_adapter_id?: string;
  to_actor: string;
  to_adapter_id: string;
  prior_state: TaskState;
  reason: string;
  control_lease_cleared: boolean;
  checkpoint: RecoveryEvidencePoint;
  task?: Task;
  task_version: number;
  created_by: string;
  created_at: number;
}

export interface IDEArtifactRef {
  task_id: string;
  version: number;
  hash: string;
  size: number;
  content_type: string;
  created_at?: number;
}

export interface IDEAdapterSummary {
  id: string;
  kind: string;
  version: string;
  health?: string;
  health_detail?: string;
  active?: boolean;
}

export interface IDEExecutionSummary {
  id: string;
  task_id: string;
  adapter_id: string;
  state: string;
  termination_unconfirmed?: boolean;
  exit_code?: number;
  output?: string;
  output_truncated?: boolean;
  duration_ms?: number;
  error?: string;
  created_at: number;
  finished_at?: number;
}

export interface IDEWorkspaceView {
  protocol_version: string;
  workspace_id: string;
  project: Project;
  task_id?: string;
  graph: Graph;
  scoped_artifacts: IDEArtifactRef[];
  transcripts: ProjectMessage[];
  adapters: IDEAdapterSummary[];
  executions: IDEExecutionSummary[];
  harness_handoffs: HarnessHandoffRecord[];
  side_effects: false;
}

export const TEAM_MATRIX_AUTHORITY = "human_planning_non_authoritative" as const;

export interface Team {
  tenant_id: string;
  workspace_id: string;
  id: string;
  name: string;
  description?: string;
  active: boolean;
  version: number;
  created_by: string;
  created_at: number;
  updated_at: number;
}

export interface NewTeam {
  id: string;
  name: string;
  description?: string;
}

export interface UpdateTeam {
  version: number;
  name: string;
  description?: string;
  active?: boolean;
}

export interface TeamAssignment {
  tenant_id: string;
  workspace_id: string;
  team_id: string;
  project_id: string;
  agent_id: string;
  role_id: string;
  active: boolean;
  version: number;
  updated_by: string;
  updated_at: number;
  available_for_planning: boolean;
}

export interface SetTeamAssignmentInput {
  project_id: string;
  agent_id: string;
  role_id: string;
  version: number;
  active: boolean;
}

export interface TeamMatrix {
  workspace_id: string;
  authority: typeof TEAM_MATRIX_AUTHORITY;
  side_effects: false;
  teams: Team[];
  assignments: TeamAssignment[];
}

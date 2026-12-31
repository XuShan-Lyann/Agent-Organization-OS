// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  connectProjectEventStream,
  type ConnectEventStreamOptions,
  type EventStreamHandlers,
  type EventStreamSubscription,
  type ProjectEvent,
  type StreamMessage,
  type WebSocketFactory,
  type WebSocketLike,
} from "./event-stream.ts";
import {
  InMemorySecretStorage,
  requireSecretRef,
  type SecretStorageBridge,
} from "./secret-store.ts";

export {
  InMemorySecretStorage,
  requireSecretRef,
  type SecretStorageBridge,
  connectProjectEventStream,
  type ConnectEventStreamOptions,
  type EventStreamHandlers,
  type EventStreamSubscription,
  type ProjectEvent,
  type StreamMessage,
  type WebSocketFactory,
  type WebSocketLike,
};
export {
  DEFAULT_IDLE_TIMEOUT_MS,
  DEFAULT_MAX_SEEN_EVENT_IDS,
  DEFAULT_READY_TIMEOUT_MS,
  MAX_STREAM_FRAME_BYTES,
  STREAM_CLIENT_PROTOCOL_CODE,
  STREAM_CLIENT_TIMEOUT_CODE,
  STREAM_POLICY_VIOLATION_CODE,
  STREAM_PROTOCOL_VERSION,
  parseStreamFrame,
  streamRetryDelayMs,
} from "./event-stream.ts";

export type DevicePlatform = "web" | "desktop" | "mobile";
export type AttentionKind = "approval" | "takeover" | "alert";
export type SurfaceAuthMode = "bearer" | "session";
export type NotificationMode = "all" | "requests" | "muted";

export const MAX_RESPONSE_BYTES = 4 * 1024 * 1024;
export const ORGANIZATION_HEADER = "X-Command-Center-Organization";

export interface MeIdentity {
  actor_id: string;
  organization_id: string;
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
  role: string;
  state?: string;
  version?: number;
  created_at: number;
}

export interface Project {
  id: string;
  name: string;
  workspace_id: string;
  state?: string;
  version?: number;
  created_at: number;
}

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
  state: string;
  version: number;
  actions: string[];
  path: string;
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

export interface Delivery {
  id: string;
  project_id: string;
  kind: AttentionKind;
  reason: string;
  task_id: string;
  title: string;
  state: string;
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

export interface Task {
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
  attempt_no: number;
  max_attempts: number;
  max_rounds?: number;
  idempotent?: boolean;
  assigned_claimant?: string;
  failure_reason?: string;
  quota_deferred?: boolean;
  deferred_until?: number;
  verifier?: Record<string, unknown>;
}

export interface TaskDependency {
  task_id: string;
  depends_on: string;
  condition?: string;
}

export interface TaskGraph {
  tasks: Task[];
  dependencies: TaskDependency[];
  next_after?: string;
  truncated?: boolean;
}

export interface ArtifactVersion {
  version: number;
  task_version: number;
  hash: string;
  evidence: string;
  usage: number;
  submitted_by?: string;
  source: string;
  created_at: number;
  content_stored: boolean;
  content_size: number;
}

export interface ReviewRecord {
  artifact_version: number;
  task_version: number;
  artifact_hash: string;
  reviewer_id?: string;
  approved: boolean;
  reason: string;
  source: string;
  created_at: number;
}

export interface RevisionRecord {
  task_version: number;
  artifact_version: number;
  requested_by: string;
  reason: string;
  created_at: number;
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

export interface Deliverables {
  artifacts: ArtifactVersion[];
  reviews: ReviewRecord[];
  revisions: RevisionRecord[];
  verifications: VerificationRecord[];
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
  trust: string;
  created_at: number;
  started_at: number;
  finished_at?: number;
}

export interface TerminationFactsSummary {
  hasUnconfirmedTermination: boolean;
  unconfirmedExecutionIds: string[];
  activeExecutionIds: string[];
  isExecutionBlocking: boolean;
}

export interface Execution {
  id: string;
  workspace_id: string;
  project_id: string;
  task_id: string;
  adapter_id: string;
  state: string;
  termination_unconfirmed?: boolean;
  exit_code: number;
  output: string;
  output_truncated: boolean;
  duration_ms: number;
  error?: string;
  error_class?: string;
  retry_after?: number;
  usage?: Record<string, unknown>;
  requested_by: string;
  created_at: number;
  started_at: number;
  finished_at?: number;
}

export interface ExecutionPage {
  executions: Execution[];
  next_after?: string;
  truncated?: boolean;
}

export interface AgentIdentity {
  id: string;
  workspace_id: string;
  name: string;
  active: boolean;
  created_at: number;
  active_adapter_id?: string;
  allowed_adapters?: string[];
  runtime_version?: number;
  runtime_updated_at?: number;
  role_id?: string;
  role_version?: number;
}

export const COLLABORATION_MESSAGE_TYPES = [
  "message.send",
  "request.help",
  "request.tool",
  "proposal.replan",
  "observation",
  "evidence.submit",
  "approval.request",
] as const;

export type CollaborationMessageType = (typeof COLLABORATION_MESSAGE_TYPES)[number];

const COLLABORATION_MESSAGE_TYPE_SET = new Set<string>(COLLABORATION_MESSAGE_TYPES);

export interface MessageActor {
  type: string;
  id: string;
}

export interface CollaborationMessage {
  sequence: number;
  message_id: string;
  project_id: string;
  task_id?: string;
  message_type: CollaborationMessageType;
  protocol_version: string;
  trace_id: string;
  causation_id?: string;
  actor: MessageActor;
  text?: string;
  payload?: Record<string, unknown>;
  created_at: number;
  redacted_at?: number;
  redacted_by?: string;
  redaction_reason?: string;
}

export interface SendMessageInput {
  message_type?: CollaborationMessageType;
  task_id?: string;
  trace_id?: string;
  causation_id?: string;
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

export interface MarkMessagesReadInput {
  task_id?: string;
  cursor: number;
  version: number;
}

export interface TaskFactModel {
  project_id: string;
  task_id: string;
  task_state: string;
  task_version: number;
  generated_at: number;
  side_effects: false;
  truncated?: boolean;
  agent_claims: {
    trust: "untrusted_agent_claim";
    artifact_claims: Array<Record<string, unknown>>;
    message_claims: Array<Record<string, unknown>>;
    truncated?: boolean;
  };
  harness_events: {
    trust: "platform_harness_event";
    events: ProjectEvent[];
    executions: HarnessExecutionFact[];
    truncated?: boolean;
  };
  objective_evidence: {
    trust: "verified_objective_evidence";
    verified_artifacts: Array<Record<string, unknown>>;
    verifications: VerificationRecord[];
    reviews: ReviewRecord[];
    truncated?: boolean;
  };
}

/** Summarizes running and unconfirmed-termination executions from a task's platform-event fact tier. */
export function summarizeTerminationFacts(facts: TaskFactModel): TerminationFactsSummary {
  const executions = Array.isArray(facts?.harness_events?.executions)
    ? facts.harness_events.executions
    : [];
  const unconfirmedExecutionIds: string[] = [];
  const activeExecutionIds: string[] = [];
  for (const ex of executions) {
    if (Boolean(ex?.termination_unconfirmed)) {
      unconfirmedExecutionIds.push(ex.id);
    }
    if (ex?.state === "running") {
      activeExecutionIds.push(ex.id);
    }
  }
  const hasUnconfirmedTermination = unconfirmedExecutionIds.length > 0;
  return {
    hasUnconfirmedTermination,
    unconfirmedExecutionIds,
    activeExecutionIds,
    isExecutionBlocking: hasUnconfirmedTermination || activeExecutionIds.length > 0,
  };
}

export interface IDEArtifactRef {
  task_id: string;
  version: number;
  hash: string;
  size: number;
  content_type: string;
  created_at: number;
}

export interface IDEWorkspaceView {
  protocol_version: string;
  workspace_id: string;
  project: Project;
  task_id?: string;
  graph: Record<string, unknown>;
  scoped_artifacts: IDEArtifactRef[];
  transcripts: Array<Record<string, unknown>>;
  adapters: Array<Record<string, unknown>>;
  executions: Array<Record<string, unknown>>;
  harness_handoffs: Array<Record<string, unknown>>;
  side_effects: false;
}

export interface VerifyTaskInput {
  version: number;
  artifact_version: number;
  artifact_hash: string;
}

export interface ReviewTaskInput {
  version: number;
  artifact_version: number;
  artifact_hash: string;
  approve: boolean;
  reason: string;
}

export interface TakeControlInput {
  version: number;
  reason: string;
}

export interface ReleaseControlInput {
  version: number;
  lease_id: string;
  reason: string;
}

export interface ReassignTaskInput {
  version: number;
  target_actor: string;
  reason: string;
}

export interface RequestRevisionInput {
  version: number;
  reason: string;
}

export interface HarnessHandoffInput {
  version: number;
  target_actor: string;
  target_adapter_id: string;
  reason: string;
  control_lease_id?: string;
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
  prior_state: string;
  reason: string;
  control_lease_cleared: boolean;
  checkpoint: Record<string, unknown>;
  task?: Task;
  task_version: number;
  created_by: string;
  created_at: number;
}

export interface SurfaceClientConfig {
  baseUrl: string;
  authMode?: SurfaceAuthMode;
  token?: string;
  credentialRef?: string;
  sessionCookieRef?: string;
  secretStore?: SecretStorageBridge;
  organizationId?: string;
  origin?: string;
  workspaceId: string;
  deviceId: string;
  platform: Exclude<DevicePlatform, "web">;
  allowInsecureHttp?: boolean;
  fetchImpl?: typeof fetch;
  webSocketFactory?: WebSocketFactory;
}

export class SurfaceClientError extends Error {
  readonly status: number;
  readonly code?: string;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = "SurfaceClientError";
    this.status = status;
    this.code = code;
  }
}

const LOOPBACK_HOSTS = new Set(["localhost", "127.0.0.1", "[::1]", "::1"]);
const textEncoder = new TextEncoder();

export function normalizeBaseUrl(raw: string, allowInsecureHttp = false): string {
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (!trimmed) {
    throw new Error("baseUrl is required");
  }
  const parsed = new URL(trimmed);
  if (parsed.username || parsed.password) {
    throw new Error("baseUrl must not contain embedded credentials");
  }
  if (parsed.protocol === "https:") {
    return parsed.toString().replace(/\/+$/, "");
  }
  if (parsed.protocol === "http:" && (allowInsecureHttp || LOOPBACK_HOSTS.has(parsed.hostname))) {
    return parsed.toString().replace(/\/+$/, "");
  }
  throw new Error(`insecure baseUrl rejected for non-loopback host: ${parsed.hostname}`);
}

function normalizeOrigin(raw: string): string {
  const parsed = new URL(raw.trim());
  if (
    (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
    parsed.username ||
    parsed.password ||
    (parsed.pathname !== "" && parsed.pathname !== "/") ||
    parsed.search ||
    parsed.hash
  ) {
    throw new Error(`invalid origin: ${raw}`);
  }
  return parsed.origin;
}

export function requireNonEmptyId(value: string, field: string): string {
  const trimmed = value.trim();
  if (!trimmed || /[\s/\\?#]/.test(trimmed)) {
    throw new Error(`invalid ${field}`);
  }
  return trimmed;
}

function requirePositiveVersion(version: number, field = "version"): number {
  if (typeof version !== "number" || !Number.isSafeInteger(version) || version < 1) {
    throw new Error(`${field} must be a positive safe integer`);
  }
  return version;
}

function requireNonNegativeVersion(version: number, field = "version"): number {
  if (typeof version !== "number" || !Number.isSafeInteger(version) || version < 0) {
    throw new Error(`${field} must be a non-negative safe integer`);
  }
  return version;
}

function requireIdempotencyKey(key: string): string {
  const trimmed = key.trim();
  if (!trimmed) {
    throw new Error("idempotencyKey is required");
  }
  return trimmed;
}

function validateTaskFactModel(value: unknown, projectId: string, taskId: string): TaskFactModel {
  if (value === null || typeof value !== "object" || Array.isArray(value)) {
    throw new SurfaceClientError("invalid task facts response", 200, "invalid_response");
  }
  const model = value as Record<string, unknown>;
  const agentClaims = model.agent_claims as Record<string, unknown> | undefined;
  const harnessEvents = model.harness_events as Record<string, unknown> | undefined;
  const objectiveEvidence = model.objective_evidence as Record<string, unknown> | undefined;
  if (
    model.side_effects !== false ||
    model.project_id !== projectId ||
    model.task_id !== taskId ||
    agentClaims?.trust !== "untrusted_agent_claim" ||
    harnessEvents?.trust !== "platform_harness_event" ||
    objectiveEvidence?.trust !== "verified_objective_evidence"
  ) {
    throw new SurfaceClientError("task facts response violated three-tier trust invariants", 200, "invalid_response");
  }
  return value as TaskFactModel;
}

/**
 * Shared thin client for native desktop and mobile shells.
 * All governance, state transitions, and authorization remain server-side in /v1/.
 */
export class SurfaceClient {
  readonly baseUrl: string;
  readonly workspaceId: string;
  readonly deviceId: string;
  readonly platform: Exclude<DevicePlatform, "web">;
  readonly authMode: SurfaceAuthMode;
  readonly organizationId?: string;
  readonly #origin?: string;
  readonly #token?: string;
  readonly #credentialRef?: string;
  readonly #sessionCookieRef?: string;
  readonly #secretStore?: SecretStorageBridge;
  readonly #fetch: typeof fetch;
  readonly #webSocketFactory?: WebSocketFactory;

  constructor(config: SurfaceClientConfig) {
    this.baseUrl = normalizeBaseUrl(config.baseUrl, Boolean(config.allowInsecureHttp));
    this.workspaceId = requireNonEmptyId(config.workspaceId, "workspaceId");
    this.deviceId = requireNonEmptyId(config.deviceId, "deviceId");
    if (config.platform !== "desktop" && config.platform !== "mobile") {
      throw new Error(`unsupported native shell platform: ${String(config.platform)}`);
    }
    this.platform = config.platform;

    const authMode = config.authMode ?? "bearer";
    if (authMode !== "bearer" && authMode !== "session") {
      throw new Error(`unsupported authMode: ${String(authMode)}`);
    }
    this.authMode = authMode;

    if (config.organizationId !== undefined) {
      this.organizationId = requireNonEmptyId(config.organizationId, "organizationId");
    }

    this.#secretStore = config.secretStore;

    if (authMode === "bearer") {
      if (config.sessionCookieRef !== undefined) {
        throw new Error("sessionCookieRef is only valid in session authMode");
      }
      const hasToken = config.token !== undefined;
      const hasRef = config.credentialRef !== undefined;
      if (hasToken && hasRef) {
        throw new Error("provide either token or credentialRef, not both");
      }
      if (hasRef) {
        if (!config.secretStore) {
          throw new Error("secretStore is required when credentialRef is set");
        }
        this.#credentialRef = requireSecretRef(config.credentialRef!);
      } else {
        const token = (config.token ?? "").trim();
        if (!token) {
          throw new Error("token is required");
        }
        this.#token = token;
      }
      if (config.origin !== undefined) {
        this.#origin = normalizeOrigin(config.origin);
      }
    } else {
      if (config.token !== undefined || config.credentialRef !== undefined) {
        throw new Error("token and credentialRef are not allowed in session authMode");
      }
      if (config.sessionCookieRef !== undefined) {
        if (!config.secretStore) {
          throw new Error("secretStore is required when sessionCookieRef is set");
        }
        this.#sessionCookieRef = requireSecretRef(config.sessionCookieRef);
      }
      this.#origin = config.origin !== undefined
        ? normalizeOrigin(config.origin)
        : new URL(this.baseUrl).origin;
    }

    this.#fetch = config.fetchImpl ?? globalThis.fetch;
    if (typeof this.#fetch !== "function") {
      throw new Error("fetch implementation is required");
    }
    this.#webSocketFactory = config.webSocketFactory;
  }

  /** Returns sanitized connection metadata; never exposes credentials or cookies. */
  describe(): {
    baseUrl: string;
    workspaceId: string;
    deviceId: string;
    platform: string;
    authMode: SurfaceAuthMode;
    organizationId?: string;
    credentialRef?: string;
    sessionCookieRef?: string;
    tokenConfigured: true;
  } {
    return {
      baseUrl: this.baseUrl,
      workspaceId: this.workspaceId,
      deviceId: this.deviceId,
      platform: this.platform,
      authMode: this.authMode,
      ...(this.organizationId !== undefined ? { organizationId: this.organizationId } : {}),
      ...(this.#credentialRef !== undefined ? { credentialRef: this.#credentialRef } : {}),
      ...(this.#sessionCookieRef !== undefined ? { sessionCookieRef: this.#sessionCookieRef } : {}),
      tokenConfigured: true,
    };
  }

  async rotateStoredSecret(newSecret: string): Promise<void> {
    const ref = this.#activeSecretRef();
    if (!this.#secretStore || typeof this.#secretStore.setSecret !== "function") {
      throw new Error("secretStore with setSecret is required to rotate stored secret");
    }
    const trimmed = newSecret.trim();
    if (!trimmed) {
      throw new Error("newSecret must be non-empty");
    }
    await this.#secretStore.setSecret(ref, trimmed);
  }

  async clearStoredSecret(): Promise<void> {
    const ref = this.#activeSecretRef();
    if (!this.#secretStore || typeof this.#secretStore.deleteSecret !== "function") {
      throw new Error("secretStore with deleteSecret is required to clear stored secret");
    }
    await this.#secretStore.deleteSecret(ref);
  }

  // --- Identity, catalog & notification reads ---

  getMe(): Promise<MeIdentity> {
    return this.#request<MeIdentity>("GET", "/v1/me");
  }

  listOrganizations(): Promise<Organization[]> {
    return this.#request<Organization[]>("GET", "/v1/organizations");
  }

  listWorkspaces(): Promise<Workspace[]> {
    return this.#request<Workspace[]>("GET", "/v1/workspaces");
  }

  listProjects(): Promise<Project[]> {
    return this.#request<Project[]>("GET", "/v1/projects");
  }

  listWorkspaceAgents(workspaceId = this.workspaceId): Promise<AgentIdentity[]> {
    const wid = requireNonEmptyId(workspaceId, "workspaceId");
    return this.#request<AgentIdentity[]>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(wid)}/agents`,
    );
  }

  listNotifications(options?: { after?: string; limit?: number }): Promise<WorkspaceNotifications> {
    const params = new URLSearchParams();
    if (options?.after !== undefined) {
      params.set("after", requireNonEmptyId(options.after, "after"));
    }
    if (options?.limit !== undefined) {
      params.set("limit", String(options.limit));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<WorkspaceNotifications>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/notifications${query}`,
    );
  }

  getNotificationPreference(projectId: string): Promise<NotificationPreference> {
    const pid = requireNonEmptyId(projectId, "projectId");
    return this.#request<NotificationPreference>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/notification-preference`,
    );
  }

  updateNotificationPreference(
    projectId: string,
    input: { mode: NotificationMode; version: number },
    idempotencyKey: string,
  ): Promise<NotificationPreference> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<NotificationPreference>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/notification-preference`,
      { mode: input.mode, version: requireNonNegativeVersion(input.version) },
      { "Idempotency-Key": key },
    );
  }

  // --- Device registration & pointer delivery ---

  async registerDevice(label: string, idempotencyKey?: string): Promise<Device> {
    const cleanLabel = label.trim();
    if (!cleanLabel) {
      throw new Error("device label is required");
    }
    const key =
      idempotencyKey !== undefined
        ? requireIdempotencyKey(idempotencyKey)
        : `device-reg-${globalThis.crypto.randomUUID()}`;
    return this.#request<Device>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices`,
      { id: this.deviceId, label: cleanLabel, platform: this.platform },
      { "Idempotency-Key": key },
    );
  }

  async listDevices(): Promise<DeviceList> {
    return this.#request<DeviceList>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices`,
    );
  }

  async revokeDevice(targetDeviceId = this.deviceId, idempotencyKey?: string): Promise<Device> {
    const id = requireNonEmptyId(targetDeviceId, "deviceId");
    const key =
      idempotencyKey !== undefined
        ? requireIdempotencyKey(idempotencyKey)
        : `device-rev-${globalThis.crypto.randomUUID()}`;
    return this.#request<Device>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(id)}/revoke`,
      {},
      { "Idempotency-Key": key },
    );
  }

  async pollDeliveries(limit?: number): Promise<DeviceDeliveries> {
    const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : "";
    return this.#request<DeviceDeliveries>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(this.deviceId)}/deliveries${query}`,
    );
  }

  async ackDeliveries(ids: string[], idempotencyKey: string): Promise<DeliveryAck> {
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<DeliveryAck>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(this.deviceId)}/deliveries/ack`,
      { ids },
      { "Idempotency-Key": key },
    );
  }

  async fetchAttention(projectId: string, limit?: number): Promise<Attention> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : "";
    return this.#request<Attention>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/attention${query}`,
    );
  }

  // --- Task reads ---

  getTaskGraph(projectId: string, options?: { after?: string; limit?: number }): Promise<TaskGraph> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const params = new URLSearchParams();
    if (options?.after !== undefined) {
      params.set("after", requireNonEmptyId(options.after, "after"));
    }
    if (options?.limit !== undefined) {
      params.set("limit", String(options.limit));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<TaskGraph>("GET", `/v1/projects/${encodeURIComponent(pid)}/graph${query}`);
  }

  getTask(projectId: string, taskId: string): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    return this.#request<Task>("GET", `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}`);
  }

  getTaskDeliverables(projectId: string, taskId: string): Promise<Deliverables> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    return this.#request<Deliverables>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/deliverables`,
    );
  }

  async getTaskFacts(projectId: string, taskId: string): Promise<TaskFactModel> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const data = await this.#request<unknown>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/facts`,
    );
    return validateTaskFactModel(data, pid, tid);
  }

  async getIDEWorkspace(projectId: string, taskId?: string): Promise<IDEWorkspaceView> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const params = new URLSearchParams();
    if (taskId !== undefined) {
      params.set("task", requireNonEmptyId(taskId, "taskId"));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    const data = await this.#request<unknown>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/ide-workspace${query}`,
    );
    if (!data || typeof data !== "object" || Array.isArray(data)) {
      throw new SurfaceClientError("invalid ide-workspace response", 502, "invalid_ide_workspace");
    }
    const view = data as Partial<IDEWorkspaceView>;
    if (view.protocol_version !== "1.0") {
      throw new SurfaceClientError(
        `unexpected ide-workspace protocol_version: ${String(view.protocol_version)}`,
        502,
        "invalid_ide_workspace",
      );
    }
    if (view.side_effects !== false) {
      throw new SurfaceClientError(
        "ide-workspace response must declare side_effects: false",
        502,
        "invalid_ide_workspace",
      );
    }
    if (
      typeof view.workspace_id !== "string" ||
      !view.project ||
      typeof view.project !== "object" ||
      !view.graph ||
      typeof view.graph !== "object" ||
      !Array.isArray(view.scoped_artifacts) ||
      !Array.isArray(view.transcripts) ||
      !Array.isArray(view.adapters) ||
      !Array.isArray(view.executions) ||
      !Array.isArray(view.harness_handoffs)
    ) {
      throw new SurfaceClientError("incomplete ide-workspace response", 502, "invalid_ide_workspace");
    }
    return view as IDEWorkspaceView;
  }

  listEvents(projectId: string, options?: { after?: number; limit?: number }): Promise<ProjectEvent[]> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const params = new URLSearchParams();
    if (options?.after !== undefined) {
      params.set("after", String(requireNonNegativeVersion(options.after, "after")));
    }
    if (options?.limit !== undefined) {
      params.set("limit", String(options.limit));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<ProjectEvent[]>("GET", `/v1/projects/${encodeURIComponent(pid)}/events${query}`);
  }

  // --- Isolated collaboration messages & private read cursors ---

  listMessages(
    projectId: string,
    options?: { taskId?: string; after?: number; limit?: number },
  ): Promise<CollaborationMessage[]> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const params = new URLSearchParams();
    if (options?.taskId !== undefined) {
      params.set("task", requireNonEmptyId(options.taskId, "taskId"));
    }
    if (options?.after !== undefined) {
      params.set("after", String(requireNonNegativeVersion(options.after, "after")));
    }
    if (options?.limit !== undefined) {
      params.set("limit", String(options.limit));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<CollaborationMessage[]>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/messages${query}`,
    );
  }

  sendMessage(
    projectId: string,
    input: SendMessageInput,
    idempotencyKey: string,
  ): Promise<CollaborationMessage> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const key = requireIdempotencyKey(idempotencyKey);
    const messageType = input.message_type ?? "message.send";
    if (!COLLABORATION_MESSAGE_TYPE_SET.has(messageType)) {
      throw new Error(`unsupported message_type: ${String(messageType)}`);
    }
    const body: Record<string, unknown> = { message_type: messageType };
    if (input.task_id !== undefined) {
      body.task_id = requireNonEmptyId(input.task_id, "task_id");
    }
    if (input.trace_id !== undefined) {
      body.trace_id = requireNonEmptyId(input.trace_id, "trace_id");
    }
    if (input.causation_id !== undefined) {
      body.causation_id = requireNonEmptyId(input.causation_id, "causation_id");
    }
    if (messageType === "message.send") {
      if (input.payload !== undefined || typeof input.text !== "string" || !input.text.trim()) {
        throw new Error("message.send requires non-empty text and no payload");
      }
      body.text = input.text;
    } else {
      if (input.text !== undefined && input.text.trim() !== "") {
        throw new Error("structured message requires empty text and an object payload");
      }
      if (input.payload === null || typeof input.payload !== "object" || Array.isArray(input.payload)) {
        throw new Error("structured message requires a JSON object payload");
      }
      body.payload = input.payload;
    }
    return this.#request<CollaborationMessage>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/messages`,
      body,
      { "Idempotency-Key": key },
    );
  }

  getMessageReadState(projectId: string, taskId?: string): Promise<MessageReadState> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const params = new URLSearchParams();
    if (taskId !== undefined) {
      params.set("task", requireNonEmptyId(taskId, "taskId"));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<MessageReadState>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/messages/read-state${query}`,
    );
  }

  markMessagesRead(
    projectId: string,
    input: MarkMessagesReadInput,
    idempotencyKey: string,
  ): Promise<MessageReadState> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const key = requireIdempotencyKey(idempotencyKey);
    const body: Record<string, unknown> = {
      cursor: requirePositiveVersion(input.cursor, "cursor"),
      version: requireNonNegativeVersion(input.version, "version"),
    };
    if (input.task_id !== undefined) {
      body.task_id = requireNonEmptyId(input.task_id, "task_id");
    }
    return this.#request<MessageReadState>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/messages/read-state`,
      body,
      { "Idempotency-Key": key },
    );
  }

  // --- Execution inspection & cancellation (Bearer /v1/ surface only; excluded from HostRoutes) ---

  listTaskExecutions(
    projectId: string,
    taskId: string,
    options?: { after?: string; limit?: number },
  ): Promise<ExecutionPage> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const params = new URLSearchParams();
    if (options?.after !== undefined) {
      params.set("after", requireNonEmptyId(options.after, "after"));
    }
    if (options?.limit !== undefined) {
      params.set("limit", String(options.limit));
    }
    const query = params.size > 0 ? `?${params.toString()}` : "";
    return this.#request<ExecutionPage>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/executions${query}`,
    );
  }

  cancelTaskExecution(
    projectId: string,
    taskId: string,
    executionId: string,
    idempotencyKey: string,
  ): Promise<Execution> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const eid = requireNonEmptyId(executionId, "executionId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Execution>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/executions/${encodeURIComponent(eid)}/cancel`,
      {},
      { "Idempotency-Key": key },
    );
  }

  // --- Governed 1-to-1 human commands (no local orchestration or shortcuts) ---

  verifyTask(
    projectId: string,
    taskId: string,
    input: VerifyTaskInput,
    idempotencyKey: string,
  ): Promise<VerificationRecord> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<VerificationRecord>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/verify`,
      {
        version: requirePositiveVersion(input.version),
        artifact_version: requirePositiveVersion(input.artifact_version, "artifact_version"),
        artifact_hash: input.artifact_hash,
      },
      { "Idempotency-Key": key },
    );
  }

  reviewTask(
    projectId: string,
    taskId: string,
    input: ReviewTaskInput,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/review`,
      {
        version: requirePositiveVersion(input.version),
        artifact_version: requirePositiveVersion(input.artifact_version, "artifact_version"),
        artifact_hash: input.artifact_hash,
        approve: Boolean(input.approve),
        reason: input.reason,
      },
      { "Idempotency-Key": key },
    );
  }

  takeControl(
    projectId: string,
    taskId: string,
    input: TakeControlInput,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/control`,
      {
        version: requirePositiveVersion(input.version),
        reason: input.reason,
      },
      { "Idempotency-Key": key },
    );
  }

  releaseControl(
    projectId: string,
    taskId: string,
    input: ReleaseControlInput,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    const leaseId = input.lease_id.trim();
    if (!leaseId) {
      throw new Error("lease_id is required");
    }
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/control/release`,
      {
        version: requirePositiveVersion(input.version),
        lease_id: leaseId,
        reason: input.reason,
      },
      { "Idempotency-Key": key },
    );
  }

  requestCancelTask(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/cancel-request`,
      { version: requirePositiveVersion(version) },
      { "Idempotency-Key": key },
    );
  }

  forceCancelTask(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/cancel`,
      { version: requirePositiveVersion(version) },
      { "Idempotency-Key": key },
    );
  }

  increaseTaskBudget(
    projectId: string,
    taskId: string,
    version: number,
    delta: number,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/increase-budget`,
      { version: requirePositiveVersion(version), delta: requirePositiveVersion(delta, "delta") },
      { "Idempotency-Key": key },
    );
  }

  retryTask(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/retry`,
      { version: requirePositiveVersion(version) },
      { "Idempotency-Key": key },
    );
  }

  reassignTask(
    projectId: string,
    taskId: string,
    input: ReassignTaskInput,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    const targetActor = requireNonEmptyId(input.target_actor, "target_actor");
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/reassign`,
      {
        version: requirePositiveVersion(input.version),
        target_actor: targetActor,
        reason: input.reason,
      },
      { "Idempotency-Key": key },
    );
  }

  requestRevision(
    projectId: string,
    taskId: string,
    input: RequestRevisionInput,
    idempotencyKey: string,
  ): Promise<Task> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    if (typeof input.reason !== "string" || !input.reason.trim()) {
      throw new Error("reason is required");
    }
    return this.#request<Task>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/revision`,
      {
        version: requirePositiveVersion(input.version),
        reason: input.reason,
      },
      { "Idempotency-Key": key },
    );
  }

  handoffTaskExecution(
    projectId: string,
    taskId: string,
    input: HarnessHandoffInput,
    idempotencyKey: string,
  ): Promise<HarnessHandoffRecord> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    const key = requireIdempotencyKey(idempotencyKey);
    const raw = input as unknown as Record<string, unknown>;
    if (
      (raw.context_text !== undefined && raw.context_text !== "") ||
      (Array.isArray(raw.file_snapshot) && raw.file_snapshot.length > 0) ||
      Boolean(raw.agent_claim_in_objective)
    ) {
      throw new Error("harness-handoff rejects context_text, file_snapshot, and agent_claim_in_objective");
    }
    if (typeof input.reason !== "string" || !input.reason.trim()) {
      throw new Error("reason is required");
    }
    const body: Record<string, unknown> = {
      version: requirePositiveVersion(input.version),
      target_actor: requireNonEmptyId(input.target_actor, "target_actor"),
      target_adapter_id: requireNonEmptyId(input.target_adapter_id, "target_adapter_id"),
      reason: input.reason,
    };
    if (input.control_lease_id !== undefined && input.control_lease_id !== "") {
      body.control_lease_id = requireNonEmptyId(input.control_lease_id, "control_lease_id");
    }
    return this.#request<HarnessHandoffRecord>(
      "POST",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/harness-handoff`,
      body,
      { "Idempotency-Key": key },
    );
  }

  listHarnessHandoffs(projectId: string, taskId: string): Promise<HarnessHandoffRecord[]> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const tid = requireNonEmptyId(taskId, "taskId");
    return this.#request<HarnessHandoffRecord[]>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/tasks/${encodeURIComponent(tid)}/harness-handoffs`,
    );
  }

  // --- Read-only WebSocket event stream ---

  buildStreamUrl(projectId: string, after?: number, options?: { taskId?: string }): string {
    const pid = requireNonEmptyId(projectId, "projectId");
    const url = new URL(this.baseUrl);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    url.pathname = `${url.pathname.replace(/\/+$/, "")}/v1/projects/${encodeURIComponent(pid)}/stream`;
    if (this.authMode === "session" && this.organizationId !== undefined) {
      url.searchParams.set("organization", this.organizationId);
    }
    if (after !== undefined) {
      url.searchParams.set("after", String(requireNonNegativeVersion(after, "after")));
    }
    if (options?.taskId !== undefined) {
      url.searchParams.set("task", requireNonEmptyId(options.taskId, "taskId"));
    }
    return url.toString();
  }

  connectEventStream(
    projectId: string,
    handlers: EventStreamHandlers,
    options?: ConnectEventStreamOptions,
  ): EventStreamSubscription {
    const pid = requireNonEmptyId(projectId, "projectId");
    return connectProjectEventStream({
      projectId: pid,
      resolveConnection: async (cursor, taskId) => {
        const headers: Record<string, string> = {};
        if (this.authMode === "bearer") {
          const secret = await this.#resolveBearerToken();
          headers.Authorization = `Bearer ${secret}`;
          if (this.organizationId !== undefined) {
            headers[ORGANIZATION_HEADER] = this.organizationId;
          }
        } else {
          if (this.#origin !== undefined) {
            headers.Origin = this.#origin;
          }
          if (this.#sessionCookieRef !== undefined) {
            const cookie = await this.#resolveSecret(this.#sessionCookieRef, "session cookie");
            headers.Cookie = cookie;
          }
        }
        return {
          url: this.buildStreamUrl(pid, cursor, taskId !== undefined ? { taskId } : undefined),
          headers,
        };
      },
      handlers,
      options: {
        ...options,
        webSocketFactory: options?.webSocketFactory ?? this.#webSocketFactory,
      },
    });
  }

  #activeSecretRef(): string {
    const ref = this.authMode === "bearer" ? this.#credentialRef : this.#sessionCookieRef;
    if (!ref) {
      throw new Error("no secret reference configured");
    }
    return ref;
  }

  async #resolveSecret(ref: string, label: string): Promise<string> {
    if (!this.#secretStore) {
      throw new Error(`secretStore is required to resolve ${label}`);
    }
    const raw = await this.#secretStore.getSecret(ref);
    const trimmed = typeof raw === "string" ? raw.trim() : "";
    if (!trimmed) {
      throw new Error(`missing ${label} in secret store`);
    }
    return trimmed;
  }

  async #resolveBearerToken(): Promise<string> {
    if (this.#credentialRef !== undefined) {
      return this.#resolveSecret(this.#credentialRef, "bearer token");
    }
    return this.#token!;
  }

  async #request<T>(
    method: "GET" | "POST",
    path: string,
    body?: unknown,
    extraHeaders?: Record<string, string>,
  ): Promise<T> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      ...extraHeaders,
    };
    const init: RequestInit = { method, headers };

    if (this.authMode === "bearer") {
      const secret = await this.#resolveBearerToken();
      headers.Authorization = `Bearer ${secret}`;
      if (this.organizationId !== undefined) {
        headers[ORGANIZATION_HEADER] = this.organizationId;
      }
    } else {
      if (this.organizationId !== undefined) {
        headers[ORGANIZATION_HEADER] = this.organizationId;
      }
      if (method === "POST" && this.#origin !== undefined) {
        headers.Origin = this.#origin;
      }
      if (this.#sessionCookieRef !== undefined) {
        headers.Cookie = await this.#resolveSecret(this.#sessionCookieRef, "session cookie");
      } else {
        init.credentials = "include";
      }
    }

    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }

    const res = await this.#fetch(`${this.baseUrl}${path}`, init);
    const text = await res.text();
    if (textEncoder.encode(text).byteLength > MAX_RESPONSE_BYTES) {
      throw new SurfaceClientError("response exceeds 4 MiB limit", res.status, "response_too_large");
    }
    let parsed: unknown;
    if (text) {
      try {
        parsed = JSON.parse(text);
      } catch {
        parsed = undefined;
      }
    }
    if (!res.ok) {
      const code =
        parsed && typeof parsed === "object" && "error" in parsed && typeof (parsed as { error?: unknown }).error === "string"
          ? (parsed as { error: string }).error
          : undefined;
      throw new SurfaceClientError(`HTTP ${res.status} on ${method} ${path}`, res.status, code);
    }
    return parsed as T;
  }
}

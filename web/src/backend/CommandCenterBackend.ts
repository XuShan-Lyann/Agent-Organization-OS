// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {AccessToken, AccessTokenRotationBody, AccessTokenScope, AgentIdentity, AgentRole, AgentRoleBinding, AgentRuntimeBinding, ArtifactContent, Attention, AttentionKind, Budget, CreatedAccessToken, CreatedWebhook, Deliverables, DependencyCondition, DependencyGate, Device, DeviceDeliveries, DeviceList, DeliveryAck, EventBatch, Graph, HostCapabilities, HostIdentity, LifecycleState, MCPCall, MCPCallFilter, MessageReadState, MessageRetentionPolicy, NewAgentRole, NewProjectMessage, NewWebhook, NotificationMode, NotificationPreference, Organization, Project, ProjectEvent, ProjectMessage, ProjectSnapshot, RedactionReason, RegisterDevice, Replay, ReplayRequest, RetentionCandidates, RoleIOContract, Subscription, Task, TaskFactModel, TaskState, UpdateAgentRole, VerificationRecord, VerifierSpec, Webhook, WebhookAction, WebhookAuthMode, TraceExport, MetricExport, WebhookDelivery, Workspace, WorkspaceNotifications} from "@/lib/command-center";

// This fixed same-origin host prefix cannot be changed to an external host by
import type {ConflictDiagnosticReport, EvidenceDiagnosticReport, HarnessHandoffInput, HarnessHandoffRecord, IDEWorkspaceView, KnowledgeEntry, KnowledgeEntryVersion, NewKnowledgeDraft, NewOrgProposal, NewTeam, NewTenantPolicy, Objection, OrgProposal, ProjectCapabilityReport, ProjectConflictDiagnosticRequest, RecoveryCompareRequest, RecoveryEvidencePoint, RecoveryEvidenceReport, RoleTemplateBundle, RoleTemplateImportResult, SetTeamAssignmentInput, TaskContextNote, TaskEvidenceDiagnosticRequest, Team, TeamAssignment, TeamMatrix, TenantPolicy, UpdateTeam} from "@/lib/command-center";
// a project, task, or API response. The host feature is opt-in.
const prefix = "/api/command-center/v1";

export class CommandCenterError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string) {
    super(code);
    this.name = "CommandCenterError";
    this.status = status;
    this.code = code;
  }
}

const pathPart = (value: string) => {
  if (typeof value !== "string" || !/^[a-zA-Z0-9._-]{1,100}$/.test(value) || value === "." || value === "..") {
    throw new CommandCenterError(200, "invalid_response");
  }
  return encodeURIComponent(value);
};

async function request<T>(path: string, organization?: string, signal?: AbortSignal, body?: unknown, idempotencyKey?: string): Promise<T> {
  const headers: Record<string, string> = {Accept: "application/json"};
  if (organization) {pathPart(organization); headers["X-Command-Center-Organization"] = organization;}
  if (body !== undefined) {headers["Content-Type"] = "application/json";}
  if (idempotencyKey) {headers["Idempotency-Key"] = idempotencyKey;}
  const response = await fetch(prefix + path, {
    method: body === undefined ? "GET" : "POST",
    credentials: "same-origin",
    mode: "same-origin",
    redirect: "error",
    headers,
    signal,
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: "no-store",
  });
  // The old app may return its HTML fallback page for an unmounted route.
  // Never interpret that response, or a failed request, as demo data.
  if (!response.headers.get("content-type")?.includes("application/json")) {
    throw new CommandCenterError(response.status, "not_mounted");
  }
  const data = await response.json();
  if (!response.ok || (data && typeof data.error === "string")) {
    throw new CommandCenterError(response.status, data?.error || "request_failed");
  }
  if (data?.status === "error") {
    throw new CommandCenterError(response.status, "host_denied");
  }
  return data as T;
}

function checkedArray<T>(value: T[]): T[] {
  if (!Array.isArray(value)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

const validEventStates = new Set<TaskState>(["draft", "blocked", "ready", "claimed", "running", "awaiting_review", "completed", "rejected", "failed_retryable", "failed_terminal", "cancel_requested", "handoff", "cancelled"]);
const lifecycleStates = new Set<LifecycleState>(["active", "paused", "archived", "cancelled"]);
export type LifecycleAction = "pause" | "resume" | "archive" | "cancel";
const lifecycleActions = new Set<LifecycleAction>(["pause", "resume", "archive", "cancel"]);
const lifecycleExpectedState: Record<LifecycleAction, LifecycleState> = {
  pause: "paused",
  resume: "active",
  archive: "archived",
  cancel: "cancelled",
};

function isValidIdentifier(value: unknown): value is string {
  return typeof value === "string" && /^[a-zA-Z0-9._-]{1,100}$/.test(value) && value !== "." && value !== "..";
}

function checkedEvents(value: ProjectEvent[], project: string): ProjectEvent[] {
  const result = checkedArray(value);
  if (result.some((event) => {
    if (!event || event.project_id !== project || event.protocol_version !== "1.0" ||
      !Number.isSafeInteger(event.sequence) || event.sequence <= 0 ||
      typeof event.event_id !== "string" || !event.event_id ||
      typeof event.trace_id !== "string" || !event.trace_id || event.trace_id.length > 200 ||
      typeof event.actor !== "string" || !event.actor || event.actor.length > 200 ||
      typeof event.type !== "string" || !/^[a-z0-9_.-]{1,100}$/.test(event.type) ||
      !Number.isSafeInteger(event.created_at) || event.created_at <= 0) {
      return true;
    }
    if (event.task_id !== undefined && !isValidIdentifier(event.task_id)) {return true;}
    if (event.task_version !== undefined && (!Number.isSafeInteger(event.task_version) || event.task_version < 0)) {return true;}
    if (event.state !== undefined && (event.state as string) !== "" && !validEventStates.has(event.state)) {return true;}
    return false;
  })) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

function checkedSubscription(value: Subscription, project: string): Subscription {
  if (!value || value.project_id !== project || !Number.isSafeInteger(value.cursor) || value.cursor < 0 || !Number.isSafeInteger(value.delivered_through) || value.delivered_through < value.cursor || !Number.isSafeInteger(value.version) || value.version <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  return value;
}

export async function me(organization?: string, signal?: AbortSignal): Promise<HostIdentity> {
  const result = await request<HostIdentity>("/me", organization, signal);
  if (!result || typeof result.actor_id !== "string" || !result.actor_id || typeof result.organization_id !== "string" || !result.organization_id) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function capabilities(signal?: AbortSignal): Promise<HostCapabilities> {
  const result = await request<HostCapabilities>("/capabilities", undefined, signal);
  if (!result || typeof result.secret_store !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function organizations(signal?: AbortSignal) {
  return checkedArray(await request<Organization[]>("/organizations", undefined, signal));
}

export async function createPersonalOrganization(name: string, key: string) {
  const result = await request<Organization>("/organizations", undefined, undefined, {name}, key);
  if (!result || typeof result.name !== "string") {throw new CommandCenterError(200, "invalid_response");}
  pathPart(result.id);
  return result;
}

export async function workspaces(organization: string, signal?: AbortSignal) {
  return checkedArray(await request<Workspace[]>("/workspaces", organization, signal));
}

export async function transitionWorkspaceLifecycle(organization: string, workspace: string, action: LifecycleAction, version: number, key: string): Promise<Workspace> {
  pathPart(workspace);
  if (!lifecycleActions.has(action) || !Number.isSafeInteger(version) || version < 1 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<Workspace>(`${workspacePath(workspace)}/${action}`, organization, undefined, {version}, key);
  if (!result || result.id !== workspace || !result.state || !lifecycleStates.has(result.state) || result.state !== lifecycleExpectedState[action] || !Number.isSafeInteger(result.version) || result.version !== version + 1) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

const notificationModes = new Set<NotificationMode>(["all", "requests", "muted"]);

function checkedNotificationPreference(value: NotificationPreference, project: string): NotificationPreference {
  if (!value || value.project_id !== project || !notificationModes.has(value.mode) || !Number.isSafeInteger(value.version) || value.version < 0 || !Number.isSafeInteger(value.updated_at) || (value.version === 0 ? value.updated_at !== 0 || value.mode !== "all" : value.updated_at <= 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.project_id);
  return value;
}

export async function workspaceNotifications(organization: string, workspace: string, after = "", signal?: AbortSignal): Promise<WorkspaceNotifications> {
  const cursor = after ? `&after=${pathPart(after)}` : "";
  const result = await request<WorkspaceNotifications>(`${workspacePath(workspace)}/notifications?limit=50${cursor}`, organization, signal);
  if (!result || result.workspace_id !== workspace || !Array.isArray(result.items) || result.items.length > 50) {throw new CommandCenterError(200, "invalid_response");}
  // The server uses SQLite's binary ordering for validated ASCII project IDs.
  let previous = after;
  for (const item of result.items) {
    checkedNotificationPreference(item, item?.project_id);
    if (item.project_id <= previous || typeof item.project_name !== "string" || !item.project_name.trim() || !Number.isSafeInteger(item.unread_count) || item.unread_count < 0 || !Number.isSafeInteger(item.notification_count) || item.notification_count < 0 || item.notification_count > item.unread_count || (item.mode === "muted" && item.notification_count !== 0)) {
      throw new CommandCenterError(200, "invalid_response");
    }
    previous = item.project_id;
  }
  if (result.next_after !== undefined && (result.items.length !== 50 || result.next_after !== previous)) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function notificationPreference(organization: string, project: string, signal?: AbortSignal) {
  return checkedNotificationPreference(await request<NotificationPreference>(`${projectPath(project)}/notification-preference`, organization, signal), project);
}

export async function updateNotificationPreference(organization: string, state: NotificationPreference, mode: NotificationMode, key: string) {
  checkedNotificationPreference(state, state?.project_id);
  if (!notificationModes.has(mode) || !key) {throw new CommandCenterError(200, "invalid_response");}
  const result = checkedNotificationPreference(await request<NotificationPreference>(`${projectPath(state.project_id)}/notification-preference`, organization, undefined, {mode, version: state.version}, key), state.project_id);
  if (result.mode !== mode || result.version !== state.version + (state.mode === mode ? 0 : 1)) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function createWorkspace(organization: string, id: string, name: string, key: string) {
  pathPart(id);
  const result = await request<Workspace>("/workspaces", organization, undefined, {id, name}, key);
  if (!result || result.id !== id) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

const accessTokenScopes = new Set<AccessTokenScope>(["read", "task.create", "message.send"]);

function checkedAccessToken(value: AccessToken, workspace: string): AccessToken {
  if (!value || typeof value.id !== "string" || !value.id || value.workspace_id !== workspace || typeof value.actor_id !== "string" || !value.actor_id || typeof value.name !== "string" || !value.name || typeof value.hint !== "string" || !Array.isArray(value.scopes) || value.scopes.length === 0 || value.scopes.some((scope) => !accessTokenScopes.has(scope)) || !Number.isSafeInteger(value.created_at) || value.created_at <= 0 || !Number.isSafeInteger(value.expires_at) || value.expires_at <= value.created_at) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.revoked_at !== undefined && (!Number.isSafeInteger(value.revoked_at) || value.revoked_at <= 0)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.last_used_at !== undefined && (!Number.isSafeInteger(value.last_used_at) || value.last_used_at <= 0)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.grace_until !== undefined && (!Number.isSafeInteger(value.grace_until) || value.grace_until < 0)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.expires_in_days !== undefined && (!Number.isSafeInteger(value.expires_in_days) || value.expires_in_days < 0)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.expiring_soon !== undefined && typeof value.expiring_soon !== "boolean") {throw new CommandCenterError(200, "invalid_response");}
  return value;
}

// Personal access tokens are self-service: a member can create and revoke only
// their own credentials; an owner can list and revoke every token in the
// workspace. The plaintext secret is returned once and never stored.
export async function accessTokens(organization: string, workspace: string, signal?: AbortSignal) {
  return checkedArray(await request<AccessToken[]>(`${workspacePath(workspace)}/tokens`, organization, signal)).map((token) => checkedAccessToken(token, workspace));
}

export async function createAccessToken(organization: string, workspace: string, name: string, scopes: AccessTokenScope[], expiresInDays: number, key: string) {
  pathPart(workspace);
  if (typeof name !== "string" || name.trim().length === 0 || name.length > 100 || !Array.isArray(scopes) || scopes.length === 0 || scopes.some((scope) => !accessTokenScopes.has(scope)) || !Number.isSafeInteger(expiresInDays) || expiresInDays < 1 || expiresInDays > 365) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<CreatedAccessToken>(`${workspacePath(workspace)}/tokens`, organization, undefined, {name: name.trim(), scopes, expires_in_days: expiresInDays}, key);
  return {token: checkedAccessToken(result?.token, workspace), secret: typeof result?.secret === "string" ? result.secret : ""};
}

export async function revokeAccessToken(organization: string, workspace: string, id: string, key: string) {
  pathPart(workspace); pathPart(id);
  return checkedAccessToken(await request<AccessToken>(`${workspacePath(workspace)}/tokens/${pathPart(id)}/revoke`, organization, undefined, {}, key), workspace);
}

export async function rotateAccessToken(organization: string, workspace: string, id: string, expiresInDays: number, graceSeconds: number, key: string) {
  pathPart(workspace); pathPart(id);
  if (!Number.isSafeInteger(expiresInDays) || expiresInDays < 1 || expiresInDays > 365 || !Number.isSafeInteger(graceSeconds) || graceSeconds < 0 || graceSeconds > 300) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const body: AccessTokenRotationBody = {expires_in_days: expiresInDays, grace_seconds: graceSeconds};
  const result = await request<CreatedAccessToken>(`${workspacePath(workspace)}/tokens/${pathPart(id)}/rotate`, organization, undefined, body, key);
  return {token: checkedAccessToken(result?.token, workspace), secret: typeof result?.secret === "string" ? result.secret : ""};
}

const mcpCallOutcomes = new Set<MCPCall["outcome"]>(["started", "ok", "error"]);

function checkedMCPCall(value: MCPCall, workspace: string): MCPCall {
  if (!value || typeof value.sequence !== "number" || !Number.isSafeInteger(value.sequence) || value.sequence <= 0 ||
    typeof value.token_id !== "string" || !value.token_id || value.workspace_id !== workspace ||
    typeof value.actor_id !== "string" || !value.actor_id || typeof value.tool !== "string" || !value.tool ||
    !mcpCallOutcomes.has(value.outcome) || !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.project_id !== undefined && typeof value.project_id !== "string") {throw new CommandCenterError(200, "invalid_response");}
  if (value.error_code !== undefined && typeof value.error_code !== "string") {throw new CommandCenterError(200, "invalid_response");}
  return value;
}

export async function mcpCalls(organization: string, workspace: string, filter: MCPCallFilter = {}, signal?: AbortSignal) {
  pathPart(workspace);
  const query = new URLSearchParams();
  for (const [name, value] of Object.entries(filter)) {
    if (value === undefined || value === "") {continue;}
    if (!Number.isSafeInteger(value) && typeof value !== "string") {throw new CommandCenterError(200, "invalid_response");}
    query.set(name, String(value));
  }
  const suffix = query.toString();
  return checkedArray(await request<MCPCall[]>(`${workspacePath(workspace)}/mcp-calls${suffix ? `?${suffix}` : ""}`, organization, signal)).map((call) => checkedMCPCall(call, workspace));
}

const webhookAuthModes = new Set<WebhookAuthMode>(["bearer_token", "hmac_sha256"]);
const webhookActions = new Set<WebhookAction>(["task.create", "message.send"]);
const webhookOutcomes = new Set<WebhookDelivery["outcome"]>(["started", "ok", "error"]);

function checkedWebhook(value: Webhook, project: string): Webhook {
  if (!value || typeof value.id !== "string" || !value.id || value.project_id !== project || typeof value.workspace_id !== "string" || !value.workspace_id ||
    typeof value.name !== "string" || !value.name || !webhookAuthModes.has(value.auth_mode) ||
    !Array.isArray(value.allowed_actions) || value.allowed_actions.length === 0 || value.allowed_actions.some((action) => !webhookActions.has(action)) ||
    !Number.isSafeInteger(value.max_task_budget) || value.max_task_budget < 0 ||
    (value.allowed_actions.includes("task.create") ? value.max_task_budget < 1 : value.max_task_budget !== 0) ||
    typeof value.created_by !== "string" || !value.created_by || typeof value.enabled !== "boolean" ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.auth_mode === "bearer_token" && (!value.hint || value.credential_ref !== undefined)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.auth_mode === "hmac_sha256" && (!value.credential_ref || value.hint !== undefined)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.disabled_at !== undefined && (!Number.isSafeInteger(value.disabled_at) || value.disabled_at <= 0)) {throw new CommandCenterError(200, "invalid_response");}
  if (value.last_delivery_at !== undefined && (!Number.isSafeInteger(value.last_delivery_at) || value.last_delivery_at <= 0)) {throw new CommandCenterError(200, "invalid_response");}
  return value;
}

export async function webhooks(organization: string, project: string, signal?: AbortSignal) {
  return checkedArray(await request<Webhook[]>(`${projectPath(project)}/webhooks`, organization, signal)).map((hook) => checkedWebhook(hook, project));
}

export async function createWebhook(organization: string, project: string, input: NewWebhook, key: string) {
  if (!input || typeof input.name !== "string" || input.name.trim().length === 0 || input.name.length > 100 ||
    !webhookAuthModes.has(input.auth_mode) || !Array.isArray(input.allowed_actions) || input.allowed_actions.length === 0 ||
    input.allowed_actions.some((action) => !webhookActions.has(action)) ||
    !Number.isSafeInteger(input.max_task_budget) || input.max_task_budget < 0 ||
    (input.allowed_actions.includes("task.create") ? input.max_task_budget < 1 || input.max_task_budget > 1_000_000_000 : input.max_task_budget !== 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (input.id !== undefined && input.id !== "") {pathPart(input.id);}
  if (input.auth_mode === "bearer_token" && input.credential_ref) {throw new CommandCenterError(200, "invalid_response");}
  if (input.auth_mode === "hmac_sha256" && (!input.credential_ref || !pathPart(input.credential_ref))) {throw new CommandCenterError(200, "invalid_response");}
  const body: NewWebhook = {
    id: input.id?.trim() || undefined,
    name: input.name.trim(),
    auth_mode: input.auth_mode,
    credential_ref: input.auth_mode === "hmac_sha256" ? input.credential_ref?.trim() : undefined,
    allowed_actions: input.allowed_actions,
    max_task_budget: input.max_task_budget,
  };
  const result = await request<CreatedWebhook>(`${projectPath(project)}/webhooks`, organization, undefined, body, key);
  return {webhook: checkedWebhook(result?.webhook, project), secret: typeof result?.secret === "string" ? result.secret : ""};
}

export async function disableWebhook(organization: string, project: string, id: string, key: string) {
  pathPart(id);
  return checkedWebhook(await request<Webhook>(`${projectPath(project)}/webhooks/${pathPart(id)}/disable`, organization, undefined, {}, key), project);
}

export async function webhookDeliveries(organization: string, project: string, after = 0, signal?: AbortSignal) {
  if (!Number.isSafeInteger(after) || after < 0) {throw new CommandCenterError(200, "invalid_response");}
  const items = checkedArray(await request<WebhookDelivery[]>(`${projectPath(project)}/webhooks/deliveries?after=${after}&limit=50`, organization, signal));
  if (items.some((item, index) => !item || item.project_id !== project || !Number.isSafeInteger(item.sequence) || item.sequence <= (index ? items[index - 1].sequence : after) || !item.webhook_id || !item.delivery_id || !item.event_type || !webhookOutcomes.has(item.outcome) || !Number.isSafeInteger(item.created_at) || item.created_at <= 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return items;
}

export async function projects(organization: string, signal?: AbortSignal) {
  return checkedArray(await request<Project[]>("/projects", organization, signal));
}

export async function createProject(organization: string, workspace: string, id: string, name: string, key: string) {
  pathPart(workspace); pathPart(id);
  const result = await request<Project>("/projects", organization, undefined, {id, name, workspace_id: workspace}, key);
  if (!result || result.id !== id || result.workspace_id !== workspace) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function transitionProjectLifecycle(organization: string, project: string, action: LifecycleAction, version: number, key: string): Promise<Project> {
  pathPart(project);
  if (!lifecycleActions.has(action) || !Number.isSafeInteger(version) || version < 1 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<Project>(`${projectPath(project)}/${action}`, organization, undefined, {version}, key);
  if (!result || result.id !== project || !result.state || !lifecycleStates.has(result.state) || result.state !== lifecycleExpectedState[action] || !Number.isSafeInteger(result.version) || result.version !== version + 1) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

const dependencyConditions = new Set<DependencyCondition>(["on_completed", "on_failed_terminal", "on_cancelled", "on_any_terminal"]);

export interface NewTaskRecord {
  id: string;
  title: string;
  objective: string;
  acceptance: string;
  budget: number;
  dependencies: string[];
  dependency_gates?: DependencyGate[];
  max_attempts?: number;
  max_rounds?: number;
  idempotent?: boolean;
  verifier?: VerifierSpec;
  draft?: boolean;
}

function validateDependencyGates(gates: readonly DependencyGate[]) {
  for (const gate of checkedArray([...gates])) {
    if (!gate || !dependencyConditions.has(gate.condition)) {
      throw new CommandCenterError(200, "invalid_response");
    }
    pathPart(gate.depends_on);
  }
}

function validateNewTaskRecord(value: NewTaskRecord) {
  if (!value || typeof value !== "object" || !Array.isArray(value.dependencies) ||
    typeof value.title !== "string" || !value.title.trim() || typeof value.objective !== "string" || !value.objective.trim() ||
    typeof value.acceptance !== "string" || !value.acceptance.trim() || (value.draft !== undefined && typeof value.draft !== "boolean")) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  for (const dependency of value.dependencies) {pathPart(dependency);}
  if (value.dependency_gates !== undefined) {
    validateDependencyGates(value.dependency_gates);
  }
  if (!Number.isSafeInteger(value.budget) || value.budget <= 0) {throw new CommandCenterError(200, "invalid_response");}
  if (value.max_attempts !== undefined && (!Number.isSafeInteger(value.max_attempts) || value.max_attempts < 1 || value.max_attempts > 5)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.max_rounds !== undefined && (!Number.isSafeInteger(value.max_rounds) || value.max_rounds < 1 || value.max_rounds > 100)) {
    throw new CommandCenterError(200, "invalid_response");
  }
}

// Creates a human-managed task record only. Draft creation does not reserve
// budget or permit dispatch; ordinary creation retains its existing behavior.
export async function createTaskRecord(organization: string, project: string, value: NewTaskRecord, key: string) {
  validateNewTaskRecord(value);
  const result = await request<Task>(`${projectPath(project)}/tasks`, organization, undefined, value, key);
  if (!result || result.id !== value.id || result.project_id !== project || (value.draft ? result.state !== "draft" : result.state !== "ready" && result.state !== "blocked")) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

const projectPath = (project: string) => `/projects/${pathPart(project)}`;
const taskPath = (project: string, task: string) => `${projectPath(project)}/tasks/${pathPart(task)}`;
const workspacePath = (workspace: string) => `/workspaces/${pathPart(workspace)}`;

function checkedTaskResult(value: Task, project: string, task: string): Task {
  if (!value || value.id !== task || value.project_id !== project || !Number.isSafeInteger(value.version) || value.version < 1) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.quota_deferred !== undefined && typeof value.quota_deferred !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.deferred_until !== undefined && (!Number.isSafeInteger(value.deferred_until) || value.deferred_until < 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function editDraftTaskRecord(organization: string, project: string, task: string, version: number, value: NewTaskRecord, key: string): Promise<Task> {
  validateNewTaskRecord(value);
  if (value.id !== task || !key) throw new CommandCenterError(200, "invalid_response");
  const result = checkedTaskResult(await request<Task>(`${taskPath(project, task)}/draft/edit`, organization, undefined, {...value, draft: true, version: commandVersion(version)}, key), project, task);
  if (result.state !== "draft" || result.version !== version + 1) throw new CommandCenterError(200, "invalid_response");
  return result;
}

export async function publishDraftTask(organization: string, project: string, task: string, version: number, key: string): Promise<Task> {
  if (!key) throw new CommandCenterError(200, "invalid_response");
  const result = checkedTaskResult(await request<Task>(`${taskPath(project, task)}/publish`, organization, undefined, {version: commandVersion(version)}, key), project, task);
  if ((result.state !== "ready" && result.state !== "blocked") || result.version !== version + 1) throw new CommandCenterError(200, "invalid_response");
  return result;
}

export async function updateTaskDependencies(organization: string, project: string, task: string, version: number, dependencyGates: readonly DependencyGate[], key: string): Promise<Task> {
  pathPart(project);
  pathPart(task);
  if (!key) throw new CommandCenterError(200, "invalid_response");
  validateDependencyGates(dependencyGates);
  const result = checkedTaskResult(await request<Task>(`${taskPath(project, task)}/dependencies`, organization, undefined, {version: commandVersion(version), dependency_gates: dependencyGates}, key), project, task);
  if ((result.state !== "ready" && result.state !== "blocked") || result.version !== version + 1) throw new CommandCenterError(200, "invalid_response");
  return result;
}

function checkedReason(reason: string): string {
  if (typeof reason !== "string" || reason.trim().length === 0 || reason.length > 1000) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return reason;
}

function commandVersion(version: number): number {
  if (!Number.isSafeInteger(version) || version < 1) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return version;
}

// Human intervention commands are explicit, versioned and idempotent. The
// host surface does not expose harness claim, start or result submission.
export async function takeControl(organization: string, project: string, task: string, version: number, reason: string, key: string) {
  pathPart(task);
  const value = {version: commandVersion(version), reason: checkedReason(reason)};
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/control`, organization, undefined, value, key), project, task);
}

export async function releaseControl(organization: string, project: string, task: string, version: number, leaseID: string, reason: string, key: string) {
  pathPart(task); pathPart(leaseID);
  const value = {version: commandVersion(version), lease_id: leaseID, reason: checkedReason(reason)};
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/control/release`, organization, undefined, value, key), project, task);
}

export async function requestCancel(organization: string, project: string, task: string, version: number, key: string) {
  pathPart(task);
  const value = {version: commandVersion(version)};
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/cancel-request`, organization, undefined, value, key), project, task);
}

export async function forceCancel(organization: string, project: string, task: string, version: number, key: string) {
  pathPart(task);
  const value = {version: commandVersion(version)};
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/cancel`, organization, undefined, value, key), project, task);
}

const sha256Hex = /^[0-9a-f]{64}$/;

function checkedVerificationRecord(value: VerificationRecord): VerificationRecord {
  if (!value || !Number.isSafeInteger(value.sequence) || value.sequence <= 0 ||
    typeof value.id !== "string" || !value.id ||
    !Number.isSafeInteger(value.task_version) || value.task_version <= 0 ||
    !Number.isSafeInteger(value.artifact_version) || value.artifact_version <= 0 ||
    typeof value.artifact_hash !== "string" || !sha256Hex.test(value.artifact_hash) ||
    typeof value.verifier_actor !== "string" || !value.verifier_actor ||
    typeof value.passed !== "boolean" || typeof value.summary !== "string" ||
    !Array.isArray(value.checks) || value.checks.some((check) => !check || typeof check.name !== "string" || !check.name || typeof check.passed !== "boolean" || typeof check.detail !== "string") ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function verifyTask(organization: string, project: string, task: string, version: number, artifactVersion: number, artifactHash: string, key: string): Promise<VerificationRecord> {
  pathPart(task);
  if (!sha256Hex.test(artifactHash)) {throw new CommandCenterError(200, "invalid_response");}
  const body = {version: commandVersion(version), artifact_version: commandVersion(artifactVersion), artifact_hash: artifactHash};
  const record = checkedVerificationRecord(await request<VerificationRecord>(`${taskPath(project, task)}/verify`, organization, undefined, body, key));
  if (record.task_version !== version || record.artifact_version !== artifactVersion || record.artifact_hash !== artifactHash) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return record;
}

export async function increaseTaskBudget(organization: string, project: string, task: Task, delta: number, key: string) {
  pathPart(task.id);
  if (task.project_id !== project || !Number.isSafeInteger(delta) || delta <= 0 ||
      !Number.isSafeInteger(task.budget) || task.budget <= 0 || !Number.isSafeInteger(task.budget + delta) ||
      !Number.isSafeInteger(task.version + 1)) {
    throw new CommandCenterError(400, "validation");
  }
  const value = {version: commandVersion(task.version), delta};
  const result = checkedTaskResult(await request<Task>(`${taskPath(project, task.id)}/increase-budget`, organization, undefined, value, key), project, task.id);
  if (result.version !== task.version + 1 || result.budget !== task.budget + delta ||
      result.usage !== task.usage || result.state !== task.state) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function retryTask(organization: string, project: string, task: string, version: number, key: string) {
  pathPart(task);
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/retry`, organization, undefined, {version: commandVersion(version)}, key), project, task);
}

export async function reassignTask(organization: string, project: string, task: string, version: number, targetActor: string, reason: string, key: string) {
  pathPart(task); pathPart(targetActor);
  const value = {version: commandVersion(version), target_actor: targetActor, reason: checkedReason(reason)};
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/reassign`, organization, undefined, value, key), project, task);
}

export async function deferTaskOnQuota(organization: string, project: string, task: string, version: number, reason: string, key: string) {
  pathPart(task);
  const value = {
    version: commandVersion(version),
    error_class: "quota_exhausted",
    retry_after: 0,
    reason: checkedReason(reason),
  };
  return checkedTaskResult(await request<Task>(`${taskPath(project, task)}/defer-quota`, organization, undefined, value, key), project, task);
}

export async function events(organization: string, project: string, after = 0, signal?: AbortSignal) {
  if (!Number.isSafeInteger(after) || after < 0) {throw new CommandCenterError(200, "invalid_response");}
  return checkedEvents(await request<ProjectEvent[]>(`${projectPath(project)}/events?after=${after}&limit=50`, organization, signal), project);
}

const replayStateNames = new Set<TaskState>(["draft", "blocked", "ready", "claimed", "running", "awaiting_review", "completed", "rejected", "failed_retryable", "failed_terminal", "cancel_requested", "handoff", "cancelled"]);

// A replay response is validated against the window that was actually
// requested. Anything that claims side effects, moves a cursor backwards, or
// reports a snapshot outside the cursor fails closed instead of being rendered
// as history.
function checkedReplay(value: Replay, project: string, task: string | undefined, after: number, through: number, messageAfter: number, limit: number): Replay {
  const invalid = () => new CommandCenterError(200, "invalid_response");
  if (!value || value.project_id !== project || value.protocol_version !== "1.0" || value.side_effects !== false ||
    ![value.after, value.through, value.latest].every((number) => Number.isSafeInteger(number) && number >= 0) ||
    value.through > value.latest || value.after !== after || value.task_id !== task || typeof value.truncated !== "boolean" ||
    value.through !== (through === 0 || through > value.latest ? value.latest : through)) {
    throw invalid();
  }
  const frames = checkedEvents(value.frames, project);
  if (frames.length > limit || frames.some((frame, index) => frame.sequence <= (index ? frames[index - 1].sequence : after) ||
    frame.sequence > value.through || frame.protocol_version !== "1.0" || (task !== undefined && frame.task_id !== task))) {
    throw invalid();
  }
  if (value.truncated ? frames.length !== limit || value.next_after !== frames[frames.length - 1].sequence : value.next_after !== undefined) {
    throw invalid();
  }
  const states = checkedArray(value.states);
  if (states.some((state, index) => {
    if (!state || typeof state.task_id !== "string" || !state.task_id || !replayStateNames.has(state.state) ||
      !Number.isSafeInteger(state.task_version) || state.task_version < 1 ||
      !Number.isSafeInteger(state.sequence) || state.sequence < 1 || state.sequence > value.through ||
      typeof state.event_type !== "string" || !state.event_type ||
      !Number.isSafeInteger(state.updated_at) || state.updated_at <= 0) {
      return true;
    }
    pathPart(state.task_id);
    return (index > 0 && state.task_id <= states[index - 1].task_id) || (task !== undefined && state.task_id !== task);
  })) {
    throw invalid();
  }
  if (task === undefined) {
    // A project-wide replay must not carry a transcript it never scoped.
    if (value.messages !== undefined || value.message_after !== undefined || value.message_through !== undefined ||
      value.messages_truncated !== undefined || value.next_message_after !== undefined) {
      throw invalid();
    }
    return value;
  }
  const messageThrough = value.message_through ?? 0;
  const messagesTruncated = value.messages_truncated ?? false;
  const items = checkedMessages(value.messages === undefined ? [] : value.messages, project);
  if (!Number.isSafeInteger(messageThrough) || messageThrough < 0 || (value.message_after ?? 0) !== messageAfter ||
    typeof messagesTruncated !== "boolean" || items.length > limit ||
    items.some((message, index) => message.task_id !== task || message.sequence > messageThrough ||
      message.sequence <= (index ? items[index - 1].sequence : messageAfter))) {
    throw invalid();
  }
  if (messagesTruncated ? items.length !== limit || value.next_message_after !== items[items.length - 1].sequence : value.next_message_after !== undefined) {
    throw invalid();
  }
  return value;
}

// Replay is a pure read: no POST, no idempotency key and no movement of a
// durable subscription cursor. The message window is only sent for a session
// replay because the two logs have independent sequence spaces.
export async function replay(organization: string, project: string, filter: ReplayRequest = {}, signal?: AbortSignal): Promise<Replay> {
  const after = filter.after ?? 0;
  const through = filter.through ?? 0;
  const messageAfter = filter.message_after ?? 0;
  const messageThrough = filter.message_through ?? 0;
  const limit = filter.limit ?? 200;
  if (![after, through, messageAfter, messageThrough].every((number) => Number.isSafeInteger(number) && number >= 0) ||
    !Number.isSafeInteger(limit) || limit < 1 || limit > 500 ||
    (filter.task !== undefined && (typeof filter.task !== "string" || !filter.task))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const scope = filter.task === undefined ? "" : `&task=${pathPart(filter.task)}&message_after=${messageAfter}&message_through=${messageThrough}`;
  const value = await request<Replay>(`${projectPath(project)}/replay?after=${after}&through=${through}&limit=${limit}${scope}`, organization, signal);
  return checkedReplay(value, project, filter.task, after, through, messageAfter, limit);
}

const attentionKinds = new Set<AttentionKind>(["approval", "takeover", "alert"]);
const attentionActions = new Set(["review", "revision", "retry", "reassign", "acknowledge_cancellation", "cancel", "take_control", "release_control", "recover"]);

// The feed is a projection, so it is validated like one: counts must add up,
// actions must come from the closed verb set, duplicate ids are rejected, and a
// truncated page must be shorter than the total it reports. Anything else is a
// contract violation and fails closed instead of being rendered as work.
function checkedAttention(value: Attention, project: string, limit: number): Attention {
  const invalid = () => new CommandCenterError(200, "invalid_response");
  if (!value || value.project_id !== project || value.protocol_version !== "1.0" || value.side_effects !== false ||
    !Number.isSafeInteger(value.generated_at) || value.generated_at <= 0 || typeof value.truncated !== "boolean") {
    throw invalid();
  }
  const counts = value.counts;
  if (!counts || ![counts.approval, counts.takeover, counts.alert, counts.total].every((number) => Number.isSafeInteger(number) && number >= 0) ||
    counts.total !== counts.approval + counts.takeover + counts.alert) {
    throw invalid();
  }
  const items = checkedArray(value.items);
  if (items.length > limit || counts.total < items.length) {
    throw invalid();
  }
  const seen = new Set<string>();
  if (items.some((item) => {
    if (!item || typeof item.id !== "string" || !item.id || !attentionKinds.has(item.kind) || typeof item.reason !== "string" || !item.reason ||
      typeof item.task_id !== "string" || !item.task_id || typeof item.title !== "string" || !replayStateNames.has(item.state) ||
      !Number.isSafeInteger(item.version) || item.version < 1 || !Number.isSafeInteger(item.updated_at) || item.updated_at < 0 ||
      !Array.isArray(item.actions) || item.actions.some((action) => !attentionActions.has(action)) ||
      (item.claimant !== undefined && typeof item.claimant !== "string") ||
      (item.execution_id !== undefined && typeof item.execution_id !== "string") ||
      (item.lease_expires !== undefined && (!Number.isSafeInteger(item.lease_expires) || item.lease_expires < 0)) ||
      (item.task_budget !== undefined && (!Number.isSafeInteger(item.task_budget) || item.task_budget < 0)) ||
      (item.task_usage !== undefined && (!Number.isSafeInteger(item.task_usage) || item.task_usage < 0))) {
      return true;
    }
    pathPart(item.task_id);
    if (seen.has(item.id)) {
      return true;
    }
    seen.add(item.id);
    return false;
  })) {
    throw invalid();
  }
  if (value.truncated !== counts.total > items.length) {
    throw invalid();
  }
  if (!value.truncated) {
    const counted: Record<AttentionKind, number> = {approval: 0, takeover: 0, alert: 0};
    for (const item of items) {
      counted[item.kind] += 1;
    }
    if (counted.approval !== counts.approval || counted.takeover !== counts.takeover || counted.alert !== counts.alert) {
      throw invalid();
    }
  }
  return value;
}

// One GET, no cursor and no receipt: a phone asks what needs a human and renders
// the short list. Counts describe the whole set, so a badge stays honest when
// the list itself is truncated.
// Both export surfaces are read-only projections: the client fails closed on
// any response that does not echo its project, keep side_effects false and
// carry the nested OTLP document, matching the Go-side contract.
function checkedTrace(value: TraceExport, project: string, after: number, limit: number): TraceExport {
  if (value.project_id !== project || value.side_effects !== false || value.after !== after ||
    !value.otlp || !Array.isArray(value.otlp.resourceSpans) ||
    (value.truncated === (value.next_after === undefined))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (limit !== 0 && value.truncated && (value.next_after ?? 0) <= after) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function traces(organization: string, project: string, filter: {after?: number; afterId?: string; limit?: number} = {}, signal?: AbortSignal): Promise<TraceExport> {
  const after = filter.after ?? 0;
  const limit = filter.limit ?? 100;
  const afterId = filter.afterId ?? "";
  if (!Number.isSafeInteger(after) || after < 0 || !Number.isSafeInteger(limit) || limit < 1 || limit > 500 ||
    (afterId !== "" && (typeof afterId !== "string" || !afterId))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const idPart = afterId === "" ? "" : `&after_id=${pathPart(afterId)}`;
  const value = await request<TraceExport>(`${projectPath(project)}/traces?after=${after}&limit=${limit}${idPart}`, organization, signal);
  return checkedTrace(value, project, after, limit);
}

function checkedMetric(value: MetricExport, project: string): MetricExport {
  if (value.project_id !== project || value.side_effects !== false || !value.otlp ||
    !Array.isArray(value.otlp.resourceMetrics) || !Number.isSafeInteger(value.generated_at) || value.generated_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function metrics(organization: string, project: string, signal?: AbortSignal): Promise<MetricExport> {
  const value = await request<MetricExport>(`${projectPath(project)}/metrics`, organization, signal);
  return checkedMetric(value, project);
}

export async function attention(organization: string, project: string, limit = 50, signal?: AbortSignal): Promise<Attention> {
  if (!Number.isSafeInteger(limit) || limit < 1 || limit > 200) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return checkedAttention(await request<Attention>(`${projectPath(project)}/attention?limit=${limit}`, organization, signal), project, limit);
}

const devicePlatforms = new Set(["web", "desktop", "mobile"]);

function checkedCounts(value: Attention["counts"]): boolean {
  return !!value && [value.approval, value.takeover, value.alert, value.total].every((number) => Number.isSafeInteger(number) && number >= 0) &&
    value.total === value.approval + value.takeover + value.alert;
}

function checkedDevice(value: Device, workspace: string): Device {
  if (!value || value.workspace_id !== workspace || typeof value.id !== "string" || !value.id || typeof value.actor_id !== "string" || !value.actor_id ||
    typeof value.label !== "string" || !value.label.trim() || !devicePlatforms.has(value.platform) ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0 || !Number.isSafeInteger(value.last_seen_at) || value.last_seen_at <= 0 ||
    (value.revoked_at !== undefined && (!Number.isSafeInteger(value.revoked_at) || value.revoked_at <= 0))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  return value;
}

// A device is only a routing target. Listing or revoking one never returns
// credential material and never changes task permission.
export async function devices(organization: string, workspace: string, signal?: AbortSignal): Promise<Device[]> {
  const result = await request<DeviceList>(`${workspacePath(workspace)}/devices`, organization, signal);
  if (!result || result.workspace_id !== workspace || !Array.isArray(result.items) || result.items.length > 20) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result.items.map((device) => checkedDevice(device, workspace));
}

export async function registerDevice(organization: string, workspace: string, input: RegisterDevice, key: string, signal?: AbortSignal): Promise<Device> {
  if (!input || typeof input.id !== "string" || !input.id || typeof input.label !== "string" || !input.label.trim() || input.label.trim().length > 80 || !devicePlatforms.has(input.platform)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(input.id);
  const body = {id: input.id, label: input.label.trim(), platform: input.platform};
  return checkedDevice(await request<Device>(`${workspacePath(workspace)}/devices`, organization, signal, body, key), workspace);
}

export async function revokeDevice(organization: string, workspace: string, device: string, key: string, signal?: AbortSignal): Promise<Device> {
  return checkedDevice(await request<Device>(`${workspacePath(workspace)}/devices/${pathPart(device)}/revoke`, organization, signal, {}, key), workspace);
}

function checkedDeliveries(value: DeviceDeliveries, workspace: string, device: string, limit: number): DeviceDeliveries {
  const invalid = () => new CommandCenterError(200, "invalid_response");
  if (!value || value.workspace_id !== workspace || value.device_id !== device || value.side_effects !== false ||
    !Number.isSafeInteger(value.generated_at) || value.generated_at <= 0 || typeof value.truncated !== "boolean" || !checkedCounts(value.counts)) {
    throw invalid();
  }
  const items = checkedArray(value.items);
  if (items.length > limit || value.counts.total < items.length || value.truncated !== value.counts.total > items.length) {
    throw invalid();
  }
  const seen = new Set<string>();
  if (items.some((item) => {
    if (!item || typeof item.id !== "string" || !item.id || typeof item.project_id !== "string" || !item.project_id ||
      !attentionKinds.has(item.kind) || typeof item.reason !== "string" || !item.reason || typeof item.task_id !== "string" || !item.task_id ||
      typeof item.title !== "string" || !replayStateNames.has(item.state) || !Number.isSafeInteger(item.version) || item.version < 1 ||
      !Number.isSafeInteger(item.updated_at) || item.updated_at < 0 || !Array.isArray(item.actions) ||
      item.actions.some((action) => !attentionActions.has(action)) || typeof item.path !== "string" ||
      !item.path.startsWith("/command-center?") || item.id !== `${item.kind}:${item.project_id}:${item.task_id}:${item.version}`) {
      return true;
    }
    pathPart(item.project_id);
    pathPart(item.task_id);
    if (seen.has(item.id)) {
      return true;
    }
    seen.add(item.id);
    return false;
  })) {
    throw invalid();
  }
  if (!value.truncated) {
    const counted: Record<AttentionKind, number> = {approval: 0, takeover: 0, alert: 0};
    for (const item of items) {
      counted[item.kind] += 1;
    }
    if (counted.approval !== value.counts.approval || counted.takeover !== value.counts.takeover || counted.alert !== value.counts.alert) {
      throw invalid();
    }
  }
  return value;
}

// Delivery is a content-free pointer feed: the client renders and navigates,
// but the same attention API remains the only place a task can be acted on.
export async function deliveries(organization: string, workspace: string, device: string, limit = 50, signal?: AbortSignal): Promise<DeviceDeliveries> {
  if (!Number.isSafeInteger(limit) || limit < 1 || limit > 200) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return checkedDeliveries(await request<DeviceDeliveries>(`${workspacePath(workspace)}/devices/${pathPart(device)}/deliveries?limit=${limit}`, organization, signal), workspace, device, limit);
}

export async function acknowledgeDeliveries(organization: string, workspace: string, device: string, ids: string[], key: string, signal?: AbortSignal): Promise<DeliveryAck> {
  if (!Array.isArray(ids) || ids.length === 0 || ids.length > 200 || ids.some((id) => typeof id !== "string" || !id)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<DeliveryAck>(`${workspacePath(workspace)}/devices/${pathPart(device)}/deliveries/ack`, organization, signal, {ids: [...new Set(ids)]}, key);
  if (!result || result.device_id !== device || !Number.isSafeInteger(result.acknowledged) || result.acknowledged < 0 || result.acknowledged > ids.length) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

const messageTypes = new Set(["message.send", "request.help", "request.tool", "proposal.replan", "observation", "evidence.submit", "approval.request", "objection.raise"]);
const redactionReasons = new Set<RedactionReason>(["privacy", "confidential", "inappropriate", "retention"]);

function checkedMessages(value: ProjectMessage[], project: string): ProjectMessage[] {
  const result = checkedArray(value);
  if (result.some((message) => {
    if (!message || message.project_id !== project || !Number.isSafeInteger(message.sequence) || message.sequence <= 0 || typeof message.message_id !== "string" || !message.message_id || !messageTypes.has(message.message_type) || message.protocol_version !== "1.0" || typeof message.trace_id !== "string" || !message.trace_id || !message.actor || (message.actor.type !== "human" && message.actor.type !== "mock_harness") || typeof message.actor.id !== "string" || !message.actor.id || !Number.isSafeInteger(message.created_at) || message.created_at <= 0) {
      return true;
    }
    if (message.task_id !== undefined && (typeof message.task_id !== "string" || !message.task_id)) {return true;}
    if (message.causation_id !== undefined && (typeof message.causation_id !== "string" || !message.causation_id)) {return true;}
    if (message.text !== undefined && typeof message.text !== "string") {return true;}
    if (message.payload !== undefined && (typeof message.payload !== "object" || message.payload === null || Array.isArray(message.payload))) {return true;}
    if (message.redacted_at !== undefined) {
      if (!Number.isSafeInteger(message.redacted_at) || message.redacted_at <= 0 || !message.redacted_by || typeof message.redacted_by !== "string" || !message.redaction_reason || !redactionReasons.has(message.redaction_reason) || message.text !== undefined || message.payload !== undefined) {return true;}
    } else if (message.redacted_by !== undefined || message.redaction_reason !== undefined || (message.message_type === "message.send" ? !message.text || message.payload !== undefined : !message.payload || message.text !== undefined)) {return true;}
    return false;
  })) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

// Message sequence is independent of event sequence. Fetching after the last
// delivered sequence is the reconnect/replay boundary for the message panel.
export async function messages(organization: string, project: string, after = 0, task?: string, signal?: AbortSignal) {
  if (!Number.isSafeInteger(after) || after < 0) {throw new CommandCenterError(200, "invalid_response");}
  const filter = task === undefined ? "" : `&task=${encodeURIComponent(pathPart(task))}`;
  const items = checkedMessages(await request<ProjectMessage[]>(`${projectPath(project)}/messages?after=${after}&limit=200${filter}`, organization, signal), project);
  if (items.length > 200 || items.some((message, index) => message.sequence <= (index ? items[index - 1].sequence : after) || (task !== undefined && message.task_id !== task))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return items;
}

function checkedMessageReadState(value: MessageReadState, project: string, task?: string): MessageReadState {
  if (!value || value.project_id !== project || value.task_id !== task ||
    ![value.cursor, value.version, value.updated_at, value.latest_sequence, value.unread_count].every((number) => Number.isSafeInteger(number) && number >= 0) ||
    value.latest_sequence < value.cursor || value.unread_count > value.latest_sequence - value.cursor ||
    (value.version === 0 ? value.cursor !== 0 || value.updated_at !== 0 : value.cursor === 0 || value.updated_at === 0) ||
    (value.latest_sequence === value.cursor) !== (value.unread_count === 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function messageReadState(organization: string, project: string, task?: string, signal?: AbortSignal) {
  const filter = task === undefined ? "" : `?task=${pathPart(task)}`;
  return checkedMessageReadState(await request<MessageReadState>(`${projectPath(project)}/messages/read-state${filter}`, organization, signal), project, task);
}

export async function markMessagesRead(organization: string, project: string, state: MessageReadState, cursor: number, key: string) {
  checkedMessageReadState(state, project, state.task_id);
  if (state.task_id !== undefined) {pathPart(state.task_id);}
  if (!Number.isSafeInteger(cursor) || cursor <= state.cursor || cursor > state.latest_sequence || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = checkedMessageReadState(await request<MessageReadState>(`${projectPath(project)}/messages/read-state`, organization, undefined, {task_id: state.task_id, version: state.version, cursor}, key), project, state.task_id);
  if (result.cursor !== cursor || result.version !== state.version + 1) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function sendMessage(organization: string, project: string, value: NewProjectMessage, key: string) {
  const result = await request<ProjectMessage>(`${projectPath(project)}/messages`, organization, undefined, value, key);
  return checkedMessages([result], project)[0];
}

export async function redactMessage(organization: string, project: string, messageID: string, reason: RedactionReason, key: string) {
  if (!redactionReasons.has(reason) || !key) {throw new CommandCenterError(200, "invalid_response");}
  const message = checkedMessages([await request<ProjectMessage>(`${projectPath(project)}/messages/${pathPart(messageID)}/redact`, organization, undefined, {reason}, key)], project)[0];
  if (message.message_id !== messageID || !message.redacted_at || message.redaction_reason !== reason) {throw new CommandCenterError(200, "invalid_response");}
  return message;
}

function checkedRetentionPolicy(value: MessageRetentionPolicy, project: string): MessageRetentionPolicy {
  if (!value || value.project_id !== project || !Number.isSafeInteger(value.retention_days) || value.retention_days < 0 || value.retention_days > 3650 || !Number.isSafeInteger(value.version) || value.version < 0 || !Number.isSafeInteger(value.updated_at) || (value.version === 0 ? value.retention_days !== 0 || value.updated_at !== 0 || value.updated_by !== undefined : value.updated_at <= 0 || typeof value.updated_by !== "string" || !value.updated_by)) {throw new CommandCenterError(200, "invalid_response");}
  return value;
}

export async function messageRetention(organization: string, project: string, signal?: AbortSignal) {
  return checkedRetentionPolicy(await request<MessageRetentionPolicy>(`${projectPath(project)}/message-retention`, organization, signal), project);
}

export async function updateMessageRetention(organization: string, project: string, state: MessageRetentionPolicy, days: number, key: string) {
  checkedRetentionPolicy(state, project);
  if (!Number.isSafeInteger(days) || days < 0 || days > 3650 || !key) {throw new CommandCenterError(200, "invalid_response");}
  const result = checkedRetentionPolicy(await request<MessageRetentionPolicy>(`${projectPath(project)}/message-retention`, organization, undefined, {retention_days: days, version: state.version}, key), project);
  if (result.retention_days !== days || result.version !== state.version + (state.retention_days === days ? 0 : 1)) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function retentionCandidates(organization: string, project: string, after = 0, signal?: AbortSignal): Promise<RetentionCandidates> {
  if (!Number.isSafeInteger(after) || after < 0) {throw new CommandCenterError(200, "invalid_response");}
  const page = await request<RetentionCandidates>(`${projectPath(project)}/message-retention/candidates?after=${after}&limit=50`, organization, signal);
  const policy = checkedRetentionPolicy(page?.policy, project);
  if (!Number.isSafeInteger(page.cutoff) || !Array.isArray(page.items) || page.items.length > 50 || (policy.retention_days === 0 && (page.cutoff !== 0 || page.items.length !== 0))) {throw new CommandCenterError(200, "invalid_response");}
  let previous = after;
  for (const item of page.items) {
    if (!item || !Number.isSafeInteger(item.sequence) || item.sequence <= previous || !messageTypes.has(item.message_type) || !Number.isSafeInteger(item.created_at) || item.created_at <= 0 || item.created_at > page.cutoff || "text" in item || "payload" in item) {throw new CommandCenterError(200, "invalid_response");}
    pathPart(item.message_id);
    if (item.task_id !== undefined) {pathPart(item.task_id);}
    previous = item.sequence;
  }
  if (page.next_after !== undefined && (page.items.length !== 50 || page.next_after !== previous)) {throw new CommandCenterError(200, "invalid_response");}
  return page;
}

function checkedAgentIdentity(value: AgentIdentity, workspace: string): AgentIdentity {
  if (!value || !isValidIdentifier(value.id) || typeof value.name !== "string" || !value.name || value.workspace_id !== workspace ||
    typeof value.active !== "boolean" || !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.active_adapter_id !== undefined && value.active_adapter_id !== "" && !isValidIdentifier(value.active_adapter_id)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.allowed_adapters !== undefined) {
    if (!Array.isArray(value.allowed_adapters) || value.allowed_adapters.some((item) => !isValidIdentifier(item))) {
      throw new CommandCenterError(200, "invalid_response");
    }
  }
  if (value.runtime_version !== undefined && (!Number.isSafeInteger(value.runtime_version) || value.runtime_version < 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.runtime_updated_at !== undefined && (!Number.isSafeInteger(value.runtime_updated_at) || value.runtime_updated_at < 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.role_id !== undefined && value.role_id !== "" && !isValidIdentifier(value.role_id)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.role_version !== undefined && (!Number.isSafeInteger(value.role_version) || value.role_version < 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

function checkedRoleIOContract(value: RoleIOContract | undefined): RoleIOContract {
  const contract = value ?? {};
  for (const list of [contract.required_input_terms, contract.required_output_terms]) {
    if (list !== undefined) {
      if (!Array.isArray(list) || list.some((term) => typeof term !== "string" || !term.trim())) {
        throw new CommandCenterError(200, "invalid_response");
      }
    }
  }
  return contract;
}

function checkedAgentRole(value: AgentRole, workspace: string): AgentRole {
  if (!value || value.workspace_id !== workspace || !isValidIdentifier(value.id) ||
    typeof value.name !== "string" || !value.name.trim() ||
    typeof value.objective !== "string" || !value.objective.trim() ||
    !Array.isArray(value.tools_allowlist) || value.tools_allowlist.some((item) => typeof item !== "string" || !item.trim()) ||
    !Number.isSafeInteger(value.max_budget) || value.max_budget < 0 ||
    typeof value.active !== "boolean" ||
    !Number.isSafeInteger(value.version) || value.version < 1 ||
    !Number.isSafeInteger(value.created_at) || value.created_at < 0 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at < 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedRoleIOContract(value.io_contract);
  return value;
}

function checkedAgentRoleBinding(value: AgentRoleBinding, workspace: string, agentID: string): AgentRoleBinding {
  if (!value || value.workspace_id !== workspace || value.agent_id !== agentID ||
    !Number.isSafeInteger(value.version) || value.version < 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.role_id !== undefined && value.role_id !== "" && !isValidIdentifier(value.role_id)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.role !== undefined) {
    checkedAgentRole(value.role, workspace);
  }
  if (value.bound_at !== undefined && (!Number.isSafeInteger(value.bound_at) || value.bound_at < 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function roles(organization: string, workspace: string, signal?: AbortSignal): Promise<AgentRole[]> {
  return checkedArray(await request<AgentRole[]>(`${workspacePath(workspace)}/roles`, organization, signal)).map((role) => checkedAgentRole(role, workspace));
}

export async function createRole(organization: string, workspace: string, input: NewAgentRole, key: string): Promise<AgentRole> {
  pathPart(input.id);
  if (!input.name.trim() || !input.objective.trim() || (input.max_budget !== undefined && (!Number.isSafeInteger(input.max_budget) || input.max_budget < 0)) || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (input.tools_allowlist !== undefined && (!Array.isArray(input.tools_allowlist) || input.tools_allowlist.some((item) => !item.trim()))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedRoleIOContract(input.io_contract);
  return checkedAgentRole(await request<AgentRole>(`${workspacePath(workspace)}/roles`, organization, undefined, input, key), workspace);
}

export async function updateRole(organization: string, workspace: string, roleID: string, input: UpdateAgentRole, key: string): Promise<AgentRole> {
  pathPart(roleID);
  if (!input.name.trim() || !input.objective.trim() || (input.max_budget !== undefined && (!Number.isSafeInteger(input.max_budget) || input.max_budget < 0)) || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  commandVersion(input.version);
  if (input.tools_allowlist !== undefined && (!Array.isArray(input.tools_allowlist) || input.tools_allowlist.some((item) => !item.trim()))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedRoleIOContract(input.io_contract);
  return checkedAgentRole(await request<AgentRole>(`${workspacePath(workspace)}/roles/${pathPart(roleID)}`, organization, undefined, input, key), workspace);
}

export async function agentRoleBinding(organization: string, workspace: string, agentID: string, signal?: AbortSignal): Promise<AgentRoleBinding> {
  return checkedAgentRoleBinding(await request<AgentRoleBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/role`, organization, signal), workspace, agentID);
}

export async function bindAgentRole(
  organization: string,
  workspace: string,
  agentID: string,
  roleID: string,
  version: number,
  reason: string,
  key: string,
): Promise<AgentRoleBinding> {
  pathPart(agentID);
  pathPart(roleID);
  if (!Number.isSafeInteger(version) || version < 0 || reason.length > 1000 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const body = {role_id: roleID, version, reason: reason.trim() || undefined};
  return checkedAgentRoleBinding(await request<AgentRoleBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/role`, organization, undefined, body, key), workspace, agentID);
}

export async function unbindAgentRole(
  organization: string,
  workspace: string,
  agentID: string,
  version: number,
  reason: string,
  key: string,
): Promise<AgentRoleBinding> {
  pathPart(agentID);
  if (reason.length > 1000 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const body = {version: commandVersion(version), reason: reason.trim() || undefined};
  return checkedAgentRoleBinding(await request<AgentRoleBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/role/unbind`, organization, undefined, body, key), workspace, agentID);
}

const roleTemplateSchema = "openagent.role-templates/v1";

function checkedRoleSpecInput(entry: NewAgentRole) {
  if (!entry || typeof entry !== "object" || typeof entry.name !== "string" || typeof entry.objective !== "string") {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(entry.id);
  if (!entry.name.trim() || !entry.objective.trim() || (entry.max_budget !== undefined && (!Number.isSafeInteger(entry.max_budget) || entry.max_budget < 0))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (entry.tools_allowlist !== undefined && (!Array.isArray(entry.tools_allowlist) || entry.tools_allowlist.some((item) => typeof item !== "string" || !item.trim()))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedRoleIOContract(entry.io_contract);
}

export async function exportRoleTemplates(organization: string, workspace: string, signal?: AbortSignal, after?: string): Promise<RoleTemplateBundle> {
  const suffix = after ? `?after=${pathPart(after)}` : "";
  const result = await request<RoleTemplateBundle>(`${workspacePath(workspace)}/role-templates${suffix}`, organization, signal);
  if (!result || result.schema !== roleTemplateSchema || result.side_effects !== false ||
    (result.workspace_id !== undefined && result.workspace_id !== workspace) ||
    !Array.isArray(result.roles) || result.roles.length > 64 ||
    (result.has_more !== undefined && typeof result.has_more !== "boolean") ||
    (result.has_more === true ? !result.roles.length || result.next_after !== result.roles.at(-1)?.id : Boolean(result.next_after))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  result.roles.forEach(checkedRoleSpecInput);
  if (result.roles.some((role, i) => role.id <= (i === 0 ? after || "" : result.roles[i - 1].id))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function importRoleTemplates(
  organization: string,
  workspace: string,
  bundle: RoleTemplateBundle,
  key: string,
): Promise<RoleTemplateImportResult> {
  if (!bundle || bundle.schema !== roleTemplateSchema || bundle.side_effects !== false || !Array.isArray(bundle.roles) || bundle.roles.length === 0 || bundle.roles.length > 64 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (new TextEncoder().encode(JSON.stringify(bundle)).byteLength > 64 * 1024) {
    throw new CommandCenterError(413, "body_too_large");
  }
  const seen = new Set<string>();
  for (const role of bundle.roles) {
    checkedRoleSpecInput(role);
    if (seen.has(role.id)) {
      throw new CommandCenterError(200, "invalid_response");
    }
    seen.add(role.id);
  }
  const result = await request<RoleTemplateImportResult>(`${workspacePath(workspace)}/role-templates/import`, organization, undefined, bundle, key);
  if (!result || result.schema !== roleTemplateSchema || result.workspace_id !== workspace ||
    !Array.isArray(result.roles) || result.imported_count !== result.roles.length) {
    throw new CommandCenterError(200, "invalid_response");
  }
  result.roles = result.roles.map((role) => checkedAgentRole(role, workspace));
  return result;
}

function checkedAgentRuntimeBinding(value: AgentRuntimeBinding, workspace: string, agentID: string): AgentRuntimeBinding {
  if (!value || value.workspace_id !== workspace || value.agent_id !== agentID ||
    !Array.isArray(value.allowed_adapters) || value.allowed_adapters.some((item) => !isValidIdentifier(item)) ||
    !Number.isSafeInteger(value.version) || value.version < 0 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at < 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.active_adapter_id !== undefined && value.active_adapter_id !== "" &&
    (!isValidIdentifier(value.active_adapter_id) || !value.allowed_adapters.includes(value.active_adapter_id))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.updated_by !== undefined && typeof value.updated_by !== "string") {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function agentRuntime(organization: string, workspace: string, agentID: string, signal?: AbortSignal): Promise<AgentRuntimeBinding> {
  return checkedAgentRuntimeBinding(await request<AgentRuntimeBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/runtime`, organization, signal), workspace, agentID);
}

export async function bindAgentRuntime(
  organization: string,
  workspace: string,
  agentID: string,
  allowedAdapters: string[],
  activeAdapterID: string,
  version: number,
  reason: string,
  key: string,
): Promise<AgentRuntimeBinding> {
  if (!Array.isArray(allowedAdapters) || allowedAdapters.length === 0 || allowedAdapters.length > 16 || !Number.isSafeInteger(version) || version < 0 || !key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  allowedAdapters.forEach(pathPart);
  if (activeAdapterID) {
    pathPart(activeAdapterID);
  }
  const body = {
    allowed_adapters: allowedAdapters,
    active_adapter_id: activeAdapterID || undefined,
    version,
    reason: reason.trim() || undefined,
  };
  return checkedAgentRuntimeBinding(await request<AgentRuntimeBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/runtime`, organization, undefined, body, key), workspace, agentID);
}

export async function switchAgentRuntime(
  organization: string,
  workspace: string,
  agentID: string,
  adapterID: string,
  version: number,
  reason: string,
  key: string,
): Promise<AgentRuntimeBinding> {
  pathPart(agentID);
  pathPart(adapterID);
  if (!key) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const body = {adapter_id: adapterID, version: commandVersion(version), reason: checkedReason(reason)};
  return checkedAgentRuntimeBinding(await request<AgentRuntimeBinding>(`${workspacePath(workspace)}/agents/${pathPart(agentID)}/runtime/switch`, organization, undefined, body, key), workspace, agentID);
}

export async function snapshot(organization: string, project: Project, signal?: AbortSignal): Promise<ProjectSnapshot> {
  const [graph, budget, agents, initialEvents] = await Promise.all([
    request<Graph>(`${projectPath(project.id)}/graph`, organization, signal),
    request<Budget>(`${workspacePath(project.workspace_id)}/budget`, organization, signal),
    request<AgentIdentity[]>(`${workspacePath(project.workspace_id)}/agents`, organization, signal),
    events(organization, project.id, 0, signal),
  ]);
  checkedArray(graph?.tasks);
  for (const edge of checkedArray(graph?.dependencies)) {
    if (!edge || typeof edge.task_id !== "string" || typeof edge.depends_on !== "string" || (edge.condition !== undefined && !dependencyConditions.has(edge.condition))) {
      throw new CommandCenterError(200, "invalid_response");
    }
  }
  const checkedAgents = checkedArray(agents).map((agent) => checkedAgentIdentity(agent, project.workspace_id));
  if (!budget || budget.workspace_id !== project.workspace_id || !Number.isSafeInteger(budget.limit) || budget.limit < 0 || !Number.isSafeInteger(budget.reserved) || !Number.isSafeInteger(budget.spent) || budget.spent < 0 || budget.reserved < 0 || budget.limit < budget.spent + budget.reserved || budget.available !== budget.limit - budget.spent - budget.reserved || graph.tasks.some((task) => task?.project_id !== project.id)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return {graph, budget, agents: checkedAgents, events: initialEvents};
}

export async function deliverables(organization: string, project: string, task: string, signal?: AbortSignal) {
  const result = await request<Deliverables>(`${projectPath(project)}/tasks/${pathPart(task)}/deliverables`, organization, signal);
  checkedArray(result?.artifacts);
  checkedArray(result?.reviews);
  checkedArray(result?.revisions);
  if (result.verifications !== undefined) {
    checkedArray(result.verifications).forEach(checkedVerificationRecord);
  }
  return result;
}

export async function taskFacts(organization: string, project: string, task: string, signal?: AbortSignal): Promise<TaskFactModel> {
  const result = await request<TaskFactModel>(`${projectPath(project)}/tasks/${pathPart(task)}/facts`, organization, signal);
  if (!result || result.project_id !== project || result.task_id !== task || result.side_effects !== false ||
    !replayStateNames.has(result.task_state) ||
    !Number.isSafeInteger(result.task_version) || result.task_version <= 0 ||
    !Number.isSafeInteger(result.generated_at) || result.generated_at <= 0 ||
    result.agent_claims?.trust !== "untrusted_agent_claim" ||
    result.harness_events?.trust !== "platform_harness_event" ||
    result.objective_evidence?.trust !== "verified_objective_evidence") {
    throw new CommandCenterError(200, "invalid_response");
  }
  const artifactClaims = checkedArray(result.agent_claims.artifact_claims);
  const messageClaims = checkedArray(result.agent_claims.message_claims);
  const flags = [result.agent_claims.truncated, result.harness_events.truncated, result.objective_evidence.truncated];
  if ([result.truncated, ...flags].some((flag) => flag !== undefined && typeof flag !== "boolean") || Boolean(result.truncated) !== flags.some((flag) => flag === true)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (artifactClaims.some((item) => !item || item.trust !== "untrusted_agent_claim") ||
    messageClaims.some((item) => !item || item.trust !== "untrusted_agent_claim" || item.actor_kind !== "mock_harness" || (item.redacted && (Boolean(item.text) || item.payload !== undefined)))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedEvents(result.harness_events.events, project);
  if (checkedArray(result.harness_events.executions).some((item) => !item || item.trust !== "platform_harness_event" ||
    (item.termination_unconfirmed !== undefined && typeof item.termination_unconfirmed !== "boolean"))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (checkedArray(result.objective_evidence.verified_artifacts).some((item) => !item || item.trust !== "verified_objective_evidence" || typeof item.digest_matches !== "boolean" || !sha256Hex.test(item.hash))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedArray(result.objective_evidence.verifications).forEach(checkedVerificationRecord);
  checkedArray(result.objective_evidence.reviews);
  return result;
}

const diagnosticAuthority = "diagnostic_only_non_authoritative";
const forbiddenRecoveryKeys = ["context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id", "control_lease_id", "lease_id"] as const;

function assertDiagnosticMeta(result: {side_effects?: unknown; authority?: unknown} | null | undefined) {
  if (!result || result.side_effects !== false || result.authority !== diagnosticAuthority) {
    throw new CommandCenterError(200, "invalid_response");
  }
}

export async function capabilityStats(organization: string, project: string, signal?: AbortSignal): Promise<ProjectCapabilityReport> {
  const result = await request<ProjectCapabilityReport>(`${projectPath(project)}/capability-stats`, organization, signal);
  assertDiagnosticMeta(result);
  if (result.project_id !== project || result.untrusted_claims_excluded !== true ||
    !Number.isSafeInteger(result.schema_version) || result.schema_version < 1 ||
    typeof result.statistics_version !== "string" || !result.statistics_version ||
    typeof result.workspace_id !== "string" || !result.workspace_id ||
    !Number.isSafeInteger(result.generated_at) || result.generated_at <= 0 ||
    !Number.isSafeInteger(result.min_recommended_samples) || result.min_recommended_samples < 1 ||
    !result.summary || !Number.isSafeInteger(result.summary.total_tasks) || result.summary.total_tasks < 0 ||
    typeof result.summary.insufficient_sample !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedArray(result.agents);
  checkedArray(result.advisories);
  return result;
}

export async function taskRecoveryEvidence(organization: string, project: string, task: string, signal?: AbortSignal): Promise<RecoveryEvidencePoint> {
  const result = await request<RecoveryEvidencePoint>(`${taskPath(project, task)}/recovery-evidence`, organization, signal);
  assertDiagnosticMeta(result);
  if (!result || typeof result !== "object" ||
    forbiddenRecoveryKeys.some((key) => key in (result as unknown as Record<string, unknown>)) ||
    result.schema_version !== "openagent.recovery-evidence/v1" || result.project_id !== project || result.task_id !== task ||
    !validEventStates.has(result.task_state) ||
    !Number.isSafeInteger(result.task_version) || result.task_version < 1 ||
    !Number.isSafeInteger(result.artifact_version) || result.artifact_version < 0 ||
    typeof result.verified !== "boolean" || typeof result.control_held !== "boolean" || typeof result.quota_deferred !== "boolean" ||
    (result.artifact_version === 0 ? Boolean(result.artifact_hash) || result.verified : typeof result.artifact_hash !== "string" || !sha256Hex.test(result.artifact_hash)) ||
    (result.control_held ? typeof result.control_owner !== "string" || !result.control_owner : Boolean(result.control_owner)) ||
    (result.verification !== undefined && (!result.verification || result.verification.passed !== true || result.verification.artifact_version !== result.artifact_version || result.verification.artifact_hash !== result.artifact_hash)) ||
    (result.review !== undefined && (!result.review || result.review.approved !== true || result.review.artifact_version !== result.artifact_version || result.review.artifact_hash !== result.artifact_hash))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (checkedArray(result.audit_refs).some((ref) => typeof ref !== "string" || !ref)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function compareTaskRecoveryEvidence(organization: string, project: string, task: string, body: RecoveryCompareRequest, signal?: AbortSignal): Promise<RecoveryEvidenceReport> {
  const result = await request<RecoveryEvidenceReport>(`${taskPath(project, task)}/recovery-evidence/compare`, organization, signal, body);
  assertDiagnosticMeta(result);
  if (typeof result.schema !== "string" || !result.schema ||
    typeof result.passed !== "boolean" || typeof result.comparable !== "boolean" || typeof result.objective_ready !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedArray(result.findings);
  return result;
}

export async function diagnoseTaskEvidence(organization: string, project: string, task: string, body: TaskEvidenceDiagnosticRequest, signal?: AbortSignal): Promise<EvidenceDiagnosticReport> {
  const result = await request<EvidenceDiagnosticReport>(`${taskPath(project, task)}/diagnostics/evidence`, organization, signal, body);
  assertDiagnosticMeta(result);
  if (typeof result.passed !== "boolean" || typeof result.claims_consistent !== "boolean" || typeof result.objective_ready !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedArray(result.covered_acceptance);
  checkedArray(result.uncovered_acceptance);
  checkedArray(result.findings);
  return result;
}

export async function diagnoseProjectConflicts(organization: string, project: string, body: ProjectConflictDiagnosticRequest, signal?: AbortSignal): Promise<ConflictDiagnosticReport> {
  const result = await request<ConflictDiagnosticReport>(`${projectPath(project)}/diagnostics/conflicts`, organization, signal, body);
  assertDiagnosticMeta(result);
  if (typeof result.clean !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  checkedArray(result.overlapping_paths);
  checkedArray(result.findings);
  return result;
}

// Reviewer/owner read of verified bytes. The server rejects corrupted or
// unstored content; the client never fetches a path from a task record.
export async function artifactContent(organization: string, project: string, task: string, version: number, signal?: AbortSignal) {
  pathPart(task);
  if (!Number.isSafeInteger(version) || version < 1) {throw new CommandCenterError(200, "invalid_response");}
  const result = await request<ArtifactContent>(`${taskPath(project, task)}/artifacts/${version}/content`, organization, signal);
  if (result?.version !== version || result.verified !== true || typeof result.content !== "string" || result.content_type !== "application/octet-stream" || !Number.isSafeInteger(result.size) || result.size < 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function subscriptions(organization: string, project: string, signal?: AbortSignal) {
  return checkedArray(await request<Subscription[]>(`${projectPath(project)}/subscriptions`, organization, signal)).map((item) => checkedSubscription(item, project));
}

export async function createSubscription(organization: string, project: string, id: string, key: string) {
  pathPart(id);
  const result = checkedSubscription(await request<Subscription>(`${projectPath(project)}/subscriptions`, organization, undefined, {id, start_after: 0}, key), project);
  if (result.id !== id) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export async function pollSubscription(organization: string, project: string, id: string) {
  const result = await request<EventBatch>(`${projectPath(project)}/subscriptions/${pathPart(id)}/poll`, organization, undefined, {limit: 50});
  const sub = checkedSubscription(result?.subscription, project);
  const page = checkedEvents(result?.events, project);
  if (sub.id !== id || typeof result.has_more !== "boolean" || page.some((event) => event.sequence <= sub.cursor || event.sequence > sub.delivered_through)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function acknowledgeSubscription(organization: string, project: string, subscription: Subscription, cursor: number, key: string) {
  checkedSubscription(subscription, project);
  if (!Number.isSafeInteger(cursor) || cursor < subscription.cursor || cursor > subscription.delivered_through) {throw new CommandCenterError(200, "invalid_response");}
  const result = checkedSubscription(await request<Subscription>(`${projectPath(project)}/subscriptions/${pathPart(subscription.id)}/ack`, organization, undefined, {version: subscription.version, cursor}, key), project);
  if (result.id !== subscription.id || result.cursor !== cursor) {throw new CommandCenterError(200, "invalid_response");}
  return result;
}

export interface StreamMessage {
  type: "ready" | "event" | "heartbeat";
  protocol_version: string;
  cursor: number;
  event?: ProjectEvent;
}

export interface StreamClose {
  code: number;
  reason: string;
  clean: boolean;
}

export interface StreamHandlers {
  onMessage: (message: StreamMessage) => void;
  onClose?: (close: StreamClose) => void;
  onError?: (error: unknown) => void;
}

const streamReadyTimeout = 10_000;
const streamIdleTimeout = 45_000;
// Browser WebSocket.close only accepts 1000 or application codes 3000-4999.
export const streamClientTimeoutCode = 4000;
export const streamClientProtocolCode = 4002;

export function streamRetryDelay(attempt: number, random = Math.random()) {
  const step = Math.max(1, Math.min(3, Math.trunc(attempt)));
  const jitter = Math.max(0, Math.min(1, random));
  return Math.round(1000 * 2 ** (step - 1) * (0.8 + 0.4 * jitter));
}

function checkedCursor(value: unknown): number {
  if (!Number.isSafeInteger(value) || (value as number) < 0) {throw new CommandCenterError(200, "invalid_response");}
  return value as number;
}

// Browser WebSocket clients cannot set an Authorization header. The host
// session cookie is the credential; `organization` only selects the tenant
// scope and the server re-checks membership and project read permission.
export function streamPath(organization: string, project: string, after: number, task?: string): string {
  pathPart(organization);
  if (!Number.isSafeInteger(after) || after < 0) {throw new CommandCenterError(200, "invalid_response");}
  const filter = task === undefined ? "" : `&task=${pathPart(task)}`;
  return `${prefix}${projectPath(project)}/stream?organization=${encodeURIComponent(organization)}&after=${after}${filter}`;
}

export function streamURL(organization: string, project: string, after: number, task?: string): string {
  const location = globalThis.location;
  if (!location || (location.protocol !== "https:" && location.protocol !== "http:")) {throw new CommandCenterError(200, "invalid_response");}
  return `${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}${streamPath(organization, project, after, task)}`;
}

// The stream is read-only and cursor-resumable. Every frame carries the
// protocol version and the sequence the client should resume after.
export function parseStreamMessage(raw: string, project: string): StreamMessage {
  if (typeof raw !== "string" || raw.length > 64 * 1024) {throw new CommandCenterError(200, "invalid_response");}
  let data: Record<string, unknown>;
  try {data = JSON.parse(raw);} catch {throw new CommandCenterError(200, "invalid_response");}
  if (!data || (data.type !== "ready" && data.type !== "event" && data.type !== "heartbeat") || data.protocol_version !== "1.0") {
    throw new CommandCenterError(200, "invalid_response");
  }
  const cursor = checkedCursor(data.cursor);
  if (data.type === "event") {
    const event = checkedEvents([data.event as ProjectEvent], project)[0];
    if (event.sequence !== cursor) {throw new CommandCenterError(200, "invalid_response");}
    return {type: "event", protocol_version: "1.0", cursor, event};
  }
  if (data.event !== undefined) {throw new CommandCenterError(200, "invalid_response");}
  return {type: data.type, protocol_version: "1.0", cursor};
}

// Opens one connection. Reconnection, backoff and cursor persistence are the
// caller's responsibility; this function only closes a socket whose payload
// violates the protocol rather than forwarding untrusted data.
export function openEventStream(organization: string, project: string, after: number, handlers: StreamHandlers, task?: string, WebSocketImpl: typeof WebSocket = globalThis.WebSocket) {
  if (typeof WebSocketImpl !== "function") {throw new CommandCenterError(200, "invalid_response");}
  const socket = new WebSocketImpl(streamURL(organization, project, after, task));
  let closed = false;
  let ready = false;
  let cursor = after;
  let watchdog: ReturnType<typeof setTimeout> | undefined;
  const clearWatchdog = () => {if (watchdog !== undefined) {clearTimeout(watchdog); watchdog = undefined;}};
  const stop = (code: number, reason: string, failure?: CommandCenterError) => {
    if (closed) {return;}
    closed = true; clearWatchdog();
    // Set closed first: a synchronous or later browser close callback must
    // not notify the caller a second time or schedule a duplicate reconnect.
    if (failure) {handlers.onError?.(failure);}
    try {socket.close(code, reason);} catch { /* already closed or connecting */ }
    if (failure) {handlers.onClose?.({code, reason, clean: false});}
  };
  const armWatchdog = (delay: number) => {
    clearWatchdog();
    watchdog = setTimeout(() => stop(streamClientTimeoutCode, "stream timeout", new CommandCenterError(0, "stream_timeout")), delay);
  };
  armWatchdog(streamReadyTimeout);
  socket.onmessage = (event) => {
    if (closed) {return;}
    let message: StreamMessage;
    try {
      message = parseStreamMessage(event.data, project);
      // Ready must be first and must echo the exact requested cursor. An
      // unfiltered heartbeat may not silently skip undelivered events.
      if (!ready) {
        if (message.type !== "ready" || message.cursor !== after) {throw new CommandCenterError(200, "invalid_response");}
        ready = true;
      } else if (message.type === "ready" || message.cursor < cursor ||
        (message.type === "event" && (message.cursor <= cursor || (task !== undefined && message.event?.task_id !== task))) ||
        (message.type === "heartbeat" && task === undefined && message.cursor !== cursor)) {
        throw new CommandCenterError(200, "invalid_response");
      }
      cursor = message.cursor;
    } catch {
      stop(streamClientProtocolCode, "invalid message", new CommandCenterError(200, "invalid_response"));
      return;
    }
    armWatchdog(streamIdleTimeout);
    handlers.onMessage(message);
  };
  socket.onerror = () => {if (!closed) {handlers.onError?.(new CommandCenterError(0, "network_error"));}};
  socket.onclose = (event) => {
    if (closed) {return;}
    closed = true; clearWatchdog();
    handlers.onClose?.({code: event.code, reason: event.reason, clean: event.wasClean});
  };
  return () => stop(1000, "client closed");
}

const policyEffects = new Set(["allow", "deny"]);
const policyActions = new Set(["*", "task.create", "adapter.register", "execution.start", "webhook.deliver", "artifact.publish"]);
const proposalKinds = new Set(["role_update", "tenant_policy"]);
const proposalStatuses = new Set(["pending", "approved", "rejected"]);

function validPolicyValues(value: NewTenantPolicy) {
  const {max_budget_cents = 0, max_rate_per_minute = 0, allowed_adapter_kinds = [], priority = 100, version = 0} = value;
  return policyActions.has(value.action) && policyEffects.has(value.effect) &&
    Number.isSafeInteger(max_budget_cents) && max_budget_cents >= 0 &&
    Number.isSafeInteger(max_rate_per_minute) && max_rate_per_minute >= 0 &&
    Number.isSafeInteger(priority) && priority >= 1 && priority <= 1000 &&
    Number.isSafeInteger(version) && version >= 0 &&
    (value.active === undefined || typeof value.active === "boolean") &&
    Array.isArray(allowed_adapter_kinds) && allowed_adapter_kinds.every((kind) => typeof kind === "string" && kind.trim());
}

function checkedTenantPolicy(value: TenantPolicy, expectedWorkspace: string, expectedID?: string): TenantPolicy {
  const {workspace_id = "", max_budget_cents = 0, max_rate_per_minute = 0} = value ?? {};
  if (!value || typeof value.id !== "string" || !value.id || typeof value.tenant_id !== "string" || !value.tenant_id ||
    (workspace_id !== expectedWorkspace && (workspace_id !== "" || expectedID !== undefined)) ||
    (expectedID !== undefined && value.id !== expectedID) || !validPolicyValues(value) ||
    !Number.isSafeInteger(value.priority) || value.priority < 1 ||
    typeof value.active !== "boolean" || !Number.isSafeInteger(value.version) || value.version < 1 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at < 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  return {...value, workspace_id, max_budget_cents, max_rate_per_minute};
}

function checkedOrgProposal(value: OrgProposal, workspace: string, expectedID?: string): OrgProposal {
  if (!value || value.workspace_id !== workspace || typeof value.id !== "string" || !value.id ||
    (expectedID !== undefined && value.id !== expectedID) ||
    !proposalKinds.has(value.kind) || !proposalStatuses.has(value.status) ||
    typeof value.project_id !== "string" || !value.project_id ||
    typeof value.advisory_code !== "string" || !value.advisory_code ||
    typeof value.statistics_version !== "string" || !value.statistics_version ||
    typeof value.target_id !== "string" || !value.target_id ||
    typeof value.summary !== "string" || !value.summary.trim() ||
    !Number.isSafeInteger(value.version) || value.version < 1 ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  if (value.kind === "tenant_policy") {
    if (!value.policy || value.role_update !== undefined || value.policy.id !== value.target_id ||
      value.policy.workspace_id !== workspace || !validPolicyValues(value.policy)) {
      throw new CommandCenterError(200, "invalid_response");
    }
  } else {
    const role = value.role_update;
    if (!role || value.policy !== undefined || !Number.isSafeInteger(role.version) || role.version < 1 ||
      (role.active !== undefined && typeof role.active !== "boolean") ||
      (role.io_contract !== undefined && (!role.io_contract || typeof role.io_contract !== "object" || Array.isArray(role.io_contract)))) {
      throw new CommandCenterError(200, "invalid_response");
    }
    checkedRoleSpecInput({...role, id: value.target_id});
  }
  return value;
}

export async function tenantPolicies(organization: string, workspace: string, signal?: AbortSignal): Promise<TenantPolicy[]> {
  const result = await request<TenantPolicy[]>(`${workspacePath(workspace)}/policies`, organization, signal);
  return checkedArray(result).map((policy) => checkedTenantPolicy(policy, workspace));
}

export async function upsertTenantPolicy(organization: string, workspace: string, policy: NewTenantPolicy, idempotencyKey: string): Promise<TenantPolicy> {
  if (!policy || !policy.id) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(policy.id);
  const result = await request<TenantPolicy>(`${workspacePath(workspace)}/policies`, organization, undefined, {...policy, workspace_id: workspace}, idempotencyKey);
  return checkedTenantPolicy(result, workspace, policy.id);
}

export async function orgProposals(organization: string, workspace: string, signal?: AbortSignal): Promise<OrgProposal[]> {
  const result = await request<OrgProposal[]>(`${workspacePath(workspace)}/proposals`, organization, signal);
  return checkedArray(result).map((proposal) => checkedOrgProposal(proposal, workspace));
}

export async function createOrgProposal(organization: string, workspace: string, proposal: NewOrgProposal, idempotencyKey: string): Promise<OrgProposal> {
  if (!proposal || !proposal.id) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(proposal.id);
  const result = await request<OrgProposal>(`${workspacePath(workspace)}/proposals`, organization, undefined, proposal, idempotencyKey);
  return checkedOrgProposal(result, workspace, proposal.id);
}

export async function decideOrgProposal(organization: string, workspace: string, proposalId: string, version: number, approve: boolean, reason: string, idempotencyKey: string): Promise<OrgProposal> {
  if (!Number.isSafeInteger(version) || version < 1 || !reason.trim()) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<OrgProposal>(
    `${workspacePath(workspace)}/proposals/${pathPart(proposalId)}/decide`,
    organization,
    undefined,
    {version, approve, reason},
    idempotencyKey,
  );
  const validated = checkedOrgProposal(result, workspace, proposalId);
  const expectedStatus = approve ? "approved" : "rejected";
  if (validated.status !== expectedStatus || validated.version <= version) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return validated;
}

function checkedHarnessHandoffRecord(value: HarnessHandoffRecord, project: string, taskId: string): HarnessHandoffRecord {
  if (!value || value.project_id !== project || value.task_id !== taskId ||
    typeof value.id !== "string" || !value.id ||
    typeof value.to_actor !== "string" || !value.to_actor ||
    typeof value.to_adapter_id !== "string" || !value.to_adapter_id ||
    typeof value.reason !== "string" || !value.reason.trim() ||
    !Number.isSafeInteger(value.task_version) || value.task_version < 1 ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0 ||
    !value.checkpoint) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const cp = value.checkpoint as RecoveryEvidencePoint & {
    context_text?: unknown;
    file_snapshot?: unknown[];
    agent_claim_in_objective?: unknown;
  };
  if (cp.project_id !== project || cp.task_id !== taskId ||
    cp.authority !== "diagnostic_only_non_authoritative" ||
    cp.context_text !== undefined || (Array.isArray(cp.file_snapshot) && cp.file_snapshot.length > 0) ||
    Boolean(cp.agent_claim_in_objective)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.task !== undefined) {
    if (value.task.id !== taskId || value.task.project_id !== project || value.task.state !== "ready" || value.task.assigned_claimant !== value.to_actor) {
      throw new CommandCenterError(200, "invalid_response");
    }
  }
  return value;
}

export async function handoffExecution(organization: string, project: string, taskId: string, input: HarnessHandoffInput, idempotencyKey: string): Promise<HarnessHandoffRecord> {
  if (!Number.isSafeInteger(input.version) || input.version < 1 || !input.target_actor || !input.target_adapter_id || !input.reason.trim()) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(input.target_actor);
  pathPart(input.target_adapter_id);
  const result = await request<HarnessHandoffRecord>(
    `${projectPath(project)}/tasks/${pathPart(taskId)}/harness-handoff`,
    organization,
    undefined,
    input,
    idempotencyKey,
  );
  const validated = checkedHarnessHandoffRecord(result, project, taskId);
  if (!validated.task || validated.to_actor !== input.target_actor || validated.to_adapter_id !== input.target_adapter_id) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return validated;
}

export async function harnessHandoffs(organization: string, project: string, taskId: string, signal?: AbortSignal): Promise<HarnessHandoffRecord[]> {
  const result = await request<HarnessHandoffRecord[]>(
    `${projectPath(project)}/tasks/${pathPart(taskId)}/harness-handoffs`,
    organization,
    signal,
  );
  return checkedArray(result).map((record) => checkedHarnessHandoffRecord(record, project, taskId));
}

export async function ideWorkspace(organization: string, project: string, taskId?: string, signal?: AbortSignal): Promise<IDEWorkspaceView> {
  const query = taskId ? `?task=${pathPart(taskId)}` : "";
  const result = await request<IDEWorkspaceView>(`${projectPath(project)}/ide-workspace${query}`, organization, signal);
  if (!result || result.side_effects !== false || result.protocol_version !== "1.0" ||
    !result.project || result.project.id !== project ||
    !result.graph || !Array.isArray(result.graph.tasks) || !Array.isArray(result.graph.dependencies) ||
    !Array.isArray(result.scoped_artifacts) || !Array.isArray(result.transcripts) ||
    !Array.isArray(result.adapters) || !Array.isArray(result.executions) || !Array.isArray(result.harness_handoffs)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (taskId !== undefined && result.task_id !== undefined && result.task_id !== taskId) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (result.adapters.some((adp) => Boolean((adp as unknown as Record<string, unknown>).credential_ref))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (result.executions.some((ex) => !ex || typeof ex !== "object" ||
    (ex.termination_unconfirmed !== undefined && typeof ex.termination_unconfirmed !== "boolean"))) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return result;
}

export async function workspaceAgents(organization: string, workspace: string, signal?: AbortSignal): Promise<AgentIdentity[]> {
  const result = await request<AgentIdentity[]>(`${workspacePath(workspace)}/agents`, organization, signal);
  return checkedArray(result).filter((item) => {
    if (!item || typeof item.id !== "string" || !item.id || typeof item.name !== "string" || typeof item.active !== "boolean") {
      throw new CommandCenterError(200, "invalid_response");
    }
    return true;
  });
}

function checkedTeam(value: Team, workspace: string, expectedID?: string): Team {
  if (!value || value.workspace_id !== workspace || typeof value.id !== "string" || !value.id ||
    (expectedID !== undefined && value.id !== expectedID) ||
    typeof value.name !== "string" || !value.name.trim() ||
    typeof value.active !== "boolean" || !Number.isSafeInteger(value.version) || value.version < 1 ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.id);
  return value;
}

function checkedTeamAssignment(value: TeamAssignment, workspace: string, expectedTeamID?: string): TeamAssignment {
  if (!value || value.workspace_id !== workspace ||
    typeof value.team_id !== "string" || !value.team_id ||
    (expectedTeamID !== undefined && value.team_id !== expectedTeamID) ||
    typeof value.project_id !== "string" || !value.project_id ||
    typeof value.agent_id !== "string" || !value.agent_id ||
    typeof value.role_id !== "string" || !value.role_id ||
    typeof value.active !== "boolean" || typeof value.available_for_planning !== "boolean" ||
    !Number.isSafeInteger(value.version) || value.version < 1 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(value.team_id);
  pathPart(value.project_id);
  pathPart(value.agent_id);
  pathPart(value.role_id);
  return value;
}

export async function teamMatrix(organization: string, workspace: string, signal?: AbortSignal): Promise<TeamMatrix> {
  const result = await request<TeamMatrix>(`${workspacePath(workspace)}/team-matrix`, organization, signal);
  if (!result || result.workspace_id !== workspace || result.authority !== "human_planning_non_authoritative" || result.side_effects !== false ||
    !Array.isArray(result.teams) || !Array.isArray(result.assignments)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return {
    ...result,
    teams: result.teams.map((item) => checkedTeam(item, workspace)),
    assignments: result.assignments.map((item) => checkedTeamAssignment(item, workspace)),
  };
}

export async function createTeam(organization: string, workspace: string, input: NewTeam, idempotencyKey: string): Promise<Team> {
  if (!input || !input.id || !input.name.trim()) {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(input.id);
  const result = await request<Team>(`${workspacePath(workspace)}/teams`, organization, undefined, input, idempotencyKey);
  return checkedTeam(result, workspace, input.id);
}

export async function updateTeam(organization: string, workspace: string, teamID: string, input: UpdateTeam, idempotencyKey: string): Promise<Team> {
  if (!input || !Number.isSafeInteger(input.version) || input.version < 1 || !input.name.trim()) {
    throw new CommandCenterError(200, "invalid_response");
  }
  const result = await request<Team>(`${workspacePath(workspace)}/teams/${pathPart(teamID)}`, organization, undefined, input, idempotencyKey);
  const validated = checkedTeam(result, workspace, teamID);
  if (validated.version <= input.version) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return validated;
}

export async function setTeamAssignment(organization: string, workspace: string, teamID: string, input: SetTeamAssignmentInput, idempotencyKey: string): Promise<TeamAssignment> {
  if (!input || !input.project_id || !input.agent_id || !input.role_id || !Number.isSafeInteger(input.version) || input.version < 0 || typeof input.active !== "boolean") {
    throw new CommandCenterError(200, "invalid_response");
  }
  pathPart(input.project_id);
  pathPart(input.agent_id);
  pathPart(input.role_id);
  const result = await request<TeamAssignment>(`${workspacePath(workspace)}/teams/${pathPart(teamID)}/assignments`, organization, undefined, input, idempotencyKey);
  const validated = checkedTeamAssignment(result, workspace, teamID);
  if (validated.version <= input.version) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return validated;
}

// ADR-0038 M2: objections against recorded human decisions.
const objectionKinds = new Set(["review_reject", "request_revision", "reassignment", "cancel_request"]);
const objectionStatuses = new Set(["pending", "accepted", "rejected"]);

function checkedObjection(value: Objection, project: string, task: string): Objection {
  if (!value || value.project_id !== project || value.task_id !== task || typeof value.message_id !== "string" || !value.message_id ||
    !Number.isSafeInteger(value.message_sequence) || value.message_sequence <= 0 || !objectionStatuses.has(value.status) ||
    !Array.isArray(value.evidence_refs) || !Number.isSafeInteger(value.disposition_version) || value.disposition_version < 0 ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0 || typeof value.raised_by !== "string" || !value.raised_by) {
    throw new CommandCenterError(200, "invalid_response");
  }
  // Redacting the source message clears its payload, so a redacted objection
  // no longer carries decision_kind or decision_version. Only live objections
  // must bind a known decision kind and a positive decision version.
  if (!value.redacted && (!objectionKinds.has(value.decision_kind) || !Number.isSafeInteger(value.decision_version) || value.decision_version <= 0)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.status === "pending" && value.disposition_version !== 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.status !== "pending" && (value.disposition_version !== 1 || !value.decided_by || !value.decided_at)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function listObjections(organization: string, project: string, task: string, signal?: AbortSignal): Promise<Objection[]> {
  pathPart(task);
  const result = await request<Objection[]>(`${taskPath(project, task)}/objections?after=0&limit=100`, organization, signal);
  const items = checkedArray(result);
  let previous = 0;
  return items.map((item) => {
    const objection = checkedObjection(item, project, task);
    if (objection.message_sequence <= previous) {throw new CommandCenterError(200, "invalid_response");}
    previous = objection.message_sequence;
    return objection;
  });
}

export async function disposeObjection(organization: string, project: string, task: string, messageID: string, version: number, status: "accepted" | "rejected", reason: string, idempotencyKey: string): Promise<Objection> {
  pathPart(task);
  pathPart(messageID);
  if (!Number.isSafeInteger(version) || version < 0 || (status !== "accepted" && status !== "rejected") || !reason.trim() || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<Objection>(`${taskPath(project, task)}/objections/${pathPart(messageID)}/disposition`, organization, undefined, {version, status, reason}, idempotencyKey);
  const objection = checkedObjection(result, project, task);
  if (objection.message_id !== messageID || objection.status !== status || objection.disposition_version !== version + 1) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return objection;
}

// ADR-0038 M3: immutable task context notes promoted from task chat.
function checkedContextNote(value: TaskContextNote, project: string, task: string): TaskContextNote {
  if (!value || value.project_id !== project || value.task_id !== task || typeof value.id !== "string" || !value.id ||
    typeof value.message_id !== "string" || !value.message_id || !Number.isSafeInteger(value.message_version) || value.message_version <= 0 ||
    typeof value.content !== "string" || typeof value.promoted_by !== "string" || !value.promoted_by ||
    !Number.isSafeInteger(value.created_at) || value.created_at <= 0) {
    throw new CommandCenterError(200, "invalid_response");
  }
  if (value.redacted_at !== undefined && (value.redacted_at <= 0 || value.content !== "")) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function listContextNotes(organization: string, project: string, task: string, signal?: AbortSignal): Promise<TaskContextNote[]> {
  pathPart(task);
  const result = await request<TaskContextNote[]>(`${taskPath(project, task)}/context-notes`, organization, signal);
  const items = checkedArray(result);
  if (items.length > 200) {throw new CommandCenterError(200, "invalid_response");}
  return items.map((item) => checkedContextNote(item, project, task));
}

export async function promoteContextNote(organization: string, project: string, task: string, messageID: string, messageVersion: number, idempotencyKey: string): Promise<TaskContextNote> {
  pathPart(task);
  pathPart(messageID);
  if (!Number.isSafeInteger(messageVersion) || messageVersion <= 0 || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<TaskContextNote>(`${taskPath(project, task)}/context-notes`, organization, undefined, {message_id: messageID, message_version: messageVersion}, idempotencyKey);
  const note = checkedContextNote(result, project, task);
  if (note.message_id !== messageID || note.message_version !== messageVersion) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return note;
}

// ADR-0038 M4: versioned, human-reviewed knowledge entries.
const knowledgeKinds = new Set(["task_summary", "role_playbook", "code_convention"]);
const knowledgeStatuses = new Set(["draft", "published", "rejected", "deprecated", "revoked"]);

function validKnowledgePrivacy(value: KnowledgeEntry | KnowledgeEntryVersion): boolean {
  if (value.redacted_at === undefined) {return value.redacted_by === undefined && value.redaction_reason === undefined;}
  return Number.isSafeInteger(value.redacted_at) && value.redacted_at > 0 &&
    typeof value.redacted_by === "string" && Boolean(value.redacted_by) &&
    (value.redaction_reason === "privacy" || value.redaction_reason === "confidential") &&
    value.title === "" && value.content === "" && Array.isArray(value.evidence_refs) && value.evidence_refs.length === 0;
}

function checkedKnowledgeEntry(value: KnowledgeEntry, workspace: string, expectedID?: string): KnowledgeEntry {
  if (!value || value.workspace_id !== workspace || typeof value.id !== "string" || !value.id ||
    (expectedID !== undefined && value.id !== expectedID) || !knowledgeKinds.has(value.kind) || !knowledgeStatuses.has(value.status) ||
    typeof value.title !== "string" || typeof value.content !== "string" || !Array.isArray(value.evidence_refs) ||
    !Number.isSafeInteger(value.version) || value.version < 1 || !Number.isSafeInteger(value.proposed_at) || value.proposed_at <= 0 ||
    !Number.isSafeInteger(value.updated_at) || value.updated_at <= 0 || !validKnowledgePrivacy(value)) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return value;
}

export async function listKnowledge(organization: string, workspace: string, signal?: AbortSignal): Promise<KnowledgeEntry[]> {
  const result = await request<KnowledgeEntry[]>(`${workspacePath(workspace)}/knowledge`, organization, signal);
  return checkedArray(result).map((entry) => checkedKnowledgeEntry(entry, workspace));
}

export async function submitKnowledgeDraft(organization: string, project: string, draft: NewKnowledgeDraft, idempotencyKey: string): Promise<KnowledgeEntry> {
  if (!draft || !draft.id || !knowledgeKinds.has(draft.kind) || !draft.title.trim() || !draft.content.trim() ||
    !Array.isArray(draft.evidence_refs) || draft.evidence_refs.length === 0 || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  pathPart(draft.id);
  const result = await request<KnowledgeEntry>(`${projectPath(project)}/knowledge`, organization, undefined, draft, idempotencyKey);
  if (!result) {throw new CommandCenterError(200, "invalid_response");}
  const entry = checkedKnowledgeEntry(result, result.workspace_id, draft.id);
  if (entry.project_id !== project || entry.status !== "draft") {throw new CommandCenterError(200, "invalid_response");}
  return entry;
}

export async function decideKnowledgeEntry(organization: string, workspace: string, entryID: string, version: number, approve: boolean, reason: string, idempotencyKey: string): Promise<KnowledgeEntry> {
  if (!Number.isSafeInteger(version) || version < 1 || !reason.trim() || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<KnowledgeEntry>(`${workspacePath(workspace)}/knowledge/${pathPart(entryID)}/decide`, organization, undefined, {version, approve, reason}, idempotencyKey);
  const entry = checkedKnowledgeEntry(result, workspace, entryID);
  const expected = approve ? "published" : "rejected";
  if (entry.status !== expected || entry.version <= version) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return entry;
}

export async function deprecateKnowledgeEntry(organization: string, workspace: string, entryID: string, version: number, reason: string, idempotencyKey: string): Promise<KnowledgeEntry> {
  if (!Number.isSafeInteger(version) || version < 1 || !reason.trim() || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<KnowledgeEntry>(`${workspacePath(workspace)}/knowledge/${pathPart(entryID)}/deprecate`, organization, undefined, {version, reason}, idempotencyKey);
  const entry = checkedKnowledgeEntry(result, workspace, entryID);
  if (entry.status !== "deprecated" || entry.version <= version) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return entry;
}

export async function revokeKnowledgeEntry(organization: string, workspace: string, entryID: string, version: number, reason: string, idempotencyKey: string): Promise<KnowledgeEntry> {
  if (!Number.isSafeInteger(version) || version < 1 || !reason.trim() || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<KnowledgeEntry>(`${workspacePath(workspace)}/knowledge/${pathPart(entryID)}/revoke`, organization, undefined, {version, reason}, idempotencyKey);
  const entry = checkedKnowledgeEntry(result, workspace, entryID);
  if (entry.status !== "revoked" || entry.version <= version || entry.content !== "" || entry.title !== "") {
    throw new CommandCenterError(200, "invalid_response");
  }
  return entry;
}

export async function redactKnowledgeEntry(organization: string, workspace: string, entryID: string, version: number, reason: "privacy" | "confidential", idempotencyKey: string): Promise<KnowledgeEntry> {
  if (!Number.isSafeInteger(version) || version < 1 || (reason !== "privacy" && reason !== "confidential") || !idempotencyKey) {
    throw new CommandCenterError(400, "validation");
  }
  const result = await request<KnowledgeEntry>(`${workspacePath(workspace)}/knowledge/${pathPart(entryID)}/redact`, organization, undefined, {version, reason}, idempotencyKey);
  const entry = checkedKnowledgeEntry(result, workspace, entryID);
  if (!entry.redacted_at || entry.version <= version || entry.redaction_reason !== reason) {
    throw new CommandCenterError(200, "invalid_response");
  }
  return entry;
}

export async function knowledgeEntryVersions(organization: string, workspace: string, entryID: string, signal?: AbortSignal): Promise<KnowledgeEntryVersion[]> {
  const result = await request<KnowledgeEntryVersion[]>(`${workspacePath(workspace)}/knowledge/${pathPart(entryID)}/versions`, organization, signal);
  return checkedArray(result).map((version) => {
    if (!version || version.workspace_id !== workspace || version.entry_id !== entryID || !knowledgeKinds.has(version.kind) ||
      !Number.isSafeInteger(version.version) || version.version < 1 || typeof version.title !== "string" || typeof version.content !== "string" ||
      !Array.isArray(version.evidence_refs) || typeof version.published_by !== "string" || !Number.isSafeInteger(version.published_at) || version.published_at <= 0 || !validKnowledgePrivacy(version)) {
      throw new CommandCenterError(200, "invalid_response");
    }
    return version;
  });
}

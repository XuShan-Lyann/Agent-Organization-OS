// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

const currentSchemaVersion = 42

// Separate, namespaced tables avoid colliding with OpenAgent's existing
// educational Task model. The schema is SQLite-specific for this milestone.
const schema = `
CREATE TABLE IF NOT EXISTS cc_project (
  tenant_id TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived','cancelled')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_at INTEGER NOT NULL, PRIMARY KEY(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_mock_harness (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, id TEXT NOT NULL,
  PRIMARY KEY(tenant_id, project_id, id),
  FOREIGN KEY(tenant_id, project_id) REFERENCES cc_project(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_task (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, id TEXT NOT NULL,
  title TEXT NOT NULL, objective TEXT NOT NULL, acceptance TEXT NOT NULL, state TEXT NOT NULL,
  version INTEGER NOT NULL CHECK(version > 0), budget INTEGER NOT NULL CHECK(budget > 0),
  usage INTEGER NOT NULL DEFAULT 0 CHECK(usage >= 0 AND usage <= budget),
  claimant TEXT NOT NULL DEFAULT '', lease_id TEXT NOT NULL DEFAULT '',
  lease_expires INTEGER NOT NULL DEFAULT 0, artifact_hash TEXT NOT NULL DEFAULT '',
  evidence TEXT NOT NULL DEFAULT '', review_reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(tenant_id, project_id, id),
  FOREIGN KEY(tenant_id, project_id) REFERENCES cc_project(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_dependency (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  depends_on TEXT NOT NULL, CHECK(task_id <> depends_on),
  PRIMARY KEY(tenant_id, project_id, task_id, depends_on),
  FOREIGN KEY(tenant_id, project_id, task_id) REFERENCES cc_task(tenant_id, project_id, id),
  FOREIGN KEY(tenant_id, project_id, depends_on) REFERENCES cc_task(tenant_id, project_id, id)
);
CREATE TABLE IF NOT EXISTS cc_command (
  tenant_id TEXT NOT NULL, actor_id TEXT NOT NULL, actor_kind TEXT NOT NULL,
  idempotency_key TEXT NOT NULL, fingerprint TEXT NOT NULL, response TEXT NOT NULL,
  PRIMARY KEY(tenant_id, actor_id, actor_kind, idempotency_key)
);
CREATE TABLE IF NOT EXISTS cc_event (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
  trace_id TEXT NOT NULL,
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  actor TEXT NOT NULL, type TEXT NOT NULL, state TEXT NOT NULL,
  task_version INTEGER NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS cc_event_scope ON cc_event(tenant_id, project_id, sequence);
`

// Version two adds explicit governance and workspace bindings without
// automatically assigning pre-governance projects to a guessed owner.
const governanceSchema = `
CREATE TABLE IF NOT EXISTS cc_organization (
  id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL, owner_id TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS cc_org_member (
  tenant_id TEXT NOT NULL, actor_id TEXT NOT NULL,
  PRIMARY KEY(tenant_id, actor_id),
  FOREIGN KEY(tenant_id) REFERENCES cc_organization(id)
);
CREATE TABLE IF NOT EXISTS cc_workspace (
  tenant_id TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived','cancelled')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_at INTEGER NOT NULL, PRIMARY KEY(tenant_id, id),
  FOREIGN KEY(tenant_id) REFERENCES cc_organization(id)
);
CREATE TABLE IF NOT EXISTS cc_workspace_member (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, actor_id TEXT NOT NULL,
  role TEXT NOT NULL CHECK(role IN ('operator','reviewer','viewer')),
  PRIMARY KEY(tenant_id, workspace_id, actor_id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id),
  FOREIGN KEY(tenant_id, actor_id) REFERENCES cc_org_member(tenant_id, actor_id)
);
CREATE TABLE IF NOT EXISTS cc_project_workspace (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, workspace_id TEXT NOT NULL,
  PRIMARY KEY(tenant_id, project_id),
  FOREIGN KEY(tenant_id, project_id) REFERENCES cc_project(tenant_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_agent_identity (
  tenant_id TEXT NOT NULL, id TEXT NOT NULL, workspace_id TEXT NOT NULL,
  name TEXT NOT NULL, active INTEGER NOT NULL CHECK(active IN (0,1)),
  created_at INTEGER NOT NULL, PRIMARY KEY(tenant_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_governance_event (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL, actor_id TEXT NOT NULL, subject_id TEXT NOT NULL,
  action TEXT NOT NULL, detail TEXT NOT NULL, created_at INTEGER NOT NULL,
  FOREIGN KEY(tenant_id) REFERENCES cc_organization(id)
);
CREATE INDEX IF NOT EXISTS cc_governance_scope ON cc_governance_event(tenant_id, sequence);
CREATE INDEX IF NOT EXISTS cc_project_workspace_scope ON cc_project_workspace(tenant_id, workspace_id);
`

// Version three introduces accounting and immutable artifact/review records.
// Legacy data is imported only as historical metadata, not verified evidence.
const accountingSchema = `
ALTER TABLE cc_task ADD COLUMN artifact_version INTEGER NOT NULL DEFAULT 0 CHECK(artifact_version >= 0 AND artifact_version <= 100);
CREATE UNIQUE INDEX IF NOT EXISTS cc_project_workspace_binding ON cc_project_workspace(tenant_id,project_id,workspace_id);
CREATE TABLE cc_workspace_budget (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL,
  limit_units INTEGER NOT NULL CHECK(limit_units >= 0),
  reserved_units INTEGER NOT NULL CHECK(reserved_units >= 0),
  spent_units INTEGER NOT NULL CHECK(spent_units >= 0 AND spent_units <= limit_units),
  version INTEGER NOT NULL CHECK(version > 0),
  CHECK(reserved_units <= limit_units - spent_units),
  PRIMARY KEY(tenant_id,workspace_id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
);
CREATE TABLE cc_task_allocation (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL, reserved_units INTEGER NOT NULL CHECK(reserved_units >= 0),
  spent_units INTEGER NOT NULL CHECK(spent_units >= 0),
  PRIMARY KEY(tenant_id,project_id,task_id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,project_id,workspace_id) REFERENCES cc_project_workspace(tenant_id,project_id,workspace_id)
);
CREATE TABLE cc_budget_event (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  actor TEXT NOT NULL, type TEXT NOT NULL, delta_reserved INTEGER NOT NULL,
  delta_spent INTEGER NOT NULL, limit_after INTEGER NOT NULL, reserved_after INTEGER NOT NULL,
  spent_after INTEGER NOT NULL, budget_version INTEGER NOT NULL, created_at INTEGER NOT NULL,
  UNIQUE(tenant_id,workspace_id,budget_version),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace_budget(tenant_id,workspace_id)
);
CREATE INDEX cc_budget_event_scope ON cc_budget_event(tenant_id,workspace_id,sequence);
CREATE TABLE cc_artifact_version (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  version INTEGER NOT NULL CHECK(version > 0 AND version <= 100), task_version INTEGER NOT NULL CHECK(task_version > 0),
  hash TEXT NOT NULL, evidence TEXT NOT NULL, usage INTEGER NOT NULL CHECK(usage >= 0),
  submitted_by TEXT NOT NULL, source TEXT NOT NULL CHECK(source IN ('mock_fixture','legacy_import')),
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,task_id,version),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id)
);
CREATE TABLE cc_review_record (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  artifact_version INTEGER NOT NULL, task_version INTEGER NOT NULL CHECK(task_version > 0),
  artifact_hash TEXT NOT NULL, reviewer_id TEXT NOT NULL, approved INTEGER NOT NULL CHECK(approved IN (0,1)),
  reason TEXT NOT NULL, source TEXT NOT NULL CHECK(source IN ('human_review','legacy_import')),
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,task_id,artifact_version),
  FOREIGN KEY(tenant_id,project_id,task_id,artifact_version) REFERENCES cc_artifact_version(tenant_id,project_id,task_id,version)
);
CREATE TABLE cc_revision_record (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  task_version INTEGER NOT NULL CHECK(task_version > 0), artifact_version INTEGER NOT NULL,
  requested_by TEXT NOT NULL, reason TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,task_id,task_version),
  UNIQUE(tenant_id,project_id,task_id,artifact_version),
  FOREIGN KEY(tenant_id,project_id,task_id,artifact_version) REFERENCES cc_review_record(tenant_id,project_id,task_id,artifact_version)
);
`

// Version four adds independent human-owned read cursors. These records are
// not queues, execution triggers, or permission grants.
const subscriptionSchema = `
CREATE TABLE cc_event_subscription (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, actor_id TEXT NOT NULL, id TEXT NOT NULL,
  cursor INTEGER NOT NULL CHECK(cursor >= 0),
  delivered_through INTEGER NOT NULL CHECK(delivered_through >= cursor),
  version INTEGER NOT NULL CHECK(version > 0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,actor_id,id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
);
`

// Version five records explicit human session control and the cancellation
// handshake. Existing tasks have no active control lease and no pending
// cancellation, which is represented by the column defaults.
const controlSchema = `
ALTER TABLE cc_task ADD COLUMN control_owner TEXT NOT NULL DEFAULT '';
ALTER TABLE cc_task ADD COLUMN control_lease_id TEXT NOT NULL DEFAULT '';
ALTER TABLE cc_task ADD COLUMN control_expires INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cc_task ADD COLUMN prior_state TEXT NOT NULL DEFAULT '';
`

// Version six stores bounded, content-addressed artifact bytes in the same
// dedicated database. Content is immutable and cannot become a review input
// after a decision has already been recorded for that artifact version.
const artifactContentSchema = `
CREATE TABLE cc_artifact_content (
  tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  version INTEGER NOT NULL CHECK(version > 0 AND version <= 100),
  hash TEXT NOT NULL, size INTEGER NOT NULL CHECK(size >= 0 AND size <= 65536),
  content_type TEXT NOT NULL CHECK(content_type = 'application/octet-stream'),
  content BLOB NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,task_id,version),
  FOREIGN KEY(tenant_id,project_id,task_id,version) REFERENCES cc_artifact_version(tenant_id,project_id,task_id,version)
);
`

// Version seven adds the opt-in execution plane: a declarative adapter
// registry (connection kind, capabilities, workspace policy and an opaque
// credential reference) plus a bounded execution record per task. Adapter
// configuration never contains credential material and the one-running-
// execution constraint is enforced by a partial unique index.
const runtimeSchema = `
CREATE TABLE cc_adapter (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('local','ssh')),
  version TEXT NOT NULL, capabilities TEXT NOT NULL, config TEXT NOT NULL,
  credential_ref TEXT NOT NULL,
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
  health TEXT NOT NULL CHECK(health IN ('unknown','healthy','unhealthy')),
  health_detail TEXT NOT NULL DEFAULT '', health_checked_at INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
);
CREATE TABLE cc_execution (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, project_id TEXT NOT NULL,
  task_id TEXT NOT NULL, adapter_id TEXT NOT NULL, id TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('running','succeeded','failed','cancelled','timed_out')),
  exit_code INTEGER NOT NULL, output TEXT NOT NULL,
  output_truncated INTEGER NOT NULL CHECK(output_truncated IN (0,1)),
  duration_ms INTEGER NOT NULL CHECK(duration_ms >= 0), error TEXT NOT NULL DEFAULT '',
  requested_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,project_id,task_id,id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,workspace_id,adapter_id) REFERENCES cc_adapter(tenant_id,workspace_id,id)
);
CREATE UNIQUE INDEX cc_execution_active ON cc_execution(tenant_id,project_id,task_id) WHERE state='running';
CREATE INDEX cc_execution_scope ON cc_execution(tenant_id,project_id,task_id,created_at);
`

// Version eight adds an append-only collaboration message log. Messages are
// never task commands: a natural-language message cannot change state, budget,
// permissions or system instructions. Structured payloads are validated and
// canonicalized before they are stored, and every append emits one event for
// the existing realtime stream.
const messageSchema = `
CREATE TABLE cc_message (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  message_type TEXT NOT NULL CHECK(message_type IN ('message.send','request.help','request.tool','proposal.replan','observation','evidence.submit','approval.request')),
  actor_id TEXT NOT NULL,
  actor_kind TEXT NOT NULL CHECK(actor_kind IN ('human','mock_harness')),
  trace_id TEXT NOT NULL,
  causation_id TEXT NOT NULL DEFAULT '',
  protocol_version TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
);
CREATE INDEX cc_message_scope ON cc_message(tenant_id,project_id,sequence);
CREATE INDEX cc_message_task ON cc_message(tenant_id,project_id,task_id,sequence);
`

// Version nine adds workspace-scoped access tokens for external MCP clients and
// an append-only audit row for every tool call. Tokens store only a SHA-256
// hash and a non-secret hint; the plaintext is returned once at creation. A
// token never carries its own authority: every call re-reads current workspace
// membership and role, so revocation and membership changes take effect
// immediately.
const accessTokenSchema = `
CREATE TABLE cc_access_token (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  hint TEXT NOT NULL,
  scopes TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  last_used_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
);
CREATE INDEX cc_access_token_scope ON cc_access_token(tenant_id,workspace_id,created_at);
CREATE TABLE cc_mcp_call (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id TEXT NOT NULL,
  token_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  tool TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL CHECK(outcome IN ('started','ok','error')),
  error_code TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  FOREIGN KEY(tenant_id,token_id) REFERENCES cc_access_token(tenant_id,id)
);
CREATE INDEX cc_mcp_call_token ON cc_mcp_call(tenant_id,token_id,sequence);
`

// Version twenty-one adds a cold audit archive. MCP calls older than the hot
// retention window are moved here before their active row is deleted, so the
// active audit table stays bounded without silently discarding the evidence.
// The archive keeps the token hint because token metadata has its own, shorter
// retention window and may no longer be joinable.
const auditRetentionSchema = `
CREATE TABLE IF NOT EXISTS cc_mcp_call_archive (
  sequence INTEGER PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  token_id TEXT NOT NULL,
  token_hint TEXT NOT NULL DEFAULT '',
  workspace_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  tool TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL CHECK(outcome IN ('started','ok','error')),
  error_code TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  archived_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS cc_mcp_call_archive_scope ON cc_mcp_call_archive(tenant_id,workspace_id,created_at);
CREATE INDEX IF NOT EXISTS cc_mcp_call_archive_token ON cc_mcp_call_archive(tenant_id,token_id);
`

// Version ten records private, explicitly acknowledged human message cursors.
// Empty task_id denotes the entire project; task and project cursors are independent.
const messageReadSchema = `
CREATE TABLE cc_message_read_state (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  cursor INTEGER NOT NULL CHECK(cursor > 0),
  version INTEGER NOT NULL CHECK(version > 0),
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,actor_id,task_id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
);
`

// Version eleven persists private human notification preferences. Badges are
// derived from existing messages and project-wide read progress, not a queue.
const notificationSchema = `
CREATE TABLE cc_notification_preference (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  mode TEXT NOT NULL CHECK(mode IN ('all','requests','muted')),
  version INTEGER NOT NULL CHECK(version > 0),
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,actor_id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
);
`

// Version twelve adds content-free, immutable redaction records and an
// optional owner-managed retention review policy. No migration deletes data.
const messageGovernanceSchema = `
CREATE TABLE cc_message_redaction (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  redacted_by TEXT NOT NULL,
  reason TEXT NOT NULL CHECK(reason IN ('privacy','confidential','inappropriate','retention')),
  redacted_at INTEGER NOT NULL CHECK(redacted_at > 0),
  PRIMARY KEY(tenant_id,project_id,message_id),
  FOREIGN KEY(tenant_id,project_id,message_id) REFERENCES cc_message(tenant_id,project_id,id)
);
CREATE TABLE cc_message_retention (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  retention_days INTEGER NOT NULL CHECK(retention_days >= 0 AND retention_days <= 3650),
  version INTEGER NOT NULL CHECK(version > 0),
  updated_by TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
);
`

// Version thirteen adds project-scoped inbound webhooks and durable delivery
// audit/idempotency records. Bearer webhooks store only a SHA-256 hash and hint;
// HMAC webhooks store only an opaque credential reference resolved via SecretResolver.
const webhookSchema = `
CREATE TABLE IF NOT EXISTS cc_webhook (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  id TEXT NOT NULL UNIQUE,
  workspace_id TEXT NOT NULL,
  name TEXT NOT NULL,
  auth_mode TEXT NOT NULL CHECK(auth_mode IN ('bearer_token','hmac_sha256')),
  secret_hash TEXT NOT NULL DEFAULT '',
  hint TEXT NOT NULL DEFAULT '',
  credential_ref TEXT NOT NULL DEFAULT '',
  allowed_actions TEXT NOT NULL,
  max_task_budget INTEGER NOT NULL CHECK(max_task_budget >= 0),
  created_by TEXT NOT NULL,
  creator_host_provider TEXT NOT NULL DEFAULT '',
  creator_host_subject TEXT NOT NULL DEFAULT '',
  creator_host_name TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
  created_at INTEGER NOT NULL,
  disabled_at INTEGER NOT NULL DEFAULT 0,
  last_delivery_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,project_id,workspace_id) REFERENCES cc_project_workspace(tenant_id,project_id,workspace_id)
);
CREATE INDEX IF NOT EXISTS cc_webhook_scope ON cc_webhook(tenant_id,project_id,created_at);
CREATE TABLE IF NOT EXISTS cc_webhook_delivery (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  webhook_id TEXT NOT NULL,
  delivery_id TEXT NOT NULL,
  event_type TEXT NOT NULL,
  body_hash TEXT NOT NULL,
  outcome TEXT NOT NULL CHECK(outcome IN ('started','ok','error')),
  action TEXT NOT NULL DEFAULT '',
  target_id TEXT NOT NULL DEFAULT '',
  error_code TEXT NOT NULL DEFAULT '',
  response TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(tenant_id,project_id,webhook_id,delivery_id),
  FOREIGN KEY(tenant_id,project_id,webhook_id) REFERENCES cc_webhook(tenant_id,project_id,id)
);
CREATE INDEX IF NOT EXISTS cc_webhook_delivery_scope ON cc_webhook_delivery(tenant_id,project_id,sequence);
`

// Version fifteen adds a bounded rotation grace window to access tokens. A
// rotated credential remains usable only until grace_until, then fails the
// same way as any revoked token. The default keeps old databases compatible.
const tokenRotationSchema = `
CREATE INDEX IF NOT EXISTS cc_access_token_grace ON cc_access_token(tenant_id,workspace_id,grace_until);
CREATE INDEX IF NOT EXISTS cc_mcp_call_audit_filter ON cc_mcp_call(tenant_id,workspace_id,outcome,sequence);
`

// Version sixteen persists per-human delivery endpoints and their
// acknowledgements. Both tables hold pointers only: a device row names an
// endpoint, an ack row names an attention key that endpoint has already shown.
// No message body, artifact or review note is copied into either table.
const deliverySchema = `
CREATE TABLE IF NOT EXISTS cc_device (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  label TEXT NOT NULL,
  platform TEXT NOT NULL CHECK(platform IN ('web','desktop','mobile')),
  created_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
);
CREATE INDEX IF NOT EXISTS cc_device_owner ON cc_device(tenant_id,workspace_id,actor_id,created_at);
CREATE TABLE IF NOT EXISTS cc_delivery_ack (
  tenant_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  delivery_key TEXT NOT NULL,
  delivered_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,device_id,delivery_key),
  FOREIGN KEY(tenant_id,device_id) REFERENCES cc_device(tenant_id,id)
);
CREATE INDEX IF NOT EXISTS cc_delivery_ack_age ON cc_delivery_ack(tenant_id,device_id,delivered_at);
`

// Version twenty-two adds immutable task verifier specifications and
// verification run records so approval gates can enforce objective rule and
// declared-adapter checks bound to the exact artifact version and hash.
const verifierSchema = `
CREATE TABLE IF NOT EXISTS cc_task_verifier (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  spec_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,project_id,task_id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id)
);
CREATE TABLE IF NOT EXISTS cc_verification_record (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  task_version INTEGER NOT NULL CHECK(task_version > 0),
  artifact_version INTEGER NOT NULL CHECK(artifact_version > 0 AND artifact_version <= 100),
  artifact_hash TEXT NOT NULL,
  verifier_actor TEXT NOT NULL,
  passed INTEGER NOT NULL CHECK(passed IN (0,1)),
  summary TEXT NOT NULL,
  checks_json TEXT NOT NULL,
  adapter_id TEXT NOT NULL DEFAULT '',
  exit_code INTEGER NOT NULL DEFAULT 0,
  output TEXT NOT NULL DEFAULT '',
  output_truncated INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  FOREIGN KEY(tenant_id,project_id,task_id,artifact_version) REFERENCES cc_artifact_version(tenant_id,project_id,task_id,version)
);
CREATE INDEX IF NOT EXISTS cc_verification_lookup ON cc_verification_record(tenant_id,project_id,task_id,artifact_version,sequence);
`

// Version twenty-three adds bounded retry and human reassignment columns so
// idempotent tasks can transition cleanly through failed_retryable and
// failed_terminal while tracking attempt_no and explicit target claimants.
var retryColumns = []struct{ name, ddl string }{
	{"attempt_no", "ALTER TABLE cc_task ADD COLUMN attempt_no INTEGER NOT NULL DEFAULT 0"},
	{"max_attempts", "ALTER TABLE cc_task ADD COLUMN max_attempts INTEGER NOT NULL DEFAULT 1"},
	{"idempotent", "ALTER TABLE cc_task ADD COLUMN idempotent INTEGER NOT NULL DEFAULT 0 CHECK(idempotent IN (0,1))"},
	{"assigned_claimant", "ALTER TABLE cc_task ADD COLUMN assigned_claimant TEXT NOT NULL DEFAULT ''"},
	{"failure_reason", "ALTER TABLE cc_task ADD COLUMN failure_reason TEXT NOT NULL DEFAULT ''"},
}

// Version twenty-four adds subscription-bound concurrency and daily usage
// quotas alongside widened CLI adapter health and execution state checks.
const subscriptionQuotaSchema = `
CREATE TABLE IF NOT EXISTS cc_subscription_quota (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  subscription_id TEXT NOT NULL,
  max_concurrency INTEGER NOT NULL CHECK(max_concurrency >= 1 AND max_concurrency <= 8),
  max_calls_per_day INTEGER NOT NULL DEFAULT 0 CHECK(max_calls_per_day >= 0),
  max_rounds_per_task INTEGER NOT NULL DEFAULT 0 CHECK(max_rounds_per_task >= 0),
  max_duration_ms_per_day INTEGER NOT NULL DEFAULT 0 CHECK(max_duration_ms_per_day >= 0),
  max_tasks_per_day INTEGER NOT NULL DEFAULT 0 CHECK(max_tasks_per_day >= 0),
  window_day TEXT NOT NULL DEFAULT '',
  calls_today INTEGER NOT NULL DEFAULT 0 CHECK(calls_today >= 0),
  duration_ms_today INTEGER NOT NULL DEFAULT 0 CHECK(duration_ms_today >= 0),
  tasks_today INTEGER NOT NULL DEFAULT 0 CHECK(tasks_today >= 0),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id, workspace_id, subscription_id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
`

// Version twenty-five adds per-task cumulative call/duration caps and task-level
// quota deferral retry-exemption tracking.
var v25TaskColumns = []struct{ name, ddl string }{
	{"quota_deferred", "ALTER TABLE cc_task ADD COLUMN quota_deferred INTEGER NOT NULL DEFAULT 0 CHECK(quota_deferred IN (0,1))"},
	{"deferred_until", "ALTER TABLE cc_task ADD COLUMN deferred_until INTEGER NOT NULL DEFAULT 0 CHECK(deferred_until >= 0)"},
}

var v25QuotaColumns = []struct{ name, ddl string }{
	{"max_calls_per_task", "ALTER TABLE cc_subscription_quota ADD COLUMN max_calls_per_task INTEGER NOT NULL DEFAULT 0 CHECK(max_calls_per_task >= 0)"},
	{"max_duration_ms_per_task", "ALTER TABLE cc_subscription_quota ADD COLUMN max_duration_ms_per_task INTEGER NOT NULL DEFAULT 0 CHECK(max_duration_ms_per_task >= 0)"},
}

// Version twenty-six binds an agent identity to an explicit workspace adapter
// allowlist and active runtime so the same identity can switch across local,
// SSH and remote runtimes under versioned human governance.
const agentRuntimeSchema = `
CREATE TABLE IF NOT EXISTS cc_agent_runtime (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  active_adapter_id TEXT NOT NULL DEFAULT '',
  allowed_adapters TEXT NOT NULL DEFAULT '[]',
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id, workspace_id, agent_id),
  FOREIGN KEY(tenant_id, agent_id) REFERENCES cc_agent_identity(tenant_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
`

// Version twenty-seven adds explicit terminal-state conditions to DAG edges
// (FR-020 conditional gates). Existing edges default to on_completed.
var v27DependencyColumns = []struct{ name, ddl string }{
	{"condition", "ALTER TABLE cc_dependency ADD COLUMN condition TEXT NOT NULL DEFAULT 'on_completed' CHECK(condition IN ('on_completed','on_failed_terminal','on_cancelled','on_any_terminal'))"},
}

// Version twenty-nine adds a deterministic collaboration message round limit on
// cc_task so SendMessage enforces bounded task collaboration in code.
var v29TaskRoundColumns = []struct{ name, ddl string }{
	{"max_rounds", "ALTER TABLE cc_task ADD COLUMN max_rounds INTEGER NOT NULL DEFAULT 100 CHECK(max_rounds >= 1 AND max_rounds <= 100)"},
}

// Version thirty adds workspace-scoped dynamic agent roles (FR-012) with
// objectives, tool allowlists, budget ceilings, and IO contracts, plus
// versioned per-agent role bindings.
const agentRoleSchema = `
CREATE TABLE IF NOT EXISTS cc_role (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  id TEXT NOT NULL,
  name TEXT NOT NULL,
  objective TEXT NOT NULL,
  tools_allowlist TEXT NOT NULL DEFAULT '[]',
  max_budget INTEGER NOT NULL DEFAULT 0 CHECK(max_budget >= 0),
  io_contract_json TEXT NOT NULL DEFAULT '{}',
  active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id, workspace_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
CREATE TABLE IF NOT EXISTS cc_agent_role (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  role_id TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  reason TEXT NOT NULL DEFAULT '',
  bound_by TEXT NOT NULL DEFAULT '',
  bound_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id, workspace_id, agent_id),
  FOREIGN KEY(tenant_id, agent_id) REFERENCES cc_agent_identity(tenant_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id)
);
`

// Version thirty-one separates admission/settlement from quota configuration.
// One durable row reserves capacity before an adapter may run; its immutable
// UTC day makes late settlements independent of the current calendar window.
// The v30 quota counters remain a frozen legacy baseline for their recorded day.
const subscriptionAdmissionSchema = `
CREATE TABLE IF NOT EXISTS cc_subscription_admission (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, subscription_id TEXT NOT NULL,
  source TEXT NOT NULL CHECK(source IN ('execution','verification')),
  operation_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
  day TEXT NOT NULL, calls INTEGER NOT NULL CHECK(calls >= 1),
  duration_ms INTEGER NOT NULL CHECK(duration_ms >= 0),
  counted_task INTEGER NOT NULL CHECK(counted_task IN (0,1)),
  settled INTEGER NOT NULL DEFAULT 0 CHECK(settled IN (0,1)),
  task_exempt INTEGER NOT NULL DEFAULT 0 CHECK(task_exempt IN (0,1)),
  PRIMARY KEY(tenant_id,workspace_id,subscription_id,source,operation_id),
  FOREIGN KEY(tenant_id,workspace_id,subscription_id) REFERENCES cc_subscription_quota(tenant_id,workspace_id,subscription_id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id)
);
CREATE INDEX IF NOT EXISTS cc_subscription_admission_day ON cc_subscription_admission(tenant_id,workspace_id,subscription_id,day);
CREATE INDEX IF NOT EXISTS cc_subscription_admission_task ON cc_subscription_admission(tenant_id,project_id,task_id,subscription_id,day);
`

// Version thirty-two adds cross-replica shared rate/quota windows and tenant
// policy rules persisted in the shared relational database.
const sharedQuotaAndPolicySchema = `
CREATE TABLE IF NOT EXISTS cc_shared_rate_quota (
  tenant_id TEXT NOT NULL,
  scope_key TEXT NOT NULL,
  window_start INTEGER NOT NULL,
  used_count INTEGER NOT NULL DEFAULT 0 CHECK(used_count >= 0),
  PRIMARY KEY(tenant_id,scope_key,window_start)
);
CREATE TABLE IF NOT EXISTS cc_tenant_policy (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  workspace_id TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  effect TEXT NOT NULL CHECK(effect IN ('allow','deny')),
  max_budget_cents INTEGER NOT NULL DEFAULT 0 CHECK(max_budget_cents >= 0),
  max_rate_per_minute INTEGER NOT NULL DEFAULT 0 CHECK(max_rate_per_minute >= 0),
  allowed_adapter_kinds TEXT NOT NULL DEFAULT '[]',
  priority INTEGER NOT NULL DEFAULT 100 CHECK(priority >= 1 AND priority <= 1000),
  active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version >= 1),
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,id)
);
CREATE INDEX IF NOT EXISTS cc_tenant_policy_lookup ON cc_tenant_policy(tenant_id,workspace_id,action,active,priority);
`

// Version thirty-three adds workspace-scoped organizational learning proposals
// linked to objective capability statistics and explicit owner approval.
const orgProposalSchema = `
CREATE TABLE IF NOT EXISTS cc_org_proposal (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('role_update','tenant_policy')),
  project_id TEXT NOT NULL,
  advisory_code TEXT NOT NULL,
  statistics_version TEXT NOT NULL,
  target_id TEXT NOT NULL,
  summary TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  evidence_refs_json TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  proposed_by TEXT NOT NULL,
  decided_by TEXT NOT NULL DEFAULT '',
  decision_reason TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  decided_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id, workspace_id, id),
  FOREIGN KEY(tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id),
  FOREIGN KEY(tenant_id, project_id) REFERENCES cc_project(tenant_id, id)
);
CREATE INDEX IF NOT EXISTS cc_org_proposal_lookup ON cc_org_proposal(tenant_id, workspace_id, status, created_at);
`

// Version thirty-four adds human-maintained, non-authoritative organizational
// planning. Composite foreign keys prevent assignments across workspaces.
// These tables are deliberately separate from effective agent role bindings.
const teamMatrixSchema = `
CREATE UNIQUE INDEX IF NOT EXISTS cc_agent_identity_workspace_binding ON cc_agent_identity(tenant_id,id,workspace_id);
CREATE TABLE IF NOT EXISTS cc_team (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, id TEXT NOT NULL,
  name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
);
CREATE TABLE IF NOT EXISTS cc_team_assignment (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, team_id TEXT NOT NULL,
  project_id TEXT NOT NULL, agent_id TEXT NOT NULL, role_id TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  updated_by TEXT NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,team_id,project_id,agent_id),
  FOREIGN KEY(tenant_id,workspace_id,team_id) REFERENCES cc_team(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,project_id,workspace_id) REFERENCES cc_project_workspace(tenant_id,project_id,workspace_id),
  FOREIGN KEY(tenant_id,agent_id,workspace_id) REFERENCES cc_agent_identity(tenant_id,id,workspace_id),
  FOREIGN KEY(tenant_id,workspace_id,role_id) REFERENCES cc_role(tenant_id,workspace_id,id)
);
`

// Version thirty-five adds governed cross-harness execution handoffs carrying an
// objective recovery evidence checkpoint without copying prompts or snapshots.
const harnessHandoffSchema = `
CREATE TABLE IF NOT EXISTS cc_harness_handoff (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  id TEXT NOT NULL,
  from_actor TEXT NOT NULL DEFAULT '',
  from_adapter_id TEXT NOT NULL DEFAULT '',
  to_actor TEXT NOT NULL,
  to_adapter_id TEXT NOT NULL,
  prior_state TEXT NOT NULL,
  reason TEXT NOT NULL,
  control_lease_cleared INTEGER NOT NULL DEFAULT 0 CHECK(control_lease_cleared IN (0,1)),
  checkpoint_json TEXT NOT NULL,
  task_version INTEGER NOT NULL CHECK(task_version > 0),
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id, project_id, task_id, id),
  FOREIGN KEY(tenant_id, project_id, task_id) REFERENCES cc_task(tenant_id, project_id, id)
);
CREATE INDEX IF NOT EXISTS cc_harness_handoff_lookup ON cc_harness_handoff(tenant_id, project_id, task_id, created_at);
`

// Version forty implements ADR-0038 M2: a structured `objection.raise`
// message type plus one explicit human disposition (accepted or rejected)
// per objection. The disposition is a separate append-only decision row; it
// never changes task state, budget, permissions or the original decision.
const objectionSchema = `
CREATE TABLE IF NOT EXISTS cc_objection_disposition (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  status TEXT NOT NULL CHECK(status IN ('accepted','rejected')),
  version INTEGER NOT NULL CHECK(version > 0),
  decided_by TEXT NOT NULL,
  reason TEXT NOT NULL,
  decided_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, project_id, message_id),
  FOREIGN KEY (tenant_id, project_id, message_id) REFERENCES cc_message(tenant_id, project_id, id)
);
CREATE INDEX IF NOT EXISTS cc_objection_disposition_task ON cc_objection_disposition(tenant_id, project_id, task_id);
`

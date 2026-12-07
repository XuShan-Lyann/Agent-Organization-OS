// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Development-only, read-only browser fixture. This entry is not part of the
// production build. All data comes from local synthetic records; it must not
// contact a configured backend, issue mutations, or open a runtime stream.
import {demoDeliverables, demoMessages, demoProject, demoSnapshot, demoWorkspace} from "../src/lib/command-center-demo";
import type {Attention, Device, DeviceDeliveries, HarnessHandoffRecord, IDEAdapterSummary, IDEArtifactRef, IDEExecutionSummary, MetricExport, OrgProposal, ProjectCapabilityReport, RecoveryEvidencePoint, Replay, ReplayState, TenantPolicy, TraceExport, WorkspaceNotifications} from "../src/lib/command-center";

const response = (data: unknown, status = 200) => new Response(JSON.stringify(data), {status, headers: {"Content-Type": "application/json"}});
const prefix = "/api/command-center/v1";
const projectPath = `/projects/${demoProject.id}`;
const workspacePath = `/workspaces/${demoWorkspace.id}`;
const generatedAt = demoProject.created_at;
const actorID = "sample-viewer";
const notifications: WorkspaceNotifications = {workspace_id: demoWorkspace.id, items: [{project_id: demoProject.id, project_name: demoProject.name, mode: "all", version: 0, updated_at: 0, unread_count: demoMessages.length, notification_count: demoMessages.length}]};
const notificationsWithStalePointer: WorkspaceNotifications = {...notifications, items: [...notifications.items, {project_id: "unavailable-fixture-project", project_name: "Unavailable fixture project", mode: "all", version: 0, updated_at: 0, unread_count: 1, notification_count: 1}]};
const device: Device = {id: "fixture-phone", workspace_id: demoWorkspace.id, actor_id: actorID, label: "Fixture phone", platform: "mobile", created_at: generatedAt, last_seen_at: generatedAt};
const tablet: Device = {id: "fixture-tablet", workspace_id: demoWorkspace.id, actor_id: actorID, label: "Fixture tablet", platform: "mobile", created_at: generatedAt, last_seen_at: generatedAt};
const attention: Attention = {
  project_id: demoProject.id, protocol_version: "1.0", generated_at: generatedAt, side_effects: false, truncated: false,
  counts: {approval: 1, takeover: 0, alert: 0, total: 1},
  items: [{id: "fixture-review", kind: "approval", reason: "awaiting_review", task_id: "review", title: "Editorial review", state: "awaiting_review", version: 8, actions: [], updated_at: generatedAt}],
};
// Simulate a previously observed attention pointer that is absent from the
// fresh task graph. Only the opt-in navigation fixture exposes this row.
const attentionWithStalePointer: Attention = {
  ...attention, counts: {approval: 2, takeover: 0, alert: 0, total: 2},
  items: [...attention.items, {id: "fixture-unavailable", kind: "approval", reason: "awaiting_review", task_id: "unavailable-fixture-task", title: "Unavailable fixture task", state: "awaiting_review", version: 1, actions: [], updated_at: generatedAt}],
};
const deliveries: DeviceDeliveries = {
  workspace_id: demoWorkspace.id, device_id: device.id, generated_at: generatedAt, side_effects: false, truncated: false, counts: attention.counts,
  items: attention.items.map((item) => ({...item, id: `${item.kind}:${demoProject.id}:${item.task_id}:${item.version}`, project_id: demoProject.id, path: `/command-center?project=${demoProject.id}&task=${item.task_id}`})),
};
// Keep the graph and default fixture unchanged. This opt-in pointer represents
// an earlier delivery whose task is absent from the refreshed records.
const deliveriesWithStalePointer: DeviceDeliveries = {
  ...deliveries, counts: {approval: 2, takeover: 0, alert: 0, total: 2},
  items: [...deliveries.items, {...deliveries.items[0], id: `approval:${demoProject.id}:unavailable-delivery-task:1`, task_id: "unavailable-delivery-task", title: "Unavailable delivery task", version: 1, path: `/command-center?project=${demoProject.id}&task=unavailable-delivery-task`}],
};
const emptyTabletDeliveries: DeviceDeliveries = {
  workspace_id: demoWorkspace.id, device_id: tablet.id, generated_at: generatedAt, side_effects: false,
  truncated: false, counts: {approval: 0, takeover: 0, alert: 0, total: 0}, items: [],
};
const metrics: MetricExport = {project_id: demoProject.id, protocol_version: "1.0", generated_at: generatedAt, side_effects: false,
  otlp: {resourceMetrics: [{scopeMetrics: [{metrics: [{name: "fixture.cost", gauge: {data_points: [{as_int: 150}]}}]}]}]},
};
const traces: TraceExport = {project_id: demoProject.id, protocol_version: "1.0", after: 0, side_effects: false, truncated: false,
  otlp: {resourceSpans: [{scopeSpans: [{spans: [{name: "fixture.execution", status: {code: "OK"}, attributes: [{key: "cc.task.id", value: {as_string: "review"}}]}]}]}]},
};
const capabilityReport: ProjectCapabilityReport = {
  schema_version: 30,
  statistics_version: "openagent.capability-stats/v1",
  project_id: demoProject.id,
  workspace_id: demoWorkspace.id,
  generated_at: generatedAt,
  min_recommended_samples: 5,
  untrusted_claims_excluded: true,
  side_effects: false,
  authority: "diagnostic_only_non_authoritative",
  summary: {
    total_tasks: demoSnapshot.graph.tasks.length,
    sampled_terminal_tasks: 1,
    unattributed_terminal_tasks: 0,
    completed_tasks: 1,
    failed_terminal_tasks: 0,
    cancelled_tasks: 0,
    in_flight_or_waiting_tasks: demoSnapshot.graph.tasks.length - 1,
    digest_verified_artifacts: 1,
    mock_fixture_artifact_versions: 0,
    legacy_imported_artifact_versions: 0,
    missing_objective_records: 0,
    verifier_passed: 1,
    verifier_failed: 0,
    approved_reviews: 1,
    rejected_reviews: 0,
    rework_cycles: 0,
    executions: 1,
    succeeded_executions: 1,
    failed_executions: 0,
    execution_total_ms: 42,
    total_budget_used: demoSnapshot.budget.spent,
    task_completion_rate: 1,
    objective_verified_rate: 1,
    insufficient_sample: true,
  },
  agents: [],
  advisories: [{code: "insufficient_sample", severity: "info", subject_id: demoProject.id, message: "Only 1 terminal task recorded in fixture", requires_human_approval: true}],
};
const tenantPolicies: TenantPolicy[] = [{
  tenant_id: "sample-org",
  id: "cap-create",
  workspace_id: demoWorkspace.id,
  action: "task.create",
  effect: "allow",
  max_budget_cents: 500,
  max_rate_per_minute: 10,
  priority: 10,
  active: true,
  version: 1,
  updated_by: actorID,
  updated_at: generatedAt,
}];
const orgProposals: OrgProposal[] = [{
  tenant_id: "sample-org",
  workspace_id: demoWorkspace.id,
  id: "prop-cap-1",
  kind: "tenant_policy",
  project_id: demoProject.id,
  advisory_code: "insufficient_sample",
  statistics_version: "openagent.capability-stats/v1",
  target_id: "cap-create",
  summary: "Synthetic capability advisory proposal for read-only review",
  policy: {
    id: "cap-create",
    workspace_id: demoWorkspace.id,
    action: "task.create",
    effect: "allow",
    max_budget_cents: 500,
    max_rate_per_minute: 10,
    active: true,
  },
  evidence_refs: [`stats:${demoProject.id}`],
  status: "pending",
  version: 1,
  proposed_by: actorID,
  created_at: generatedAt,
}];
const ideArtifacts: IDEArtifactRef[] = [{
  task_id: "review",
  version: 2,
  hash: "3".repeat(64),
  size: 128,
  content_type: "text/markdown",
  created_at: generatedAt,
}];
const ideAdapters: IDEAdapterSummary[] = [{
  id: "mock-local",
  kind: "mock",
  version: "1.0.0",
  health: "healthy",
  active: true,
}];
const ideExecutions: IDEExecutionSummary[] = [{
  id: "exec-1",
  task_id: "review",
  adapter_id: "mock-local",
  state: "succeeded",
  exit_code: 0,
  output: "fixture verification output line 1\nfixture verification output line 2",
  duration_ms: 42,
  created_at: generatedAt,
  finished_at: generatedAt + 1,
}, {
  id: "exec-2",
  task_id: "review",
  adapter_id: "mock-local",
  state: "cancelled",
  exit_code: -1,
  output: "fixture cancelled before daemon confirmation",
  duration_ms: 19,
  termination_unconfirmed: true,
  created_at: generatedAt + 2,
  finished_at: generatedAt + 3,
}];
const ideHandoffs: HarnessHandoffRecord[] = [{
  tenant_id: "sample-org",
  project_id: demoProject.id,
  task_id: "review",
  id: "handoff-1",
  from_actor: "sample-researcher",
  from_adapter_id: "mock-local",
  to_actor: "sample-editor",
  to_adapter_id: "mock-backup",
  prior_state: "awaiting_review",
  reason: "Synthetic read-only handoff checkpoint",
  control_lease_cleared: false,
  checkpoint: {
    schema_version: "openagent.recovery-evidence/v1",
    project_id: demoProject.id,
    task_id: "review",
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    task_state: "awaiting_review",
    task_version: 8,
    artifact_version: 2,
    artifact_hash: "3".repeat(64),
    verified: false,
    control_held: false,
    quota_deferred: false,
    audit_refs: ["demo-event-5"],
  },
  task_version: 8,
  created_by: actorID,
  created_at: generatedAt,
}];

function fixtureReplay(query: URLSearchParams): Replay {
  const task = query.get("task") || undefined;
  const after = Number(query.get("after") ?? 0);
  const latest = demoSnapshot.events.at(-1)?.sequence ?? 0;
  const through = Math.min(Number(query.get("through")) || latest, latest);
  const limit = Number(query.get("limit") ?? 20);
  const scoped = demoSnapshot.events.filter((event) => event.sequence <= through && (!task || event.task_id === task));
  const states = new Map<string, ReplayState>();
  for (const event of scoped) {
    if (event.task_id && event.state) {states.set(event.task_id, {task_id: event.task_id, state: event.state, task_version: event.task_version ?? event.sequence, sequence: event.sequence, event_type: event.type, updated_at: event.created_at});}
  }
  const remaining = scoped.filter((event) => event.sequence > after);
  const frames = remaining.slice(0, limit);
  const truncated = remaining.length > frames.length;
  const replay: Replay = {project_id: demoProject.id, task_id: task, protocol_version: "1.0", after, through, latest, frames, states: [...states.values()].sort((a, b) => a.task_id < b.task_id ? -1 : a.task_id > b.task_id ? 1 : 0), truncated, next_after: truncated ? frames.at(-1)?.sequence : undefined, side_effects: false};
  if (task) {
    const messageAfter = Number(query.get("message_after") ?? 0);
    const messageThrough = Math.min(Number(query.get("message_through")) || demoMessages.at(-1)!.sequence, demoMessages.at(-1)!.sequence);
    const remainingMessages = demoMessages.filter((message) => message.task_id === task && message.sequence > messageAfter && message.sequence <= messageThrough);
    const messages = remainingMessages.slice(0, limit);
    const messagesTruncated = remainingMessages.length > messages.length;
    Object.assign(replay, {message_after: messageAfter, message_through: messageThrough, messages, messages_truncated: messagesTruncated, next_message_after: messagesTruncated ? messages.at(-1)?.sequence : undefined});
  }
  return replay;
}

export function createReadOnlyFixtureFetch(origin: string, options: {staleAttention?: boolean; staleNotification?: boolean; staleDelivery?: boolean} = {}): typeof fetch {
  return async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), origin);
    const method = (init?.method ?? (input instanceof Request ? input.method : "GET")).toUpperCase();
    if (url.origin !== new URL(origin).origin || !url.pathname.startsWith(`${prefix}/`) || method !== "GET") {return response({error: "fixture_read_only"}, 403);}
    const path = url.pathname.slice(prefix.length);
    if (path === "/organizations") {return response([{id: "sample-org", name: "Synthetic organization", owner_id: "sample-owner", created_at: demoProject.created_at}]);}
    if (path === "/me") {return response({actor_id: actorID, organization_id: "sample-org"});}
    if (path === "/capabilities") {return response({secret_store: false});}
    if (path === "/workspaces") {return response([demoWorkspace]);}
    if (path === "/projects") {return response([demoProject]);}
    if (path === `${projectPath}/graph`) {return response(demoSnapshot.graph);}
    if (path === `${workspacePath}/budget`) {return response(demoSnapshot.budget);}
    if (path === `${workspacePath}/agents`) {return response(demoSnapshot.agents);}
    if ([`${workspacePath}/tokens`, `${workspacePath}/roles`, `${projectPath}/subscriptions`, `${projectPath}/webhooks`, `${projectPath}/webhooks/deliveries`].includes(path)) {return response([]);}
    if (path === `${workspacePath}/policies`) {return response(tenantPolicies);}
    if (path === `${workspacePath}/proposals`) {return response(orgProposals);}
    if (path === `${workspacePath}/team-matrix`) {
      return response({
        workspace_id: demoWorkspace.id,
        authority: "human_planning_non_authoritative",
        side_effects: false,
        teams: [{
          tenant_id: "sample-org", workspace_id: demoWorkspace.id, id: "core-team", name: "Core planning",
          description: "Synthetic planning fixture", active: true, version: 1,
          created_by: actorID, created_at: generatedAt, updated_at: generatedAt,
        }],
        assignments: [{
          tenant_id: "sample-org", workspace_id: demoWorkspace.id, team_id: "core-team",
          project_id: demoProject.id, agent_id: demoSnapshot.agents[0]?.id ?? "sample-agent",
          role_id: "reviewer", active: true, version: 1, updated_by: actorID,
          updated_at: generatedAt, available_for_planning: true,
        }],
      });
    }
    if (path === `${projectPath}/ide-workspace`) {
      return response({
        protocol_version: "1.0",
        workspace_id: demoWorkspace.id,
        project: demoProject,
        task_id: url.searchParams.get("task") || undefined,
        graph: demoSnapshot.graph,
        scoped_artifacts: ideArtifacts,
        transcripts: demoMessages,
        adapters: ideAdapters,
        executions: ideExecutions,
        harness_handoffs: ideHandoffs,
        side_effects: false,
      });
    }
    if (path === `${workspacePath}/role-templates`) {return response({schema: "openagent.role-templates/v1", workspace_id: demoWorkspace.id, exported_at: generatedAt, side_effects: false, roles: []});}
    if (path === `${workspacePath}/devices`) {return response({workspace_id: demoWorkspace.id, items: [device, tablet]});}
    if (path === `${workspacePath}/devices/${device.id}/deliveries`) {return response(options.staleDelivery ? deliveriesWithStalePointer : deliveries);}
    if (path === `${workspacePath}/devices/${tablet.id}/deliveries`) {return response(emptyTabletDeliveries);}
    if (path === `${workspacePath}/notifications`) {return response(options.staleNotification ? notificationsWithStalePointer : notifications);}
    const after = Number(url.searchParams.get("after") ?? 0);
    if (path === `${projectPath}/attention`) {return response(options.staleAttention ? attentionWithStalePointer : attention);}
    if (path === `${projectPath}/replay`) {return response(fixtureReplay(url.searchParams));}
    if (path === `${projectPath}/metrics`) {return response(metrics);}
    if (path === `${projectPath}/traces`) {return response({...traces, after});}
    if (path === `${projectPath}/capability-stats`) {return response(capabilityReport);}
    if (path === `${projectPath}/events`) {return response(demoSnapshot.events.filter((event) => event.sequence > after));}
    if (path === `${projectPath}/messages`) {return response(demoMessages.filter((message) => message.sequence > after));}
    if (path === `${projectPath}/messages/read-state`) {return response({project_id: demoProject.id, cursor: 0, version: 0, updated_at: 0, latest_sequence: demoMessages.at(-1)?.sequence ?? 0, unread_count: demoMessages.length});}
    if (path.startsWith(`${projectPath}/tasks/`) && path.endsWith("/deliverables")) {
      const task = path.split("/").at(-2) ?? "";
      return response(demoDeliverables[task] ?? {artifacts: [], reviews: [], revisions: []});
    }
    if (path.startsWith(`${projectPath}/tasks/`) && path.endsWith("/facts")) {
      const task = demoSnapshot.graph.tasks.find((item) => item.id === path.split("/").at(-2));
      if (task) {
        const executions = task.id === "review" ? [{
          id: "exec-2",
          adapter_id: "mock-local",
          state: "cancelled" as const,
          exit_code: -1,
          duration_ms: 19,
          requested_by: actorID,
          trust: "platform_harness_event" as const,
          termination_unconfirmed: true,
          created_at: generatedAt + 2,
          started_at: generatedAt + 2,
          finished_at: generatedAt + 3,
        }] : [];
        return response({project_id: demoProject.id, task_id: task.id, task_state: task.state, task_version: task.version, generated_at: generatedAt, side_effects: false, agent_claims: {trust: "untrusted_agent_claim", artifact_claims: [], message_claims: []}, harness_events: {trust: "platform_harness_event", events: demoSnapshot.events.filter((event) => event.task_id === task.id), executions}, objective_evidence: {trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: []}});
      }
    }
    if (path.startsWith(`${projectPath}/tasks/`) && path.endsWith("/recovery-evidence")) {
      const task = demoSnapshot.graph.tasks.find((item) => item.id === path.split("/").at(-2));
      if (task) {
        const snapshot: RecoveryEvidencePoint = {
          schema_version: "openagent.recovery-evidence/v1",
          project_id: demoProject.id,
          task_id: task.id,
          side_effects: false,
          authority: "diagnostic_only_non_authoritative",
          task_state: task.state,
          task_version: task.version,
          artifact_version: task.artifact_version ?? 0,
          artifact_hash: task.artifact_hash || undefined,
          verified: task.state === "completed",
          control_held: Boolean(task.control_owner),
          control_owner: task.control_owner || undefined,
          quota_deferred: Boolean(task.quota_deferred),
          audit_refs: demoSnapshot.events.filter((event) => event.task_id === task.id).map((event) => event.event_id),
        };
        return response(snapshot);
      }
    }
    return response({error: "fixture_not_available"}, 404);
  };
}

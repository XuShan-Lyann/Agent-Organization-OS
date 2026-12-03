// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Development-only, read-only browser fixture. This entry is not part of the
// production build. All data comes from local synthetic records; it must not
// contact a configured backend, issue mutations, or open a runtime stream.
import {demoDeliverables, demoMessages, demoProject, demoSnapshot, demoWorkspace} from "../src/lib/command-center-demo";
import type {Attention, Device, DeviceDeliveries, MetricExport, Replay, ReplayState, TraceExport} from "../src/lib/command-center";

const response = (data: unknown, status = 200) => new Response(JSON.stringify(data), {status, headers: {"Content-Type": "application/json"}});
const prefix = "/api/command-center/v1";
const projectPath = `/projects/${demoProject.id}`;
const workspacePath = `/workspaces/${demoWorkspace.id}`;
const generatedAt = demoProject.created_at;
const actorID = "sample-viewer";
const device: Device = {id: "fixture-phone", workspace_id: demoWorkspace.id, actor_id: actorID, label: "Fixture phone", platform: "mobile", created_at: generatedAt, last_seen_at: generatedAt};
const attention: Attention = {
  project_id: demoProject.id, protocol_version: "1.0", generated_at: generatedAt, side_effects: false, truncated: false,
  counts: {approval: 1, takeover: 0, alert: 0, total: 1},
  items: [{id: "fixture-review", kind: "approval", reason: "awaiting_review", task_id: "review", title: "Editorial review", state: "awaiting_review", version: 8, actions: [], updated_at: generatedAt}],
};
const deliveries: DeviceDeliveries = {
  workspace_id: demoWorkspace.id, device_id: device.id, generated_at: generatedAt, side_effects: false, truncated: false, counts: attention.counts,
  items: attention.items.map((item) => ({...item, id: `${item.kind}:${demoProject.id}:${item.task_id}:${item.version}`, project_id: demoProject.id, path: `/command-center?project=${demoProject.id}&task=${item.task_id}`})),
};
const metrics: MetricExport = {project_id: demoProject.id, protocol_version: "1.0", generated_at: generatedAt, side_effects: false,
  otlp: {resourceMetrics: [{scopeMetrics: [{metrics: [{name: "fixture.cost", gauge: {data_points: [{as_int: 150}]}}]}]}]},
};
const traces: TraceExport = {project_id: demoProject.id, protocol_version: "1.0", after: 0, side_effects: false, truncated: false,
  otlp: {resourceSpans: [{scopeSpans: [{spans: [{name: "fixture.execution", status: {code: "OK"}, attributes: [{key: "cc.task.id", value: {as_string: "review"}}]}]}]}]},
};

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

export function createReadOnlyFixtureFetch(origin: string): typeof fetch {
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
    if ([`${workspacePath}/tokens`, `${projectPath}/subscriptions`, `${projectPath}/webhooks`, `${projectPath}/webhooks/deliveries`].includes(path)) {return response([]);}
    if (path === `${workspacePath}/devices`) {return response({workspace_id: demoWorkspace.id, items: [device]});}
    if (path === `${workspacePath}/devices/${device.id}/deliveries`) {return response(deliveries);}
    if (path === `${workspacePath}/notifications`) {return response({workspace_id: demoWorkspace.id, items: [{project_id: demoProject.id, project_name: demoProject.name, mode: "all", version: 0, updated_at: 0, unread_count: demoMessages.length, notification_count: demoMessages.length}]});}
    const after = Number(url.searchParams.get("after") ?? 0);
    if (path === `${projectPath}/attention`) {return response(attention);}
    if (path === `${projectPath}/replay`) {return response(fixtureReplay(url.searchParams));}
    if (path === `${projectPath}/metrics`) {return response(metrics);}
    if (path === `${projectPath}/traces`) {return response({...traces, after});}
    if (path === `${projectPath}/events`) {return response(demoSnapshot.events.filter((event) => event.sequence > after));}
    if (path === `${projectPath}/messages`) {return response(demoMessages.filter((message) => message.sequence > after));}
    if (path === `${projectPath}/messages/read-state`) {return response({project_id: demoProject.id, cursor: 0, version: 0, updated_at: 0, latest_sequence: demoMessages.at(-1)?.sequence ?? 0, unread_count: demoMessages.length});}
    if (path.startsWith(`${projectPath}/tasks/`) && path.endsWith("/deliverables")) {
      const task = path.split("/").at(-2) ?? "";
      return response(demoDeliverables[task] ?? {artifacts: [], reviews: [], revisions: []});
    }
    if (path.startsWith(`${projectPath}/tasks/`) && path.endsWith("/facts")) {
      const task = demoSnapshot.graph.tasks.find((item) => item.id === path.split("/").at(-2));
      if (task) {return response({project_id: demoProject.id, task_id: task.id, task_state: task.state, task_version: task.version, generated_at: generatedAt, side_effects: false, agent_claims: {trust: "untrusted_agent_claim", artifact_claims: [], message_claims: []}, harness_events: {trust: "platform_harness_event", events: demoSnapshot.events.filter((event) => event.task_id === task.id), executions: []}, objective_evidence: {trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: []}});}
    }
    return response({error: "fixture_not_available"}, 404);
  };
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import test from "node:test";

import {CommandCenterClient, CommandCenterError, newIdempotencyKey} from "../src/index.ts";

const TOKEN = "ccpat_sdk_test_token_value_1234567890";

function reply(status, body, headers = {}) {
  return {
    status,
    headers: {get: (name) => headers[name.toLowerCase()] ?? null},
    text: async () => (typeof body === "string" ? body : JSON.stringify(body)),
  };
}

function agentCard() {
  return {
    protocol: "a2a-draft/1.0", version: "1.0", name: "Composite Team: Lab", organization_id: "org-1",
    workspace_id: "workspace", capabilities: {mcp: true, webhooks: true, async_tasks: true, human_review_required: true},
    authentication: {schemes: ["bearer"], token_prefix: "ccpat_"},
    skills: [], endpoints: {mcp: "/mcp", tasks: "/a2a/tasks", agent_card: "/a2a/agent-card"},
  };
}

function task(status = "ready") {
  return {
    project_id: "sample", id: "task-1", title: "Task", objective: "Do it", acceptance: "Done",
    state: status, version: 1, budget: 5, usage: 0, artifact_version: 0,
  };
}

function harness(handler) {
  const calls = [];
  const sleeps = [];
  const fetch = async (url, init) => {
    calls.push({url, init, body: init.body === undefined ? undefined : JSON.parse(init.body)});
    return handler(calls.length - 1, url, init);
  };
  const client = new CommandCenterClient({
    baseUrl: "https://host.example/api/command-center/", token: TOKEN, fetch,
    sleep: async (ms) => { sleeps.push(ms); },
  });
  return {client, calls, sleeps};
}

test("client rejects a non-ccpat token and a relative base URL", () => {
  assert.throws(() => new CommandCenterClient({baseUrl: "https://host.example/v1", token: "secret"}), (error) => error instanceof CommandCenterError && error.category === "validation");
  assert.throws(() => new CommandCenterClient({baseUrl: "/v1", token: TOKEN}), (error) => error.code === "validation");
  assert.throws(() => new CommandCenterClient({baseUrl: "https://host.example/v1?x=1", token: TOKEN}), (error) => error.code === "validation");
});

test("agent card uses the A2A path and the bearer header", async () => {
  const {client, calls} = harness(() => reply(200, agentCard()));
  const card = await client.agentCard();
  assert.equal(card.workspace_id, "workspace");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "https://host.example/api/command-center/a2a/agent-card");
  assert.equal(calls[0].init.headers.Authorization, `Bearer ${TOKEN}`);
  assert.equal(calls[0].init.headers["X-Attempt-No"], "1");
  assert.match(calls[0].init.headers["X-Trace-Id"], /^trace_[0-9a-f]{24}$/);
  assert.equal(calls[0].init.redirect, "manual");
});

test("task creation injects one idempotency key and reuses it on a retry", async () => {
  const {client, calls, sleeps} = harness((index) => index === 0
    ? reply(503, {error: "unavailable"})
    : reply(200, {protocol: "a2a-draft/1.0", version: "1.0", workspace_id: "workspace", project_id: "sample", task: task()}));
  const created = await client.createTask({project: "sample", title: "Task", objective: "Do it", acceptance: "Done", budget: 5});
  assert.equal(created.task.id, "task-1");
  assert.equal(calls.length, 2);
  const first = calls[0].body.idempotency_key;
  const second = calls[1].body.idempotency_key;
  assert.ok(first.startsWith("sdk-task-"));
  assert.equal(first, second);
  assert.equal(calls[0].init.headers["Idempotency-Key"], first);
  assert.equal(calls[1].init.headers["Idempotency-Key"], first);
  assert.equal(calls[1].init.headers["X-Attempt-No"], "2");
  assert.equal(sleeps.length, 1);
  assert.ok(sleeps[0] >= 200);
});

test("429 honours Retry-After and eventually succeeds", async () => {
  const {client, sleeps} = harness((index) => index === 0
    ? reply(429, {error: "rate_limit"}, {"retry-after": "2"})
    : reply(200, agentCard()));
  await client.agentCard();
  assert.deepEqual(sleeps, [2000]);
});

test("a non-JSON gateway error keeps its status and still retries", async () => {
  const {client, calls} = harness((index) => index === 0
    ? reply(503, "<html>bad gateway</html>")
    : reply(200, agentCard()));
  await client.agentCard();
  assert.equal(calls.length, 2);
});

test("authentication failures are classified and never retried", async () => {
  const {client, calls} = harness(() => reply(401, {error: "authentication_required"}));
  await assert.rejects(client.agentCard(), (error) => {
    assert.equal(error.category, "authentication");
    assert.equal(error.status, 401);
    assert.equal(error.attempts, 1);
    assert.equal(error.retryable, false);
    assert.ok(!error.message.includes(TOKEN));
    return true;
  });
  assert.equal(calls.length, 1);
});

test("authorization, conflict and validation statuses map to their categories", async () => {
  for (const [status, category] of [[403, "authorization"], [409, "conflict"], [400, "validation"]]) {
    const {client} = harness(() => reply(status, {error: "x"}));
    await assert.rejects(client.agentCard(), (error) => error.category === category && error.status === status);
  }
});

test("write tools require a local idempotency key before any request", async () => {
  const {client, calls} = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: []}}));
  await assert.rejects(client.callTool("task.create", {project: "sample"}), (error) => error.category === "validation" && error.code === "validation");
  await assert.rejects(client.callTool("message.send", {project: "sample", text: "hi"}), (error) => error.category === "validation");
  assert.equal(calls.length, 0);
  await client.callTool("task.create", {project: "sample"}, {idempotencyKey: "sdk-key"});
  assert.equal(calls[0].body.params.arguments.idempotency_key, "sdk-key");
  assert.equal(calls[0].url, "https://host.example/api/command-center/mcp");
});

test("tool failures keep the server error code and classify policy blocks", async () => {
  const {client} = harness(() => reply(200, {
    jsonrpc: "2.0", id: 1,
    result: {content: [{type: "text", text: JSON.stringify({error: "budget_exhausted"})}], isError: true},
  }));
  await assert.rejects(client.callTool("task.create", {project: "sample"}, {idempotencyKey: "k"}), (error) => {
    assert.equal(error.code, "budget_exhausted");
    assert.equal(error.category, "policy_block");
    return true;
  });
});

test("a JSON-RPC method error is classified without a transport retry", async () => {
  const {client, calls} = harness(() => reply(200, {jsonrpc: "2.0", id: 1, error: {code: -32601, message: "method not found"}}));
  await assert.rejects(client.initialize(), (error) => {
    assert.equal(error.category, "validation");
    assert.equal(error.rpcCode, -32601);
    return true;
  });
  assert.equal(calls.length, 1);
});

test("malformed success payloads fail closed", async () => {
  const missingTask = harness(() => reply(200, {protocol: "a2a-draft/1.0", version: "1.0", workspace_id: "workspace", project_id: "sample"}));
  await assert.rejects(missingTask.client.getTask("sample", "task-1"), (error) => error.code === "invalid_response");

  const notJSON = harness(() => reply(200, "not-json"));
  await assert.rejects(notJSON.client.agentCard(), (error) => error.code === "invalid_response");

  const badTools = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {tools: "nope"}}));
  await assert.rejects(badTools.client.listTools(), (error) => error.code === "invalid_response");
});

test("tool listing and initialization parse the documented envelopes", async () => {
  const {client} = harness((index) => index === 0
    ? reply(200, {jsonrpc: "2.0", id: 1, result: {protocolVersion: "2025-06-18", capabilities: {}, serverInfo: {name: "openagent-command-center", version: "1.0.0"}}})
    : reply(200, {jsonrpc: "2.0", id: 2, result: {tools: [{name: "workspace.get", description: "Read workspace", inputSchema: {type: "object"}}]}}));
  const negotiated = await client.initialize();
  assert.equal(negotiated.protocolVersion, "2025-06-18");
  const tools = await client.listTools();
  assert.deepEqual(tools.map((tool) => tool.name), ["workspace.get"]);
  assert.equal(tools[0].inputSchema.type, "object");
});

test("task reads validate the version and use one path segment per id", async () => {
  const {client, calls} = harness(() => reply(200, {protocol: "a2a-draft/1.0", version: "1.0", workspace_id: "workspace", project_id: "sample", task: task("running"), deliverables: {artifacts: [], reviews: [], revisions: []}}));
  const status = await client.getTask("sample", "task-1");
  assert.equal(status.task.state, "running");
  assert.equal(calls[0].url, "https://host.example/api/command-center/a2a/tasks/sample/task-1");
  assert.equal(calls[0].init.headers.Authorization, `Bearer ${TOKEN}`);
});

test("generated idempotency keys are unique per call", () => {
  const keys = new Set(Array.from({length: 50}, () => newIdempotencyKey("sdk-task")));
  assert.equal(keys.size, 50);
});

test("replay is a bounded read-only tool call", async () => {
  const record = {
    project_id: "sample", protocol_version: "1.0", after: 0, through: 3, latest: 3,
    frames: [], states: [], truncated: false, side_effects: false,
  };
  const {client, calls} = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: record}}));
  const result = await client.replay("sample", {task: "task-1", after: 1, through: 3, limit: 5});
  assert.equal(result.side_effects, false);
  assert.deepEqual(calls[0].body.params.arguments, {project: "sample", task: "task-1", after: 1, through: 3, limit: 5});
  assert.equal(calls[0].body.method, "tools/call");
  assert.equal(calls[0].init.headers.Authorization, `Bearer ${TOKEN}`);
  await assert.rejects(client.replay("sample", {limit: 501}), (error) => error.code === "validation");
  await assert.rejects(client.replay("sample", {after: -1}), (error) => error.code === "validation");
  await assert.rejects(client.replay("sample", {task: ""}), (error) => error.code === "validation");
});

test("A2A replay uses the composite path and keeps query selectors bounded", async () => {
  const record = {
    project_id: "sample", protocol_version: "1.0", after: 0, through: 3, latest: 3,
    frames: [], states: [], truncated: false, side_effects: false,
  };
  const {client, calls} = harness(() => reply(200, record));
  const result = await client.replayA2A("sample", {task: "task-1", after: 2, limit: 5});
  assert.equal(result.side_effects, false);
  assert.equal(calls[0].url, "https://host.example/api/command-center/a2a/projects/sample/replay?task=task-1&after=2&limit=5");
  assert.equal(calls[0].init.method, "GET");
  assert.equal(calls[0].init.body, undefined);
  await assert.rejects(client.replayA2A("sample", {limit: 501}), (error) => error.code === "validation");
});

test("observability exports are read-only and bounded on both surfaces", async () => {
  const doc = {side_effects: false, otlp: {resourceSpans: []}};
  const mcp = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: doc}}));
  const traces = await mcp.client.traces("sample", {after: 2, limit: 5});
  assert.equal(traces.side_effects, false);
  assert.deepEqual(mcp.calls[0].body.params.arguments, {project: "sample", after: 2, limit: 5});
  assert.equal((await mcp.client.metrics("sample")).side_effects, false);
  await assert.rejects(mcp.client.traces("sample", {limit: 501}), (error) => error.code === "validation");

  const a2a = harness(() => reply(200, {...doc, protocol: "a2a-draft/1.0"}));
  await a2a.client.tracesA2A("sample", {after: 3});
  assert.equal(a2a.calls[0].url, "https://host.example/api/command-center/a2a/projects/sample/traces?after=3");
  await a2a.client.metricsA2A("sample");
  assert.equal(a2a.calls[1].url, "https://host.example/api/command-center/a2a/projects/sample/metrics");
});

function attentionFeed(overrides = {}) {
  return {
    project_id: "sample", protocol_version: "1.0", generated_at: 1,
    counts: {approval: 1, takeover: 0, alert: 0, total: 1}, truncated: false, side_effects: false,
    items: [{id: "approval:task-1", kind: "approval", reason: "awaiting_review", task_id: "task-1",
      title: "Task", state: "awaiting_review", version: 2, actions: ["review", "revision"], updated_at: 1}],
    ...overrides,
  };
}

test("attention is served identically over MCP and A2A and rejects partial feeds", async () => {
  const mcp = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: attentionFeed()}}));
  const feed = await mcp.client.attention("sample", {limit: 50});
  assert.equal(feed.counts.total, 1);
  assert.deepEqual(mcp.calls[0].body.params.arguments, {project: "sample", limit: 50});
  assert.equal(mcp.calls[0].body.params.name, "attention.get");

  const a2a = harness(() => reply(200, {...attentionFeed(), protocol: "a2a-draft/1.0"}));
  await a2a.client.attentionA2A("sample", {limit: 20});
  assert.equal(a2a.calls[0].url, "https://host.example/api/command-center/a2a/projects/sample/attention?limit=20");
  assert.equal(a2a.calls[0].init.method, "GET");

  await assert.rejects(mcp.client.attention("sample", {limit: 201}), (error) => error.code === "validation");
  const broken = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: attentionFeed({counts: {approval: 2, takeover: 0, alert: 0, total: 1}})}}));
  await assert.rejects(broken.client.attention("sample"), (error) => error.code === "invalid_response");
  const truncated = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: attentionFeed({truncated: true})}}));
  await assert.rejects(truncated.client.attention("sample"), (error) => error.code === "invalid_response");
  const writes = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: attentionFeed({side_effects: true})}}));
  await assert.rejects(writes.client.attention("sample"), (error) => error.code === "invalid_response");
});

test("deprecation and sunset markers are surfaced through a callback", async () => {
  const notices = [];
  const fetch = async (url, init) => reply(200, agentCard(), {
    "deprecation": "version=2",
    "sunset": "Wed, 01 Jan 2027 00:00:00 GMT",
  });
  const client = new CommandCenterClient({
    baseUrl: "https://host.example/api/command-center/", token: TOKEN, fetch,
    sleep: async () => {},
    onDeprecation: (notice) => notices.push(notice),
  });
  await client.agentCard();
  assert.deepEqual(notices, [{
    path: "/a2a/agent-card",
    deprecation: "version=2",
    sunset: "Wed, 01 Jan 2027 00:00:00 GMT",
  }]);

  const throwing = new CommandCenterClient({
    baseUrl: "https://host.example/api/command-center/", token: TOKEN, fetch,
    sleep: async () => {},
    onDeprecation: () => { throw new Error("callback failure must not fail the call"); },
  });
  const card = await throwing.agentCard();
  assert.equal(card.workspace_id, "workspace");

  // No callback configured: response headers are simply ignored.
  const silent = new CommandCenterClient({
    baseUrl: "https://host.example/api/command-center/", token: TOKEN, fetch,
    sleep: async () => {},
  });
  const silentCard = await silent.agentCard();
  assert.equal(silentCard.workspace_id, "workspace");
});

test("501 is classified as runtime_failure and never retried", async () => {
  const {client, calls} = harness(() => reply(501, {error: "unsupported"}));
  await assert.rejects(client.agentCard(), (error) => {
    assert.equal(error.status, 501);
    assert.equal(error.category, "runtime_failure");
    assert.equal(error.retryable, false);
    assert.equal(error.attempts, 1);
    return true;
  });
  assert.equal(calls.length, 1);
});

test("oversized responses fail explicitly without silent truncation", async () => {
  const {client} = harness(() => reply(200, "x", {"content-length": String(5 * 1024 * 1024)}));
  await assert.rejects(client.agentCard(), (error) => error.code === "response_too_large" && error.retryable === false);

  const big = "x".repeat(4 * 1024 * 1024 + 1);
  const bodyFetch = harness(() => reply(200, big));
  await assert.rejects(bodyFetch.client.agentCard(), (error) => error.code === "response_too_large");
});

test("baseUrl rejects userinfo and non-loopback http while allowing loopback http", () => {
  assert.throws(() => new CommandCenterClient({baseUrl: "https://user:pass@host.example/api/command-center", token: TOKEN}), (error) => error.code === "validation");
  assert.throws(() => new CommandCenterClient({baseUrl: "http://host.example/api/command-center", token: TOKEN}), (error) => error.code === "validation");
  const local = new CommandCenterClient({baseUrl: "http://127.0.0.1:14000/api/command-center", token: TOKEN, fetch: async () => reply(200, agentCard())});
  assert.ok(local);
});

test("createTask forwards dependencyGates and maxRounds and validates before send", async () => {
  const {client, calls} = harness(() => reply(200, {
    protocol: "a2a-draft/1.0",
    version: "1.0",
    workspace_id: "workspace",
    project_id: "sample",
    task: task({id: "fallback", state: "blocked"}),
  }));
  await client.createTask({
    project: "sample",
    id: "fallback",
    title: "Fallback",
    objective: "Handle failed root",
    acceptance: "Passes",
    budget: 5,
    dependencyGates: [{depends_on: "root", condition: "on_failed_terminal"}],
    maxRounds: 4,
  });
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body.dependency_gates, [{depends_on: "root", condition: "on_failed_terminal"}]);
  assert.equal(calls[0].body.max_rounds, 4);

  await assert.rejects(
    client.createTask({
      project: "sample",
      title: "Bad Gate",
      objective: "Invalid",
      acceptance: "Never sent",
      budget: 5,
      dependencyGates: [{depends_on: "root", condition: "on_bogus"}],
    }),
    (error) => error.code === "validation" && error.category === "validation",
  );
  await assert.rejects(
    client.createTask({
      project: "sample",
      title: "Bad Rounds",
      objective: "Invalid",
      acceptance: "Never sent",
      budget: 5,
      maxRounds: 101,
    }),
    (error) => error.code === "validation" && error.category === "validation",
  );
  assert.equal(calls.length, 1);
});

test("read-only diagnostic helpers validate inputs and fail closed on authority or leak tampering", async () => {
  const factsFixture = (overrides = {}) => ({
    project_id: "sample",
    task_id: "task-1",
    task_state: "awaiting_review",
    task_version: 3,
    generated_at: 1,
    side_effects: false,
    agent_claims: {trust: "untrusted_agent_claim", artifact_claims: [], message_claims: []},
    harness_events: {trust: "platform_harness_event", events: [], executions: []},
    objective_evidence: {trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: []},
    ...overrides,
  });
  const statsFixture = (overrides = {}) => ({
    schema_version: 30,
    statistics_version: "openagent.capability-stats/v1",
    project_id: "sample",
    workspace_id: "workspace",
    generated_at: 1,
    min_recommended_samples: 5,
    untrusted_claims_excluded: true,
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    summary: {total_tasks: 1, insufficient_sample: true},
    agents: [],
    advisories: [],
    ...overrides,
  });
  const recoveryFixture = (overrides = {}) => ({
    schema_version: "openagent.recovery-evidence/v1",
    project_id: "sample",
    task_id: "task-1",
    authority: "diagnostic_only_non_authoritative",
    side_effects: false,
    task_state: "awaiting_review",
    task_version: 3,
    artifact_version: 1,
    artifact_hash: "a".repeat(64),
    verified: true,
    control_held: false,
    quota_deferred: false,
    audit_refs: ["evt-1"],
    ...overrides,
  });

  const factsHarness = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: factsFixture()}}));
  const facts = await factsHarness.client.taskFacts("sample", "task-1");
  assert.equal(facts.task_id, "task-1");
  assert.equal(factsHarness.calls[0].body.params.name, "task.facts");
  assert.deepEqual(factsHarness.calls[0].body.params.arguments, {project: "sample", task: "task-1"});

  const statsHarness = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: statsFixture()}}));
  const stats = await statsHarness.client.capabilityStats("sample");
  assert.equal(stats.authority, "diagnostic_only_non_authoritative");
  assert.equal(statsHarness.calls[0].body.params.name, "capability_stats.get");
  assert.deepEqual(statsHarness.calls[0].body.params.arguments, {project: "sample"});

  const recoveryHarness = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: recoveryFixture()}}));
  const recovery = await recoveryHarness.client.recoveryEvidence("sample", "task-1");
  assert.equal(recovery.verified, true);
  assert.equal(recoveryHarness.calls[0].body.params.name, "recovery_evidence.get");
  assert.deepEqual(recoveryHarness.calls[0].body.params.arguments, {project: "sample", task: "task-1"});
  const emptyRecovery = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: recoveryFixture({task_state: "ready", artifact_version: 0, artifact_hash: undefined, verified: false, audit_refs: []})}}));
  assert.equal((await emptyRecovery.client.recoveryEvidence("sample", "task-1")).artifact_version, 0);

  await assert.rejects(factsHarness.client.taskFacts("", "task-1"), (error) => error.code === "validation");
  await assert.rejects(recoveryHarness.client.recoveryEvidence("sample", " "), (error) => error.code === "validation");
  assert.equal(factsHarness.calls.length, 1);

  const tamperedFacts = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: factsFixture({side_effects: true})}}));
  await assert.rejects(tamperedFacts.client.taskFacts("sample", "task-1"), (error) => error.code === "invalid_response");

  const authoritativeStats = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: statsFixture({authority: "authoritative"})}}));
  await assert.rejects(authoritativeStats.client.capabilityStats("sample"), (error) => error.code === "invalid_response");

  const leakedRecovery = harness(() => reply(200, {jsonrpc: "2.0", id: 1, result: {content: [], structuredContent: recoveryFixture({context_text: "secret prompt"})}}));
  await assert.rejects(leakedRecovery.client.recoveryEvidence("sample", "task-1"), (error) => error.code === "invalid_response");
});

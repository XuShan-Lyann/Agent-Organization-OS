// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";
import {
  InMemorySecretStorage,
  MAX_STREAM_FRAME_BYTES,
  ORGANIZATION_HEADER,
  STREAM_CLIENT_PROTOCOL_CODE,
  STREAM_CLIENT_TIMEOUT_CODE,
  STREAM_POLICY_VIOLATION_CODE,
  SurfaceClient,
  SurfaceClientError,
  connectProjectEventStream,
  parseStreamFrame,
  requireSecretRef,
  streamRetryDelayMs,
  summarizeTerminationFacts,
} from "../src/surface-client.ts";

function startMockServer(handler) {
  const server = http.createServer(handler);
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      resolve({
        baseUrl: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise((r) => server.close(r)),
      });
    });
  });
}

function makeFakeSocketFactory() {
  const sockets = [];
  const factory = (url, headers) => {
    const closed = [];
    const sock = {
      url,
      headers,
      closed,
      onmessage: null,
      onerror: null,
      onclose: null,
      emitMessage(payload) {
        this.onmessage?.({ data: typeof payload === "string" ? payload : JSON.stringify(payload) });
      },
      emitClose(code, reason = "") {
        this.onclose?.({ code, reason });
      },
      close(code, reason) {
        closed.push({ code, reason });
      },
    };
    sockets.push(sock);
    return sock;
  };
  return { sockets, factory };
}

function eventFrame(seq, id, project = "proj-1", taskId = "task-1") {
  return {
    type: "event",
    protocol_version: "1.0",
    cursor: seq,
    event: {
      sequence: seq,
      event_id: id,
      trace_id: "trace-1",
      protocol_version: "1.0",
      project_id: project,
      task_id: taskId,
      actor: "operator",
      type: "task.updated",
      state: "running",
      task_version: seq,
      created_at: 1000 + seq,
    },
  };
}

test("InMemorySecretStorage validates refs, rotates, deletes, and redacts serialized output", () => {
  const store = new InMemorySecretStorage();
  assert.throws(() => requireSecretRef(""), /invalid secret reference/);
  assert.throws(() => requireSecretRef("bad/ref"), /invalid secret reference/);
  assert.throws(() => requireSecretRef("bad ref"), /invalid secret reference/);
  assert.throws(() => store.setSecret("tok-1", "   "), /non-empty/);

  store.setSecret("tok-1", "super-secret-value");
  assert.equal(store.getSecret("tok-1"), "super-secret-value");
  assert.equal(JSON.stringify(store).includes("super-secret-value"), false);
  assert.equal(String(store), "[RedactedSecretStorage]");

  store.setSecret("tok-1", "rotated-secret-value");
  assert.equal(store.getSecret("tok-1"), "rotated-secret-value");

  store.deleteSecret("tok-1");
  assert.equal(store.getSecret("tok-1"), null);
});

test("SurfaceClient session mode sends Origin, X-Command-Center-Organization, Cookie and never Authorization", async () => {
  const seen = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    seen.push({
      method: req.method,
      url: req.url,
      headers: req.headers,
      body: chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined,
    });
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/me") {
      res.end(JSON.stringify({ actor_id: "user-1", organization_id: "org-1" }));
      return;
    }
    if (req.url === "/v1/projects/proj-1/notification-preference") {
      res.end(JSON.stringify({ project_id: "proj-1", mode: "muted", version: 1, updated_at: 10 }));
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not_found" }));
  });

  try {
    const secrets = new InMemorySecretStorage();
    secrets.setSecret("host-session", "sid=cookie-secret-xyz");
    const client = new SurfaceClient({
      baseUrl: server.baseUrl,
      authMode: "session",
      sessionCookieRef: "host-session",
      secretStore: secrets,
      organizationId: "org-1",
      origin: server.baseUrl,
      workspaceId: "ws-1",
      deviceId: "desk-1",
      platform: "desktop",
    });

    const desc = client.describe();
    assert.equal(desc.authMode, "session");
    assert.equal(desc.sessionCookieRef, "host-session");
    assert.equal(JSON.stringify(desc).includes("cookie-secret-xyz"), false);

    const me = await client.getMe();
    assert.equal(me.organization_id, "org-1");
    assert.equal(seen[0].headers.authorization, undefined);
    assert.equal(seen[0].headers.cookie, "sid=cookie-secret-xyz");
    assert.equal(seen[0].headers[ORGANIZATION_HEADER.toLowerCase()], "org-1");

    const pref = await client.updateNotificationPreference(
      "proj-1",
      { mode: "muted", version: 0 },
      "idem-pref-1",
    );
    assert.equal(pref.mode, "muted");
    assert.equal(seen[1].headers.authorization, undefined);
    assert.equal(seen[1].headers.origin, server.baseUrl);
    assert.equal(seen[1].headers["idempotency-key"], "idem-pref-1");
    assert.deepEqual(seen[1].body, { mode: "muted", version: 0 });

    const streamUrl = client.buildStreamUrl("proj-1", 7, { taskId: "task-9" });
    assert.equal(
      streamUrl,
      `${server.baseUrl.replace("http://", "ws://")}/v1/projects/proj-1/stream?organization=org-1&after=7&task=task-9`,
    );

    assert.throws(
      () => new SurfaceClient({
        baseUrl: server.baseUrl,
        authMode: "session",
        token: "forbidden-in-session",
        workspaceId: "ws-1",
        deviceId: "desk-1",
        platform: "desktop",
      }),
      /not allowed in session authMode/,
    );
  } finally {
    await server.close();
  }
});

test("SurfaceClient enforces 4 MiB response cap and fail-closed TaskFactModel checks", async () => {
  const server = await startMockServer((req, res) => {
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/projects/p1/tasks/t1/facts") {
      res.end(JSON.stringify({
        project_id: "p1",
        task_id: "t1",
        task_state: "awaiting_review",
        task_version: 2,
        generated_at: 1,
        side_effects: true, // invalid!
        agent_claims: { trust: "untrusted_agent_claim", artifact_claims: [], message_claims: [] },
        harness_events: { trust: "platform_harness_event", events: [], executions: [] },
        objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
      }));
      return;
    }
    if (req.url === "/v1/projects/p1/tasks/t2/facts") {
      res.end(JSON.stringify({
        project_id: "p1",
        task_id: "t2",
        task_state: "awaiting_review",
        task_version: 2,
        generated_at: 1,
        side_effects: false,
        agent_claims: { trust: "verified_objective_evidence", artifact_claims: [], message_claims: [] }, // tampered trust!
        harness_events: { trust: "platform_harness_event", events: [], executions: [] },
        objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
      }));
      return;
    }
    if (req.url === "/v1/me") {
      res.end(`{"actor_id":"${"a".repeat(4 * 1024 * 1024 + 64)}"}`);
      return;
    }
    res.statusCode = 404;
    res.end("{}");
  });

  try {
    const client = new SurfaceClient({
      baseUrl: server.baseUrl,
      token: "tok",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      platform: "desktop",
    });
    await assert.rejects(
      () => client.getTaskFacts("p1", "t1"),
      (err) => err instanceof SurfaceClientError && err.code === "invalid_response",
    );
    await assert.rejects(
      () => client.getTaskFacts("p1", "t2"),
      (err) => err instanceof SurfaceClientError && err.code === "invalid_response",
    );
    await assert.rejects(
      () => client.getMe(),
      (err) => err instanceof SurfaceClientError && err.code === "response_too_large",
    );
  } finally {
    await server.close();
  }
});

test("parseStreamFrame rejects oversized, malformed, foreign-project, and wrong-version frames", () => {
  assert.throws(() => parseStreamFrame("x".repeat(MAX_STREAM_FRAME_BYTES + 1), "proj-1"), /64 KiB/);
  assert.throws(() => parseStreamFrame("{bad-json", "proj-1"), /JSON/);
  assert.throws(() => parseStreamFrame(JSON.stringify({ type: "ready", protocol_version: "2.0", cursor: 0 }), "proj-1"), /protocol_version/);
  assert.throws(() => parseStreamFrame(JSON.stringify(eventFrame(1, "ev-1", "foreign-proj")), "proj-1"), /validation/);
  assert.throws(() => parseStreamFrame(JSON.stringify({ type: "heartbeat", protocol_version: "1.0", cursor: 0, event: {} }), "proj-1"), /unexpected event/);

  const ok = parseStreamFrame(JSON.stringify(eventFrame(3, "ev-3", "proj-1")), "proj-1");
  assert.equal(ok.type, "event");
  assert.equal(ok.cursor, 3);
  assert.equal(streamRetryDelayMs(1, 100, 0), 80);
  assert.equal(streamRetryDelayMs(2, 100, 1), 240);
});

test("connectProjectEventStream reconnects from last cursor, deduplicates event_id, and rotates secrets", async () => {
  const { sockets, factory } = makeFakeSocketFactory();
  const secrets = new InMemorySecretStorage();
  secrets.setSecret("api-tok", "token-v1");
  const received = [];
  const reconnects = [];

  const sub = connectProjectEventStream({
    projectId: "proj-1",
    resolveConnection: async (cursor) => ({
      url: `ws://127.0.0.1:9999/v1/projects/proj-1/stream?after=${cursor}`,
      headers: { Authorization: `Bearer ${secrets.getSecret("api-tok")}` },
    }),
    handlers: {
      onEvent: (ev, cursor) => received.push({ id: ev.event_id, cursor }),
      onReconnectScheduled: (info) => reconnects.push(info),
    },
    options: {
      after: 0,
      baseRetryDelayMs: 5,
      readyTimeoutMs: 500,
      idleTimeoutMs: 500,
      webSocketFactory: factory,
    },
  });

  await new Promise((r) => setTimeout(r, 10));
  assert.equal(sockets.length, 1);
  assert.equal(sockets[0].headers.Authorization, "Bearer token-v1");
  sockets[0].emitMessage({ type: "ready", protocol_version: "1.0", cursor: 0 });
  sockets[0].emitMessage(eventFrame(1, "ev-1"));
  sockets[0].emitMessage(eventFrame(2, "ev-2"));
  assert.equal(sub.cursor, 2);

  // Rotate token and simulate unexpected drop.
  secrets.setSecret("api-tok", "token-v2");
  sockets[0].emitClose(1006, "network drop");

  await new Promise((r) => setTimeout(r, 40));
  assert.equal(reconnects.length, 1);
  assert.equal(reconnects[0].cursor, 2);
  assert.equal(sockets.length, 2);
  assert.equal(sockets[1].url.endsWith("after=2"), true);
  assert.equal(sockets[1].headers.Authorization, "Bearer token-v2");

  sockets[1].emitMessage({ type: "ready", protocol_version: "1.0", cursor: 2 });
  // Duplicate event_id at newer sequence must still be deduplicated.
  sockets[1].emitMessage(eventFrame(3, "ev-2"));
  sockets[1].emitMessage(eventFrame(4, "ev-4"));
  assert.deepEqual(received, [
    { id: "ev-1", cursor: 1 },
    { id: "ev-2", cursor: 2 },
    { id: "ev-4", cursor: 4 },
  ]);
  sub.close();
});

test("connectProjectEventStream halts permanently on protocol violation (4002) and auth revocation (1008), and retries timeout (4000)", async () => {
  // 1. Protocol violation (wrong ready cursor) -> 4002, zero reconnects.
  {
    const { sockets, factory } = makeFakeSocketFactory();
    const closes = [];
    const reconnects = [];
    connectProjectEventStream({
      projectId: "proj-1",
      resolveConnection: async (cursor) => ({ url: `ws://127.0.0.1:9999/stream?after=${cursor}`, headers: {} }),
      handlers: {
        onClose: (info) => closes.push(info),
        onReconnectScheduled: (info) => reconnects.push(info),
      },
      options: { after: 5, baseRetryDelayMs: 5, webSocketFactory: factory },
    });
    await new Promise((r) => setTimeout(r, 10));
    sockets[0].emitMessage({ type: "ready", protocol_version: "1.0", cursor: 99 });
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(sockets[0].closed[0].code, STREAM_CLIENT_PROTOCOL_CODE);
    assert.equal(reconnects.length, 0);
    assert.equal(closes[0].permanent, true);
  }

  // 2. Auth revocation (1008) -> onAuthRevoked, zero reconnects.
  {
    const { sockets, factory } = makeFakeSocketFactory();
    const revoked = [];
    const reconnects = [];
    connectProjectEventStream({
      projectId: "proj-1",
      resolveConnection: async (cursor) => ({ url: `ws://127.0.0.1:9999/stream?after=${cursor}`, headers: {} }),
      handlers: {
        onAuthRevoked: (info) => revoked.push(info),
        onReconnectScheduled: (info) => reconnects.push(info),
      },
      options: { after: 0, baseRetryDelayMs: 5, webSocketFactory: factory },
    });
    await new Promise((r) => setTimeout(r, 10));
    sockets[0].emitClose(STREAM_POLICY_VIOLATION_CODE, "authorization");
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(revoked.length, 1);
    assert.equal(revoked[0].code, STREAM_POLICY_VIOLATION_CODE);
    assert.equal(reconnects.length, 0);
  }

  // 3. Ready timeout (4000) -> reconnects automatically.
  {
    const { sockets, factory } = makeFakeSocketFactory();
    const reconnects = [];
    const sub = connectProjectEventStream({
      projectId: "proj-1",
      resolveConnection: async (cursor) => ({ url: `ws://127.0.0.1:9999/stream?after=${cursor}`, headers: {} }),
      handlers: {
        onReconnectScheduled: (info) => reconnects.push(info),
      },
      options: { after: 0, readyTimeoutMs: 25, baseRetryDelayMs: 5, webSocketFactory: factory },
    });
    await new Promise((r) => setTimeout(r, 70));
    assert.equal(sockets[0].closed[0].code, STREAM_CLIENT_TIMEOUT_CODE);
    assert.ok(reconnects.length >= 1);
    assert.ok(sockets.length >= 2);
    sub.close();
  }
});

test("summarizeTerminationFacts distinguishes unconfirmed, running, and idle executions", () => {
  const baseFacts = {
    project_id: "p1",
    task_id: "t1",
    task_state: "running",
    task_version: 3,
    generated_at: 100,
    side_effects: false,
    agent_claims: { trust: "untrusted_agent_claim", artifact_claims: [], message_claims: [] },
    harness_events: { trust: "platform_harness_event", events: [], executions: [] },
    objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
  };
  assert.deepEqual(summarizeTerminationFacts(baseFacts), {
    hasUnconfirmedTermination: false,
    unconfirmedExecutionIds: [],
    activeExecutionIds: [],
    isExecutionBlocking: false,
  });

  const busyFacts = {
    ...baseFacts,
    harness_events: {
      ...baseFacts.harness_events,
      executions: [
        { id: "ex-run", adapter_id: "a1", state: "running", exit_code: 0, duration_ms: 10, requested_by: "m1", trust: "platform_harness_event", created_at: 1, started_at: 1 },
        { id: "ex-unconf", adapter_id: "a1", state: "cancelled", termination_unconfirmed: true, exit_code: -1, duration_ms: 20, requested_by: "m1", trust: "platform_harness_event", created_at: 2, started_at: 2 },
        { id: "ex-done", adapter_id: "a1", state: "cancelled", termination_unconfirmed: false, exit_code: 0, duration_ms: 30, requested_by: "m1", trust: "platform_harness_event", created_at: 3, started_at: 3 },
      ],
    },
  };
  assert.deepEqual(summarizeTerminationFacts(busyFacts), {
    hasUnconfirmedTermination: true,
    unconfirmedExecutionIds: ["ex-unconf"],
    activeExecutionIds: ["ex-run"],
    isExecutionBlocking: true,
  });
});

test("SurfaceClient supports revision, objective harness-handoff, chat, read-state, agents, and executions with strict validation", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, idempotency: req.headers["idempotency-key"], body });
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ ok: true }));
  });

  try {
    const client = new SurfaceClient({
      baseUrl: server.baseUrl,
      token: "tok-parity",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      platform: "desktop",
    });

    // Reject untrusted context fields on harness-handoff before sending.
    assert.throws(
      () =>
        client.handoffTaskExecution(
          "p1",
          "t1",
          { version: 2, target_actor: "m2", target_adapter_id: "adp-2", reason: "switch", context_text: "bad" },
          "idem-bad-1",
        ),
      /rejects context_text/,
    );
    assert.throws(
      () =>
        client.handoffTaskExecution(
          "p1",
          "t1",
          { version: 2, target_actor: "m2", target_adapter_id: "adp-2", reason: "switch", file_snapshot: ["a.go"] },
          "idem-bad-2",
        ),
      /rejects context_text/,
    );
    assert.throws(
      () =>
        client.handoffTaskExecution(
          "p1",
          "t1",
          { version: 2, target_actor: "m2", target_adapter_id: "adp-2", reason: "switch", agent_claim_in_objective: true },
          "idem-bad-3",
        ),
      /rejects context_text/,
    );
    assert.throws(() => client.requestRevision("p1", "t1", { version: 2, reason: "   " }, "idem-bad-rev"), /reason is required/);
    assert.throws(() => client.sendMessage("p1", { message_type: "message.send", text: "hi", payload: { a: 1 } }, "idem-m-bad1"), /no payload/);
    assert.throws(() => client.sendMessage("p1", { message_type: "request.help", text: "bad", payload: { question: "q" } }, "idem-m-bad2"), /empty text/);
    assert.throws(() => client.sendMessage("p1", { message_type: "request.help", payload: [] }, "idem-m-bad3"), /object payload/);
    assert.throws(() => client.sendMessage("p1", { message_type: "unknown.type", text: "x" }, "idem-m-bad4"), /unsupported message_type/);
    assert.throws(() => client.markMessagesRead("p1", { cursor: 0, version: 0 }, "idem-rs-bad"), /positive safe integer/);
    assert.equal(calls.length, 0);

    await client.listWorkspaceAgents();
    await client.requestRevision("p1", "t1", { version: 2, reason: "needs fix" }, "idem-rev");
    await client.handoffTaskExecution(
      "p1",
      "t1",
      { version: 3, target_actor: "m2", target_adapter_id: "adp-2", reason: "switch runtime", control_lease_id: "cl-1" },
      "idem-hoff",
    );
    await client.listHarnessHandoffs("p1", "t1");
    await client.listMessages("p1", { taskId: "t1", after: 1, limit: 20 });
    await client.sendMessage("p1", { task_id: "t1", text: "hello room" }, "idem-msg-1");
    await client.sendMessage(
      "p1",
      { message_type: "request.help", task_id: "t1", payload: { question: "scope?", blocking: false } },
      "idem-msg-2",
    );
    await client.getMessageReadState("p1", "t1");
    await client.getMessageReadState("p1");
    await client.markMessagesRead("p1", { task_id: "t1", cursor: 5, version: 0 }, "idem-read-1");
    await client.listTaskExecutions("p1", "t1", { after: "ex-1", limit: 10 });
    await client.cancelTaskExecution("p1", "t1", "ex-2", "idem-ex-cancel");

    assert.deepEqual(
      calls.map((c) => [c.method, c.url, c.idempotency ?? null, c.body ?? null]),
      [
        ["GET", "/v1/workspaces/ws-1/agents", null, null],
        ["POST", "/v1/projects/p1/tasks/t1/revision", "idem-rev", { version: 2, reason: "needs fix" }],
        ["POST", "/v1/projects/p1/tasks/t1/harness-handoff", "idem-hoff", { version: 3, target_actor: "m2", target_adapter_id: "adp-2", reason: "switch runtime", control_lease_id: "cl-1" }],
        ["GET", "/v1/projects/p1/tasks/t1/harness-handoffs", null, null],
        ["GET", "/v1/projects/p1/messages?task=t1&after=1&limit=20", null, null],
        ["POST", "/v1/projects/p1/messages", "idem-msg-1", { message_type: "message.send", task_id: "t1", text: "hello room" }],
        ["POST", "/v1/projects/p1/messages", "idem-msg-2", { message_type: "request.help", task_id: "t1", payload: { question: "scope?", blocking: false } }],
        ["GET", "/v1/projects/p1/messages/read-state?task=t1", null, null],
        ["GET", "/v1/projects/p1/messages/read-state", null, null],
        ["POST", "/v1/projects/p1/messages/read-state", "idem-read-1", { cursor: 5, version: 0, task_id: "t1" }],
        ["GET", "/v1/projects/p1/tasks/t1/executions?after=ex-1&limit=10", null, null],
        ["POST", "/v1/projects/p1/tasks/t1/executions/ex-2/cancel", "idem-ex-cancel", {}],
      ],
    );
  } finally {
    await server.close();
  }
});

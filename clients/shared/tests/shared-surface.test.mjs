// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";
import {
  InMemorySecretStorage,
  MAX_STREAM_FRAME_BYTES,
  MAX_RESPONSE_BYTES,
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

test("SurfaceClient bounds streaming reads and cancels oversized response bodies", async () => {
  const chunkSize = 64 * 1024;
  const makeClient = (body, headers = {}) => new SurfaceClient({
    baseUrl: "https://cc.example.com",
    token: "tok",
    workspaceId: "ws-1",
    deviceId: "desk-1",
    platform: "desktop",
    fetchImpl: async () => new Response(body, {
      status: 200,
      headers: { "Content-Type": "application/json", ...headers },
    }),
  });

  let pulls = 0;
  let cancels = 0;
  const streamedBody = new ReadableStream({
    pull(controller) {
      pulls += 1;
      if (pulls <= (MAX_RESPONSE_BYTES / chunkSize) * 2) {
        controller.enqueue(new Uint8Array(chunkSize));
      } else {
        controller.close();
      }
    },
    cancel() {
      cancels += 1;
    },
  });
  await assert.rejects(
    () => makeClient(streamedBody).getMe(),
    (err) => err instanceof SurfaceClientError && err.code === "response_too_large",
  );
  assert.equal(cancels, 1, "oversized stream must be cancelled");
  // ReadableStream may have one additional in-flight pull when cancellation arrives.
  assert.ok(pulls <= MAX_RESPONSE_BYTES / chunkSize + 2, `oversized stream was fully buffered (${pulls} chunks)`);

  let declaredPulls = 0;
  let declaredCancels = 0;
  const declaredBody = new ReadableStream({
    pull(controller) {
      declaredPulls += 1;
      if (declaredPulls <= 2) {
        controller.enqueue(new Uint8Array(chunkSize));
      } else {
        controller.close();
      }
    },
    cancel() {
      declaredCancels += 1;
    },
  });
  await assert.rejects(
    () => makeClient(declaredBody, { "Content-Length": String(MAX_RESPONSE_BYTES + 1) }).getMe(),
    (err) => err instanceof SurfaceClientError && err.code === "response_too_large",
  );
  // Response construction may schedule one prefetch before the header is inspected.
  assert.ok(declaredPulls <= 1, "oversized Content-Length should not trigger sustained body reads");
  assert.equal(declaredCancels, 1, "declared oversized body must be cancelled");
});

test("SurfaceClient rejects baseUrl query parameters and fragments", () => {
  for (const baseUrl of ["https://cc.example.com?token=leak", "https://cc.example.com/#fragment"]) {
    assert.throws(() => new SurfaceClient({
      baseUrl,
      token: "tok",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      platform: "desktop",
    }), /query parameters or fragments/);
  }
});

test("SurfaceClient preserves chunked UTF-8 JSON responses", async () => {
  const expected = { actor_id: "操作员-😀", organization_id: "org-1" };
  const bytes = new TextEncoder().encode(JSON.stringify(expected));
  const body = new ReadableStream({
    start(controller) {
      for (let offset = 0; offset < bytes.length; offset += 3) {
        controller.enqueue(bytes.slice(offset, Math.min(offset + 3, bytes.length)));
      }
      controller.close();
    },
  });
  const client = new SurfaceClient({
    baseUrl: "https://cc.example.com",
    token: "tok",
    workspaceId: "ws-1",
    deviceId: "desk-1",
    platform: "desktop",
    fetchImpl: async () => new Response(body, {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }),
  });
  assert.deepEqual(await client.getMe(), expected);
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

test("connectProjectEventStream validates retry, timeout, and dedup bounds", () => {
  const invalidOptions = [
    { maxReconnectAttempts: 1.5 },
    { baseRetryDelayMs: Number.POSITIVE_INFINITY },
    { readyTimeoutMs: Number.NaN },
    { idleTimeoutMs: -1 },
    { maxSeenEventIds: Number.POSITIVE_INFINITY },
  ];
  for (const options of invalidOptions) {
    const { factory } = makeFakeSocketFactory();
    let sub;
    try {
      assert.throws(() => {
        sub = connectProjectEventStream({
          projectId: "proj-1",
          resolveConnection: async () => ({ url: "ws://127.0.0.1:9999/stream", headers: {} }),
          handlers: {},
          options: { ...options, webSocketFactory: factory },
        });
      }, /must be/);
    } finally {
      sub?.close();
    }
  }
  assert.ok(Number.isFinite(streamRetryDelayMs(Number.NaN, 100, Number.NaN)));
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

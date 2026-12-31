// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";
import {
  DesktopShell,
  buildGovernedCcctlInvocation,
  parseDesktopProfileList,
  redactSecretOutput,
  resolveAllowedWorkbenchUrl,
  serializeDesktopProfileList,
  validateDesktopProfile,
  validateLocalWorkspacePath,
} from "../src/shell.ts";
import {
  InMemorySecretStorage,
  STREAM_POLICY_VIOLATION_CODE,
  SurfaceClientError,
} from "../../shared/src/surface-client.ts";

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

test("DesktopShell registers desktop device, navigates webview, polls and acks deliveries", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, auth: req.headers.authorization, idempotency: req.headers["idempotency-key"], body });

    res.setHeader("Content-Type", "application/json");
    if (req.method === "POST" && req.url === "/v1/workspaces/ws-1/devices") {
      res.end(JSON.stringify({ id: body.id, workspace_id: "ws-1", actor_id: "user-1", label: body.label, platform: body.platform, created_at: 1, last_seen_at: 1 }));
      return;
    }
    if (req.method === "GET" && req.url === "/v1/workspaces/ws-1/devices/desk-1/deliveries?limit=10") {
      res.end(JSON.stringify({
        workspace_id: "ws-1",
        device_id: "desk-1",
        generated_at: 2,
        counts: { approval: 1, takeover: 0, alert: 0, total: 1 },
        items: [{ id: "del-1", project_id: "proj-1", kind: "approval", reason: "awaiting_review", task_id: "task-1", title: "Review PR", state: "awaiting_review", version: 3, actions: ["approve"], path: "/projects/proj-1/tasks/task-1", updated_at: 2 }],
        truncated: false,
        side_effects: false,
      }));
      return;
    }
    if (req.method === "POST" && req.url === "/v1/workspaces/ws-1/devices/desk-1/deliveries/ack") {
      res.end(JSON.stringify({ device_id: "desk-1", acknowledged: body.ids.length }));
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not_found" }));
  });

  try {
    const navigated = [];
    const notified = [];
    const shell = new DesktopShell({
      baseUrl: server.baseUrl,
      token: "secret-bearer-token",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      deviceLabel: "MacBook Pro",
      bridge: {
        navigateWebView: (url) => { navigated.push(url); },
        notifyPointer: (ptr) => { notified.push(ptr); },
      },
    });

    const boot = await shell.bootstrap("proj-1");
    assert.equal(boot.device.platform, "desktop");
    assert.equal(navigated[0], `${server.baseUrl}/command-center?workspace=ws-1&project=proj-1`);

    const deliveries = await shell.onWindowFocus(10);
    assert.equal(deliveries.items.length, 1);
    assert.equal(notified.length, 1);
    assert.equal(notified[0].path, "/projects/proj-1/tasks/task-1");

    const ack = await shell.ackDeliveryPointers(["del-1"], "idem-desk-1");
    assert.equal(ack.acknowledged, 1);
    assert.equal(calls[2].idempotency, "idem-desk-1");
    assert.equal(calls[0].auth, "Bearer secret-bearer-token");
    assert.equal(shell.buildStreamUrl("proj-1", 42), `${server.baseUrl.replace("http://", "ws://")}/v1/projects/proj-1/stream?after=42`);
    assert.equal(JSON.stringify(shell.client.describe()).includes("secret-bearer-token"), false);
  } finally {
    await server.close();
  }
});

test("DesktopShell rejects remote insecure http and surfaces HTTP errors", async () => {
  assert.throws(
    () => new DesktopShell({
      baseUrl: "http://remote.example.com",
      token: "tok",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      deviceLabel: "Desktop",
    }),
    /insecure baseUrl/,
  );

  const server = await startMockServer((_req, res) => {
    res.statusCode = 401;
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ error: "unauthorized" }));
  });

  try {
    const shell = new DesktopShell({
      baseUrl: server.baseUrl,
      token: "expired",
      workspaceId: "ws-1",
      deviceId: "desk-1",
      deviceLabel: "Desktop",
    });
    await assert.rejects(() => shell.fetchAttention("proj-1"), (err) => err instanceof SurfaceClientError && err.status === 401 && err.code === "unauthorized");
  } finally {
    await server.close();
  }
});

test("DesktopShell supports SecretStorageBridge, task workbench URLs, and 1-to-1 governed triage commands", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, auth: req.headers.authorization, idempotency: req.headers["idempotency-key"], body });
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ id: "t-1", project_id: "proj-1", state: "ok", version: 2, artifact_version: 1, attempt_no: 1, max_attempts: 2, passed: true }));
  });

  try {
    const secrets = new InMemorySecretStorage();
    secrets.setSecret("desktop-key", "desk-secret-1");
    const shell = new DesktopShell({
      baseUrl: server.baseUrl,
      credentialRef: "desktop-key",
      secretStore: secrets,
      workspaceId: "ws-1",
      deviceId: "desk-2",
      deviceLabel: "Workstation",
    });

    assert.equal(
      shell.workbenchUrl("proj-1", "task-7"),
      `${server.baseUrl}/command-center?workspace=ws-1&project=proj-1&task=task-7`,
    );
    assert.throws(() => shell.workbenchUrl(undefined, "task-7"), /projectId is required/);
    assert.equal(JSON.stringify(shell.client.describe()).includes("desk-secret-1"), false);

    await shell.verifyTask("proj-1", "t-1", { version: 2, artifact_version: 1, artifact_hash: "sha256:abc" }, "idem-v");
    await shell.reviewTask("proj-1", "t-1", { version: 2, artifact_version: 1, artifact_hash: "sha256:abc", approve: true, reason: "looks good" }, "idem-r");
    await shell.takeTaskControl("proj-1", "t-1", { version: 3, reason: "inspect" }, "idem-tc");
    await shell.releaseTaskControl("proj-1", "t-1", { version: 4, lease_id: "lease-1", reason: "done" }, "idem-rc");
    await shell.requestTaskCancel("proj-1", "t-1", 5, "idem-cr");
    await shell.forceTaskCancel("proj-1", "t-1", 6, "idem-fc");
    await shell.retryTask("proj-1", "t-1", 7, "idem-rt");
    assert.throws(() => shell.increaseTaskBudget("proj-1", "t-1", 9, 0, "idem-budget"), /delta/);
    await shell.increaseTaskBudget("proj-1", "t-1", 9, 3, "idem-budget");
    await shell.reassignTask("proj-1", "t-1", { version: 8, target_actor: "mock-2", reason: "reroute" }, "idem-ra");

    assert.deepEqual(
      calls.map((c) => [c.method, c.url, c.idempotency, c.body]),
      [
        ["POST", "/v1/projects/proj-1/tasks/t-1/verify", "idem-v", { version: 2, artifact_version: 1, artifact_hash: "sha256:abc" }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/review", "idem-r", { version: 2, artifact_version: 1, artifact_hash: "sha256:abc", approve: true, reason: "looks good" }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/control", "idem-tc", { version: 3, reason: "inspect" }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/control/release", "idem-rc", { version: 4, lease_id: "lease-1", reason: "done" }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/cancel-request", "idem-cr", { version: 5 }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/cancel", "idem-fc", { version: 6 }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/retry", "idem-rt", { version: 7 }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/increase-budget", "idem-budget", { version: 9, delta: 3 }],
        ["POST", "/v1/projects/proj-1/tasks/t-1/reassign", "idem-ra", { version: 8, target_actor: "mock-2", reason: "reroute" }],
      ],
    );
    assert.ok(calls.every((c) => c.auth === "Bearer desk-secret-1"));
  } finally {
    await server.close();
  }
});

test("validateDesktopProfile and resolveAllowedWorkbenchUrl reject secrets and unsafe navigation", () => {
  const valid = validateDesktopProfile({
    id: "work-1",
    label: "Workstation",
    baseUrl: "https://cc.example.com/",
    workspaceId: "ws-1",
    authMode: "bearer",
    credentialRef: "desktop-pat-1",
    deviceId: "desk-1",
    deviceLabel: "Desktop",
    defaultProjectId: "proj-1",
    localWorkspaceRoot: "C:\\src\\openagent",
    sshTargetHint: "ops@build-host",
  });
  assert.equal(valid.baseUrl, "https://cc.example.com");

  const roundTrip = parseDesktopProfileList(serializeDesktopProfileList([valid]));
  assert.deepEqual(roundTrip, [valid]);

  assert.throws(() => validateDesktopProfile({ ...valid, token: "nope" }), /secret field/);
  assert.throws(() => validateDesktopProfile({ ...valid, cookie: "sid=1" }), /secret field/);
  assert.throws(() => validateDesktopProfile({ ...valid, label: "leak ccpat_abc123" }), /plaintext token/);
  assert.throws(() => validateDesktopProfile({ ...valid, baseUrl: "http://cc.example.com" }), /insecure baseUrl/);

  assert.equal(
    resolveAllowedWorkbenchUrl("https://cc.example.com", "/projects/proj-1/tasks/t-9"),
    "https://cc.example.com/command-center?project=proj-1&task=t-9",
  );
  assert.equal(
    resolveAllowedWorkbenchUrl("https://cc.example.com", "https://cc.example.com/command-center/app?project=proj-1"),
    "https://cc.example.com/command-center/app?project=proj-1",
  );
  assert.throws(() => resolveAllowedWorkbenchUrl("https://cc.example.com", "https://evil.example/command-center"), /cross-origin/);
  assert.throws(() => resolveAllowedWorkbenchUrl("https://cc.example.com", "//evil.example/command-center"), /protocol-relative/);
  assert.throws(() => resolveAllowedWorkbenchUrl("https://cc.example.com", "javascript:alert(1)"), /disallowed navigation scheme/);
  assert.throws(() => resolveAllowedWorkbenchUrl("https://cc.example.com", "/command-center?token=leak"), /credential query parameter/);
});

test("DesktopShell workspace companion validates paths, builds env-only ccctl calls, and redacts secrets", () => {
  assert.equal(validateLocalWorkspacePath("C:\\repo", "src\\app"), "C:\\repo\\src\\app");
  assert.equal(validateLocalWorkspacePath("/srv/repo", "docs/readme.md"), "/srv/repo/docs/readme.md");
  assert.throws(() => validateLocalWorkspacePath("relative/root", "a"), /absolute/);
  assert.throws(() => validateLocalWorkspacePath("/srv/repo", "../etc/passwd"), /escapes workspace root/);
  assert.throws(() => validateLocalWorkspacePath("C:\\repo", "..\\secret"), /escapes workspace root/);

  const inv = buildGovernedCcctlInvocation("https://cc.example.com/", "ccpat_secret_xyz", {
    command: "ide-workspace",
    projectId: "proj-1",
    taskId: "t-1",
  });
  assert.deepEqual(inv.args, ["--url", "https://cc.example.com", "ide-workspace", "--project", "proj-1", "--task", "t-1"]);
  assert.equal(inv.args.join(" ").includes("ccpat_secret_xyz"), false);
  assert.equal(inv.env.CC_TOKEN, "ccpat_secret_xyz");
  assert.equal(redactSecretOutput("err: ccpat_secret_xyz leaked", ["ccpat_secret_xyz"]), "err: [REDACTED] leaked");
});

test("DesktopShell.fromProfile supports IDEWorkspace, openDeliveryPointer, and live watcher dedup + 1008 halt", async () => {
  let deliveryCalls = 0;
  let ackBody;
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && req.url === "/v1/projects/proj-1/ide-workspace?task=t-1") {
      res.end(JSON.stringify({
        protocol_version: "1.0",
        workspace_id: "ws-1",
        project: { id: "proj-1", name: "Demo", workspace_id: "ws-1", created_at: 1 },
        task_id: "t-1",
        graph: { tasks: [] },
        scoped_artifacts: [],
        transcripts: [],
        adapters: [],
        executions: [],
        harness_handoffs: [],
        side_effects: false,
      }));
      return;
    }
    if (req.method === "GET" && req.url === "/v1/workspaces/ws-1/devices/desk-p/deliveries?limit=10") {
      deliveryCalls += 1;
      res.end(JSON.stringify({
        workspace_id: "ws-1",
        device_id: "desk-p",
        generated_at: deliveryCalls,
        counts: { approval: 1, takeover: 0, alert: 0, total: 1 },
        items: [{ id: "del-1", project_id: "proj-1", kind: "approval", reason: "awaiting_review", task_id: "t-1", title: "Review", state: "awaiting_review", version: 2, actions: ["approve"], path: "/projects/proj-1/tasks/t-1", updated_at: 1 }],
        truncated: false,
        side_effects: false,
      }));
      return;
    }
    if (req.method === "POST" && req.url === "/v1/workspaces/ws-1/devices/desk-p/deliveries/ack") {
      ackBody = body;
      res.end(JSON.stringify({ device_id: "desk-p", acknowledged: body.ids.length }));
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not_found" }));
  });

  let fakeSocket = null;
  let watcher = null;
  const makeFakeSocket = () => ({
    onmessage: null,
    onerror: null,
    onclose: null,
    emitMessage(payload) {
      this.onmessage?.({ data: JSON.stringify(payload) });
    },
    emitClose(code, reason = "") {
      this.onclose?.({ code, reason });
    },
    close() {},
  });

  try {
    const navigated = [];
    const notified = [];
    const states = [];
    let revoked = null;
    const store = new InMemorySecretStorage();
    store.setSecret("desk-ref", "profile-secret-1");

    const shell = DesktopShell.fromProfile(
      {
        id: "p-1",
        label: "Loopback",
        baseUrl: server.baseUrl,
        workspaceId: "ws-1",
        authMode: "bearer",
        credentialRef: "desk-ref",
        deviceId: "desk-p",
        deviceLabel: "Desktop Loopback",
      },
      store,
      {
        navigateWebView: (url) => { navigated.push(url); },
        notifyPointer: (ptr) => { notified.push(ptr); },
        onStreamStateChange: (s) => { states.push(s); },
      },
      {
        webSocketFactory: () => {
          fakeSocket = makeFakeSocket();
          return fakeSocket;
        },
      },
    );

    const ide = await shell.getIDEWorkspace("proj-1", "t-1");
    assert.equal(ide.side_effects, false);
    assert.equal(ide.task_id, "t-1");

    const opened = await shell.openDeliveryPointer({ id: "del-1", path: "/projects/proj-1/tasks/t-1" }, "idem-open-1");
    assert.equal(opened.url, `${server.baseUrl}/command-center?project=proj-1&task=t-1`);
    assert.deepEqual(navigated, [opened.url]);
    assert.deepEqual(ackBody, { ids: ["del-1"] });

    watcher = shell.startLiveAttentionWatcher("proj-1", {
      pollLimit: 10,
      baseRetryDelayMs: 20,
      onRevoked: (info) => { revoked = info; },
    });

    await new Promise((r) => setTimeout(r, 15));
    fakeSocket.emitMessage({ type: "ready", protocol_version: "1.0", cursor: 0 });
    await new Promise((r) => setTimeout(r, 30));
    fakeSocket.emitMessage({
      type: "event",
      protocol_version: "1.0",
      cursor: 1,
      event: {
        sequence: 1,
        event_id: "ev-1",
        trace_id: "trace-1",
        protocol_version: "1.0",
        project_id: "proj-1",
        task_id: "t-1",
        actor: "operator",
        type: "task.updated",
        state: "awaiting_review",
        task_version: 2,
        created_at: 1001,
      },
    });
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(deliveryCalls >= 2, true);
    assert.equal(notified.length, 1);

    fakeSocket.emitClose(STREAM_POLICY_VIOLATION_CODE, "revoked");
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(watcher.state, "revoked");
    assert.equal(revoked.code, STREAM_POLICY_VIOLATION_CODE);
    assert.ok(states.includes("ready"));
    assert.equal(states.at(-1), "revoked");
  } finally {
    watcher?.close();
    await server.close();
  }
});

test("DesktopShell delegates revision, harness handoff, group chat, executions, and termination facts", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, idempotency: req.headers["idempotency-key"], body });
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/projects/proj-1/tasks/t-1/facts") {
      res.end(JSON.stringify({
        project_id: "proj-1",
        task_id: "t-1",
        task_state: "running",
        task_version: 4,
        generated_at: 100,
        side_effects: false,
        agent_claims: { trust: "untrusted_agent_claim", artifact_claims: [], message_claims: [] },
        harness_events: {
          trust: "platform_harness_event",
          events: [],
          executions: [
            { id: "ex-9", adapter_id: "adp-1", state: "cancelled", termination_unconfirmed: true, exit_code: -1, duration_ms: 5, requested_by: "m1", trust: "platform_harness_event", created_at: 1, started_at: 1 },
          ],
        },
        objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
      }));
      return;
    }
    res.end(JSON.stringify({ ok: true }));
  });

  try {
    const shell = new DesktopShell({
      baseUrl: server.baseUrl,
      token: "desk-parity-tok",
      workspaceId: "ws-1",
      deviceId: "desk-parity",
      deviceLabel: "Parity Desktop",
    });

    const term = await shell.inspectTaskTerminationFacts("proj-1", "t-1");
    assert.deepEqual(term.termination, {
      hasUnconfirmedTermination: true,
      unconfirmedExecutionIds: ["ex-9"],
      activeExecutionIds: [],
      isExecutionBlocking: true,
    });

    await shell.listWorkspaceAgents();
    await shell.requestTaskRevision("proj-1", "t-1", { version: 4, reason: "redo" }, "d-rev");
    await shell.handoffTaskHarness(
      "proj-1",
      "t-1",
      { version: 5, target_actor: "mock-2", target_adapter_id: "adp-2", reason: "handoff", control_lease_id: "cl-2" },
      "d-hoff",
    );
    await shell.listTaskHarnessHandoffs("proj-1", "t-1");
    await shell.listMessages("proj-1", { taskId: "t-1", after: 0, limit: 15 });
    await shell.sendMessage("proj-1", { task_id: "t-1", text: "desktop note" }, "d-msg");
    await shell.getMessageReadState("proj-1", "t-1");
    await shell.markMessagesRead("proj-1", { task_id: "t-1", cursor: 2, version: 0 }, "d-rs");
    await shell.listTaskExecutions("proj-1", "t-1", { limit: 5 });
    await shell.cancelTaskExecution("proj-1", "t-1", "ex-9", "d-ex-cancel");

    assert.deepEqual(
      calls.map((c) => [c.method, c.url, c.idempotency ?? null]),
      [
        ["GET", "/v1/projects/proj-1/tasks/t-1/facts", null],
        ["GET", "/v1/workspaces/ws-1/agents", null],
        ["POST", "/v1/projects/proj-1/tasks/t-1/revision", "d-rev"],
        ["POST", "/v1/projects/proj-1/tasks/t-1/harness-handoff", "d-hoff"],
        ["GET", "/v1/projects/proj-1/tasks/t-1/harness-handoffs", null],
        ["GET", "/v1/projects/proj-1/messages?task=t-1&after=0&limit=15", null],
        ["POST", "/v1/projects/proj-1/messages", "d-msg"],
        ["GET", "/v1/projects/proj-1/messages/read-state?task=t-1", null],
        ["POST", "/v1/projects/proj-1/messages/read-state", "d-rs"],
        ["GET", "/v1/projects/proj-1/tasks/t-1/executions?limit=5", null],
        ["POST", "/v1/projects/proj-1/tasks/t-1/executions/ex-9/cancel", "d-ex-cancel"],
      ],
    );
  } finally {
    await server.close();
  }
});

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";
import { MobileShell, sanitizeDeepLinkPath } from "../src/shell.ts";
import { InMemorySecretStorage } from "../../shared/src/surface-client.ts";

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

test("MobileShell registers mobile device, polls foreground deliveries, routes deep link, and acks", async () => {
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "POST" && req.url === "/v1/workspaces/ws-1/devices") {
      res.end(JSON.stringify({ id: body.id, workspace_id: "ws-1", actor_id: "user-1", label: body.label, platform: body.platform, created_at: 1, last_seen_at: 1 }));
      return;
    }
    if (req.method === "GET" && req.url === "/v1/workspaces/ws-1/devices/mob-1/deliveries?limit=5") {
      res.end(JSON.stringify({
        workspace_id: "ws-1",
        device_id: "mob-1",
        generated_at: 2,
        counts: { approval: 0, takeover: 1, alert: 0, total: 1 },
        items: [{ id: "del-mob-1", project_id: "proj-1", kind: "takeover", reason: "handoff", task_id: "task-9", title: "Take over", state: "handoff", version: 5, actions: ["release_control"], path: "/projects/proj-1/tasks/task-9", updated_at: 2 }],
        truncated: false,
        side_effects: false,
      }));
      return;
    }
    if (req.method === "POST" && req.url === "/v1/workspaces/ws-1/devices/mob-1/deliveries/ack") {
      res.end(JSON.stringify({ device_id: "mob-1", acknowledged: body.ids.length }));
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not_found" }));
  });

  try {
    const opened = [];
    const shell = new MobileShell({
      baseUrl: server.baseUrl,
      token: "mob-token",
      workspaceId: "ws-1",
      deviceId: "mob-1",
      deviceLabel: "iPhone 16",
      bridge: {
        openDeepLink: (p) => { opened.push(p); },
      },
    });
    const device = await shell.register();
    assert.equal(device.platform, "mobile");

    const deliveries = await shell.onAppForeground(5);
    assert.equal(deliveries.items.length, 1);

    const safe = await shell.openDeliveryPointer(deliveries.items[0]);
    assert.equal(safe, "/projects/proj-1/tasks/task-9");
    assert.deepEqual(opened, ["/projects/proj-1/tasks/task-9"]);

    const ack = await shell.ackDeliveryPointers(["del-mob-1"], "idem-mob-1");
    assert.equal(ack.acknowledged, 1);
  } finally {
    await server.close();
  }
});

test("sanitizeDeepLinkPath rejects external URLs and scheme injections", () => {
  assert.throws(() => sanitizeDeepLinkPath("https://evil.example/phish"), /unsafe deep link/);
  assert.throws(() => sanitizeDeepLinkPath("//evil.example/phish"), /unsafe deep link/);
  assert.throws(() => sanitizeDeepLinkPath("javascript:alert(1)"), /unsafe deep link/);
  assert.equal(sanitizeDeepLinkPath("/projects/p1/tasks/t1?tab=review"), "/projects/p1/tasks/t1?tab=review");
});

test("MobileShell inspects delivery pointers live and delegates governed triage actions with SecretStorageBridge", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, idempotency: req.headers["idempotency-key"], body });
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/projects/proj-1/tasks/task-9/facts") {
      res.end(JSON.stringify({
        project_id: "proj-1",
        task_id: "task-9",
        task_state: "awaiting_review",
        task_version: 5,
        generated_at: 10,
        side_effects: false,
        agent_claims: { trust: "untrusted_agent_claim", artifact_claims: [], message_claims: [] },
        harness_events: { trust: "platform_harness_event", events: [], executions: [] },
        objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
      }));
      return;
    }
    res.end(JSON.stringify({ id: "task-9", project_id: "proj-1", state: "awaiting_review", version: 5, artifact_version: 1, attempt_no: 1, max_attempts: 2 }));
  });

  try {
    const secrets = new InMemorySecretStorage();
    secrets.setSecret("mob-key", "mob-secret-9");
    const shell = new MobileShell({
      baseUrl: server.baseUrl,
      credentialRef: "mob-key",
      secretStore: secrets,
      workspaceId: "ws-1",
      deviceId: "mob-2",
      deviceLabel: "Pixel",
    });

    const inspected = await shell.inspectDeliveryPointer({ project_id: "proj-1", task_id: "task-9" });
    assert.equal(inspected.task.id, "task-9");
    assert.equal(inspected.facts.side_effects, false);

    await shell.requestTaskCancel("proj-1", "task-9", 5, "idem-mob-cr");
    await shell.retryTask("proj-1", "task-9", 6, "idem-mob-rt");
    assert.throws(() => shell.increaseTaskBudget("proj-1", "task-9", 9, 0, "idem-budget"), /delta/);
    await shell.increaseTaskBudget("proj-1", "task-9", 9, 3, "idem-budget");
    const mutations = calls.filter((c) => c.method === "POST");
    assert.deepEqual(
      mutations.map((c) => [c.url, c.idempotency, c.body]),
      [
        ["/v1/projects/proj-1/tasks/task-9/cancel-request", "idem-mob-cr", { version: 5 }],
        ["/v1/projects/proj-1/tasks/task-9/retry", "idem-mob-rt", { version: 6 }],
        ["/v1/projects/proj-1/tasks/task-9/increase-budget", "idem-budget", { version: 9, delta: 3 }],
      ],
    );
  } finally {
    await server.close();
  }
});

test("MobileShell adds revision, reassign, handoff, task chat, and termination summary without execution-plane or artifact-body methods", async () => {
  const calls = [];
  const server = await startMockServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const body = chunks.length ? JSON.parse(Buffer.concat(chunks).toString("utf8")) : undefined;
    calls.push({ method: req.method, url: req.url, idempotency: req.headers["idempotency-key"], body });
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/v1/projects/proj-1/tasks/task-9/facts") {
      res.end(JSON.stringify({
        project_id: "proj-1",
        task_id: "task-9",
        task_state: "running",
        task_version: 7,
        generated_at: 20,
        side_effects: false,
        agent_claims: { trust: "untrusted_agent_claim", artifact_claims: [], message_claims: [] },
        harness_events: {
          trust: "platform_harness_event",
          events: [],
          executions: [
            { id: "ex-m-1", adapter_id: "adp-1", state: "cancelled", termination_unconfirmed: true, exit_code: -1, duration_ms: 10, requested_by: "m1", trust: "platform_harness_event", created_at: 1, started_at: 1 },
          ],
        },
        objective_evidence: { trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: [] },
      }));
      return;
    }
    res.end(JSON.stringify({ id: "task-9", project_id: "proj-1", state: "ready", version: 7, artifact_version: 1, attempt_no: 1, max_attempts: 2 }));
  });

  try {
    const shell = new MobileShell({
      baseUrl: server.baseUrl,
      token: "mob-parity-tok",
      workspaceId: "ws-1",
      deviceId: "mob-parity",
      deviceLabel: "Mobile Parity",
    });

    // Strict mobile boundary: no artifact-body download or execution-plane methods.
    assert.equal("cancelTaskExecution" in shell, false);
    assert.equal("listTaskExecutions" in shell, false);
    assert.equal("getArtifactContent" in shell, false);

    const inspected = await shell.inspectDeliveryPointer({ project_id: "proj-1", task_id: "task-9" });
    assert.deepEqual(inspected.termination, {
      hasUnconfirmedTermination: true,
      unconfirmedExecutionIds: ["ex-m-1"],
      activeExecutionIds: [],
      isExecutionBlocking: true,
    });

    await shell.listWorkspaceAgents();
    await shell.forceTaskCancel("proj-1", "task-9", 7, "m-fc");
    await shell.reassignTask("proj-1", "task-9", { version: 8, target_actor: "mock-2", reason: "reroute" }, "m-ra");
    await shell.requestTaskRevision("proj-1", "task-9", { version: 9, reason: "fix output" }, "m-rev");
    await shell.handoffTaskHarness(
      "proj-1",
      "task-9",
      { version: 10, target_actor: "mock-2", target_adapter_id: "adp-2", reason: "switch" },
      "m-hoff",
    );
    await shell.listTaskHarnessHandoffs("proj-1", "task-9");
    await shell.listMessages("proj-1", { taskId: "task-9" });
    await shell.sendMessage("proj-1", { task_id: "task-9", text: "mobile ping" }, "m-msg");
    await shell.getMessageReadState("proj-1", "task-9");
    await shell.markMessagesRead("proj-1", { task_id: "task-9", cursor: 3, version: 0 }, "m-rs");

    assert.deepEqual(
      calls.slice(2).map((c) => [c.method, c.url, c.idempotency ?? null]),
      [
        ["GET", "/v1/workspaces/ws-1/agents", null],
        ["POST", "/v1/projects/proj-1/tasks/task-9/cancel", "m-fc"],
        ["POST", "/v1/projects/proj-1/tasks/task-9/reassign", "m-ra"],
        ["POST", "/v1/projects/proj-1/tasks/task-9/revision", "m-rev"],
        ["POST", "/v1/projects/proj-1/tasks/task-9/harness-handoff", "m-hoff"],
        ["GET", "/v1/projects/proj-1/tasks/task-9/harness-handoffs", null],
        ["GET", "/v1/projects/proj-1/messages?task=task-9", null],
        ["POST", "/v1/projects/proj-1/messages", "m-msg"],
        ["GET", "/v1/projects/proj-1/messages/read-state?task=task-9", null],
        ["POST", "/v1/projects/proj-1/messages/read-state", "m-rs"],
      ],
    );
  } finally {
    await server.close();
  }
});

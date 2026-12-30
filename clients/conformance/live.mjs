// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { DesktopShell } from "../desktop/src/shell.ts";
import { MobileShell } from "../mobile/src/shell.ts";
import {
  InMemorySecretStorage,
  STREAM_POLICY_VIOLATION_CODE,
  SurfaceClient,
  SurfaceClientError,
} from "../shared/src/surface-client.ts";

const env = process.env;
const bearerBaseUrl = env.CC_BEARER_BASE_URL;
const bearerToken = env.CC_BEARER_TOKEN;
const bearerTokenRotated = env.CC_BEARER_TOKEN_ROTATED;
const hostBaseUrl = env.CC_HOST_BASE_URL;
const hostOrigin = env.CC_HOST_ORIGIN;
const hostCookie = env.CC_HOST_COOKIE;
const hostOrg = env.CC_HOST_ORG;
const controlUrl = env.CC_CONTROL_URL;
const workspaceId = env.CC_WORKSPACE_ID;
const projectId = env.CC_PROJECT_ID;
const verifyTaskId = env.CC_VERIFY_TASK_ID;
const verifyArtifactHash = env.CC_VERIFY_ARTIFACT_HASH;
const controlTaskId = env.CC_CONTROL_TASK_ID;
const retryTaskId = env.CC_RETRY_TASK_ID;
const revisionTaskId = env.CC_REVISION_TASK_ID;
const revisionArtifactHash = env.CC_REVISION_ARTIFACT_HASH;
const handoffTaskId = env.CC_HANDOFF_TASK_ID;
const mock2Id = env.CC_MOCK2_ID;
const targetAdapterId = env.CC_TARGET_ADAPTER_ID;

assert.ok(bearerBaseUrl && bearerToken && bearerTokenRotated && hostBaseUrl && hostOrigin && hostCookie && hostOrg && controlUrl && revisionTaskId && revisionArtifactHash && handoffTaskId && mock2Id && targetAdapterId);

async function controlPost(path, body = {}) {
  const res = await fetch(`${controlUrl}${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const text = await res.text();
  assert.equal(res.ok, true, `control ${path} failed (${res.status}): ${text}`);
  return text ? JSON.parse(text) : {};
}

function waitFor(predicate, label, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve, reject) => {
    const check = () => {
      if (predicate()) {
        resolve();
        return;
      }
      if (Date.now() >= deadline) {
        reject(new Error(`timed out waiting for ${label}`));
        return;
      }
      setTimeout(check, 20);
    };
    check();
  });
}

function checkNoSecretLeaks(value, secrets) {
  const serialized = typeof value === "string" ? value : JSON.stringify(value);
  let leaks = 0;
  for (const s of secrets) {
    if (s && serialized.includes(s)) {
      leaks += 1;
    }
  }
  return leaks;
}

const allSecrets = [bearerToken, bearerTokenRotated, hostCookie];
const results = [];
let secretLeaks = 0;

// Secret store shared by Desktop and Mobile test instances.
const secrets = new InMemorySecretStorage();
secrets.setSecret("bearer-tok", bearerToken);
secrets.setSecret("host-sid", hostCookie);

const desktop = new DesktopShell({
  baseUrl: bearerBaseUrl,
  credentialRef: "bearer-tok",
  secretStore: secrets,
  workspaceId,
  deviceId: "desk-live-1",
  deviceLabel: "Desktop Conformance",
});

const mobile = new MobileShell({
  baseUrl: bearerBaseUrl,
  credentialRef: "bearer-tok",
  secretStore: secrets,
  workspaceId,
  deviceId: "mob-live-1",
  deviceLabel: "Mobile Conformance",
});

// Scenario 1: Bearer device registration & delivery pointer polling.
{
  const boot = await desktop.bootstrap(projectId, verifyTaskId);
  assert.equal(boot.device.platform, "desktop");
  assert.equal(boot.workbenchUrl.includes("token="), false);
  const mobDev = await mobile.register();
  assert.equal(mobDev.platform, "mobile");

  const deliveries = await mobile.onAppForeground(20);
  assert.equal(deliveries.side_effects, false);
  assert.ok(deliveries.items.some((item) => item.task_id === verifyTaskId));

  secretLeaks += checkNoSecretLeaks(desktop.client.describe(), allSecrets);
  secretLeaks += checkNoSecretLeaks(mobile.client.describe(), allSecrets);
  secretLeaks += checkNoSecretLeaks(secrets, allSecrets);

  results.push({
    name: "bearer-device-and-delivery",
    status: "pass",
    detail: { delivery_count: deliveries.items.length },
  });
}

// Scenario 2: Verifier gate (409 before VerifyTask) -> VerifyTask -> Review(approve) -> Ack.
{
  const deliveries = await mobile.onAppForeground(20);
  const ptr = deliveries.items.find((item) => item.task_id === verifyTaskId);
  assert.ok(ptr, "missing delivery pointer for verify task");

  const inspected = await mobile.inspectDeliveryPointer(ptr);
  assert.equal(inspected.task.state, "awaiting_review");
  assert.equal(inspected.facts.side_effects, false);
  assert.equal(inspected.facts.agent_claims.trust, "untrusted_agent_claim");
  assert.equal(inspected.facts.objective_evidence.trust, "verified_objective_evidence");

  // Approving before verification must fail closed with HTTP 409 verification_failed.
  await assert.rejects(
    () =>
      mobile.reviewTask(
        projectId,
        verifyTaskId,
        {
          version: inspected.task.version,
          artifact_version: inspected.task.artifact_version,
          artifact_hash: verifyArtifactHash,
          approve: true,
          reason: "premature approve",
        },
        "mob-premature-review",
      ),
    (err) => err instanceof SurfaceClientError && err.status === 409 && err.code === "verification_failed",
  );

  const verification = await mobile.verifyTask(
    projectId,
    verifyTaskId,
    {
      version: inspected.task.version,
      artifact_version: inspected.task.artifact_version,
      artifact_hash: verifyArtifactHash,
    },
    "mob-verify-1",
  );
  assert.equal(verification.passed, true);

  const completed = await mobile.reviewTask(
    projectId,
    verifyTaskId,
    {
      version: inspected.task.version,
      artifact_version: inspected.task.artifact_version,
      artifact_hash: verifyArtifactHash,
      approve: true,
      reason: "verified and approved",
    },
    "mob-review-approve",
  );
  assert.equal(completed.state, "completed");

  const ack = await mobile.ackDeliveryPointers([ptr.id], "mob-ack-1");
  assert.equal(ack.acknowledged, 1);

  results.push({
    name: "bearer-verifier-and-review-gate",
    status: "pass",
    detail: { final_state: completed.state, verified: verification.passed },
  });
}

// Scenario 3: Single-writer human control lease blocks mock writes until explicit release.
{
  const before = await desktop.getTask(projectId, controlTaskId);
  assert.equal(before.state, "running");

  const taken = await desktop.takeTaskControl(
    projectId,
    controlTaskId,
    { version: before.version, reason: "human inspection" },
    "desk-take-control",
  );
  assert.equal(taken.state, "handoff");
  assert.ok(taken.control_lease_id);

  // Confirm Go store rejects mock SubmitResult while human holds session control lease.
  const mockAttempt = await controlPost("/assert-mock-blocked");
  assert.equal(mockAttempt.blocked, true);

  const released = await desktop.releaseTaskControl(
    projectId,
    controlTaskId,
    { version: taken.version, lease_id: taken.control_lease_id, reason: "resume" },
    "desk-release-control",
  );
  assert.equal(released.state, "running");

  results.push({
    name: "bearer-single-writer-control-lease",
    status: "pass",
    detail: { mock_blocked: mockAttempt.blocked, restored_state: released.state },
  });
}

// Scenario 4: Idempotent retry on failed_retryable task transitions back to ready.
{
  const before = await mobile.getTask(projectId, retryTaskId);
  assert.equal(before.state, "failed_retryable");
  const retried = await mobile.retryTask(projectId, retryTaskId, before.version, "mob-retry-1");
  assert.equal(retried.state, "ready");
  assert.equal(retried.version > before.version, true);

  results.push({
    name: "bearer-retry-idempotent-task",
    status: "pass",
    detail: { new_state: retried.state, new_version: retried.version },
  });
}

// Scenario 5: Live Gorilla WebSocket /stream reconnect with rotated secret and event_id dedup.
{
  const socketsSeen = [];
  const events = [];
  const reconnects = [];
  let readyCount = 0;

  const sub = desktop.watchProjectStream(
    projectId,
    {
      onReady: () => {
        readyCount += 1;
      },
      onEvent: (ev) => {
        events.push(ev);
      },
      onReconnectScheduled: (info) => {
        reconnects.push(info);
      },
    },
    {
      after: 0,
      baseRetryDelayMs: 25,
      readyTimeoutMs: 5000,
      idleTimeoutMs: 15000,
      webSocketFactory: (url, headers) => {
        const ws = new WebSocket(url, { headers });
        socketsSeen.push(ws);
        return ws;
      },
    },
  );

  await waitFor(() => readyCount >= 1 && events.length >= 1, "initial WS ready and events");
  const cursorBeforeDrop = sub.cursor;
  assert.ok(cursorBeforeDrop >= 1);

  // Rotate token in SecretStorageBridge and force-drop the first socket using a valid client-side close code (3000-4999).
  await desktop.client.rotateStoredSecret(bearerTokenRotated);
  socketsSeen[0].close(4000, "simulated drop");

  await waitFor(() => readyCount >= 2 && reconnects.length >= 1, "WS reconnect after drop");
  assert.equal(reconnects[0].cursor, cursorBeforeDrop);

  // Trigger a new message event after reconnect.
  const sent = await controlPost("/append-event", { text: "post-reconnect-event" });
  await waitFor(() => events.some((ev) => ev.type === "message.sent"), "post-reconnect message event");

  const uniqueIds = new Set(events.map((ev) => ev.event_id));
  assert.equal(uniqueIds.size, events.length, "duplicate event_id delivered across reconnect");
  sub.close();

  results.push({
    name: "bearer-ws-stream-reconnect-and-dedup",
    status: "pass",
    detail: { events_received: events.length, reconnects: reconnects.length, message_id: sent.message_id },
  });
}

// Scenario 6: NewHostHTTPHandler session mode + live WS revocation (1008 halts reconnect).
{
  const hostClient = new SurfaceClient({
    baseUrl: hostBaseUrl,
    authMode: "session",
    sessionCookieRef: "host-sid",
    secretStore: secrets,
    organizationId: hostOrg,
    origin: hostOrigin,
    workspaceId,
    deviceId: "desk-host-1",
    platform: "desktop",
  });

  const me = await hostClient.getMe();
  assert.equal(me.organization_id, hostOrg);
  const workspaces = await hostClient.listWorkspaces();
  assert.ok(workspaces.some((w) => w.id === workspaceId));
  const notifications = await hostClient.listNotifications({ limit: 10 });
  assert.equal(notifications.workspace_id, workspaceId);
  const pref = await hostClient.updateNotificationPreference(
    projectId,
    { mode: "requests", version: 0 },
    "host-pref-1",
  );
  assert.equal(pref.mode, "requests");

  const taskBefore = await hostClient.getTask(projectId, controlTaskId);
  const hostTaken = await hostClient.takeControl(
    projectId,
    controlTaskId,
    { version: taskBefore.version, reason: "host session takeover" },
    "host-tc-1",
  );
  assert.equal(hostTaken.state, "handoff");
  const hostReleased = await hostClient.releaseControl(
    projectId,
    controlTaskId,
    { version: hostTaken.version, lease_id: hostTaken.control_lease_id, reason: "host release" },
    "host-rc-1",
  );
  assert.equal(hostReleased.state, "running");

  let hostReady = false;
  let revokedInfo = null;
  let hostReconnects = 0;

  const hostSub = hostClient.connectEventStream(
    projectId,
    {
      onReady: () => {
        hostReady = true;
      },
      onAuthRevoked: (info) => {
        revokedInfo = info;
      },
      onReconnectScheduled: () => {
        hostReconnects += 1;
      },
    },
    {
      after: 0,
      baseRetryDelayMs: 25,
      readyTimeoutMs: 5000,
      idleTimeoutMs: 15000,
    },
  );

  await waitFor(() => hostReady, "host WS ready");
  await controlPost("/revoke-host-member");
  await waitFor(() => revokedInfo !== null, "host WS revocation close");
  assert.equal(revokedInfo.code, STREAM_POLICY_VIOLATION_CODE);

  // Allow enough time to prove no reconnect attempt is scheduled after 1008.
  await new Promise((r) => setTimeout(r, 150));
  assert.equal(hostReconnects, 0);
  hostSub.close();

  secretLeaks += checkNoSecretLeaks(hostClient.describe(), allSecrets);

  results.push({
    name: "host-session-routes-and-ws-revocation",
    status: "pass",
    detail: { revoked_code: revokedInfo.code, reconnects_after_revoke: hostReconnects },
  });
}

// Scenario 7: DesktopShell.fromProfile, FR-005 IDEWorkspace, openDeliveryPointer, and live attention watcher.
{
  const navigated = [];
  const notified = [];
  const streamStates = [];
  const desktopFromProfile = DesktopShell.fromProfile(
    {
      id: "profile-live-1",
      label: "Loopback Desktop",
      baseUrl: bearerBaseUrl,
      workspaceId,
      authMode: "bearer",
      credentialRef: "bearer-tok",
      deviceId: "desk-live-profile",
      deviceLabel: "Desktop Profile Conformance",
      defaultProjectId: projectId,
    },
    secrets,
    {
      navigateWebView: (url) => {
        navigated.push(url);
      },
      notifyPointer: (ptr) => {
        notified.push(ptr);
      },
      onStreamStateChange: (state) => {
        streamStates.push(state);
      },
    },
  );

  await desktopFromProfile.bootstrap(projectId, controlTaskId);
  const ide = await desktopFromProfile.getIDEWorkspace(projectId, controlTaskId);
  assert.equal(ide.protocol_version, "1.0");
  assert.equal(ide.side_effects, false);
  assert.equal(ide.task_id, controlTaskId);

  const opened = await desktopFromProfile.openDeliveryPointer({
    id: "ptr-live-control",
    path: `/projects/${projectId}/tasks/${controlTaskId}`,
  });
  assert.equal(opened.url, `${bearerBaseUrl}/command-center?project=${projectId}&task=${controlTaskId}`);
  assert.ok(navigated.includes(opened.url));

  const watcher = desktopFromProfile.startLiveAttentionWatcher(projectId, {
    after: 0,
    pollLimit: 10,
    baseRetryDelayMs: 25,
    readyTimeoutMs: 5000,
    idleTimeoutMs: 15000,
  });

  await waitFor(() => watcher.state === "ready", "desktop live attention watcher ready");
  await controlPost("/append-event", { key: "msg-desktop-live-attention", text: "desktop-live-attention-event" });
  await waitFor(() => watcher.cursor > 0, "desktop live attention cursor advance");
  watcher.close();
  assert.ok(streamStates.includes("ready"));
  assert.equal(watcher.state, "closed");

  secretLeaks += checkNoSecretLeaks(desktopFromProfile.client.describe(), allSecrets);

  results.push({
    name: "desktop-profile-ide-workspace-and-live-attention",
    status: "pass",
    detail: { ide_side_effects: ide.side_effects, navigated_count: navigated.length, notified_count: notified.length },
  });
}

// Scenario 8: Reject -> RequestRevision -> Reassign loop via mobile/desktop shared parity.
{
  const agents = await mobile.listWorkspaceAgents();
  assert.ok(agents.some((a) => a.id === "mock-1"));
  assert.ok(agents.some((a) => a.id === mock2Id));

  const before = await mobile.getTask(projectId, revisionTaskId);
  assert.equal(before.state, "awaiting_review");

  const rejected = await mobile.reviewTask(
    projectId,
    revisionTaskId,
    {
      version: before.version,
      artifact_version: before.artifact_version,
      artifact_hash: revisionArtifactHash,
      approve: false,
      reason: "needs revision pass",
    },
    "mob-rev-reject-1",
  );
  assert.equal(rejected.state, "rejected");

  const revised = await mobile.requestTaskRevision(
    projectId,
    revisionTaskId,
    { version: rejected.version, reason: "address review feedback" },
    "mob-rev-request-1",
  );
  assert.equal(revised.state, "ready");
  assert.equal(revised.artifact_hash ?? "", "");

  const deliverables = await desktop.getTaskDeliverables(projectId, revisionTaskId);
  assert.equal(deliverables.revisions.length, 1);

  const reassigned = await mobile.reassignTask(
    projectId,
    revisionTaskId,
    { version: revised.version, target_actor: mock2Id, reason: "rebalance to mock-2" },
    "mob-reassign-1",
  );
  assert.equal(reassigned.assigned_claimant, mock2Id);

  results.push({
    name: "task-revision-and-reassign-loop",
    status: "pass",
    detail: { revision_count: deliverables.revisions.length, assigned_claimant: reassigned.assigned_claimant },
  });
}

// Scenario 9: Isolated task group chat room vs project lobby and private read cursors.
{
  const taskBefore = await mobile.getTask(projectId, controlTaskId);
  const lobbyBefore = await mobile.getMessageReadState(projectId);

  await desktop.sendMessage(
    projectId,
    { text: "project lobby message for isolation check" },
    "desk-lobby-msg-1",
  );
  const m1 = await desktop.sendMessage(
    projectId,
    { task_id: controlTaskId, text: "task room message from desktop" },
    "desk-task-msg-1",
  );
  const m2 = await mobile.sendMessage(
    projectId,
    {
      message_type: "request.help",
      task_id: controlTaskId,
      causation_id: m1.message_id,
      payload: { question: "Need scope check", blocking: false },
    },
    "mob-task-help-1",
  );
  assert.equal(m2.message_type, "request.help");

  const roomMessages = await mobile.listMessages(projectId, { taskId: controlTaskId });
  assert.equal(roomMessages.length, 2);
  assert.ok(roomMessages.every((m) => m.task_id === controlTaskId));

  const taskAfter = await mobile.getTask(projectId, controlTaskId);
  assert.equal(taskAfter.version, taskBefore.version);
  assert.equal(taskAfter.state, taskBefore.state);

  const roomUnread = await mobile.getMessageReadState(projectId, controlTaskId);
  assert.equal(roomUnread.unread_count, 2);

  const roomRead = await mobile.markMessagesRead(
    projectId,
    { task_id: controlTaskId, cursor: roomUnread.latest_sequence, version: roomUnread.version },
    "mob-task-read-1",
  );
  assert.equal(roomRead.unread_count, 0);

  const lobbyAfter = await mobile.getMessageReadState(projectId);
  assert.equal(lobbyAfter.unread_count >= lobbyBefore.unread_count + 1, true);

  results.push({
    name: "isolated-task-group-chat-and-read-state",
    status: "pass",
    detail: { room_messages: roomMessages.length, lobby_unread: lobbyAfter.unread_count },
  });
}

// Scenario 10: Unconfirmed termination facts fence, execution cancel confirmation, and objective-only harness handoff.
{
  const started = await controlPost("/start-blocking-execution");
  const execId = started.execution_id;
  assert.ok(execId);

  const mobInspect = await mobile.inspectDeliveryPointer({ project_id: projectId, task_id: handoffTaskId });
  assert.equal(mobInspect.termination.hasUnconfirmedTermination, true);
  assert.equal(mobInspect.termination.isExecutionBlocking, true);
  assert.ok(mobInspect.termination.unconfirmedExecutionIds.includes(execId));

  const deskTerm = await desktop.inspectTaskTerminationFacts(projectId, handoffTaskId);
  assert.equal(deskTerm.termination.hasUnconfirmedTermination, true);
  assert.ok(deskTerm.termination.unconfirmedExecutionIds.includes(execId));

  const taken = await desktop.takeTaskControl(
    projectId,
    handoffTaskId,
    { version: mobInspect.task.version, reason: "prepare cross-harness handoff" },
    "desk-ht-take-1",
  );
  assert.equal(taken.state, "handoff");
  assert.ok(taken.control_lease_id);

  // Client-side guard blocks untrusted context fields before hitting the network.
  assert.throws(
    () =>
      desktop.handoffTaskHarness(
        projectId,
        handoffTaskId,
        {
          version: taken.version,
          target_actor: mock2Id,
          target_adapter_id: targetAdapterId,
          control_lease_id: taken.control_lease_id,
          reason: "must reject",
          context_text: "forbidden",
        },
        "desk-ht-bad-ctx",
      ),
    /rejects context_text/,
  );

  // Server-side termination fence blocks handoff with 409 execution_busy while unconfirmed.
  await assert.rejects(
    () =>
      desktop.handoffTaskHarness(
        projectId,
        handoffTaskId,
        {
          version: taken.version,
          target_actor: mock2Id,
          target_adapter_id: targetAdapterId,
          control_lease_id: taken.control_lease_id,
          reason: "blocked while unconfirmed",
        },
        "desk-ht-blocked-1",
      ),
    (err) => err instanceof SurfaceClientError && err.status === 409 && err.code === "execution_busy",
  );

  // Stop & confirm termination via Bearer /v1/ execution cancel endpoint.
  const cancelled = await desktop.cancelTaskExecution(projectId, handoffTaskId, execId, "desk-ht-cancel-1");
  assert.equal(cancelled.state, "cancelled");
  assert.equal(Boolean(cancelled.termination_unconfirmed), false);

  const handoff = await desktop.handoffTaskHarness(
    projectId,
    handoffTaskId,
    {
      version: taken.version,
      target_actor: mock2Id,
      target_adapter_id: targetAdapterId,
      control_lease_id: taken.control_lease_id,
      reason: "switch to mock-2 adapter-2",
    },
    "desk-ht-handoff-1",
  );
  assert.equal(handoff.control_lease_cleared, true);
  assert.equal(handoff.to_actor, mock2Id);
  assert.equal(handoff.to_adapter_id, targetAdapterId);

  const handoffs = await mobile.listTaskHarnessHandoffs(projectId, handoffTaskId);
  assert.equal(handoffs.length, 1);
  assert.equal(handoffs[0].id, handoff.id);

  results.push({
    name: "termination-fence-facts-and-objective-harness-handoff",
    status: "pass",
    detail: { handoff_id: handoff.id, to_actor: handoff.to_actor, to_adapter_id: handoff.to_adapter_id },
  });
}

console.log(
  JSON.stringify({
    suite: "clients-surface-loopback/v1",
    side_effects_respected: true,
    secret_leaks: secretLeaks,
    results,
  }),
);

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import test from "node:test";
import {applyAccessTokenRotation, budgetFractions, countCascadeCancelDependents, createCoalescedRefresh, dependencyLayers, eventCursor, idempotencyAttempt, isAdminTokenRotation, mergeEvents, mergeMessages, requiresTokenRotationConfirmation, summarizeTasks, taskMatchesFilter, upsertAccessToken} from "../src/lib/command-center.ts";
import {demoMessages, demoProject, demoSnapshot, demoWorkspace} from "../src/lib/command-center-demo.ts";
import * as Backend from "../src/backend/CommandCenterBackend.ts";
import {runtimeDependencyEditBase} from "../src/lib/command-center-runtime-dependencies.ts";

const json = (value, status = 200) => new Response(JSON.stringify(value), {status, headers: {"Content-Type": "application/json"}});

test("runtime dependency editing uses an exact unassigned current graph version", () => {
  const project = {...demoProject, id: "fixture-project", state: "active"};
  const task = {...demoSnapshot.graph.tasks[0], id: "task", project_id: project.id, state: "ready", version: 3, claimant: undefined, assigned_claimant: undefined, control_owner: undefined};
  const edge = {task_id: task.id, depends_on: "prerequisite", condition: "on_any_terminal"};
  const graph = {tasks: [task], dependencies: [edge]};
  const base = runtimeDependencyEditBase(project, task, graph);
  assert.deepEqual(base.gates, [{depends_on: "prerequisite", condition: "on_any_terminal"}]);
  assert.equal(runtimeDependencyEditBase(project, task, {...graph, tasks: [{...task, version: 2}]}), undefined);
  assert.equal(runtimeDependencyEditBase(project, {...task, assigned_claimant: "fixture-agent"}, graph), undefined);
  assert.equal(runtimeDependencyEditBase(project, {...task, control_owner: "owner"}, graph), undefined);
  assert.equal(runtimeDependencyEditBase(project, {...task, state: "claimed"}, graph), undefined);
  assert.equal(runtimeDependencyEditBase({...project, state: "paused"}, task, graph), undefined);
  assert.equal(runtimeDependencyEditBase(project, task, undefined), undefined);
  assert.equal(runtimeDependencyEditBase(project, task, {tasks: [], dependencies: [edge]}), undefined);
  assert.equal(runtimeDependencyEditBase(project, task, {...graph, tasks: [{...task, project_id: "other"}]}), undefined);
  // Refreshes containing the same authoritative version and edges keep edits
  // bound to that snapshot, while a new version or edge set invalidates them.
  assert.equal(runtimeDependencyEditBase(project, task, {...graph, tasks: [{...task}]}).key, base.key);
  const next = {...task, version: 4};
  assert.notEqual(runtimeDependencyEditBase(project, next, {tasks: [next], dependencies: []}).key, base.key);
});

test("demo DAG retains prerequisite layers and exact metrics", () => {
  const {layers, unresolved} = dependencyLayers(demoSnapshot.graph);
  assert.deepEqual(layers.map((layer) => layer.map((task) => task.id)), [["outline"], ["research", "review", "quality"], ["handover"]]);
  assert.deepEqual(unresolved, []);
  assert.deepEqual(summarizeTasks(demoSnapshot.graph.tasks), {total: 5, completed: 1, active: 1, waiting: 1, blocked: 1, intervening: 0});
  assert.deepEqual(budgetFractions(demoSnapshot.budget), {spent: 15, reserved: 35});
});

test("task filters preserve dependency layers and do not mutate records", () => {
  const graph = demoSnapshot.graph;
  const before = JSON.stringify(graph);
  const {layers} = dependencyLayers(graph);
  const review = graph.tasks.find((task) => task.id === "review");
  assert.equal(taskMatchesFilter(review, "  REVIEW  ", "all"), true);
  assert.equal(taskMatchesFilter(review, "review", "completed"), false);
  assert.equal(taskMatchesFilter(review, review.objective.slice(0, 10).toUpperCase(), review.state), true);
  const filtered = layers.map((layer, index) => ({index: index + 1, tasks: layer.filter((task) => taskMatchesFilter(task, "handover", "all"))})).filter((layer) => layer.tasks.length > 0);
  assert.deepEqual(filtered.map((layer) => [layer.index, ...layer.tasks.map((task) => task.id)]), [[3, "handover"]]);
  assert.equal(JSON.stringify(graph), before);
});

test("idempotency attempts reuse keys until the payload changes", () => {
  const first = idempotencyAttempt("workbench-message", "project", JSON.stringify({text: "hello"}));
  const replay = idempotencyAttempt("workbench-message", "project", JSON.stringify({text: "hello"}), first);
  const changed = idempotencyAttempt("workbench-message", "project", JSON.stringify({text: "updated"}), replay);
  assert.equal(replay.key, first.key);
  assert.equal(replay.fingerprint, first.fingerprint);
  assert.notEqual(changed.key, first.key);
  assert.equal(changed.fingerprint, JSON.stringify({text: "updated"}));
});

test("invalid dependencies remain visible rather than appearing runnable", () => {
  const [a, b] = demoSnapshot.graph.tasks;
  const result = dependencyLayers({tasks: [a, b], dependencies: [{task_id: a.id, depends_on: b.id}, {task_id: b.id, depends_on: a.id}]});
  assert.equal(result.layers.length, 0);
  assert.equal(result.unresolved.length, 2);
  assert.equal(dependencyLayers({tasks: [a], dependencies: [{task_id: a.id, depends_on: "missing"}]}).unresolved.length, 1);
});

test("redelivered events are deduplicated and unsafe cursors rejected", () => {
  const events = demoSnapshot.events;
  const merged = mergeEvents(events.slice(0, 4), events.slice(2));
  assert.deepEqual(merged, events);
  assert.equal(eventCursor(merged), events.at(-1).sequence);
  assert.throws(() => eventCursor([{...events[0], sequence: Number.MAX_SAFE_INTEGER + 1}]), /integer range/);
});

test("unmounted API never becomes demo data", async (t) => {
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(path, "/api/command-center/v1/organizations");
    assert.equal(options.credentials, "same-origin");
    assert.equal(options.redirect, "error");
    return new Response("<html>old app</html>", {headers: {"Content-Type": "text/html"}});
  });
  await assert.rejects(Backend.organizations(), (error) => error.code === "not_mounted");
});

test("snapshot uses scoped fixed-origin reads and rejects inconsistent quota", async (t) => {
  let corruptBudget = false;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.ok(path.startsWith("/api/command-center/v1/"));
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    assert.equal(options.method, "GET");
    if (path.endsWith("/graph")) {return json(demoSnapshot.graph);}
    if (path.endsWith("/budget")) {return json({...demoSnapshot.budget, available: corruptBudget ? -1 : 500});}
    if (path.endsWith("/agents")) {return json(demoSnapshot.agents);}
    if (path.includes("/events?")) {return json(demoSnapshot.events);}
    throw new Error(`unexpected path ${path}`);
  });
  assert.deepEqual(await Backend.snapshot("org-one", demoProject), JSON.parse(JSON.stringify(demoSnapshot)));
  corruptBudget = true;
  await assert.rejects(Backend.snapshot("org-one", demoProject), (error) => error.code === "invalid_response");
});

test("countCascadeCancelDependents counts only blocked downstream tasks whose gates become unsatisfiable", () => {
  const sampleTask = demoSnapshot.graph.tasks[0];
  const graph = {
    tasks: [
      {...sampleTask, id: "root", state: "running"},
      {...sampleTask, id: "direct-default", state: "blocked"},
      {...sampleTask, id: "direct-failed", state: "blocked"},
      {...sampleTask, id: "transitive", state: "blocked"},
      {...sampleTask, id: "diamond-shared", state: "blocked"},
      {...sampleTask, id: "safe-cancelled-branch", state: "blocked"},
      {...sampleTask, id: "safe-any-terminal", state: "blocked"},
      {...sampleTask, id: "already-ready", state: "ready"},
    ],
    dependencies: [
      {task_id: "direct-default", depends_on: "root"},
      {task_id: "direct-failed", depends_on: "root", condition: "on_failed_terminal"},
      {task_id: "transitive", depends_on: "direct-default", condition: "on_completed"},
      {task_id: "diamond-shared", depends_on: "direct-default", condition: "on_completed"},
      {task_id: "diamond-shared", depends_on: "direct-failed", condition: "on_completed"},
      {task_id: "safe-cancelled-branch", depends_on: "root", condition: "on_cancelled"},
      {task_id: "safe-any-terminal", depends_on: "root", condition: "on_any_terminal"},
      {task_id: "already-ready", depends_on: "root", condition: "on_completed"},
    ],
  };
  assert.equal(countCascadeCancelDependents("root", graph), 4);
  assert.equal(countCascadeCancelDependents("safe-cancelled-branch", graph), 0);
  assert.equal(countCascadeCancelDependents("unknown", graph), 0);
});

test("subscription batch cannot contain foreign or out-of-window events", async (t) => {
  const event = demoSnapshot.events[0];
  const subscription = {id: "workbench", project_id: demoProject.id, cursor: 0, delivered_through: event.sequence, version: 2, created_at: 1, updated_at: 2};
  let foreign = false;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.ok(path.endsWith("/subscriptions/workbench/poll"));
    assert.equal(options.method, "POST");
    assert.deepEqual(JSON.parse(options.body), {limit: 50});
    return json({subscription, events: [{...event, project_id: foreign ? "foreign" : demoProject.id}], has_more: false});
  });
  assert.equal((await Backend.pollSubscription("org-one", demoProject.id, "workbench")).events[0].event_id, event.event_id);
  foreign = true;
  await assert.rejects(Backend.pollSubscription("org-one", demoProject.id, "workbench"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.events("org-one", ".."), (error) => error.code === "invalid_response");
});

test("acknowledgement sends a versioned, bounded cursor with idempotency", async (t) => {
  const subscription = {id: "workbench", project_id: demoProject.id, cursor: 1, delivered_through: 5, version: 3, created_at: 1, updated_at: 2};
  let calls = 0;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls++;
    assert.ok(path.endsWith("/subscriptions/workbench/ack"));
    assert.equal(options.headers["Idempotency-Key"], "ack-test-key");
    assert.deepEqual(JSON.parse(options.body), {version: 3, cursor: 5});
    return json({...subscription, cursor: 5, version: 4});
  });
  await assert.rejects(Backend.acknowledgeSubscription("org-one", demoProject.id, subscription, 6, "ack-test-key"), (error) => error.code === "invalid_response");
  assert.equal(calls, 0);
  assert.equal((await Backend.acknowledgeSubscription("org-one", demoProject.id, subscription, 5, "ack-test-key")).version, 4);
  assert.equal(calls, 1);
});

test("human record setup stays within the selected workspace and project", async (t) => {
  const calls = [];
  const task = {...demoSnapshot.graph.tasks[0], id: "notes", state: "ready", usage: 0, artifact_version: 0};
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.method, "POST");
    assert.equal(options.credentials, "same-origin");
    calls.push([path, options.headers["X-Command-Center-Organization"], options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    if (path.endsWith("/organizations")) {return json({id: "org-one", name: "Personal"});}
    if (path.endsWith("/workspaces")) {return json({id: "workspace", name: "Workspace", role: "owner"});}
    if (path.endsWith("/projects")) {return json(demoProject);}
    if (path.endsWith("/tasks")) {return json(task);}
    throw new Error(`unexpected path ${path}`);
  });
  await Backend.createPersonalOrganization("Personal", "org-key");
  await Backend.createWorkspace("org-one", "workspace", "Workspace", "workspace-key");
  await Backend.createProject("org-one", demoProject.workspace_id, demoProject.id, demoProject.name, "project-key");
  const value = {id: "notes", title: "Notes", objective: "Record notes", acceptance: "Readable", budget: 5, dependencies: []};
  assert.equal((await Backend.createTaskRecord("org-one", demoProject.id, value, "task-key")).state, "ready");
  assert.deepEqual(calls[0], ["/api/command-center/v1/organizations", undefined, "org-key", {name: "Personal"}]);
  assert.equal(calls[2][3].workspace_id, demoProject.workspace_id);
  assert.deepEqual(calls[3], [`/api/command-center/v1/projects/${demoProject.id}/tasks`, "org-one", "task-key", value]);
});

test("human intervention sends versioned, scoped and idempotent commands", async (t) => {
  const base = {...demoSnapshot.graph.tasks[0], id: "task-one", project_id: demoProject.id, state: "running", version: 4};
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, JSON.parse(options.body), options.headers["Idempotency-Key"], options.headers["X-Command-Center-Organization"]]);
    return json({...base, state: path.endsWith("/cancel-request") ? "cancel_requested" : "handoff", version: 5});
  });
  const taken = await Backend.takeControl("org-one", demoProject.id, base.id, 4, "inspect records", "take-key");
  assert.equal(taken.state, "handoff");
  await Backend.releaseControl("org-one", demoProject.id, base.id, 5, "lease-abc", "resume", "release-key");
  await Backend.requestCancel("org-one", demoProject.id, base.id, 6, "request-key");
  await Backend.forceCancel("org-one", demoProject.id, base.id, 7, "cancel-key");
  assert.deepEqual(calls, [
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/task-one/control`, "POST", {version: 4, reason: "inspect records"}, "take-key", "org-one"],
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/task-one/control/release`, "POST", {version: 5, lease_id: "lease-abc", reason: "resume"}, "release-key", "org-one"],
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/task-one/cancel-request`, "POST", {version: 6}, "request-key", "org-one"],
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/task-one/cancel`, "POST", {version: 7}, "cancel-key", "org-one"],
  ]);
  await assert.rejects(Backend.takeControl("org-one", demoProject.id, base.id, 0, "bad", "bad-key"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.takeControl("org-one", demoProject.id, base.id, 4, " ", "bad-key"), (error) => error.code === "invalid_response");
});

test("artifact content read is scoped and rejects unverified responses", async (t) => {
  const value = {version: 1, hash: "abc", size: 3, content_type: "application/octet-stream", content: "YWJj", created_at: 1, verified: true};
  let corrupt = false;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(path, `/api/command-center/v1/projects/${demoProject.id}/tasks/task-one/artifacts/1/content`);
    assert.equal(options.method, "GET");
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    return json({...value, verified: !corrupt});
  });
  assert.equal((await Backend.artifactContent("org-one", demoProject.id, "task-one", 1)).content, "YWJj");
  corrupt = true;
  await assert.rejects(Backend.artifactContent("org-one", demoProject.id, "task-one", 1), (error) => error.code === "invalid_response");
});

test("event stream path is same-origin, tenant-scoped and resumable", () => {
  assert.equal(Backend.streamPath("org-one", demoProject.id, 7), `/api/command-center/v1/projects/${demoProject.id}/stream?organization=org-one&after=7`);
  assert.equal(Backend.streamPath("org-one", demoProject.id, 7, "task-one"), `/api/command-center/v1/projects/${demoProject.id}/stream?organization=org-one&after=7&task=task-one`);
  assert.throws(() => Backend.streamPath("org one", demoProject.id, 0), (error) => error.code === "invalid_response");
  assert.throws(() => Backend.streamPath("org-one", demoProject.id, -1), (error) => error.code === "invalid_response");
  assert.throws(() => Backend.streamPath("org-one", demoProject.id, 0, "bad task"), (error) => error.code === "invalid_response");
});

test("stream frames require protocol, cursor and project scope", () => {
  const event = demoSnapshot.events[0];
  const ready = Backend.parseStreamMessage(JSON.stringify({type: "ready", protocol_version: "1.0", cursor: 4}), demoProject.id);
  assert.deepEqual(ready, {type: "ready", protocol_version: "1.0", cursor: 4});
  const delivered = Backend.parseStreamMessage(JSON.stringify({type: "event", protocol_version: "1.0", cursor: event.sequence, event}), demoProject.id);
  assert.equal(delivered.event.event_id, event.event_id);
  assert.equal(Backend.parseStreamMessage(JSON.stringify({type: "heartbeat", protocol_version: "1.0", cursor: 9}), demoProject.id).type, "heartbeat");
  for (const invalid of [
    "{",
    JSON.stringify({type: "ready", protocol_version: "2.0", cursor: 0}),
    JSON.stringify({type: "ready", protocol_version: "1.0", cursor: -1}),
    JSON.stringify({type: "event", protocol_version: "1.0", cursor: event.sequence + 1, event}),
    JSON.stringify({type: "event", protocol_version: "1.0", cursor: event.sequence, event: {...event, project_id: "foreign"}}),
    JSON.stringify({type: "event", protocol_version: "1.0", cursor: event.sequence}),
    JSON.stringify({type: "heartbeat", protocol_version: "1.0", cursor: 0, event}),
    JSON.stringify({type: "unknown", protocol_version: "1.0", cursor: 0}),
  ]) {
    assert.throws(() => Backend.parseStreamMessage(invalid, demoProject.id), (error) => error.code === "invalid_response");
  }
});

test("event stream socket forwards valid frames and closes invalid ones", () => {
  const event = {...demoSnapshot.events[0], sequence: 4};
  const messages = [];
  const errors = [];
  const closes = [];
  class FakeSocket {
    constructor(url) {this.url = url; FakeSocket.instance = this;}
    close(code, reason) {this.closed = {code, reason};}
  }
  const previous = globalThis.location;
  Object.defineProperty(globalThis, "location", {value: {protocol: "http:", host: "localhost:5173"}, configurable: true});
  try {
    const open = (handlers) => {
      const stop = Backend.openEventStream("org-one", demoProject.id, 3, handlers, undefined, FakeSocket);
      return [FakeSocket.instance, stop];
    };
    const [socket, stop] = open({onMessage: (message) => messages.push(message), onError: (reason) => errors.push(reason)});
    assert.equal(socket.url, `ws://localhost:5173/api/command-center/v1/projects/${demoProject.id}/stream?organization=org-one&after=3`);
    socket.onmessage({data: JSON.stringify({type: "ready", protocol_version: "1.0", cursor: 3})});
    socket.onmessage({data: JSON.stringify({type: "event", protocol_version: "1.0", cursor: event.sequence, event})});
    assert.deepEqual(messages.map((message) => message.type), ["ready", "event"]);
    stop();
    assert.equal(socket.closed.code, 1000);

    const [closedSocket, stopClosed] = open({onMessage: () => {}, onClose: (close) => closes.push(close)});
    closedSocket.onclose({code: 1008, reason: "authorization", wasClean: false});
    assert.deepEqual(closes, [{code: 1008, reason: "authorization", clean: false}]);
    stopClosed();

    const [badSocket, stopBad] = open({onMessage: () => {}, onError: (reason) => errors.push(reason)});
    badSocket.onmessage({data: "not json"});
    assert.equal(errors.at(-1).code, "invalid_response");
    assert.equal(badSocket.closed.code, Backend.streamClientProtocolCode);
    stopBad();
  } finally {
    if (previous === undefined) {delete globalThis.location;} else {Object.defineProperty(globalThis, "location", {value: previous, configurable: true});}
  }
});

test("event stream enforces handshake, monotonic cursor and filtered scope", () => {
  class FakeSocket {
    constructor() {FakeSocket.instance = this;}
    close(code, reason) {this.closed = {code, reason};}
  }
  const previous = globalThis.location;
  Object.defineProperty(globalThis, "location", {value: {protocol: "http:", host: "localhost:5173"}, configurable: true});
  try {
    const ready = {type: "ready", protocol_version: "1.0", cursor: 3};
    const event = {...demoSnapshot.events[0], sequence: 4, task_id: "review"};
    const frame = {type: "event", protocol_version: "1.0", cursor: 4, event};
    const heartbeat = {type: "heartbeat", protocol_version: "1.0", cursor: 3};
    const open = (task) => {
      const forwarded = [];
      const closed = [];
      const stop = Backend.openEventStream("org-one", demoProject.id, 3, {onMessage: (message) => forwarded.push(message), onClose: (message) => closed.push(message)}, task, FakeSocket);
      const socket = FakeSocket.instance;
      return {socket, stop, forwarded, closed, send: (message) => socket.onmessage({data: JSON.stringify(message)})};
    };
    for (const sequence of [[frame], [{...ready, cursor: 2}], [ready, ready], [ready, {...heartbeat, cursor: 2}], [ready, {...heartbeat, cursor: 5}], [ready, frame, frame]]) {
      const stream = open();
      sequence.forEach(stream.send);
      assert.equal(stream.socket.closed.code, Backend.streamClientProtocolCode);
      assert.equal(stream.closed.length, 1);
      stream.socket.onclose({code: Backend.streamClientProtocolCode, reason: "invalid message", wasClean: true});
      assert.equal(stream.closed.length, 1);
      stream.stop();
    }
    const filtered = open("review");
    filtered.send(ready);
    filtered.send({...heartbeat, cursor: 5});
    filtered.send({...frame, cursor: 6, event: {...event, sequence: 6}});
    assert.equal(filtered.forwarded.length, 3);
    filtered.send({...frame, cursor: 7, event: {...event, sequence: 7, task_id: "foreign"}});
    assert.equal(filtered.socket.closed.code, Backend.streamClientProtocolCode);
    filtered.stop();
  } finally {
    if (previous === undefined) {delete globalThis.location;} else {Object.defineProperty(globalThis, "location", {value: previous, configurable: true});}
  }
});

test("event stream watchdog times out half-open sockets and cleans up on stop", (t) => {
  t.mock.timers.enable({apis: ["setTimeout"]});
  class FakeSocket {
    constructor() {FakeSocket.instance = this;}
    close(code, reason) {this.closed = {code, reason};}
  }
  const previous = globalThis.location;
  Object.defineProperty(globalThis, "location", {value: {protocol: "http:", host: "localhost:5173"}, configurable: true});
  try {
    const errors = [];
    const closes = [];
    const open = () => {
      const stop = Backend.openEventStream("org-one", demoProject.id, 0, {onMessage: () => {}, onError: (error) => errors.push(error), onClose: (close) => closes.push(close)}, undefined, FakeSocket);
      return {socket: FakeSocket.instance, stop};
    };
    const missingReady = open();
    t.mock.timers.tick(9999);
    assert.equal(missingReady.socket.closed, undefined);
    t.mock.timers.tick(1);
    assert.equal(missingReady.socket.closed.code, Backend.streamClientTimeoutCode);
    assert.equal(errors.at(-1).code, "stream_timeout");
    assert.equal(closes.length, 1);
    missingReady.socket.onclose({code: 4000, reason: "stream timeout", wasClean: true});
    assert.equal(closes.length, 1);
    const active = open();
    active.socket.onmessage({data: JSON.stringify({type: "ready", protocol_version: "1.0", cursor: 0})});
    t.mock.timers.tick(44_999);
    assert.equal(active.socket.closed, undefined);
    active.socket.onmessage({data: JSON.stringify({type: "heartbeat", protocol_version: "1.0", cursor: 0})});
    t.mock.timers.tick(44_999);
    assert.equal(active.socket.closed, undefined);
    t.mock.timers.tick(1);
    assert.equal(active.socket.closed.code, Backend.streamClientTimeoutCode);
    const manual = open();
    manual.stop();
    t.mock.timers.tick(60_000);
    assert.equal(manual.socket.closed.code, 1000);
    assert.equal(closes.length, 2);
    assert.equal(Backend.streamRetryDelay(1, 0), 800);
    assert.equal(Backend.streamRetryDelay(2, 0.5), 2000);
    assert.equal(Backend.streamRetryDelay(3, 1), 4800);
  } finally {
    if (previous === undefined) {delete globalThis.location;} else {Object.defineProperty(globalThis, "location", {value: previous, configurable: true});}
  }
});

test("coalesced realtime refresh never starves or overlaps under a burst", async (t) => {
  t.mock.timers.enable({apis: ["setTimeout"]});
  const reads = [];
  const scheduler = createCoalescedRefresh((signal) => new Promise((resolve) => {reads.push({signal, resolve});}), 400);
  scheduler.request();
  t.mock.timers.tick(200);
  scheduler.request();
  t.mock.timers.tick(200);
  assert.equal(reads.length, 1, "new events must not postpone the first refresh");
  scheduler.request(); scheduler.request(); scheduler.request();
  t.mock.timers.tick(1000);
  assert.equal(reads.length, 1, "an active refresh must not overlap or be aborted by later events");
  assert.equal(reads[0].signal.aborted, false);
  reads[0].resolve();
  await Promise.resolve();
  t.mock.timers.tick(399);
  assert.equal(reads.length, 1);
  t.mock.timers.tick(1);
  assert.equal(reads.length, 2, "one follow-up must reconcile all pending events");
  scheduler.request();
  scheduler.stop();
  assert.equal(reads[1].signal.aborted, true);
  reads[1].resolve();
  await Promise.resolve();
  scheduler.request();
  t.mock.timers.tick(1000);
  assert.equal(reads.length, 2);
});

test("message log deduplicates by id and preserves independent sequence order", () => {
  const merged = mergeMessages(demoMessages.slice(0, 1), demoMessages);
  assert.deepEqual(merged, demoMessages);
  assert.deepEqual(mergeMessages([demoMessages[1]], [demoMessages[0]]).map((message) => message.sequence), [1, 2]);
  assert.notEqual(demoMessages[0].sequence, demoSnapshot.events.at(-1).sequence);
});

test("message reads are scoped, filterable and reject malformed records", async (t) => {
  const calls = [];
  let foreign = false;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["X-Command-Center-Organization"]]);
    assert.equal(options.method, "GET");
    assert.equal(options.credentials, "same-origin");
    const scoped = path.includes("task=review");
    return json([{...demoMessages[0], project_id: foreign ? "foreign" : demoProject.id, ...(scoped ? {sequence: 3, task_id: "review"} : {})}]);
  });
  assert.equal((await Backend.messages("org-one", demoProject.id, 0)).length, 1);
  assert.equal((await Backend.messages("org-one", demoProject.id, 2, "review")).length, 1);
  assert.deepEqual(calls, [
    [`/api/command-center/v1/projects/${demoProject.id}/messages?after=0&limit=200`, "GET", "org-one"],
    [`/api/command-center/v1/projects/${demoProject.id}/messages?after=2&limit=200&task=review`, "GET", "org-one"],
  ]);
  await assert.rejects(Backend.messages("org-one", demoProject.id, -1), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.messages("org-one", demoProject.id, 0, "bad task"), (error) => error.code === "invalid_response");
  foreign = true;
  await assert.rejects(Backend.messages("org-one", demoProject.id, 0), (error) => error.code === "invalid_response");
});

test("message read state is scoped and uses an explicit versioned acknowledgement", async (t) => {
  const initial = {project_id: demoProject.id, cursor: 0, version: 0, updated_at: 0, latest_sequence: 9, unread_count: 2};
  let result = initial;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    assert.ok(path.startsWith(`/api/command-center/v1/projects/${demoProject.id}/messages/read-state`));
    if (options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "ack");
      assert.deepEqual(JSON.parse(options.body), {version: 0, cursor: 9});
      return json({...initial, cursor: 9, version: 1, updated_at: 100, unread_count: 0});
    }
    return json(result);
  });
  const state = await Backend.messageReadState("org-one", demoProject.id);
  assert.deepEqual(state, initial);
  assert.equal((await Backend.markMessagesRead("org-one", demoProject.id, state, 9, "ack")).unread_count, 0);
  await assert.rejects(Backend.markMessagesRead("org-one", demoProject.id, state, 10, "ack"), (error) => error.code === "invalid_response");
  result = {...initial, task_id: "review"};
  await assert.rejects(Backend.messageReadState("org-one", demoProject.id), (error) => error.code === "invalid_response");
  assert.equal((await Backend.messageReadState("org-one", demoProject.id, "review")).task_id, "review");
  result = {...initial, unread_count: 10};
  await assert.rejects(Backend.messageReadState("org-one", demoProject.id), (error) => error.code === "invalid_response");
});

test("message loading rejects a replayed or out-of-scope page before its cursor can advance", async (t) => {
  let result = [{...demoMessages[0], sequence: 2}];
  t.mock.method(globalThis, "fetch", async () => json(result));
  await assert.rejects(Backend.messages("org-one", demoProject.id, 2), (error) => error.code === "invalid_response");
  result = [{...demoMessages[0], sequence: 3, task_id: "another"}];
  await assert.rejects(Backend.messages("org-one", demoProject.id, 2, "review"), (error) => error.code === "invalid_response");
  result = [{...demoMessages[0], sequence: 4}, {...demoMessages[1], sequence: 3}];
  await assert.rejects(Backend.messages("org-one", demoProject.id, 2), (error) => error.code === "invalid_response");
});

test("workspace notifications are same-origin, ordered and consistently counted", async (t) => {
  const sample = {project_id: "alpha", project_name: "Alpha", mode: "all", version: 0, updated_at: 0, unread_count: 3, notification_count: 2};
  let page = {workspace_id: "workspace", items: [sample]};
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.credentials, "same-origin");
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    calls.push(path);
    return json(page);
  });
  assert.deepEqual(await Backend.workspaceNotifications("org-one", "workspace"), page);
  const items = Array.from({length: 50}, (_, index) => ({...sample, project_id: `p-${String(index).padStart(2, "0")}`}));
  page = {workspace_id: "workspace", items, next_after: "p-49"};
  assert.equal((await Backend.workspaceNotifications("org-one", "workspace", "alpha")).next_after, "p-49");
  assert.deepEqual(calls, ["/api/command-center/v1/workspaces/workspace/notifications?limit=50", "/api/command-center/v1/workspaces/workspace/notifications?limit=50&after=alpha"]);
  for (const invalid of [
    {workspace_id: "foreign", items: [sample]},
    {workspace_id: "workspace", items: [{...sample, notification_count: 4}]},
    {workspace_id: "workspace", items: [{...sample, mode: "muted", version: 1, updated_at: 10}]},
    {workspace_id: "workspace", items: [sample, sample]},
    {workspace_id: "workspace", items: [sample], next_after: "alpha"},
  ]) {
    page = invalid;
    await assert.rejects(Backend.workspaceNotifications("org-one", "workspace"), (error) => error.code === "invalid_response");
  }
  page = {workspace_id: "workspace", items: [sample]};
  await assert.rejects(Backend.workspaceNotifications("org-one", "workspace", "alpha"), (error) => error.code === "invalid_response");
});

test("notification preferences require private scope, version and idempotency", async (t) => {
  const state = {project_id: "alpha", mode: "all", version: 0, updated_at: 0};
  let wrong = false;
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    assert.equal(path, "/api/command-center/v1/projects/alpha/notification-preference");
    calls.push(options.method);
    if (options.method === "GET") {return json(state);}
    assert.equal(options.headers["Idempotency-Key"], "pref-one");
    assert.deepEqual(JSON.parse(options.body), {mode: "muted", version: 0});
    return json({...state, project_id: wrong ? "foreign" : "alpha", mode: "muted", version: 1, updated_at: 10});
  });
  assert.deepEqual(await Backend.notificationPreference("org-one", "alpha"), state);
  assert.equal((await Backend.updateNotificationPreference("org-one", state, "muted", "pref-one")).mode, "muted");
  assert.deepEqual(calls, ["GET", "POST"]);
  await assert.rejects(Backend.updateNotificationPreference("org-one", state, "other", "pref-one"), (error) => error.code === "invalid_response");
  wrong = true;
  await assert.rejects(Backend.updateNotificationPreference("org-one", state, "muted", "pref-one"), (error) => error.code === "invalid_response");
});

test("message sends carry idempotency and reject invalid response payloads", async (t) => {
  const calls = [];
  let invalid = false;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    assert.equal(options.method, "POST");
    return json(invalid ? {...demoMessages[0], payload: []} : demoMessages[0]);
  });
  const draft = {message_type: "message.send", task_id: "review", text: "Keep this note short."};
  assert.equal((await Backend.sendMessage("org-one", demoProject.id, draft, "message-key")).message_id, demoMessages[0].message_id);
  assert.deepEqual(calls, [[`/api/command-center/v1/projects/${demoProject.id}/messages`, "POST", "message-key", draft]]);
  invalid = true;
  await assert.rejects(Backend.sendMessage("org-one", demoProject.id, draft, "message-key"), (error) => error.code === "invalid_response");
});

test("redacted message envelopes contain no body and cannot be resurrected by stale pages", async (t) => {
  const original = demoMessages[0];
  const {text, payload, ...metadata} = original;
  const tombstone = {...metadata, redacted_at: original.created_at + 1, redacted_by: "owner", redaction_reason: "privacy"};
  assert.deepEqual(mergeMessages([original], [tombstone]), [tombstone]);
  assert.deepEqual(mergeMessages([tombstone], [original]), [tombstone]);
  let result = tombstone;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    if (options.method === "POST") {
      assert.equal(path, `/api/command-center/v1/projects/${demoProject.id}/messages/${original.message_id}/redact`);
      assert.equal(options.headers["Idempotency-Key"], "redaction-key");
      assert.deepEqual(JSON.parse(options.body), {reason: "privacy"});
      return json(result);
    }
    return json([result]);
  });
  assert.deepEqual(await Backend.redactMessage("org-one", demoProject.id, original.message_id, "privacy", "redaction-key"), tombstone);
  assert.deepEqual(await Backend.messages("org-one", demoProject.id), [tombstone]);
  result = {...tombstone, text: text || "unexpected body"};
  await assert.rejects(Backend.messages("org-one", demoProject.id), (error) => error.code === "invalid_response");
  result = {...tombstone, payload: payload || {summary: "unexpected body"}};
  await assert.rejects(Backend.messages("org-one", demoProject.id), (error) => error.code === "invalid_response");
  result = {...tombstone, redaction_reason: "other"};
  await assert.rejects(Backend.redactMessage("org-one", demoProject.id, original.message_id, "privacy", "redaction-key"), (error) => error.code === "invalid_response");
});

test("retention policies and candidate previews are versioned, bounded and content-free", async (t) => {
  const initial = {project_id: demoProject.id, retention_days: 0, version: 0, updated_at: 0};
  const policy = {...initial, retention_days: 30, version: 1, updated_at: 1_000_000, updated_by: "owner"};
  const item = {message_id: "old", sequence: 1, message_type: "message.send", created_at: 1};
  const page = {policy, cutoff: 10, items: [item]};
  let result = page;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    if (path.endsWith("/message-retention")) {
      if (options.method === "GET") {return json(initial);}
      assert.equal(options.headers["Idempotency-Key"], "retention-key");
      assert.deepEqual(JSON.parse(options.body), {retention_days: 30, version: 0});
      return json(policy);
    }
    assert.ok(path.includes("/message-retention/candidates?after="));
    return json(result);
  });
  assert.deepEqual(await Backend.messageRetention("org-one", demoProject.id), initial);
  assert.deepEqual(await Backend.updateMessageRetention("org-one", demoProject.id, initial, 30, "retention-key"), policy);
  assert.deepEqual(await Backend.retentionCandidates("org-one", demoProject.id), page);
  await assert.rejects(Backend.updateMessageRetention("org-one", demoProject.id, initial, 3651, "retention-key"), (error) => error.code === "invalid_response");
  result = {...page, items: [{...item, text: "unexpected body"}]};
  await assert.rejects(Backend.retentionCandidates("org-one", demoProject.id), (error) => error.code === "invalid_response");
  result = {...page, items: [{...item, created_at: 11}]};
  await assert.rejects(Backend.retentionCandidates("org-one", demoProject.id), (error) => error.code === "invalid_response");
  result = {...page, policy: {...policy, project_id: "foreign"}};
  await assert.rejects(Backend.retentionCandidates("org-one", demoProject.id), (error) => error.code === "invalid_response");
  result = page;
  await assert.rejects(Backend.retentionCandidates("org-one", demoProject.id, 1), (error) => error.code === "invalid_response");
});

test("workspace access token lifecycle is scoped, idempotent and one-time", async (t) => {
  const token = {id: "tok-one", workspace_id: "workspace", actor_id: "actor-one", name: "CI agent", hint: "a1b2", scopes: ["read", "task.create"], created_at: 10, expires_at: 20};
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["X-Command-Center-Organization"], options.headers["Idempotency-Key"], options.body === undefined ? undefined : JSON.parse(options.body)]);
    if (path.endsWith("/tokens") && options.method === "GET") {return json([token]);}
    if (path.endsWith("/tokens") && options.method === "POST") {return json({token, secret: "ccpat_secret"});}
    if (path.endsWith("/tokens/tok-one/revoke")) {return json({...token, revoked_at: 30});}
    throw new Error(`unexpected path ${path}`);
  });
  assert.deepEqual(await Backend.accessTokens("org-one", "workspace"), [token]);
  const created = await Backend.createAccessToken("org-one", "workspace", "  CI agent  ", ["read", "task.create"], 30, "token-key");
  assert.equal(created.token.id, "tok-one");
  assert.equal(created.secret, "ccpat_secret");
  assert.equal((await Backend.revokeAccessToken("org-one", "workspace", "tok-one", "revoke-key")).revoked_at, 30);
  assert.deepEqual(calls, [
    ["/api/command-center/v1/workspaces/workspace/tokens", "GET", "org-one", undefined, undefined],
    ["/api/command-center/v1/workspaces/workspace/tokens", "POST", "org-one", "token-key", {name: "CI agent", scopes: ["read", "task.create"], expires_in_days: 30}],
    ["/api/command-center/v1/workspaces/workspace/tokens/tok-one/revoke", "POST", "org-one", "revoke-key", {}],
  ]);
  await assert.rejects(Backend.createAccessToken("org-one", "workspace", "", ["read"], 30, "bad"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.createAccessToken("org-one", "workspace", "CI", [], 30, "bad"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.createAccessToken("org-one", "workspace", "CI", ["admin"], 30, "bad"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.createAccessToken("org-one", "workspace", "CI", ["read"], 0, "bad"), (error) => error.code === "invalid_response");
});

test("empty token lists are arrays and null is rejected", async (t) => {
  let payload = [];
  t.mock.method(globalThis, "fetch", async () => json(payload));
  assert.deepEqual(await Backend.accessTokens("org-one", "workspace"), []);
  payload = null;
  await assert.rejects(Backend.accessTokens("org-one", "workspace"), (error) => error.code === "invalid_response");
});

test("an idempotent token replay updates one row instead of duplicating it", () => {
  const existing = {id: "tok-two", workspace_id: "workspace", actor_id: "actor-one", name: "Other", hint: "zzzz", scopes: ["read"], created_at: 5, expires_at: 20};
  const created = {id: "tok-one", workspace_id: "workspace", actor_id: "actor-one", name: "CI agent", hint: "a1b2", scopes: ["read"], created_at: 10, expires_at: 30};
  const once = upsertAccessToken([existing], created);
  assert.deepEqual(once.map((token) => token.id), ["tok-one", "tok-two"]);
  const replayed = upsertAccessToken(once, {...created, last_used_at: 11});
  assert.deepEqual(replayed.map((token) => token.id), ["tok-one", "tok-two"]);
  assert.equal(replayed.length, 2);
  assert.equal(replayed[0].last_used_at, 11);
  assert.deepEqual(once.map((token) => token.id), ["tok-one", "tok-two"]);
});

test("access token reads reject foreign workspaces and expired records", async (t) => {
  const token = {id: "tok-one", workspace_id: "foreign", actor_id: "actor-one", name: "CI agent", hint: "a1b2", scopes: ["read"], created_at: 10, expires_at: 20};
  t.mock.method(globalThis, "fetch", async () => json([token]));
  await assert.rejects(Backend.accessTokens("org-one", "workspace"), (error) => error.code === "invalid_response");
  token.workspace_id = "workspace";
  token.expires_at = 10;
  await assert.rejects(Backend.accessTokens("org-one", "workspace"), (error) => error.code === "invalid_response");
});

test("project webhooks are scoped, bounded and return one-time bearer secrets", async (t) => {
  const hook = {
    id: "wh-one", project_id: demoProject.id, workspace_id: "default", name: "GitHub Issues",
    auth_mode: "bearer_token", hint: "x9y0", allowed_actions: ["task.create", "message.send"],
    max_task_budget: 250, created_by: "owner", enabled: true, created_at: 100,
  };
  const delivery = {
    sequence: 1, webhook_id: "wh-one", project_id: demoProject.id, delivery_id: "gh-1",
    event_type: "github.issues.opened", outcome: "ok", action: "task.create", target_id: "gh-issue-1", created_at: 120,
  };
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"]]);
    if (path.endsWith("/webhooks") && options.method === "GET") {return json([hook]);}
    if (path.endsWith("/webhooks") && options.method === "POST") {return json({webhook: hook, secret: "ccwhk_secret"});}
    if (path.endsWith("/webhooks/wh-one/disable")) {return json({...hook, enabled: false, disabled_at: 150});}
    if (path.includes("/webhooks/deliveries")) {return json([delivery]);}
    throw new Error(`unexpected path ${path}`);
  });
  assert.deepEqual(await Backend.webhooks("org-one", demoProject.id), [hook]);
  const created = await Backend.createWebhook("org-one", demoProject.id, {
    name: "  GitHub Issues  ", auth_mode: "bearer_token", allowed_actions: ["task.create", "message.send"], max_task_budget: 250,
  }, "wh-create-key");
  assert.equal(created.webhook.id, "wh-one");
  assert.equal(created.secret, "ccwhk_secret");
  assert.equal((await Backend.disableWebhook("org-one", demoProject.id, "wh-one", "wh-disable-key")).enabled, false);
  assert.deepEqual(await Backend.webhookDeliveries("org-one", demoProject.id), [delivery]);
  assert.deepEqual(calls, [
    [`/api/command-center/v1/projects/${demoProject.id}/webhooks`, "GET", undefined],
    [`/api/command-center/v1/projects/${demoProject.id}/webhooks`, "POST", "wh-create-key"],
    [`/api/command-center/v1/projects/${demoProject.id}/webhooks/wh-one/disable`, "POST", "wh-disable-key"],
    [`/api/command-center/v1/projects/${demoProject.id}/webhooks/deliveries?after=0&limit=50`, "GET", undefined],
  ]);
  await assert.rejects(Backend.createWebhook("org-one", demoProject.id, {
    name: "Missing budget", auth_mode: "bearer_token", allowed_actions: ["task.create"], max_task_budget: 0,
  }, "bad"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.createWebhook("org-one", demoProject.id, {
    name: "Missing ref", auth_mode: "hmac_sha256", allowed_actions: ["message.send"], max_task_budget: 0,
  }, "bad"), (error) => error.code === "invalid_response");
  t.mock.method(globalThis, "fetch", async () => json([{...hook, project_id: "foreign"}]));
  await assert.rejects(Backend.webhooks("org-one", demoProject.id), (error) => error.code === "invalid_response");
});

test("token rotation sends bounded parameters and keeps the one-time secret rule", async (t) => {
  const rotated = {id: "tok-new", workspace_id: "workspace", actor_id: "actor-one", name: "CI agent", hint: "new9", scopes: ["read"], created_at: 40, expires_at: 70, grace_until: 0, expires_in_days: 30, expiring_soon: false};
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    return json({token: rotated, secret: "ccpat_rotated"});
  });
  const result = await Backend.rotateAccessToken("org-one", "workspace", "tok-old", 30, 120, "rotate-key");
  assert.equal(result.secret, "ccpat_rotated");
  assert.equal(result.token.id, "tok-new");
  assert.deepEqual(calls, [[
    "/api/command-center/v1/workspaces/workspace/tokens/tok-old/rotate", "POST", "rotate-key",
    {expires_in_days: 30, grace_seconds: 120},
  ]]);
  await assert.rejects(Backend.rotateAccessToken("org-one", "workspace", "tok-old", 0, 120, "bad"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.rotateAccessToken("org-one", "workspace", "tok-old", 30, 301, "bad"), (error) => error.code === "invalid_response");
});

test("a successful rotation immediately revokes the old row and shows its grace deadline", () => {
  const old = {id: "tok-old", workspace_id: "workspace", actor_id: "actor-one", name: "CI", hint: "old1", scopes: ["read"], created_at: 10, expires_at: 20};
  const other = {...old, id: "tok-other", hint: "oth1"};
  const replacement = {...old, id: "tok-new", hint: "new1", created_at: 40, expires_at: 70};
  const result = applyAccessTokenRotation([other, old], old.id, 100, 120, replacement);
  assert.deepEqual(result.map((token) => token.id), ["tok-new", "tok-other", "tok-old"]);
  assert.equal(result[2].revoked_at, 100);
  assert.equal(result[2].grace_until, 220);
  assert.equal(result[1].revoked_at, undefined);
  assert.equal(result[0].revoked_at, undefined);
});

test("token list validates server-derived expiry fields", async (t) => {
  const token = {id: "tok-one", workspace_id: "workspace", actor_id: "actor-one", name: "CI", hint: "a1b2", scopes: ["read"], created_at: 10, expires_at: 20, expires_in_days: 5, expiring_soon: true};
  t.mock.method(globalThis, "fetch", async () => json([token]));
  assert.deepEqual(await Backend.accessTokens("org-one", "workspace"), [token]);
  t.mock.method(globalThis, "fetch", async () => json([{...token, expiring_soon: "yes"}]));
  await assert.rejects(Backend.accessTokens("org-one", "workspace"), (error) => error.code === "invalid_response");
  t.mock.method(globalThis, "fetch", async () => json([{...token, grace_until: -1}]));
  await assert.rejects(Backend.accessTokens("org-one", "workspace"), (error) => error.code === "invalid_response");
});

test("MCP audit export validates filters and response rows", async (t) => {
  const call = {sequence: 7, token_id: "tok-one", workspace_id: "workspace", actor_id: "actor-one", tool: "task.create", project_id: "demo", outcome: "error", error_code: "authorization", created_at: 99};
  let payload = [call];
  const paths = [];
  t.mock.method(globalThis, "fetch", async (path) => {paths.push(path); return json(payload);});
  assert.deepEqual(await Backend.mcpCalls("org-one", "workspace", {tool: "task.create", outcome: "error", limit: 5}), [call]);
  assert.equal(paths[0], "/api/command-center/v1/workspaces/workspace/mcp-calls?tool=task.create&outcome=error&limit=5");
  payload = [{...call, outcome: "unknown"}];
  await assert.rejects(Backend.mcpCalls("org-one", "workspace"), (error) => error.code === "invalid_response");
  payload = [{...call, workspace_id: "foreign"}];
  await assert.rejects(Backend.mcpCalls("org-one", "workspace"), (error) => error.code === "invalid_response");
  payload = [call];
  await assert.rejects(Backend.mcpCalls("org-one", "workspace", {limit: Number.NaN}), (error) => error.code === "invalid_response");
});

const replayFrame = (sequence, task, type, state, version) => ({
  sequence, event_id: `evt-${sequence}`, trace_id: `trace-${sequence}`, project_id: demoProject.id,
  task_id: task, actor: "human:owner", type, state, task_version: version, created_at: 100 + sequence, protocol_version: "1.0",
});
const replayState = (task, state, version, sequence) => ({task_id: task, state, task_version: version, sequence, event_type: "task.created", updated_at: 100 + sequence});
const stateReplay = {
  project_id: demoProject.id, protocol_version: "1.0", after: 0, through: 4, latest: 4, side_effects: false, truncated: false,
  frames: [replayFrame(3, "alpha", "task.created", "ready", 1), replayFrame(4, "beta", "task.created", "blocked", 1)],
  states: [replayState("alpha", "ready", 1, 3), replayState("beta", "blocked", 1, 4)],
};
const replayPath = (query) => `/api/command-center/v1/projects/${demoProject.id}/replay?${query}`;

test("state replay reads a cursor and refuses any claim of side effects", async (t) => {
  let payload = stateReplay;
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"]]);
    return json(payload);
  });
  assert.deepEqual(await Backend.replay("org-one", demoProject.id), stateReplay);
  assert.deepEqual(calls[0], [replayPath("after=0&through=0&limit=200"), "GET", undefined]);
  payload = {...stateReplay, through: 3, frames: [stateReplay.frames[0]], states: [stateReplay.states[0]]};
  assert.equal((await Backend.replay("org-one", demoProject.id, {through: 3, limit: 10})).through, 3);
  assert.equal(calls[1][0], replayPath("after=0&through=3&limit=10"));
  payload = stateReplay;
  assert.equal((await Backend.replay("org-one", demoProject.id, {through: 99})).through, 4);
  for (const broken of [
    {...stateReplay, side_effects: true},
    {...stateReplay, side_effects: undefined},
    {...stateReplay, through: 5},
    {...stateReplay, through: 2},
    {...stateReplay, after: 2},
    {...stateReplay, latest: 3},
    {...stateReplay, project_id: "foreign"},
    {...stateReplay, task_id: "alpha"},
  ]) {
    payload = broken;
    await assert.rejects(Backend.replay("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
  for (const filter of [{limit: 0}, {limit: 501}, {after: -1}, {through: -1}, {limit: Number.NaN}, {task: ""}]) {
    await assert.rejects(Backend.replay("org-one", demoProject.id, filter), (error) => error.code === "invalid_response");
  }
});

test("session replay keeps an independent message cursor and redaction tombstones", async (t) => {
  const note = {sequence: 1, message_id: "msg-1", project_id: demoProject.id, task_id: "alpha", message_type: "message.send", protocol_version: "1.0", trace_id: "trace-m1", actor: {type: "human", id: "owner"}, text: "remember this", created_at: 101};
  const tombstone = {sequence: 2, message_id: "msg-2", project_id: demoProject.id, task_id: "alpha", message_type: "message.send", protocol_version: "1.0", trace_id: "trace-m2", actor: {type: "human", id: "owner"}, created_at: 102, redacted_at: 110, redacted_by: "owner", redaction_reason: "privacy"};
  const session = {
    ...stateReplay, task_id: "alpha", frames: [stateReplay.frames[0]], states: [stateReplay.states[0]],
    message_after: 0, message_through: 2, messages: [note, tombstone],
  };
  let payload = session;
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path) => {calls.push(path); return json(payload);});
  const replayed = await Backend.replay("org-one", demoProject.id, {task: "alpha"});
  assert.deepEqual(replayed.messages, [note, tombstone]);
  assert.equal(replayed.messages[1].text, undefined);
  assert.equal(calls[0], replayPath("after=0&through=0&limit=200&task=alpha&message_after=0&message_through=0"));
  payload = {...session, message_through: 1, messages: [note], messages_truncated: true, next_message_after: 1};
  assert.equal((await Backend.replay("org-one", demoProject.id, {task: "alpha", limit: 1})).next_message_after, 1);
  payload = {...session, message_after: 1, messages: [tombstone]};
  assert.equal((await Backend.replay("org-one", demoProject.id, {task: "alpha", message_after: 1})).message_after, 1);
  assert.equal(calls[2], replayPath("after=0&through=0&limit=200&task=alpha&message_after=1&message_through=0"));
  for (const broken of [
    {...session, messages: [{...note, task_id: "beta"}]},
    {...session, messages: [{...note, sequence: 3}]},
    {...session, messages: [tombstone, note]},
    {...session, message_after: 1},
    {...session, messages_truncated: true},
    {...session, messages_truncated: true, next_message_after: 2},
    {...session, states: [stateReplay.states[1]]},
    {...session, frames: [stateReplay.frames[1]]},
  ]) {
    payload = broken;
    await assert.rejects(Backend.replay("org-one", demoProject.id, {task: "alpha"}), (error) => error.code === "invalid_response");
  }
  payload = {...stateReplay, messages: []};
  await assert.rejects(Backend.replay("org-one", demoProject.id), (error) => error.code === "invalid_response");
});

test("replay rejects snapshots and frames outside the requested window", async (t) => {
  let payload = stateReplay;
  t.mock.method(globalThis, "fetch", async () => json(payload));
  for (const broken of [
    {...stateReplay, states: [stateReplay.states[1], stateReplay.states[0]]},
    {...stateReplay, states: [stateReplay.states[0], stateReplay.states[0]]},
    {...stateReplay, states: [replayState("alpha", "ready", 1, 5)]},
    {...stateReplay, states: [replayState("alpha", "ready", 0, 3)]},
    {...stateReplay, states: [replayState("alpha", "teleported", 1, 3)]},
    {...stateReplay, states: [replayState("alpha", "ready", 1, 0)]},
    {...stateReplay, states: [{...stateReplay.states[0], task_id: "bad id"}]},
    {...stateReplay, frames: [stateReplay.frames[1], stateReplay.frames[0]]},
    {...stateReplay, frames: [replayFrame(5, "alpha", "task.created", "ready", 1)]},
    {...stateReplay, frames: [replayFrame(0, "alpha", "task.created", "ready", 1)]},
    {...stateReplay, frames: [{...stateReplay.frames[0], project_id: "foreign"}]},
    {...stateReplay, truncated: true},
    {...stateReplay, next_after: 4},
  ]) {
    payload = broken;
    await assert.rejects(Backend.replay("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
  // An exhausted window still returns the full snapshot: no frames is valid.
  payload = {...stateReplay, after: 4, frames: []};
  assert.deepEqual((await Backend.replay("org-one", demoProject.id, {after: 4})).states, stateReplay.states);
  payload = {...stateReplay, frames: [stateReplay.frames[0]], states: [stateReplay.states[0]], truncated: true, next_after: 3};
  assert.equal((await Backend.replay("org-one", demoProject.id, {limit: 1})).next_after, 3);
  payload = {...stateReplay, frames: [stateReplay.frames[0]], truncated: true, next_after: 4};
  await assert.rejects(Backend.replay("org-one", demoProject.id, {limit: 1}), (error) => error.code === "invalid_response");
});

const attentionPath = (query) => `/api/command-center/v1/projects/${demoProject.id}/attention?${query}`;
const attentionItem = (overrides = {}) => ({id: "approval:alpha", kind: "approval", reason: "awaiting_review", task_id: "alpha", title: "Task alpha", state: "awaiting_review", version: 3, actions: ["review", "revision"], updated_at: 101, ...overrides});
const attentionFeed = {
  project_id: demoProject.id,
  protocol_version: "1.0",
  generated_at: 200,
  counts: {approval: 1, takeover: 0, alert: 1, total: 2},
  items: [attentionItem(), attentionItem({id: "alert:alpha:exec-1:failed", kind: "alert", reason: "execution_failed", state: "running", actions: [], execution_id: "exec-1", updated_at: 99})],
  truncated: false,
  side_effects: false,
};

test("attention feed is a scoped projection with whole-set counts", async (t) => {
  let payload = attentionFeed;
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"]]);
    return json(payload);
  });
  assert.deepEqual(await Backend.attention("org-one", demoProject.id), attentionFeed);
  assert.deepEqual(calls[0], [attentionPath("limit=50"), "GET", undefined]);
  assert.equal((await Backend.attention("org-one", demoProject.id, 5)).counts.total, 2);
  assert.equal(calls[1][0], attentionPath("limit=5"));
  for (const limit of [0, 201, 1.5, Number.NaN]) {
    await assert.rejects(Backend.attention("org-one", demoProject.id, limit), (error) => error.code === "invalid_response");
  }
  for (const broken of [
    {...attentionFeed, side_effects: true},
    {...attentionFeed, side_effects: undefined},
    {...attentionFeed, generated_at: 0},
    {...attentionFeed, project_id: "foreign"},
    {...attentionFeed, protocol_version: "2.0"},
    {...attentionFeed, counts: {approval: 1, takeover: 0, alert: 0, total: 2}},
    {...attentionFeed, counts: {approval: 1, takeover: 0, alert: 1, total: 3}},
    {...attentionFeed, counts: {approval: -1, takeover: 0, alert: 1, total: 0}},
    {...attentionFeed, items: [attentionItem({kind: "urgent"})]},
    {...attentionFeed, items: [attentionItem({state: "teleported"})]},
    {...attentionFeed, items: [attentionItem({task_id: "bad id"})]},
    {...attentionFeed, items: [attentionItem({actions: ["delete_task"]})]},
    {...attentionFeed, items: [attentionItem({actions: "review"})]},
    {...attentionFeed, items: [attentionItem({version: 0})]},
    {...attentionFeed, items: [attentionItem(), attentionItem()]},
  ]) {
    payload = {...broken, counts: broken.counts ?? {approval: 1, takeover: 0, alert: 1, total: 2}};
    if (broken.items?.length === 2) {
      payload = {...broken, counts: {approval: 1, takeover: 0, alert: 1, total: 3}};
    }
    await assert.rejects(Backend.attention("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
});

test("a truncated attention page keeps counts whole and never pads the list", async (t) => {
  let payload = {...attentionFeed, items: [attentionItem()], truncated: true};
  t.mock.method(globalThis, "fetch", async () => json(payload));
  const page = await Backend.attention("org-one", demoProject.id, 1);
  assert.equal(page.truncated, true);
  assert.equal(page.counts.total, 2);
  assert.equal(page.items.length, 1);
  payload = {...attentionFeed, items: [attentionItem()], truncated: false, counts: {approval: 1, takeover: 0, alert: 0, total: 1}};
  assert.equal((await Backend.attention("org-one", demoProject.id, 1)).items.length, 1);
  for (const broken of [
    {...attentionFeed, items: [attentionItem()], truncated: false},
    {...attentionFeed, items: [attentionItem(), attentionItem({id: "alert:alpha:exec-1:failed", kind: "alert", reason: "execution_failed", state: "running", actions: []})], truncated: true, counts: {approval: 1, takeover: 0, alert: 1, total: 2}},
    {...attentionFeed, items: [{...attentionItem(), updated_at: -1}]},
    {...attentionFeed, items: [{...attentionItem(), execution_id: 7, kind: "alert", actions: []}]},
  ]) {
    payload = broken;
    await assert.rejects(Backend.attention("org-one", demoProject.id, 1), (error) => error.code === "invalid_response");
  }
});

const workspaceID = demoProject.workspace_id;
const deviceRecord = (overrides = {}) => ({id: "phone", workspace_id: workspaceID, actor_id: "human", label: "Mahiro's phone", platform: "mobile", created_at: 10, last_seen_at: 20, ...overrides});
const deliveryRecord = {
  id: "approval:sample-project:review:3",
  project_id: demoProject.id,
  kind: "approval",
  reason: "awaiting_review",
  task_id: "review",
  title: "Task review",
  state: "awaiting_review",
  version: 3,
  actions: ["review", "revision"],
  path: ` /command-center?project=${demoProject.id}&task=review`.trim(),
  updated_at: 101,
};
const deliveryPage = {
  workspace_id: workspaceID,
  device_id: "phone",
  generated_at: 120,
  counts: {approval: 1, takeover: 0, alert: 0, total: 1},
  items: [deliveryRecord],
  truncated: false,
  side_effects: false,
};

test("device registration is scoped, bounded and revocable", async (t) => {
  let payload = {workspace_id: workspaceID, items: [deviceRecord()]};
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body]);
    return json(payload);
  });
  assert.deepEqual(await Backend.devices("org-one", workspaceID), [deviceRecord()]);
  assert.deepEqual(calls[0], [`/api/command-center/v1/workspaces/${workspaceID}/devices`, "GET", undefined, undefined]);
  payload = deviceRecord({label: "Work desktop", platform: "desktop"});
  const registered = await Backend.registerDevice("org-one", workspaceID, {id: "phone", label: " Work desktop ", platform: "desktop"}, "device-key");
  assert.equal(registered.platform, "desktop");
  assert.deepEqual(JSON.parse(calls[1][3]), {id: "phone", label: "Work desktop", platform: "desktop"});
  assert.equal(calls[1][1], "POST");
  assert.equal(calls[1][2], "device-key");
  payload = deviceRecord({revoked_at: 30});
  assert.equal((await Backend.revokeDevice("org-one", workspaceID, "phone", "revoke-key")).revoked_at, 30);
  assert.equal(calls[2][0], `/api/command-center/v1/workspaces/${workspaceID}/devices/phone/revoke`);

  for (const bad of [{id: "phone", label: "", platform: "mobile"}, {id: "phone", label: "x", platform: "tablet"}, {id: "bad id", label: "x", platform: "web"}]) {
    await assert.rejects(Backend.registerDevice("org-one", workspaceID, bad, "key"), (error) => error.code === "invalid_response");
  }
  for (const broken of [
    {workspace_id: "foreign"},
    {items: [deviceRecord({platform: "tablet"})]},
    {items: [deviceRecord({id: "bad id"})]},
    {items: new Array(21).fill(deviceRecord())},
  ]) {
    payload = {workspace_id: workspaceID, items: [], ...broken};
    await assert.rejects(Backend.devices("org-one", workspaceID), (error) => error.code === "invalid_response");
  }
});

test("cross-device delivery stays a content-free pointer feed with explicit acknowledgement", async (t) => {
  let payload = deliveryPage;
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body]);
    return json(payload);
  });
  const page = await Backend.deliveries("org-one", workspaceID, "phone");
  assert.deepEqual(page, deliveryPage);
  assert.deepEqual(calls[0], [`/api/command-center/v1/workspaces/${workspaceID}/devices/phone/deliveries?limit=50`, "GET", undefined, undefined]);
  // Pointer records must not smuggle message text or artifact bytes.
  assert.equal("body" in page.items[0], false);
  assert.equal("acceptance" in page.items[0], false);
  assert.equal("artifact_hash" in page.items[0], false);

  payload = {device_id: "phone", acknowledged: 1};
  assert.deepEqual(await Backend.acknowledgeDeliveries("org-one", workspaceID, "phone", ["approval:sample-project:review:3"], "ack-key"), payload);
  assert.deepEqual(JSON.parse(calls[1][3]), {ids: ["approval:sample-project:review:3"]});
  assert.equal(calls[1][2], "ack-key");

  for (const broken of [
    {...deliveryPage, side_effects: true},
    {...deliveryPage, device_id: "other"},
    {...deliveryPage, workspace_id: "foreign"},
    {...deliveryPage, generated_at: 0},
    {...deliveryPage, counts: {approval: 1, takeover: 0, alert: 0, total: 2}},
    {...deliveryPage, items: [{...deliveryRecord, id: "approval:other:review:3"}]},
    {...deliveryPage, items: [{...deliveryRecord, path: "https://evil.example"}]},
    {...deliveryPage, items: [{...deliveryRecord, actions: ["approve_everything"]}]},
    {...deliveryPage, items: [deliveryRecord, deliveryRecord]},
    {...deliveryPage, truncated: true},
  ]) {
    payload = broken;
    await assert.rejects(Backend.deliveries("org-one", workspaceID, "phone"), (error) => error.code === "invalid_response");
  }
  payload = {device_id: "phone", acknowledged: 2};
  await assert.rejects(Backend.acknowledgeDeliveries("org-one", workspaceID, "phone", ["approval:sample-project:review:3"], "key"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.acknowledgeDeliveries("org-one", workspaceID, "phone", [], "key"), (error) => error.code === "invalid_response");
});

test("observability exports echo the project, stay side-effect free and page deterministically", async (t) => {
  const traceExport = () => ({
    project_id: demoProject.id,
    protocol_version: "1.0",
    after: 0,
    truncated: true,
    next_after: 20,
    side_effects: false,
    otlp: {resourceSpans: [{scopeSpans: [{spans: [{name: "task.create", status: {code: "OK"}, attributes: [{key: "cc.task.id", value: {as_string: "alpha"}}]}]}]}]},
  });
  const metricExport = () => ({
    project_id: demoProject.id,
    protocol_version: "1.0",
    generated_at: 1_700_000_000,
    side_effects: false,
    otlp: {resourceMetrics: [{scopeMetrics: [{metrics: [{name: "cc.task.active", gauge: {data_points: [{as_int: 2}]}}]}]}]},
  });
  t.mock.method(globalThis, "fetch", async () => json(traceExport()));
  const page = await Backend.traces("org-one", demoProject.id, {after: 0, limit: 20});
  assert.equal(page.side_effects, false);
  assert.equal(page.truncated, true);
  assert.equal(page.otlp.resourceSpans[0].scopeSpans[0].spans[0].attributes[0].key, "cc.task.id");
  t.mock.reset();
  t.mock.method(globalThis, "fetch", async () => json(metricExport()));
  const gauges = await Backend.metrics("org-one", demoProject.id);
  assert.equal(gauges.otlp.resourceMetrics[0].scopeMetrics[0].metrics[0].name, "cc.task.active");
  for (const broken of [
    {...traceExport(), project_id: "other"},
    {...traceExport(), side_effects: true},
    {...traceExport(), after: 7},
    {...traceExport(), truncated: true, next_after: undefined},
    {...traceExport(), truncated: false},
    {...metricExport(), project_id: "other"},
    {...metricExport(), side_effects: true},
    {...metricExport(), generated_at: 0},
    {...metricExport(), otlp: {}},
  ]) {
    const isMetric = "generated_at" in broken;
    t.mock.reset();
    t.mock.method(globalThis, "fetch", async () => json(broken));
    await assert.rejects(isMetric ? Backend.metrics("org-one", demoProject.id) : Backend.traces("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
  for (const filter of [{limit: 0}, {limit: 501}, {after: -1}, {afterId: "bad id"}]) {
    await assert.rejects(Backend.traces("org-one", demoProject.id, filter), (error) => error.code === "invalid_response");
  }
});

test("event validation rejects malformed event protocol, type, task_id or state", async (t) => {
  const validEvent = demoSnapshot.events[0];
  let payload = [validEvent];
  t.mock.method(globalThis, "fetch", async () => json(payload));
  assert.equal((await Backend.events("org-one", demoProject.id)).length, 1);

  for (const broken of [
    {...validEvent, protocol_version: "2.0"},
    {...validEvent, trace_id: ""},
    {...validEvent, actor: ""},
    {...validEvent, type: "bad event type"},
    {...validEvent, created_at: 0},
    {...validEvent, task_id: "../escape"},
    {...validEvent, task_version: -1},
    {...validEvent, state: "teleported"},
  ]) {
    payload = [broken];
    await assert.rejects(Backend.events("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
});

test("project and workspace lifecycle transitions enforce versions and idempotency", async (t) => {
  const calls = [];
  let replyBody = {...demoProject, state: "paused", version: 2};
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    return json(replyBody);
  });
  const paused = await Backend.transitionProjectLifecycle("org-one", demoProject.id, "pause", 1, "proj-pause");
  assert.equal(paused.state, "paused");
  assert.equal(paused.version, 2);

  replyBody = {...demoWorkspace, state: "cancelled", version: 3};
  const cancelled = await Backend.transitionWorkspaceLifecycle("org-one", demoWorkspace.id, "cancel", 2, "ws-cancel");
  assert.equal(cancelled.state, "cancelled");
  assert.equal(cancelled.version, 3);
  assert.deepEqual(calls, [
    [`/api/command-center/v1/projects/${demoProject.id}/pause`, "POST", "proj-pause", {version: 1}],
    [`/api/command-center/v1/workspaces/${demoWorkspace.id}/cancel`, "POST", "ws-cancel", {version: 2}],
  ]);

  await assert.rejects(Backend.transitionProjectLifecycle("org-one", demoProject.id, "pause", 0, "k"), (error) => error.code === "invalid_response");
  replyBody = {...demoProject, state: "active", version: 2};
  await assert.rejects(Backend.transitionProjectLifecycle("org-one", demoProject.id, "pause", 1, "k"), (error) => error.code === "invalid_response");
});

test("capabilities, me, and admin token rotation checks fail closed", async (t) => {
  let reply = {secret_store: false};
  t.mock.method(globalThis, "fetch", async () => json(reply));
  assert.deepEqual(await Backend.capabilities(), {secret_store: false});
  reply = {secret_store: "yes"};
  await assert.rejects(Backend.capabilities(), (error) => error.code === "invalid_response");

  t.mock.reset();
  let identityReply = {actor_id: "owner-1", organization_id: "org-one"};
  t.mock.method(globalThis, "fetch", async () => json(identityReply));
  assert.deepEqual(await Backend.me("org-one"), {actor_id: "owner-1", organization_id: "org-one"});
  identityReply = {actor_id: "", organization_id: "org-one"};
  await assert.rejects(Backend.me("org-one"), (error) => error.code === "invalid_response");

  assert.equal(isAdminTokenRotation({actor_id: "member-2"}, "owner-1"), true);
  assert.equal(isAdminTokenRotation({actor_id: "owner-1"}, "owner-1"), false);
  assert.equal(isAdminTokenRotation({actor_id: "member-2"}, undefined), false);
  assert.equal(requiresTokenRotationConfirmation({actor_id: "member-2"}, true, "owner-1"), true);
  assert.equal(requiresTokenRotationConfirmation({actor_id: "owner-1"}, true, "owner-1"), false);
  assert.equal(requiresTokenRotationConfirmation({actor_id: "member-2"}, true, undefined), true);
  assert.equal(requiresTokenRotationConfirmation({actor_id: "member-2"}, false, undefined), false);
});

test("verifyTask validates request, response, idempotency, and deliverables verifications", async (t) => {
  const hash = "a".repeat(64);
  const validRecord = {
    sequence: 1,
    id: "ver-1",
    task_version: 3,
    artifact_version: 2,
    artifact_hash: hash,
    verifier_actor: "operator",
    passed: true,
    summary: "passed 2/2 verification checks",
    checks: [{name: "artifact_content", passed: true, detail: "verified"}],
    created_at: 1_796_100_000,
  };
  let nextReply = validRecord;
  let captured = null;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    captured = {path, method: options.method, key: options.headers["Idempotency-Key"], body: JSON.parse(options.body)};
    return json(nextReply);
  });

  const got = await Backend.verifyTask("org-one", demoProject.id, "task-1", 3, 2, hash, "verify-key-1");
  assert.deepEqual(got, validRecord);
  assert.deepEqual(captured, {
    path: `/api/command-center/v1/projects/${demoProject.id}/tasks/task-1/verify`,
    method: "POST",
    key: "verify-key-1",
    body: {version: 3, artifact_version: 2, artifact_hash: hash},
  });

  await assert.rejects(Backend.verifyTask("org-one", demoProject.id, "task-1", 3, 2, "not-a-hash", "k"), (error) => error.code === "invalid_response");
  nextReply = {...validRecord, artifact_version: 99};
  await assert.rejects(Backend.verifyTask("org-one", demoProject.id, "task-1", 3, 2, hash, "k2"), (error) => error.code === "invalid_response");

  t.mock.reset();
  let deliverablesReply = {artifacts: [], reviews: [], revisions: [], verifications: [validRecord]};
  t.mock.method(globalThis, "fetch", async () => json(deliverablesReply));
  const deliv = await Backend.deliverables("org-one", demoProject.id, "task-1");
  assert.equal(deliv.verifications.length, 1);
  deliverablesReply = {artifacts: [], reviews: [], revisions: [], verifications: [{...validRecord, artifact_hash: "bad"}]};
  await assert.rejects(Backend.deliverables("org-one", demoProject.id, "task-1"), (error) => error.code === "invalid_response");
});

test("taskFacts enforces three-tier trust boundaries and rejects redacted leaks", async (t) => {
  const hash = "b".repeat(64);
  const validFacts = {
    project_id: demoProject.id,
    task_id: "task-1",
    task_state: "completed",
    task_version: 4,
    generated_at: 1_796_100_100,
    side_effects: false,
    agent_claims: {
      trust: "untrusted_agent_claim",
      artifact_claims: [{
        artifact_version: 1,
        task_version: 3,
        claimed_hash: hash,
        evidence: "agent says tests passed",
        usage: 2,
        submitted_by: "mock-1",
        source: "mock_fixture",
        trust: "untrusted_agent_claim",
        created_at: 1_796_100_010,
      }],
      message_claims: [{
        sequence: 5,
        message_id: "msg-1",
        message_type: "observation",
        actor_id: "mock-1",
        actor_kind: "mock_harness",
        redacted: true,
        redacted_at: 1_796_100_020,
        redaction_reason: "privacy",
        trust: "untrusted_agent_claim",
        created_at: 1_796_100_015,
      }],
    },
    harness_events: {
      trust: "platform_harness_event",
      events: [{...demoSnapshot.events[0], task_id: "task-1"}],
      executions: [{
        id: "exec-1",
        adapter_id: "local",
        state: "succeeded",
        termination_unconfirmed: false,
        exit_code: 0,
        output: "ok",
        duration_ms: 12,
        requested_by: "mock-1",
        trust: "platform_harness_event",
        created_at: 1_796_100_005,
        started_at: 1_796_100_005,
        finished_at: 1_796_100_006,
      }],
    },
    objective_evidence: {
      trust: "verified_objective_evidence",
      verified_artifacts: [{
        artifact_version: 1,
        hash,
        size: 16,
        content_type: "application/octet-stream",
        digest_matches: true,
        trust: "verified_objective_evidence",
        created_at: 1_796_100_030,
      }],
      verifications: [],
      reviews: [],
    },
  };
  let reply = validFacts;
  let capturedPath = "";
  t.mock.method(globalThis, "fetch", async (path) => {
    capturedPath = path;
    return json(reply);
  });

  const got = await Backend.taskFacts("org-one", demoProject.id, "task-1");
  assert.equal(capturedPath, `/api/command-center/v1/projects/${demoProject.id}/tasks/task-1/facts`);
  assert.equal(got.side_effects, false);
  assert.equal(got.objective_evidence.verified_artifacts[0].digest_matches, true);

  reply = {...validFacts, side_effects: true};
  await assert.rejects(Backend.taskFacts("org-one", demoProject.id, "task-1"), (error) => error.code === "invalid_response");

  reply = {...validFacts, agent_claims: {...validFacts.agent_claims, trust: "verified_objective_evidence"}};
  await assert.rejects(Backend.taskFacts("org-one", demoProject.id, "task-1"), (error) => error.code === "invalid_response");

  reply = {
    ...validFacts,
    agent_claims: {
      ...validFacts.agent_claims,
      message_claims: [{...validFacts.agent_claims.message_claims[0], text: "leaked body"}],
    },
  };
  await assert.rejects(Backend.taskFacts("org-one", demoProject.id, "task-1"), (error) => error.code === "invalid_response");

  reply = {
    ...validFacts,
    harness_events: {
      ...validFacts.harness_events,
      executions: [{...validFacts.harness_events.executions[0], termination_unconfirmed: "yes"}],
    },
  };
  await assert.rejects(Backend.taskFacts("org-one", demoProject.id, "task-1"), (error) => error.code === "invalid_response");
});

test("retryTask, reassignTask, and retryable/terminal task states pass validation", async (t) => {
  const calls = [];
  let reply = {...demoSnapshot.graph.tasks[0], id: "t-1", project_id: demoProject.id, state: "ready", version: 5, attempt_no: 1, max_attempts: 3, idempotent: true};
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    return json(reply);
  });

  const retried = await Backend.retryTask("org-one", demoProject.id, "t-1", 4, "retry-k-1");
  assert.equal(retried.state, "ready");
  reply = {...reply, version: 6, assigned_claimant: "mock-b"};
  const reassigned = await Backend.reassignTask("org-one", demoProject.id, "t-1", 5, "mock-b", "switch specialist", "reassign-k-1");
  assert.equal(reassigned.assigned_claimant, "mock-b");
  assert.deepEqual(calls, [
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/t-1/retry`, "POST", "retry-k-1", {version: 4}],
    [`/api/command-center/v1/projects/${demoProject.id}/tasks/t-1/reassign`, "POST", "reassign-k-1", {version: 5, target_actor: "mock-b", reason: "switch specialist"}],
  ]);

  await assert.rejects(Backend.createTaskRecord("org-one", demoProject.id, {
    id: "bad-retry", title: "T", objective: "O", acceptance: "A", budget: 10, dependencies: [], max_attempts: 6,
  }, "k-bad"), (error) => error.code === "invalid_response");
});

test("deferTaskOnQuota sends a versioned command and validates cooldown fields", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    return json({...demoSnapshot.graph.tasks[0], id: "t-defer", project_id: demoProject.id, state: "ready", version: 6, quota_deferred: true, deferred_until: 1700000300});
  });
  const deferred = await Backend.deferTaskOnQuota("org-one", demoProject.id, "t-defer", 5, "rate limited", "defer-k-1");
  assert.equal(deferred.quota_deferred, true);
  assert.equal(deferred.deferred_until, 1700000300);
  assert.deepEqual(calls, [[
    `/api/command-center/v1/projects/${demoProject.id}/tasks/t-defer/defer-quota`, "POST", "defer-k-1",
    {version: 5, error_class: "quota_exhausted", retry_after: 0, reason: "rate limited"},
  ]]);

  t.mock.method(globalThis, "fetch", async () => json({...demoSnapshot.graph.tasks[0], id: "t-defer", project_id: demoProject.id, version: 6, quota_deferred: "yes"}));
  await assert.rejects(Backend.deferTaskOnQuota("org-one", demoProject.id, "t-defer", 5, "rate limited", "defer-k-2"), (error) => error.code === "invalid_response");
});

test("agentRuntime binds, switches, and validates runtime fields fail-closed", async (t) => {
  const calls = [];
  const validBinding = {
    workspace_id: demoWorkspace.id,
    agent_id: "sample-researcher",
    active_adapter_id: "remote-b",
    allowed_adapters: ["local-a", "remote-b"],
    version: 2,
    updated_by: "owner",
    updated_at: 1_796_200_000,
  };
  let nextReply = validBinding;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body ? JSON.parse(options.body) : undefined]);
    return json(nextReply);
  });

  const got = await Backend.agentRuntime("org-one", demoWorkspace.id, "sample-researcher");
  assert.deepEqual(got, validBinding);
  const switched = await Backend.switchAgentRuntime("org-one", demoWorkspace.id, "sample-researcher", "remote-b", 1, "move to remote", "switch-rt-1");
  assert.equal(switched.active_adapter_id, "remote-b");
  assert.deepEqual(calls[1], [
    `/api/command-center/v1/workspaces/${demoWorkspace.id}/agents/sample-researcher/runtime/switch`,
    "POST",
    "switch-rt-1",
    {adapter_id: "remote-b", version: 1, reason: "move to remote"},
  ]);

  nextReply = {...validBinding, active_adapter_id: "unlisted-c"};
  await assert.rejects(Backend.agentRuntime("org-one", demoWorkspace.id, "sample-researcher"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.switchAgentRuntime("org-one", demoWorkspace.id, "sample-researcher", "remote-b", 0, "bad version", "k"), (error) => error.code === "invalid_response");
});

test("dependency gates validate request payloads and fail-closed on invalid graph conditions", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body ? JSON.parse(options.body) : undefined]);
    if (path.endsWith("/tasks")) {
      return json({...demoSnapshot.graph.tasks[0], id: "fallback", project_id: demoProject.id, state: "blocked", version: 1});
    }
    if (path.endsWith("/graph")) {
      return json({
        ...demoSnapshot.graph,
        dependencies: [{task_id: "fallback", depends_on: "sample-plan", condition: "on_failed_terminal"}],
      });
    }
    if (path.endsWith("/budget")) {return json(demoSnapshot.budget);}
    if (path.endsWith("/agents")) {return json(demoSnapshot.agents);}
    return json([]);
  });

  const created = await Backend.createTaskRecord("org-one", demoProject.id, {
    id: "fallback", title: "Fallback", objective: "Recover", acceptance: "Approved", budget: 10, dependencies: [],
    dependency_gates: [{depends_on: "sample-plan", condition: "on_failed_terminal"}],
  }, "gate-k-1");
  assert.equal(created.state, "blocked");
  assert.deepEqual(calls[0][3].dependency_gates, [{depends_on: "sample-plan", condition: "on_failed_terminal"}]);

  const snap = await Backend.snapshot("org-one", demoProject);
  assert.equal(snap.graph.dependencies[0].condition, "on_failed_terminal");

  await assert.rejects(Backend.createTaskRecord("org-one", demoProject.id, {
    id: "bad-gate", title: "Bad", objective: "Bad", acceptance: "Ok", budget: 10, dependencies: [],
    dependency_gates: [{depends_on: "sample-plan", condition: "on_magic"}],
  }, "gate-k-bad"), (error) => error.code === "invalid_response");

  t.mock.method(globalThis, "fetch", async (path) => {
    if (path.endsWith("/graph")) {
      return json({
        ...demoSnapshot.graph,
        dependencies: [{task_id: "fallback", depends_on: "sample-plan", condition: "on_magic"}],
      });
    }
    if (path.endsWith("/budget")) {return json(demoSnapshot.budget);}
    if (path.endsWith("/agents")) {return json(demoSnapshot.agents);}
    return json([]);
  });
  await assert.rejects(Backend.snapshot("org-one", demoProject), (error) => error.code === "invalid_response");
});

test("countCascadeCancelDependents counts only blocked downstream tasks whose gates become unsatisfiable", () => {
  const sampleTask = demoSnapshot.graph.tasks[0];
  const graph = {
    tasks: [
      {...sampleTask, id: "root", state: "running"},
      {...sampleTask, id: "direct-default", state: "blocked"},
      {...sampleTask, id: "direct-failed", state: "blocked"},
      {...sampleTask, id: "transitive", state: "blocked"},
      {...sampleTask, id: "diamond-shared", state: "blocked"},
      {...sampleTask, id: "safe-cancelled-branch", state: "blocked"},
      {...sampleTask, id: "safe-any-terminal", state: "blocked"},
      {...sampleTask, id: "already-ready", state: "ready"},
    ],
    dependencies: [
      {task_id: "direct-default", depends_on: "root"},
      {task_id: "direct-failed", depends_on: "root", condition: "on_failed_terminal"},
      {task_id: "transitive", depends_on: "direct-default", condition: "on_completed"},
      {task_id: "diamond-shared", depends_on: "direct-default", condition: "on_completed"},
      {task_id: "diamond-shared", depends_on: "direct-failed", condition: "on_completed"},
      {task_id: "safe-cancelled-branch", depends_on: "root", condition: "on_cancelled"},
      {task_id: "safe-any-terminal", depends_on: "root", condition: "on_any_terminal"},
      {task_id: "already-ready", depends_on: "root", condition: "on_completed"},
    ],
  };
  assert.equal(countCascadeCancelDependents("root", graph), 4);
  assert.equal(countCascadeCancelDependents("safe-cancelled-branch", graph), 0);
  assert.equal(countCascadeCancelDependents("unknown", graph), 0);
});

test("agent roles CRUD, bindings, and max_rounds validation work fail-closed", async (t) => {
  const sampleRole = {
    workspace_id: "default",
    id: "coder",
    name: "Software Coder",
    objective: "Implement scoped changes",
    tools_allowlist: ["git", "go"],
    max_budget: 50,
    io_contract: {required_input_terms: ["spec"], required_output_terms: ["verified"]},
    active: true,
    version: 1,
    created_at: 1000,
    updated_at: 1000,
  };
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push({path, method: init?.method || "GET", body: init?.body ? JSON.parse(init.body) : undefined});
    if (path.endsWith("/roles") && (!init?.method || init.method === "GET")) {
      return json([sampleRole]);
    }
    if (path.endsWith("/roles") && init?.method === "POST") {
      return json(sampleRole);
    }
    if (path.endsWith("/roles/coder") && init?.method === "POST") {
      return json({...sampleRole, active: false, version: 2});
    }
    if (path.endsWith("/agents/agent-1/role") && init?.method === "POST") {
      return json({workspace_id: "default", agent_id: "agent-1", role_id: "coder", role: sampleRole, version: 1, bound_at: 1001});
    }
    if (path.endsWith("/agents/agent-1/role/unbind") && init?.method === "POST") {
      return json({workspace_id: "default", agent_id: "agent-1", version: 2, bound_at: 1002});
    }
    if (path.endsWith("/tasks") && init?.method === "POST") {
      return json({...demoSnapshot.graph.tasks[0], id: "bounded-task", project_id: demoProject.id, state: "ready", max_rounds: 5});
    }
    return json({});
  });

  const list = await Backend.roles("org-one", "default");
  assert.equal(list.length, 1);
  assert.equal(list[0].id, "coder");

  const created = await Backend.createRole("org-one", "default", {
    id: "coder", name: "Software Coder", objective: "Implement scoped changes",
    tools_allowlist: ["git", "go"], max_budget: 50, io_contract: {required_input_terms: ["spec"], required_output_terms: ["verified"]},
  }, "key-create-role");
  assert.equal(created.version, 1);

  const updated = await Backend.updateRole("org-one", "default", "coder", {
    name: "Software Coder", objective: "Implement scoped changes", active: false, version: 1,
  }, "key-update-role");
  assert.equal(updated.active, false);

  const bound = await Backend.bindAgentRole("org-one", "default", "agent-1", "coder", 0, "assign coder", "key-bind-role");
  assert.equal(bound.role_id, "coder");

  const unbound = await Backend.unbindAgentRole("org-one", "default", "agent-1", 1, "clear", "key-unbind-role");
  assert.equal(unbound.version, 2);

  const task = await Backend.createTaskRecord("org-one", demoProject.id, {
    id: "bounded-task", title: "Bounded", objective: "Obj", acceptance: "Acc", budget: 5, dependencies: [], max_rounds: 5,
  }, "key-task-rounds");
  assert.equal(task.max_rounds, 5);
  assert.equal(calls.at(-1).body.max_rounds, 5);

  await assert.rejects(
    Backend.createRole("org-one", "default", {id: "bad", name: "", objective: "Obj"}, "key-bad-role"),
    (error) => error.code === "invalid_response",
  );
  await assert.rejects(
    Backend.createTaskRecord("org-one", demoProject.id, {
      id: "bad-rounds", title: "Bad", objective: "Obj", acceptance: "Acc", budget: 5, dependencies: [], max_rounds: 101,
    }, "key-bad-rounds"),
    (error) => error.code === "invalid_response",
  );
});

test("read-only diagnostics and capability endpoints fail closed on authority, side effects, and leaked context", async (t) => {
  const capReport = {
    schema_version: 30,
    statistics_version: "openagent.capability-stats/v1",
    project_id: demoProject.id,
    workspace_id: demoWorkspace.id,
    generated_at: 1000,
    min_recommended_samples: 5,
    untrusted_claims_excluded: true,
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    summary: {
      total_tasks: 2,
      sampled_terminal_tasks: 1,
      unattributed_terminal_tasks: 0,
      completed_tasks: 1,
      failed_terminal_tasks: 0,
      cancelled_tasks: 0,
      in_flight_or_waiting_tasks: 1,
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
      total_budget_used: 3,
      task_completion_rate: 1,
      objective_verified_rate: 1,
      insufficient_sample: true,
    },
    agents: [],
    advisories: [{code: "insufficient_sample", severity: "info", subject_id: demoProject.id, message: "Only 1 terminal task(s) recorded", requires_human_approval: true}],
  };
  const recoveryPoint = {
    schema_version: "openagent.recovery-evidence/v1",
    project_id: demoProject.id,
    task_id: "task-one",
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    task_state: "completed",
    task_version: 4,
    artifact_version: 1,
    artifact_hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    verified: true,
    control_held: false,
    quota_deferred: false,
    audit_refs: ["evt-1"],
  };
  const recoveryCompare = {
    schema: "openagent.recovery-evidence/v1",
    passed: true,
    comparable: true,
    objective_ready: true,
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    findings: [],
  };
  const evReport = {
    passed: true,
    claims_consistent: true,
    objective_ready: true,
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    expected_source: {artifact_version: 1, artifact_hash: recoveryPoint.artifact_hash},
    covered_acceptance: ["acc-1"],
    uncovered_acceptance: [],
    findings: [],
  };
  const conflictReport = {
    clean: true,
    side_effects: false,
    authority: "diagnostic_only_non_authoritative",
    overlapping_paths: [],
    findings: [],
  };

  let tamper = "";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    assert.equal(options.headers["Idempotency-Key"], undefined);
    if (path.endsWith("/capability-stats")) {
      if (tamper === "cap-side-effects") {return json({...capReport, side_effects: true});}
      if (tamper === "cap-authority") {return json({...capReport, authority: "authoritative"});}
      if (tamper === "cap-claims") {return json({...capReport, untrusted_claims_excluded: false});}
      return json(capReport);
    }
    if (path.endsWith("/recovery-evidence")) {
      if (tamper === "rec-leak") {return json({...recoveryPoint, context_text: "secret"});}
      if (tamper === "rec-empty") {return json({...recoveryPoint, task_state: "ready", artifact_version: 0, artifact_hash: undefined, verified: false, audit_refs: []});}
      return json(recoveryPoint);
    }
    if (path.endsWith("/recovery-evidence/compare")) {
      if (tamper === "compare-authority") {return json({...recoveryCompare, authority: "admin"});}
      return json(recoveryCompare);
    }
    if (path.endsWith("/diagnostics/evidence")) {
      if (tamper === "ev-side-effects") {return json({...evReport, side_effects: true});}
      return json(evReport);
    }
    if (path.endsWith("/diagnostics/conflicts")) {
      if (tamper === "conf-side-effects") {return json({...conflictReport, side_effects: true});}
      return json(conflictReport);
    }
    return json({});
  });

  const gotCap = await Backend.capabilityStats("org-one", demoProject.id);
  assert.equal(gotCap.side_effects, false);
  assert.equal(gotCap.authority, "diagnostic_only_non_authoritative");
  const gotPoint = await Backend.taskRecoveryEvidence("org-one", demoProject.id, "task-one");
  assert.equal(gotPoint.task_id, "task-one");
  assert.equal((await Backend.compareTaskRecoveryEvidence("org-one", demoProject.id, "task-one", {before: gotPoint})).passed, true);
  assert.equal((await Backend.diagnoseTaskEvidence("org-one", demoProject.id, "task-one", {acceptance_items: [], worker_report: null})).passed, true);
  assert.equal((await Backend.diagnoseProjectConflicts("org-one", demoProject.id, {snapshots: []})).clean, true);

  tamper = "rec-empty";
  assert.equal((await Backend.taskRecoveryEvidence("org-one", demoProject.id, "task-one")).artifact_version, 0);

  for (const mode of ["cap-side-effects", "cap-authority", "cap-claims"]) {
    tamper = mode;
    await assert.rejects(Backend.capabilityStats("org-one", demoProject.id), (error) => error.code === "invalid_response");
  }
  tamper = "rec-leak";
  await assert.rejects(Backend.taskRecoveryEvidence("org-one", demoProject.id, "task-one"), (error) => error.code === "invalid_response");
  tamper = "compare-authority";
  await assert.rejects(Backend.compareTaskRecoveryEvidence("org-one", demoProject.id, "task-one", {before: gotPoint}), (error) => error.code === "invalid_response");
  tamper = "ev-side-effects";
  await assert.rejects(Backend.diagnoseTaskEvidence("org-one", demoProject.id, "task-one", {acceptance_items: [], worker_report: null}), (error) => error.code === "invalid_response");
  tamper = "conf-side-effects";
  await assert.rejects(Backend.diagnoseProjectConflicts("org-one", demoProject.id, {snapshots: []}), (error) => error.code === "invalid_response");
});

test("role template export cursor advances one independently importable page", async (t) => {
  const seen = [];
  t.mock.method(globalThis, "fetch", async (path) => {
    seen.push(path);
    const next = path.endsWith("?after=role-a");
    return json({schema: "openagent.role-templates/v1", workspace_id: demoWorkspace.id, side_effects: false,
      roles: [{id: next ? "role-b" : "role-a", name: "Fixture role", objective: "Fixture objective"}],
      has_more: !next, ...(next ? {} : {next_after: "role-a"})});
  });
  const first = await Backend.exportRoleTemplates("org-one", demoWorkspace.id);
  assert.equal(first.has_more, true);
  const second = await Backend.exportRoleTemplates("org-one", demoWorkspace.id, undefined, first.next_after);
  assert.deepEqual(second.roles.map((role) => role.id), ["role-b"]);
  assert.equal(second.has_more, false);
  assert.equal(seen.length, 2);
  assert.ok(seen[1].endsWith("?after=role-a"));
});

test("role template export and import validate schema, workspace scope, idempotency, and side_effects fail-closed", async (t) => {
  const sampleRoleSpec = {
    id: "auditor",
    name: "Auditor",
    objective: "Verify build artifacts",
    tools_allowlist: ["go"],
    max_budget: 20,
    io_contract: {required_input_terms: ["artifact"], required_output_terms: ["verdict"]},
  };
  const bundle = {
    schema: "openagent.role-templates/v1",
    workspace_id: "default",
    exported_at: 1000,
    side_effects: false,
    roles: [sampleRoleSpec],
  };
  let tamper = "";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    if (path.endsWith("/role-templates")) {
      assert.equal(options.method, "GET");
      if (tamper === "exp-side-effects") {return json({...bundle, side_effects: true});}
      if (tamper === "exp-schema") {return json({...bundle, schema: "bad"});}
      return json(bundle);
    }
    if (path.endsWith("/role-templates/import")) {
      assert.equal(options.method, "POST");
      assert.equal(options.headers["Idempotency-Key"], "key-rt-import");
      if (tamper === "imp-count") {
        return json({schema: "openagent.role-templates/v1", workspace_id: "target", imported_count: 2, roles: []});
      }
      return json({
        schema: "openagent.role-templates/v1",
        workspace_id: "target",
        imported_count: 1,
        roles: [{...sampleRoleSpec, workspace_id: "target", active: true, version: 1, created_at: 1001, updated_at: 1001}],
      });
    }
    return json({});
  });

  const exported = await Backend.exportRoleTemplates("org-one", "default");
  assert.equal(exported.schema, "openagent.role-templates/v1");
  assert.equal(exported.roles.length, 1);

  const imported = await Backend.importRoleTemplates("org-one", "target", exported, "key-rt-import");
  assert.equal(imported.imported_count, 1);
  assert.equal(imported.roles[0].id, "auditor");

  tamper = "exp-side-effects";
  await assert.rejects(Backend.exportRoleTemplates("org-one", "default"), (error) => error.code === "invalid_response");
  tamper = "exp-schema";
  await assert.rejects(Backend.exportRoleTemplates("org-one", "default"), (error) => error.code === "invalid_response");
  tamper = "imp-count";
  await assert.rejects(Backend.importRoleTemplates("org-one", "target", exported, "key-rt-import"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.importRoleTemplates("org-one", "target", {...bundle, roles: []}, "key-rt-import"), (error) => error.code === "invalid_response");
});

test("updateTaskDependencies validates version, gates, idempotency key, and response envelope", async (t) => {
  await assert.rejects(Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 0, [], "key-1"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 1, [{depends_on: "task-a", condition: "invalid_gate"}], "key-1"), (error) => error.code === "invalid_response");
  await assert.rejects(Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 1, [{depends_on: "task-a", condition: "on_completed"}], ""), (error) => error.code === "invalid_response");

  let mode = "ok";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(path, "/api/command-center/v1/projects/proj-a/tasks/task-b/dependencies");
    assert.equal(options.method, "POST");
    assert.equal(options.headers["Idempotency-Key"], "key-deps-1");
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    const body = JSON.parse(options.body);
    assert.deepEqual(body, {version: 2, dependency_gates: [{depends_on: "task-a", condition: "on_any_terminal"}]});
    if (mode === "bad-version") {return json({id: "task-b", project_id: "proj-a", state: "blocked", version: 2});}
    if (mode === "bad-state") {return json({id: "task-b", project_id: "proj-a", state: "completed", version: 3});}
    return json({id: "task-b", project_id: "proj-a", state: "blocked", version: 3});
  });

  const updated = await Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 2, [{depends_on: "task-a", condition: "on_any_terminal"}], "key-deps-1");
  assert.equal(updated.state, "blocked");
  assert.equal(updated.version, 3);

  mode = "bad-version";
  await assert.rejects(Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 2, [{depends_on: "task-a", condition: "on_any_terminal"}], "key-deps-1"), (error) => error.code === "invalid_response");
  mode = "bad-state";
  await assert.rejects(Backend.updateTaskDependencies("org-one", "proj-a", "task-b", 2, [{depends_on: "task-a", condition: "on_any_terminal"}], "key-deps-1"), (error) => error.code === "invalid_response");
});

test("tenantPolicies, upsertTenantPolicy, orgProposals, createOrgProposal, and decideOrgProposal validate scope, version, and response contracts", async (t) => {
  const samplePolicy = {
    tenant_id: "org-one", id: "pol-1", workspace_id: "default",
    action: "task.create", effect: "allow", max_budget_cents: 100, max_rate_per_minute: 10,
    allowed_adapter_kinds: ["local"], priority: 100, active: true, version: 1, updated_at: 1000,
  };
  const sampleProposal = {
    tenant_id: "org-one", workspace_id: "default", id: "prop-1", kind: "tenant_policy",
    project_id: "demo", advisory_code: "high_rework_rate", statistics_version: "openagent.capability-stats/v1",
    target_id: "pol-1", summary: "Cap budget at 100", policy: samplePolicy, evidence_refs: ["stats:demo"],
    status: "pending", version: 1, proposed_by: "owner", created_at: 1000,
  };
  let mode = "ok";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    if (path.endsWith("/workspaces/default/policies") && options.method === "GET") {
      return json(mode === "bad-list" ? null : [samplePolicy]);
    }
    if (path.endsWith("/workspaces/default/policies") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-pol-1");
      return json(mode === "bad-pol" ? {...samplePolicy, id: "other"} : samplePolicy);
    }
    if (path.endsWith("/workspaces/default/proposals") && options.method === "GET") {
      return json([sampleProposal]);
    }
    if (path.endsWith("/workspaces/default/proposals") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-prop-1");
      return json(sampleProposal);
    }
    if (path.endsWith("/workspaces/default/proposals/prop-1/decide") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-dec-1");
      return json(mode === "bad-decide" ? {...sampleProposal, status: "pending", version: 1} : {...sampleProposal, status: "approved", version: 2, decided_by: "owner", decided_at: 1005});
    }
    return json({});
  });

  const policies = await Backend.tenantPolicies("org-one", "default");
  assert.equal(policies.length, 1);
  const upserted = await Backend.upsertTenantPolicy("org-one", "default", {
    id: "pol-1", workspace_id: "default", action: "task.create", effect: "allow", max_budget_cents: 100,
  }, "key-pol-1");
  assert.equal(upserted.version, 1);
  const proposals = await Backend.orgProposals("org-one", "default");
  assert.equal(proposals[0].status, "pending");
  const created = await Backend.createOrgProposal("org-one", "default", {
    id: "prop-1", kind: "tenant_policy", project_id: "demo", advisory_code: "high_rework_rate",
    statistics_version: "openagent.capability-stats/v1", target_id: "pol-1", summary: "Cap budget at 100",
    policy: {id: "pol-1", workspace_id: "default", action: "task.create", effect: "allow", max_budget_cents: 100},
  }, "key-prop-1");
  assert.equal(created.id, "prop-1");
  const decided = await Backend.decideOrgProposal("org-one", "default", "prop-1", 1, true, "owner approved", "key-dec-1");
  assert.equal(decided.status, "approved");

  mode = "bad-list";
  await assert.rejects(Backend.tenantPolicies("org-one", "default"), (error) => error.code === "invalid_response");
  mode = "bad-pol";
  await assert.rejects(Backend.upsertTenantPolicy("org-one", "default", {
    id: "pol-1", workspace_id: "default", action: "task.create", effect: "allow",
  }, "key-pol-1"), (error) => error.code === "invalid_response");
  mode = "bad-decide";
  await assert.rejects(Backend.decideOrgProposal("org-one", "default", "prop-1", 1, true, "owner approved", "key-dec-1"), (error) => error.code === "invalid_response");
});

test("tenant policy reads normalize omitted zero values and updates preserve explicit inactive state and version", async (t) => {
  const policy = {
    tenant_id: "org-one", id: "workspace-policy", workspace_id: "default",
    action: "artifact.publish", effect: "deny", priority: 100, active: false, version: 2, updated_at: 1000,
  };
  const {workspace_id: _scope, ...tenantPolicy} = {...policy, id: "tenant-policy", action: "*"};
  let response = [policy, tenantPolicy];
  t.mock.method(globalThis, "fetch", async (_path, options) => {
    if (options.method === "POST") {
      assert.deepEqual(JSON.parse(options.body), {
        id: policy.id, action: policy.action, effect: policy.effect, active: false, version: 1, workspace_id: "default",
      });
      return json(policy);
    }
    return json(response);
  });

  const policies = await Backend.tenantPolicies("org-one", "default");
  assert.deepEqual(policies.map(({id, workspace_id, max_budget_cents, max_rate_per_minute}) => ({
    id, workspace_id, max_budget_cents, max_rate_per_minute,
  })), [
    {id: policy.id, workspace_id: "default", max_budget_cents: 0, max_rate_per_minute: 0},
    {id: tenantPolicy.id, workspace_id: "", max_budget_cents: 0, max_rate_per_minute: 0},
  ]);
  const updated = await Backend.upsertTenantPolicy("org-one", "default", {
    id: policy.id, action: policy.action, effect: policy.effect, active: false, version: 1,
  }, "key-disable");
  assert.equal(updated.active, false);
  assert.equal(updated.version, 2);
  assert.equal(updated.max_rate_per_minute, 0);

  for (const invalid of [
    {...policy, max_budget_cents: null}, {...policy, max_rate_per_minute: -1},
    {...policy, workspace_id: null}, {...policy, workspace_id: "other"},
  ]) {
    response = [invalid];
    await assert.rejects(Backend.tenantPolicies("org-one", "default"), (error) => error.code === "invalid_response");
  }
});

test("organization proposal reads require actual policy or role changes before Web approval", async (t) => {
  const proposal = {
    tenant_id: "org-one", workspace_id: "default", id: "prop-preview", kind: "tenant_policy",
    project_id: "demo", advisory_code: "high_rework_rate", statistics_version: "openagent.capability-stats/v1",
    target_id: "scope-target", summary: "Review the proposed change", evidence_refs: ["stats:demo"],
    status: "pending", version: 1, proposed_by: "operator", created_at: 1000,
  };
  const policy = {id: proposal.target_id, workspace_id: "default", action: "artifact.publish", effect: "deny", active: false, version: 2};
  const role = {name: "Auditor", objective: "Review evidence", max_budget: 50, tools_allowlist: ["git"], active: false, version: 3};
  let response = {...proposal, policy};
  t.mock.method(globalThis, "fetch", async () => json([response]));

  assert.deepEqual((await Backend.orgProposals("org-one", "default"))[0].policy, policy);
  response = {...proposal, kind: "role_update", role_update: role};
  assert.deepEqual((await Backend.orgProposals("org-one", "default"))[0].role_update, role);

  for (const invalid of [proposal, {...proposal, policy: {...policy, workspace_id: "other"}},
    {...proposal, policy: {...policy, max_rate_per_minute: "5"}},
    {...proposal, kind: "role_update", role_update: {...role, tools_allowlist: null}},
  ]) {
    response = invalid;
    await assert.rejects(Backend.orgProposals("org-one", "default"), (error) => error.code === "invalid_response");
  }
});

test("handoffExecution and harnessHandoffs enforce objective checkpoint contract and idempotency", async (t) => {
  const sampleTask = {
    project_id: "demo", id: "task-1", title: "Task", objective: "Obj", acceptance: "Acc",
    state: "ready", version: 4, budget: 100, usage: 0, attempt_no: 1, max_attempts: 3, max_rounds: 10,
    assigned_claimant: "mock-2",
  };
  const sampleCheckpoint = {
    schema_version: "openagent.recovery-evidence/v1",
    project_id: "demo", task_id: "task-1",
    authority: "diagnostic_only_non_authoritative",
    task_state: "running", task_version: 3, artifact_version: 0,
    verified: false, control_held: false, quota_deferred: false, audit_refs: ["ev-1"],
  };
  const sampleRecord = {
    tenant_id: "org-one", project_id: "demo", task_id: "task-1", id: "hoff-1",
    from_actor: "mock-1", from_adapter_id: "adapter-a", to_actor: "mock-2", to_adapter_id: "adapter-b",
    prior_state: "running", reason: "Cross-harness migration", control_lease_cleared: false,
    checkpoint: sampleCheckpoint, task: sampleTask, task_version: 4, created_by: "owner", created_at: 1005,
  };
  let mode = "ok";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    if (path.endsWith("/projects/demo/tasks/task-1/harness-handoff") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-hoff-1");
      if (mode === "busy") {
        return json({error: "execution_busy", hint: "Wait for confirmed termination"}, 409);
      }
      if (mode === "bad-leak") {
        return json({...sampleRecord, checkpoint: {...sampleCheckpoint, context_text: "leaked prompt"}});
      }
      if (mode === "bad-state") {
        return json({...sampleRecord, task: {...sampleTask, state: "completed"}});
      }
      return json(sampleRecord);
    }
    if (path.endsWith("/projects/demo/tasks/task-1/harness-handoffs") && options.method === "GET") {
      return json(mode === "bad-list" ? null : [sampleRecord]);
    }
    return json({});
  });

  const rec = await Backend.handoffExecution("org-one", "demo", "task-1", {
    version: 3, target_actor: "mock-2", target_adapter_id: "adapter-b", reason: "Cross-harness migration",
  }, "key-hoff-1");
  assert.equal(rec.to_adapter_id, "adapter-b");
  assert.equal(rec.task.state, "ready");
  mode = "busy";
  await assert.rejects(Backend.handoffExecution("org-one", "demo", "task-1", {
    version: 3, target_actor: "mock-2", target_adapter_id: "adapter-b", reason: "Cross-harness migration",
  }, "key-hoff-1"), (error) => error.status === 409 && error.code === "execution_busy");
  mode = "ok";

  const list = await Backend.harnessHandoffs("org-one", "demo", "task-1");
  assert.equal(list.length, 1);

  mode = "bad-leak";
  await assert.rejects(Backend.handoffExecution("org-one", "demo", "task-1", {
    version: 3, target_actor: "mock-2", target_adapter_id: "adapter-b", reason: "Cross-harness migration",
  }, "key-hoff-1"), (error) => error.code === "invalid_response");

  mode = "bad-state";
  await assert.rejects(Backend.handoffExecution("org-one", "demo", "task-1", {
    version: 3, target_actor: "mock-2", target_adapter_id: "adapter-b", reason: "Cross-harness migration",
  }, "key-hoff-1"), (error) => error.code === "invalid_response");

  mode = "bad-list";
  await assert.rejects(Backend.harnessHandoffs("org-one", "demo", "task-1"), (error) => error.code === "invalid_response");
});

test("ideWorkspace validates read-only side_effects, project scope, and fail-closed invariants", async (t) => {
  const sampleView = {
    protocol_version: "1.0",
    workspace_id: "default",
    project: {...demoProject, id: "demo"},
    task_id: "outline",
    graph: demoSnapshot.graph,
    scoped_artifacts: [
      {task_id: "outline", version: 1, hash: "a".repeat(64), size: 27, content_type: "application/octet-stream"},
    ],
    transcripts: demoMessages,
    adapters: [],
    executions: [{id: "ex-1", task_id: "outline", adapter_id: "local", state: "cancelled", termination_unconfirmed: true, created_at: 10}],
    harness_handoffs: [],
    side_effects: false,
  };
  let mode = "ok";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    assert.equal(options.method, "GET");
    if (path.includes("/projects/demo/ide-workspace")) {
      if (mode === "side-effects") {
        return json({...sampleView, side_effects: true});
      }
      if (mode === "wrong-project") {
        return json({...sampleView, project: {...demoProject, id: "foreign"}});
      }
      if (mode === "bad-termination-flag") {
        return json({...sampleView, executions: [{id: "ex-1", task_id: "outline", adapter_id: "local", state: "cancelled", termination_unconfirmed: "true", created_at: 10}]});
      }
      return json(sampleView);
    }
    return json({});
  });

  const view = await Backend.ideWorkspace("org-one", "demo", "outline");
  assert.equal(view.side_effects, false);
  assert.equal(view.scoped_artifacts.length, 1);
  assert.equal(view.executions[0].termination_unconfirmed, true);

  mode = "side-effects";
  await assert.rejects(Backend.ideWorkspace("org-one", "demo", "outline"), (error) => error.code === "invalid_response");

  mode = "wrong-project";
  await assert.rejects(Backend.ideWorkspace("org-one", "demo", "outline"), (error) => error.code === "invalid_response");

  mode = "bad-termination-flag";
  await assert.rejects(Backend.ideWorkspace("org-one", "demo", "outline"), (error) => error.code === "invalid_response");
});

test("teamMatrix, createTeam, updateTeam, and setTeamAssignment enforce non-authoritative authority, scope, and versioning", async (t) => {
  const sampleTeam = {
    tenant_id: "org-one", workspace_id: "default", id: "alpha", name: "Alpha",
    description: "Planning group", active: true, version: 1, created_by: "owner", created_at: 1000, updated_at: 1000,
  };
  const sampleAssignment = {
    tenant_id: "org-one", workspace_id: "default", team_id: "alpha", project_id: "demo",
    agent_id: "mock-1", role_id: "coder", active: true, version: 1, updated_by: "owner",
    updated_at: 1001, available_for_planning: true,
  };
  const sampleMatrix = {
    workspace_id: "default",
    authority: "human_planning_non_authoritative",
    side_effects: false,
    teams: [sampleTeam],
    assignments: [sampleAssignment],
  };
  let mode = "ok";
  t.mock.method(globalThis, "fetch", async (path, options) => {
    assert.equal(options.headers["X-Command-Center-Organization"], "org-one");
    if (path.endsWith("/workspaces/default/team-matrix") && options.method === "GET") {
      if (mode === "bad-authority") {return json({...sampleMatrix, authority: "authoritative"});}
      if (mode === "side-effects") {return json({...sampleMatrix, side_effects: true});}
      return json(sampleMatrix);
    }
    if (path.endsWith("/workspaces/default/teams") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-team-1");
      return json(mode === "bad-team" ? {...sampleTeam, id: "other"} : sampleTeam);
    }
    if (path.endsWith("/workspaces/default/teams/alpha") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-team-2");
      return json({...sampleTeam, version: 2, name: "Alpha revised", active: false});
    }
    if (path.endsWith("/workspaces/default/teams/alpha/assignments") && options.method === "POST") {
      assert.equal(options.headers["Idempotency-Key"], "key-cell-1");
      return json(sampleAssignment);
    }
    return json({});
  });

  const matrix = await Backend.teamMatrix("org-one", "default");
  assert.equal(matrix.authority, "human_planning_non_authoritative");
  assert.equal(matrix.side_effects, false);
  assert.equal(matrix.assignments.length, 1);

  const created = await Backend.createTeam("org-one", "default", {id: "alpha", name: "Alpha"}, "key-team-1");
  assert.equal(created.id, "alpha");

  const updated = await Backend.updateTeam("org-one", "default", "alpha", {version: 1, name: "Alpha revised", active: false}, "key-team-2");
  assert.equal(updated.version, 2);
  assert.equal(updated.active, false);

  const cell = await Backend.setTeamAssignment("org-one", "default", "alpha", {
    project_id: "demo", agent_id: "mock-1", role_id: "coder", version: 0, active: true,
  }, "key-cell-1");
  assert.equal(cell.available_for_planning, true);

  mode = "bad-authority";
  await assert.rejects(Backend.teamMatrix("org-one", "default"), (error) => error.code === "invalid_response");

  mode = "side-effects";
  await assert.rejects(Backend.teamMatrix("org-one", "default"), (error) => error.code === "invalid_response");

  mode = "bad-team";
  await assert.rejects(Backend.createTeam("org-one", "default", {id: "alpha", name: "Alpha"}, "key-team-1"), (error) => error.code === "invalid_response");
});

test("increaseTaskBudget validates the increment and binds the response to the requested task version", async (t) => {
  const calls = [];
  const task = {...demoSnapshot.graph.tasks[0], id: "low", project_id: demoProject.id, state: "rejected", version: 4, usage: 10, budget: 10};
  let reply = {...task, version: 5, budget: 13};
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], JSON.parse(options.body)]);
    return json(reply);
  });
  const increase = (delta) => Backend.increaseTaskBudget("org-one", demoProject.id, task, delta, "extra-key");
  for (const delta of [0, -1, 1.5, NaN, Number.MAX_SAFE_INTEGER]) {
    await assert.rejects(increase(delta));
  }
  assert.equal((await increase(3)).budget, 13);
  assert.deepEqual(calls, [[`/api/command-center/v1/projects/${demoProject.id}/tasks/low/increase-budget`, "POST", "extra-key", {version: 4, delta: 3}]]);
  for (const patch of [{state: "ready"}, {project_id: "wrong"}, {id: "other"}, {version: 4}, {budget: 14}, {usage: 0}]) {
    reply = {...task, version: 5, budget: 13, ...patch};
    await assert.rejects(increase(3), (err) => err.code === "invalid_response");
  }
});

test("objections and context notes bind task scope, decision version, and redacted content", async (t) => {
  const calls = [];
  const project = demoProject.id;
  const task = {...demoSnapshot.graph.tasks[0], id: "obj-task", project_id: project};
  const messageId = "obj-msg-1";
  const objection = {project_id: project, task_id: task.id, message_id: messageId, message_sequence: 4, decision_kind: "review_reject", decision_version: 3, reason: "evidence contradicts", evidence_refs: ["artifact:1"], raised_by: "mock-1", raised_by_kind: "mock_harness", created_at: 100, status: "pending", disposition_version: 0};
  const disposed = {...objection, status: "accepted", disposition_version: 1, decided_by: "operator", decision_reason: "confirmed", decided_at: 101};
  const note = {project_id: project, task_id: task.id, id: "note-1", message_id: "msg-1", message_version: 2, content: "use staging", promoted_by: "operator", created_at: 102};
  let reply;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body ? JSON.parse(options.body) : undefined]);
    if (path.includes(`/tasks/${task.id}/objections?`)) {return json([objection]);}
    if (path.includes(`/objections/${messageId}/disposition`)) {return json(reply === undefined ? disposed : reply);}
    if (path.endsWith(`/tasks/${task.id}/context-notes`) && options.method === "GET") {return json(reply === undefined ? [note] : reply);}
    if (path.endsWith(`/tasks/${task.id}/context-notes`)) {return json(reply === undefined ? note : reply);}
    return json(reply);
  });
  const listed = await Backend.listObjections("org", project, task.id);
  assert.equal(listed.length, 1);
  assert.equal(listed[0].status, "pending");
  const decided = await Backend.disposeObjection("org", project, task.id, messageId, 0, "accepted", "confirmed", "disp-key");
  assert.equal(decided.status, "accepted");
  const notes = await Backend.listContextNotes("org", project, task.id);
  assert.equal(notes[0].content, "use staging");
  const promoted = await Backend.promoteContextNote("org", project, task.id, "msg-1", 2, "ctx-key");
  assert.equal(promoted.message_version, 2);
  assert.deepEqual(calls.map((call) => [call[0], call[1], call[2]]), [
    [`/api/command-center/v1/projects/${project}/tasks/${task.id}/objections?after=0&limit=100`, "GET", undefined],
    [`/api/command-center/v1/projects/${project}/tasks/${task.id}/objections/${messageId}/disposition`, "POST", "disp-key"],
    [`/api/command-center/v1/projects/${project}/tasks/${task.id}/context-notes`, "GET", undefined],
    [`/api/command-center/v1/projects/${project}/tasks/${task.id}/context-notes`, "POST", "ctx-key"],
  ]);
  assert.deepEqual(calls[1][3], {version: 0, status: "accepted", reason: "confirmed"});
  assert.deepEqual(calls[3][3], {message_id: "msg-1", message_version: 2});
  await assert.rejects(Backend.disposeObjection("org", project, task.id, messageId, 0, "ignored", "reason", "k"));
  await assert.rejects(Backend.promoteContextNote("org", project, task.id, "msg-1", 0, "k"));
  reply = {...disposed, disposition_version: 2};
  await assert.rejects(Backend.disposeObjection("org", project, task.id, messageId, 0, "accepted", "confirmed", "disp-key-2"), (err) => err.code === "invalid_response");
  reply = {...note, task_id: "other"};
  await assert.rejects(Backend.promoteContextNote("org", project, task.id, "msg-1", 2, "ctx-key-2"), (err) => err.code === "invalid_response");
});

test("redacted objections clear the decision binding but still validate and dispose", async (t) => {
  const project = demoProject.id;
  const task = {...demoSnapshot.graph.tasks[0], id: "obj-redacted-task", project_id: project};
  const redacted = {project_id: project, task_id: task.id, message_id: "obj-msg-r", message_sequence: 2, decision_kind: "", decision_version: 0, evidence_refs: [], raised_by: "mock-1", raised_by_kind: "mock_harness", created_at: 100, status: "pending", disposition_version: 0, redacted: true};
  const live = {project_id: project, task_id: task.id, message_id: "obj-msg-live", message_sequence: 3, decision_kind: "review_reject", decision_version: 1, reason: "evidence contradicts", evidence_refs: ["artifact:1"], raised_by: "mock-1", raised_by_kind: "mock_harness", created_at: 101, status: "pending", disposition_version: 0};
  let reply = [redacted, live];
  t.mock.method(globalThis, "fetch", async () => json(reply));
  const listed = await Backend.listObjections("org", project, task.id);
  assert.equal(listed.length, 2);
  assert.equal(listed[0].redacted, true);
  assert.equal(listed[0].decision_kind, "");
  assert.equal(listed[0].decision_version, 0);
  assert.equal(listed[1].decision_kind, "review_reject");
  // A live objection still has to bind a known decision kind and version.
  reply = [{...live, decision_kind: ""}];
  await assert.rejects(Backend.listObjections("org", project, task.id), (err) => err.code === "invalid_response");
  reply = [{...live, decision_version: 0}];
  await assert.rejects(Backend.listObjections("org", project, task.id), (err) => err.code === "invalid_response");
  // Disposing a redacted pending objection returns the redacted envelope.
  reply = {...redacted, status: "accepted", disposition_version: 1, decided_by: "operator", decision_reason: "confirmed", decided_at: 102};
  const disposed = await Backend.disposeObjection("org", project, task.id, "obj-msg-r", 0, "accepted", "confirmed", "disp-redacted");
  assert.equal(disposed.status, "accepted");
  assert.equal(disposed.decision_kind, "");
});

test("knowledge entries enforce draft, publication, deprecation, revocation, and version contracts", async (t) => {
  const calls = [];
  const workspace = "default";
  const entry = {workspace_id: workspace, id: "kb-1", kind: "role_playbook", project_id: "demo", title: "Playbook", content: "Use staging", evidence_refs: ["task:1"], status: "draft", version: 1, proposed_by: "mock-1", proposed_by_kind: "mock_harness", proposed_at: 10, updated_at: 10};
  const published = {...entry, status: "published", version: 2, published_version: 2, decided_by: "reviewer", decision_reason: "verified", decided_at: 11};
  const deprecated = {...published, status: "deprecated", version: 3};
  const revoked = {...deprecated, status: "revoked", version: 4, title: "", content: "", evidence_refs: []};
  let reply = entry;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body ? JSON.parse(options.body) : undefined]);
    return json(reply);
  });
  const submitted = await Backend.submitKnowledgeDraft("org", "demo", {id: "kb-1", kind: "role_playbook", title: "Playbook", content: "Use staging", evidence_refs: ["task:1"]}, "kb-draft");
  assert.equal(submitted.status, "draft");
  reply = published;
  assert.equal((await Backend.decideKnowledgeEntry("org", workspace, "kb-1", 1, true, "verified", "kb-approve")).status, "published");
  reply = deprecated;
  assert.equal((await Backend.deprecateKnowledgeEntry("org", workspace, "kb-1", 2, "superseded", "kb-deprecate")).status, "deprecated");
  reply = revoked;
  assert.equal((await Backend.revokeKnowledgeEntry("org", workspace, "kb-1", 3, "privacy", "kb-revoke")).content, "");
  reply = [{workspace_id: workspace, entry_id: "kb-1", version: 2, kind: "role_playbook", title: "Playbook", content: "Use staging", evidence_refs: ["task:1"], published_by: "reviewer", published_at: 11}];
  assert.equal((await Backend.knowledgeEntryVersions("org", workspace, "kb-1"))[0].version, 2);
  reply = [revoked];
  assert.equal((await Backend.listKnowledge("org", workspace)).length, 1);
  assert.deepEqual(calls.map((call) => [call[0], call[1], call[2]]), [
    ["/api/command-center/v1/projects/demo/knowledge", "POST", "kb-draft"],
    [`/api/command-center/v1/workspaces/${workspace}/knowledge/kb-1/decide`, "POST", "kb-approve"],
    [`/api/command-center/v1/workspaces/${workspace}/knowledge/kb-1/deprecate`, "POST", "kb-deprecate"],
    [`/api/command-center/v1/workspaces/${workspace}/knowledge/kb-1/revoke`, "POST", "kb-revoke"],
    [`/api/command-center/v1/workspaces/${workspace}/knowledge/kb-1/versions`, "GET", undefined],
    [`/api/command-center/v1/workspaces/${workspace}/knowledge`, "GET", undefined],
  ]);
  assert.deepEqual(calls[1][3], {version: 1, approve: true, reason: "verified"});
  assert.deepEqual(calls[2][3], {version: 2, reason: "superseded"});
  assert.deepEqual(calls[3][3], {version: 3, reason: "privacy"});
  await assert.rejects(Backend.submitKnowledgeDraft("org", "demo", {id: "kb-2", kind: "role_playbook", title: "x", content: "y", evidence_refs: []}, "kb-bad"));
  reply = {...published, status: "draft"};
  await assert.rejects(Backend.decideKnowledgeEntry("org", workspace, "kb-1", 1, true, "verified", "kb-bad-decide"), (err) => err.code === "invalid_response");
  reply = {...revoked, content: "leaked"};
  await assert.rejects(Backend.revokeKnowledgeEntry("org", workspace, "kb-1", 3, "privacy", "kb-bad-revoke"), (err) => err.code === "invalid_response");
});

test("knowledge privacy redaction preserves historical status and rejects uncleared content", async (t) => {
  const original = {workspace_id: "default", id: "kb-private", kind: "task_summary", project_id: "demo", title: "Synthetic title", content: "Synthetic content", evidence_refs: ["synthetic"], status: "rejected", version: 2, proposed_by: "mock", proposed_by_kind: "mock_harness", proposed_at: 10, updated_at: 10, decided_by: "reviewer", decision_reason: "rejected", decided_at: 11};
  const cleared = {...original, version: 3, title: "", content: "", evidence_refs: [], redacted_at: 12, redacted_by: "owner", redaction_reason: "privacy"};
  const calls = [];
  let reply = cleared;
  t.mock.method(globalThis, "fetch", async (path, options) => {
    calls.push([path, options.method, options.headers["Idempotency-Key"], options.body ? JSON.parse(options.body) : undefined]);
    return json(reply);
  });
  const result = await Backend.redactKnowledgeEntry("org", "default", "kb-private", 2, "privacy", "kb-redact");
  assert.equal(result.status, "rejected");
  assert.equal(result.decision_reason, "rejected");
  assert.deepEqual(calls[0], ["/api/command-center/v1/workspaces/default/knowledge/kb-private/redact", "POST", "kb-redact", {version: 2, reason: "privacy"}]);
  await assert.rejects(Backend.redactKnowledgeEntry("org", "default", "kb-private", 2, "other", "kb-bad"));
  reply = {...cleared, content: "synthetic leaked content"};
  await assert.rejects(Backend.redactKnowledgeEntry("org", "default", "kb-private", 2, "privacy", "kb-bad-response"), (err) => err.code === "invalid_response");
  reply = [cleared];
  assert.equal((await Backend.listKnowledge("org", "default"))[0].redacted_by, "owner");
});

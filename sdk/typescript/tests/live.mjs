// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0
// Live SDK conformance run against an enabled Beego host.
// Requires CC_BASE_URL, CC_TOKEN and CC_PROJECT. Not part of `npm test`.

import assert from "node:assert/strict";
import {readFile} from "node:fs/promises";
import {fileURLToPath} from "node:url";
import path from "node:path";
import {CommandCenterClient, CommandCenterError} from "../src/index.ts";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const fixture = JSON.parse(await readFile(path.join(root, "sdk/conformance/fixtures.json"), "utf8"));
const baseUrl = process.env.CC_BASE_URL;
const token = process.env.CC_TOKEN;
const project = process.env.CC_PROJECT;
const runId = process.env.CC_RUN_ID ?? new Date().toISOString().replace(/[^a-z0-9]/gi, "").slice(0, 12);
if (!baseUrl || !token || !project) {
  throw new Error("CC_BASE_URL, CC_TOKEN and CC_PROJECT are required");
}

const client = new CommandCenterClient({baseUrl, token, timeoutMs: 15000});
const results = [];
const step = async (name, run) => {
  try {
    const detail = await run();
    results.push({name, status: "pass", detail});
  } catch (error) {
    const classified = error instanceof CommandCenterError ? `${error.category}/${error.code}` : String(error);
    results.push({name, status: "fail", detail: classified});
    throw error;
  }
};

await step("agent-card", async () => {
  const card = await client.agentCard();
  assert.equal(card.protocol, fixture.protocol);
  assert.equal(card.version, "1.0");
  assert.ok(card.workspace_id);
  return {protocol: card.protocol, workspace_id: card.workspace_id};
});
await step("initialize", async () => {
  const result = await client.initialize();
  assert.ok(result.protocolVersion);
  return {protocolVersion: result.protocolVersion};
});
await step("tools-list", async () => {
  const tools = await client.listTools();
  const names = new Set(tools.map((tool) => tool.name));
  for (const required of fixture.required_tools) {assert.ok(names.has(required), `missing ${required}`);}
  return {count: tools.length};
});
await step("a2a-create-and-read", async () => {
  const id = `${fixture.task.id_prefix}${runId}`;
  const created = await client.createTask({...fixture.task, id, project, idempotencyKey: `sdk-live-task-${runId}`});
  assert.equal(created.task.id, id);
  const read = await client.getTask(project, id);
  assert.equal(read.task.id, id);
  assert.ok(read.task.version >= 1);
  return {id, state: read.task.state, version: read.task.version};
});
await step("mcp-message-send", async () => {
  const result = await client.callTool("message.send", {
    project,
    message_type: fixture.message.message_type,
    text: fixture.message.text,
  }, {idempotencyKey: `sdk-live-message-${runId}`});
  assert.ok(typeof result.message_id === "string" && result.message_id);
  return {message_id: result.message_id};
});
await step("mcp-task-deliverables", async () => {
  const id = `${fixture.task.id_prefix}${runId}`;
  const result = await client.callTool("task.deliverables", {project, task: id});
  assert.ok(Array.isArray(result.artifacts));
  const facts = await client.taskFacts(project, id);
  assert.equal(facts.side_effects, false);
  assert.equal(facts.task_id, id);
  const stats = await client.capabilityStats(project);
  assert.equal(stats.side_effects, false);
  assert.equal(stats.authority, "diagnostic_only_non_authoritative");
  const recovery = await client.recoveryEvidence(project, id);
  assert.equal(recovery.task_state, "ready");
  assert.equal(recovery.verified, false);
  const ide = await client.ideWorkspace(project, id);
  assert.equal(ide.side_effects, false);
  assert.equal(ide.project.id, project);
  assert.equal(ide.task_id, id);
  assert.ok(Array.isArray(ide.scoped_artifacts));
  const matrix = await client.teamMatrix();
  assert.equal(matrix.side_effects, false);
  assert.equal(matrix.authority, "human_planning_non_authoritative");
  assert.ok(Array.isArray(matrix.teams));
  assert.ok(Array.isArray(matrix.assignments));
  const pols = await client.policies();
  assert.equal(pols.side_effects, false);
  assert.ok(Array.isArray(pols.policies));
  const props = await client.orgProposals();
  assert.equal(props.side_effects, false);
  assert.ok(Array.isArray(props.proposals));
  const handoffs = await client.harnessHandoffs(project, id);
  assert.equal(handoffs.side_effects, false);
  assert.equal(handoffs.project_id, project);
  assert.equal(handoffs.task_id, id);
  assert.ok(Array.isArray(handoffs.handoffs));
  return {artifacts: result.artifacts.length};
});

await step("mcp-replay", async () => {
  const id = `${fixture.task.id_prefix}${runId}`;
  const replay = await client.replay(project, {task: id, limit: 5});
  assert.equal(replay.side_effects, false);
  assert.ok(replay.frames.length >= 1);
  assert.equal(replay.states.length >= 1, true);
  return {frames: replay.frames.length, states: replay.states.length, side_effects: replay.side_effects};
});

await step("a2a-replay", async () => {
  const id = `${fixture.task.id_prefix}${runId}`;
  const replay = await client.replayA2A(project, {task: id, limit: 5});
  assert.equal(replay.side_effects, false);
  assert.ok(replay.frames.length >= 1);
  assert.equal(replay.protocol, fixture.protocol);
  return {frames: replay.frames.length, states: replay.states.length};
});

process.stdout.write(`${JSON.stringify({language: "typescript", runId, results}, null, 2)}\n`);

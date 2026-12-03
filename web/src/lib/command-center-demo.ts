// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {Deliverables, Project, ProjectEvent, ProjectMessage, ProjectSnapshot, Task, TaskState, Workspace} from "./command-center";

// Local fixtures only. They are never sent to the real Command Center API.
const stamp = 1_796_032_800;
export const demoWorkspace: Workspace = {id: "sample-workspace", name: "Sample studio", role: "viewer", created_at: stamp};
export const demoProject: Project = {id: "sample-project", name: "Research brief · sample", workspace_id: demoWorkspace.id, created_at: stamp};
const base = {project_id: demoProject.id, version: 1, usage: 0, artifact_version: 0};
const tasks: Task[] = [
  {...base, id: "outline", title: "Define the outline", objective: "Prepare a concise research structure.", acceptance: "The outline covers all agreed sections.", state: "completed", version: 5, budget: 120, usage: 80, artifact_version: 1, artifact_hash: "1".repeat(64)},
  {...base, id: "research", title: "Summarize supporting notes", objective: "Organize the supplied sample notes.", acceptance: "All sources are listed in the draft summary.", state: "running", version: 3, budget: 200, claimant: "sample-researcher"},
  {...base, id: "review", title: "Editorial review", objective: "Check clarity and consistency of the revised draft.", acceptance: "A human reviewer accepts the current artifact version.", state: "awaiting_review", version: 8, budget: 160, usage: 70, artifact_version: 2, artifact_hash: "3".repeat(64)},
  {...base, id: "quality", title: "Check formatting", objective: "Prepare a reusable formatting checklist.", acceptance: "The checklist is complete and readable.", state: "ready", budget: 60},
  {...base, id: "handover", title: "Prepare final handover", objective: "Combine the accepted records into a final document summary.", acceptance: "All prerequisite tasks are completed.", state: "blocked", budget: 90},
];

function sampleEvent(sequence: number, type: string, task?: string, state?: TaskState): ProjectEvent {
  return {sequence, event_id: `demo-event-${sequence}`, trace_id: `demo-trace-${task || "project"}`, project_id: demoProject.id, task_id: task, actor: type === "task.result_submitted" || type === "task.started" ? "mock:sample-editor" : "human:sample-operator", type, state, created_at: stamp + sequence * 60, protocol_version: "1.0"};
}

export const demoSnapshot: ProjectSnapshot = {
  graph: {tasks, dependencies: [
    {task_id: "research", depends_on: "outline"}, {task_id: "review", depends_on: "outline"}, {task_id: "quality", depends_on: "outline"},
    {task_id: "handover", depends_on: "research"}, {task_id: "handover", depends_on: "review"}, {task_id: "handover", depends_on: "quality"},
  ]},
  budget: {workspace_id: demoWorkspace.id, limit: 1000, spent: 150, reserved: 350, available: 500, version: 8},
  agents: [
    {id: "sample-researcher", name: "Research identity", workspace_id: demoWorkspace.id, active: true, created_at: stamp},
    {id: "sample-editor", name: "Editorial identity", workspace_id: demoWorkspace.id, active: true, created_at: stamp},
    {id: "sample-archived", name: "Archived identity", workspace_id: demoWorkspace.id, active: false, created_at: stamp},
  ],
  events: [
    sampleEvent(1, "project.created"), sampleEvent(2, "task.created", "outline", "ready"), sampleEvent(3, "task.reviewed", "outline", "completed"),
    sampleEvent(4, "task.ready", "research", "ready"), sampleEvent(5, "task.started", "research", "running"), sampleEvent(6, "task.result_submitted", "review", "awaiting_review"),
    sampleEvent(7, "task.reviewed", "review", "rejected"), sampleEvent(8, "task.revision_requested", "review", "ready"), sampleEvent(9, "task.result_submitted", "review", "awaiting_review"),
  ],
};

// Messages are immutable collaboration records in the sample, just as they are
// in the API. They do not alter the demo task graph or budget.
export const demoMessages: ProjectMessage[] = [
  {sequence: 1, message_id: "demo-message-1", project_id: demoProject.id, message_type: "message.send", protocol_version: "1.0", trace_id: "demo-trace-message-1", actor: {type: "human", id: "sample-operator"}, text: "Please keep the summary concise and list the sources.", created_at: stamp + 600},
  {sequence: 2, message_id: "demo-message-2", project_id: demoProject.id, task_id: "review", message_type: "request.help", protocol_version: "1.0", trace_id: "demo-trace-message-2", actor: {type: "mock_harness", id: "sample-editor"}, payload: {question: "Should the terminology follow the house style guide?", blocking: false}, created_at: stamp + 660},
];

export const demoDeliverables: Record<string, Deliverables> = {
  outline: {artifacts: [{version: 1, task_version: 4, hash: "1".repeat(64), evidence: "Synthetic outline metadata.", usage: 80, submitted_by: "sample-researcher", source: "mock_fixture", created_at: stamp + 120}], reviews: [{artifact_version: 1, task_version: 5, artifact_hash: "1".repeat(64), reviewer_id: "sample-reviewer", approved: true, reason: "Agreed outline is complete.", source: "human_review", created_at: stamp + 180}], revisions: []},
  review: {artifacts: [
    {version: 1, task_version: 4, hash: "2".repeat(64), evidence: "Initial synthetic draft review.", usage: 20, submitted_by: "sample-editor", source: "mock_fixture", created_at: stamp + 360},
    {version: 2, task_version: 8, hash: "3".repeat(64), evidence: "Revised sample: terminology and sections were clarified.", usage: 50, submitted_by: "sample-editor", source: "mock_fixture", created_at: stamp + 540},
  ], reviews: [{artifact_version: 1, task_version: 5, artifact_hash: "2".repeat(64), reviewer_id: "sample-reviewer", approved: false, reason: "The terminology needs clarification.", source: "human_review", created_at: stamp + 420}], revisions: [{task_version: 6, artifact_version: 1, requested_by: "sample-operator", reason: "Address the review comments.", created_at: stamp + 480}]},
};

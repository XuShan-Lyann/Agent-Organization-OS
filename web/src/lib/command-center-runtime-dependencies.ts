// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {DependencyCondition, DependencyGate, Graph, Project, Task} from "@/lib/command-center";

const knownConditions = new Set<DependencyCondition>(["on_completed", "on_failed_terminal", "on_cancelled", "on_any_terminal"]);

function unallocated(task: Task): boolean {
  return (task.state === "ready" || task.state === "blocked") && !task.assigned_claimant && !task.claimant && !task.control_owner;
}

// Graph pages include every outgoing edge for each included task. Require the
// selected task's exact version in that page before replacing those edges;
// a separately refreshed detail record must not stamp stale graph data with
// a newer version. The platform still decides authorization and DAG validity.
export function runtimeDependencyEditBase(project: Project, task: Task, graph?: Graph): {key: string; gates: DependencyGate[]} | undefined {
  if (!graph || (project.state ?? "active") !== "active" || task.project_id !== project.id || !unallocated(task) || !Number.isSafeInteger(task.version) || task.version <= 0) {return undefined;}
  const matching = graph.tasks.filter((item) => item.id === task.id);
  if (matching.length !== 1) {return undefined;}
  const current = matching[0];
  if (current.project_id !== project.id || current.version !== task.version || current.state !== task.state || !unallocated(current)) {return undefined;}
  const gates: DependencyGate[] = [];
  const seen = new Set<string>();
  for (const edge of graph.dependencies) {
    if (edge.task_id !== task.id) {continue;}
    const condition = edge.condition ?? "on_completed";
    if (!knownConditions.has(condition) || edge.depends_on === task.id || seen.has(edge.depends_on) || !/^[a-zA-Z0-9._-]{1,100}$/.test(edge.depends_on) || edge.depends_on === "." || edge.depends_on === "..") {return undefined;}
    seen.add(edge.depends_on);
    gates.push({depends_on: edge.depends_on, condition});
  }
  // Stable under ordinary refreshes of the same task version.
  gates.sort((a, b) => a.depends_on.localeCompare(b.depends_on));
  return {key: JSON.stringify([project.id, task.id, task.version, gates]), gates};
}

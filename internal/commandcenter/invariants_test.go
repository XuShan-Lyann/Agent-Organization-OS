// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMockHarnessCannotGovernOrEscalate covers the "Agent cannot elevate
// itself" invariant (#2). A mock harness is the only non-human principal the
// store accepts, so it stands in for an agent. Every governance or authoring
// entry point must reject it in authorize(p, Human) before membership, scope or
// payload validation can be reached.
func TestMockHarnessCannotGovernOrEscalate(t *testing.T) {
	s := setup(t)
	requireDenied := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrDenied) {
			t.Fatalf("%s: err=%v, want ErrDenied", name, err)
		}
	}

	_, err := s.SetWorkspaceRole(ctx, mock, "mock-role", DefaultWorkspace, mock.ActorID, RoleOwner)
	requireDenied("set workspace role", err)

	_, err = s.CreateWorkspace(ctx, mock, "mock-workspace", "mock-workspace", "Mock Workspace")
	requireDenied("create workspace", err)

	_, err = s.CreateProjectInWorkspace(ctx, mock, "mock-project", DefaultWorkspace, "mock-project", "Mock Project")
	requireDenied("create project", err)

	_, err = s.CreateAgent(ctx, mock, "mock-agent", DefaultWorkspace, "mock-agent", "Mock Agent")
	requireDenied("create agent identity", err)

	_, err = s.CreateTask(ctx, mock, "mock-task", "demo", taskInput("mock-task"))
	requireDenied("create task", err)

	_, err = s.CreateAccessToken(ctx, mock, "mock-token", DefaultWorkspace, NewAccessToken{Name: "mock", ExpiresInDays: 30})
	requireDenied("create access token", err)
}

// TestTaskDependencyGraphIsCreateOnlyAndAcyclic covers the DAG invariant (#3).
// The store does not run a separate cycle search because the write path makes a
// cycle unreachable: an edge may only point at a task that already exists in the
// same project, and a task id can never be created twice. Re-creating an
// existing task is therefore the only way to add a reverse edge, and it returns
// ErrConflict. The assertions below pin both halves of that argument and then
// walk the graph the API actually returns.
func TestTaskDependencyGraphIsCreateOnlyAndAcyclic(t *testing.T) {
	s := setup(t)
	a := create(t, s, "a")
	b := create(t, s, "b", a.ID)

	// Adding b -> a is legal. Adding the reverse edge would require creating
	// "a" a second time with b as its dependency; create is not an update.
	if _, err := s.CreateTask(ctx, operator, "rewire-a", "demo", taskInput("a", b.ID)); !errors.Is(err, ErrConflict) {
		t.Fatalf("re-create a with dependency b: err=%v, want ErrConflict", err)
	}
	if _, err := s.CreateTask(ctx, operator, "self-edge", "demo", taskInput("self-edge", "self-edge")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self dependency: err=%v, want ErrInvalid", err)
	}
	if _, err := s.CreateTask(ctx, operator, "duplicate-edge", "demo", taskInput("duplicate-edge", a.ID, a.ID)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate dependency: err=%v, want ErrInvalid", err)
	}
	if _, err := s.CreateTask(ctx, operator, "missing-edge", "demo", taskInput("missing-edge", "no-such-task")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing dependency: err=%v, want ErrNotFound", err)
	}

	// A dependency in another project must be invisible, not silently linked.
	_, err := s.CreateProjectInWorkspace(ctx, operator, "other-project", DefaultWorkspace, "other", "Other Project")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateTask(ctx, operator, "other-task", "other", taskInput("other-task"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTask(ctx, operator, "cross-project-edge", "demo", taskInput("cross-project-edge", other.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project dependency: err=%v, want ErrNotFound", err)
	}

	graph, err := s.TaskGraph(ctx, operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Tasks) != 2 || len(graph.Dependencies) != 1 {
		t.Fatalf("graph tasks=%d dependencies=%d", len(graph.Tasks), len(graph.Dependencies))
	}
	if graph.Dependencies[0].TaskID != b.ID || graph.Dependencies[0].DependsOn != a.ID {
		t.Fatalf("dependency=%+v, want %s -> %s", graph.Dependencies[0], b.ID, a.ID)
	}
	if cycle := firstDependencyCycle(graph.Dependencies); cycle != "" {
		t.Fatalf("task graph contains a cycle: %s", cycle)
	}
}

// firstDependencyCycle returns a readable cycle path, or "" when the edge set
// is acyclic. It is test-only on purpose: the production write path prevents a
// cycle structurally rather than repairing one after the fact.
func firstDependencyCycle(edges []Dependency) string {
	adjacent := make(map[string][]string, len(edges))
	nodes := make(map[string]bool, len(edges))
	for _, edge := range edges {
		adjacent[edge.TaskID] = append(adjacent[edge.TaskID], edge.DependsOn)
		nodes[edge.TaskID] = true
		nodes[edge.DependsOn] = true
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]int, len(nodes))
	var visit func(string) string
	visit = func(node string) string {
		color[node] = gray
		for _, next := range adjacent[node] {
			switch color[next] {
			case gray:
				return node + " -> " + next
			case white:
				if cycle := visit(next); cycle != "" {
					return cycle
				}
			}
		}
		color[node] = black
		return ""
	}
	for node := range nodes {
		if color[node] == white {
			if cycle := visit(node); cycle != "" {
				return cycle
			}
		}
	}
	return ""
}

// TestDependencyCycleRejectedBeforeWrite covers the write-time half of the DAG
// invariant (#3). The API can only create tasks, so a healthy graph can never
// grow a cycle; the pre-write guard exists for stored edges that are already
// cyclic. This test plants such an edge directly in the database, proves every
// new task is refused instead of inheriting it, and proves the project accepts
// writes again once the corrupt edge is removed.
func TestDependencyCycleRejectedBeforeWrite(t *testing.T) {
	s := setup(t)
	a := create(t, s, "a")
	b := create(t, s, "b", a.ID)
	c := create(t, s, "c", b.ID)

	// Insert a reverse edge the public API can never write. The stored graph is
	// now a -> c -> b -> a.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO cc_dependency(tenant_id,project_id,task_id,depends_on) VALUES(?,?,?,?)`, operator.TenantID, "demo", a.ID, c.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateTask(ctx, operator, "on-cycle", "demo", taskInput("on-cycle", a.ID)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dependency on a cyclic graph: err=%v, want ErrInvalid", err)
	}
	// The guard is a property of the whole graph, not just the new edges: while
	// the project is not a DAG every create is refused, including an unrelated
	// one, so the corruption cannot be built around silently.
	if _, err := s.CreateTask(ctx, operator, "unrelated", "demo", taskInput("unrelated")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("create in a cyclic project: err=%v, want ErrInvalid", err)
	}
	// Refused writes leave nothing behind.
	if _, err := s.GetTask(ctx, operator, "demo", "on-cycle"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected task was persisted: err=%v", err)
	}

	if _, err := s.db.ExecContext(ctx, `DELETE FROM cc_dependency WHERE tenant_id=? AND project_id=? AND task_id=? AND depends_on=?`, operator.TenantID, "demo", a.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	// a has not completed, so the repaired write is accepted and blocked on it.
	repaired := create(t, s, "after-repair", a.ID)
	if repaired.State != Blocked {
		t.Fatalf("repaired graph state=%s, want %s", repaired.State, Blocked)
	}
}

// TestReplayDoesNotRunProgramsOrWriteFiles covers the runtime half of the
// "replay is read-only" invariant (#9) from outside the database. A program that
// appends one line per run is executed once; replaying the history afterwards
// must leave that file byte-identical, which no amount of table counting can
// prove.
func TestReplayDoesNotRunProgramsOrWriteFiles(t *testing.T) {
	fixture := newLocalFixture(t)
	counter := filepath.Join(fixture.root, "replay-counter.txt")
	if _, err := fixture.store.Execute(ctx, mock, "exec-append", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "append", counter)); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if runs := strings.Count(string(before), "run"); runs != 1 {
		t.Fatalf("program runs before replay=%d, want 1", runs)
	}

	for _, in := range []ReplayRequest{
		{},
		{Task: fixture.task.ID},
		{Task: fixture.task.ID, Through: 10, Limit: 50},
	} {
		if out := mustReplay(t)(fixture.store.Replay(ctx, operator, "demo", in)); out.SideEffects {
			t.Fatalf("replay %+v reported side effects", in)
		}
	}

	after, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("replay changed the workspace file: before=%q after=%q", before, after)
	}
}

// TestReplayDoesNotReExecuteRuntimeWork covers the "replay is read-only"
// invariant (#9) at the runtime boundary. TestReplayHasNoSideEffects already
// checks every table's row count; this test adds a real execution row and proves
// that replay neither starts the adapter again nor mutates the recorded result.
func TestReplayDoesNotReExecuteRuntimeWork(t *testing.T) {
	fixture := newLocalFixture(t)
	execution, err := fixture.store.Execute(ctx, mock, "exec-once", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "done"))
	if err != nil {
		t.Fatal(err)
	}

	before, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 1 || before[0].ID != execution.ID {
		t.Fatalf("executions before replay=%+v", before)
	}

	for _, in := range []ReplayRequest{
		{},
		{Task: fixture.task.ID},
		{Task: fixture.task.ID, Through: 3},
	} {
		out, err := fixture.store.Replay(ctx, operator, "demo", in)
		if err != nil {
			t.Fatal(err)
		}
		if out.SideEffects {
			t.Fatalf("replay %+v reported side effects", in)
		}
	}

	after, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("execution count %d -> %d after replay", len(before), len(after))
	}
	if after[0].ID != before[0].ID || after[0].State != before[0].State || after[0].FinishedAt != before[0].FinishedAt || after[0].Output != before[0].Output {
		t.Fatalf("execution changed during replay: before=%+v after=%+v", before[0], after[0])
	}
}

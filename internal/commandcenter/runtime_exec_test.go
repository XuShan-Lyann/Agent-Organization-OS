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
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func waitForRunning(t *testing.T, s *Store, task string) Execution {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		executions, err := s.Executions(ctx, operator, "demo", task)
		if err != nil {
			t.Fatal(err)
		}
		for _, execution := range executions {
			if execution.State == ExecutionRunning {
				return execution
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("execution did not reach running")
	return Execution{}
}

func TestLocalExecutionSucceedsAndReplays(t *testing.T) {
	fixture := newLocalFixture(t)
	execution, err := fixture.store.Execute(ctx, mock, "exec-echo", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "hello", "world"))
	execution = must(t, execution, err)
	if execution.State != ExecutionSucceeded || execution.ExitCode != 0 || !strings.Contains(execution.Output, "hello world") || execution.OutputTruncated || execution.DurationMS < 0 {
		t.Fatalf("execution=%+v", execution)
	}
	if execution.RequestedBy != string(mock.Kind)+":"+mock.ActorID || execution.TaskID != fixture.task.ID || execution.WorkspaceID != DefaultWorkspace {
		t.Fatalf("execution=%+v", execution)
	}
	replay, err := fixture.store.Execute(ctx, mock, "exec-echo", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "hello", "world"))
	replay = must(t, replay, err)
	if replay.ID != execution.ID || replay.Output != execution.Output || replay.FinishedAt != execution.FinishedAt {
		t.Fatalf("replay=%+v execution=%+v", replay, execution)
	}
	_, err = fixture.store.Execute(ctx, mock, "exec-echo", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "different"))
	requireError(t, err, ErrConflict)
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 {
		t.Fatalf("executions=%+v err=%v", executions, err)
	}
	task, err := fixture.store.GetTask(ctx, operator, "demo", fixture.task.ID)
	task = must(t, task, err)
	if task.State != Running || task.Version != fixture.task.Version {
		t.Fatalf("execution mutated task: %+v", task)
	}
	events, err := fixture.store.Events(ctx, operator, "demo", 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.Type] = true
	}
	for _, kind := range []string{"task.execution_started", "task.execution_succeeded"} {
		if !seen[kind] {
			t.Fatalf("missing event %s", kind)
		}
	}
}

func TestLocalExecutionFailureAndTruncation(t *testing.T) {
	fixture := newLocalFixture(t)
	failed, err := fixture.store.Execute(ctx, mock, "exec-fail", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "fail", "7"))
	failed = must(t, failed, err)
	if failed.State != ExecutionFailed || failed.ExitCode != 7 || !strings.Contains(failed.Error, "code 7") {
		t.Fatalf("execution=%+v", failed)
	}
	request := executionRequest(fixture.task, fixture.adapter, fixture.program, "spam", "500000")
	request.MaxOutputBytes = 1024
	truncated, err := fixture.store.Execute(ctx, mock, "exec-spam", "demo", fixture.task.ID, request)
	truncated = must(t, truncated, err)
	if truncated.State != ExecutionSucceeded || !truncated.OutputTruncated || len(truncated.Output) != 1024 {
		t.Fatalf("execution=%+v len=%d", truncated, len(truncated.Output))
	}
}

func TestLocalExecutionUsesMinimalEnvironmentAndRootDirectory(t *testing.T) {
	fixture := newLocalFixture(t)
	t.Setenv("CC_TEST_SECRET", "leak-me-if-inherited")
	environment, err := fixture.store.Execute(ctx, mock, "exec-env", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "env"))
	environment = must(t, environment, err)
	if strings.Contains(environment.Output, "leak-me-if-inherited") || !strings.Contains(environment.Output, "CC_TEST_SECRET=\n") || !strings.Contains(environment.Output, "PATH_SET=true") {
		t.Fatalf("output=%q", environment.Output)
	}
	directory, err := fixture.store.Execute(ctx, mock, "exec-cwd", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "cwd"))
	directory = must(t, directory, err)
	expected, err := filepath.EvalSymlinks(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(directory.Output) != expected {
		t.Fatalf("cwd=%q want=%q", directory.Output, expected)
	}
}

func TestLocalExecutionTimeout(t *testing.T) {
	fixture := newLocalFixture(t)
	request := executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000")
	request.TimeoutSeconds = 1
	started := time.Now()
	execution, err := fixture.store.Execute(ctx, mock, "exec-timeout", "demo", fixture.task.ID, request)
	execution = must(t, execution, err)
	elapsed := time.Since(started)
	if execution.State != ExecutionTimedOut || elapsed > 15*time.Second {
		t.Fatalf("execution=%+v elapsed=%v", execution, elapsed)
	}
}

func TestLocalExecutionSingleActiveThenCancel(t *testing.T) {
	fixture := newLocalFixture(t)
	type result struct {
		execution Execution
		err       error
	}
	done := make(chan result, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-sleep", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- result{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)
	_, err := fixture.store.Execute(ctx, mock, "exec-second", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "second"))
	requireError(t, err, ErrBusy)
	cancelled, err := fixture.store.CancelExecution(ctx, mock, "cancel-sleep", "demo", fixture.task.ID, running.ID, CancelExecution{LeaseID: fixture.task.LeaseID})
	cancelled = must(t, cancelled, err)
	if cancelled.State != ExecutionCancelled {
		t.Fatalf("cancelled=%+v", cancelled)
	}
	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		if outcome.execution.State != ExecutionCancelled {
			t.Fatalf("execution=%+v", outcome.execution)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("execution did not stop after cancellation")
	}
	again, err := fixture.store.CancelExecution(ctx, mock, "cancel-sleep-2", "demo", fixture.task.ID, running.ID, CancelExecution{LeaseID: fixture.task.LeaseID})
	again = must(t, again, err)
	if again.State != ExecutionCancelled {
		t.Fatalf("again=%+v", again)
	}
}

func TestHumanCanCancelExecutionAndReadHistory(t *testing.T) {
	fixture := newLocalFixture(t)
	done := make(chan error, 1)
	go func() {
		_, err := fixture.store.Execute(ctx, mock, "exec-human-cancel", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- err
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)
	viewer := secondHuman(t, fixture.store, "exec-viewer", RoleViewer)
	if _, err := fixture.store.CancelExecution(ctx, viewer, "cancel-viewer", "demo", fixture.task.ID, running.ID, CancelExecution{}); err != nil {
		// Viewers are expected to be denied; assert the specific class.
		requireError(t, err, ErrDenied)
	}
	cancelled, err := fixture.store.CancelExecution(ctx, operator, "cancel-human", "demo", fixture.task.ID, running.ID, CancelExecution{})
	cancelled = must(t, cancelled, err)
	if cancelled.State != ExecutionCancelled || !strings.Contains(cancelled.Error, "human:operator") {
		t.Fatalf("cancelled=%+v", cancelled)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	history, err := fixture.store.Executions(ctx, viewer, "demo", fixture.task.ID)
	if err != nil || len(history) != 1 || history[0].State != ExecutionCancelled {
		t.Fatalf("history=%+v err=%v", history, err)
	}
}

func TestExecutionReplayWhileRunningDoesNotStartTwice(t *testing.T) {
	fixture := newLocalFixture(t)
	done := make(chan Execution, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-once", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "800"))
		if err == nil {
			done <- execution
		}
	}()
	waitForRunning(t, fixture.store, fixture.task.ID)
	replay, err := fixture.store.Execute(ctx, mock, "exec-once", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "800"))
	replay = must(t, replay, err)
	if replay.State != ExecutionRunning {
		t.Fatalf("replay=%+v", replay)
	}
	execution := <-done
	if execution.State != ExecutionSucceeded {
		t.Fatalf("execution=%+v", execution)
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 {
		t.Fatalf("executions=%+v err=%v", executions, err)
	}
}

func TestExecutionReceiptAfterCancelWithoutRunnerSettlement(t *testing.T) {
	fixture := newLocalFixture(t)
	for round := 0; round < 5; round++ {
		t.Run(strconv.Itoa(round+1), func(t *testing.T) {
			task := start(t, fixture.store, create(t, fixture.store, "cancel-receipt-"+strconv.Itoa(round)))
			request := executionRequest(task, fixture.adapter, fixture.program, "echo", "must-not-run")
			normalized, _, _, err := normalizeExecutionRequest(request)
			if err != nil {
				t.Fatal(err)
			}
			fingerprint, err := commandFingerprint("execution.start", struct {
				Project string
				Task    string
				Request ExecutionRequest
			}{"demo", task.ID, normalized})
			if err != nil {
				t.Fatal(err)
			}
			key := "execute-cancel-receipt-" + strconv.Itoa(round)
			started, err := fixture.store.beginExecution(ctx, mock, key, fingerprint, "demo", task.ID, normalized)
			if err != nil {
				t.Fatal(err)
			}
			defer started.release()

			// Simulate a runner that disappears after admission and never calls
			// finishExecution. Cancellation still commits the durable terminal state.
			cancelled, err := fixture.store.CancelExecution(ctx, operator, "cancel-receipt-"+strconv.Itoa(round), "demo", task.ID, started.Execution.ID, CancelExecution{})
			if err != nil {
				t.Fatal(err)
			}
			if cancelled.State != ExecutionCancelled {
				t.Fatalf("cancelled=%+v", cancelled)
			}
			replay, err := fixture.store.Execute(ctx, mock, key, "demo", task.ID, normalized)
			if err != nil {
				t.Fatal(err)
			}
			if replay.ID != started.Execution.ID || replay.State != ExecutionCancelled ||
				replay.TerminationUnconfirmed != cancelled.TerminationUnconfirmed || replay.FinishedAt != cancelled.FinishedAt {
				t.Fatalf("stale replay=%+v cancelled=%+v", replay, cancelled)
			}
			history, err := fixture.store.Executions(ctx, operator, "demo", task.ID)
			if err != nil || len(history) != 1 {
				t.Fatalf("execution restarted or duplicated: history=%+v err=%v", history, err)
			}
		})
	}
}

func TestTaskExecutionIdleGate(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	check := func(want error) {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := s.requireTaskExecutionIdle(ctx, tx, operator, "demo", fixture.task.ID); err != want {
			t.Fatalf("idle gate=%v, want %v", err, want)
		}
	}
	check(nil)
	// Exercise the admission predicate on synthetic durable states;
	// no adapter is dispatched and no task is recovered or reassigned.
	const executionID = "fixture-execution"
	if _, err := s.db.ExecContext(ctx, `INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,requested_by,created_at,started_at) VALUES(?,?,?,?,?,?,?,0,'',0,0,?,1,1)`,
		operator.TenantID, DefaultWorkspace, "demo", fixture.task.ID, fixture.adapter.ID, executionID, ExecutionRunning, "mock_harness:"+mock.ActorID); err != nil {
		t.Fatal(err)
	}
	check(ErrBusy)
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, ExecutionCancelled, executionID); err != nil {
		t.Fatal(err)
	}
	check(ErrBusy)
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET termination_confirmed=1 WHERE id=?`, executionID); err != nil {
		t.Fatal(err)
	}
	check(nil)
}

func TestLocalExecutionCompletionTerminatesDescendants(t *testing.T) {
	fixture := newLocalFixture(t)
	marker := filepath.Join(t.TempDir(), "child.pid")
	execution, err := fixture.store.Execute(ctx, mock, "exec-spawn", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "spawn", marker))
	execution = must(t, execution, err)
	if execution.State != ExecutionSucceeded {
		t.Fatalf("execution=%+v", execution)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || childPID <= 0 {
		t.Fatalf("child pid=%q err=%v", raw, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !processAliveForTest(childPID) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("descendant process %d survived normal completion", childPID)
}

func TestLocalExecutionCancelTerminatesDescendants(t *testing.T) {
	fixture := newLocalFixture(t)
	marker := filepath.Join(t.TempDir(), "child.pid")
	type result struct {
		execution Execution
		err       error
	}
	done := make(chan result, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-tree", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "child", marker))
		done <- result{execution: execution, err: err}
	}()
	var childPID int
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(marker)
		if err == nil {
			childPID, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			if childPID > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID <= 0 {
		t.Fatal("helper did not report a descendant pid")
	}
	running := waitForRunning(t, fixture.store, fixture.task.ID)
	cancelled, err := fixture.store.CancelExecution(ctx, operator, "cancel-tree", "demo", fixture.task.ID, running.ID, CancelExecution{})
	cancelled = must(t, cancelled, err)
	if cancelled.State != ExecutionCancelled {
		t.Fatalf("cancelled=%+v", cancelled)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution=%+v", got.execution)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("execution did not settle after cancellation")
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !processAliveForTest(childPID) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("descendant process %d survived cancellation", childPID)
}

func TestExecutionsPagePaginatesAndValidatesCursor(t *testing.T) {
	fixture := newLocalFixture(t)
	for i, key := range []string{"exec-1", "exec-2", "exec-3"} {
		ex, err := fixture.store.Execute(ctx, mock, key, "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", key))
		ex = must(t, ex, err)
		if ex.State != ExecutionSucceeded {
			t.Fatalf("exec %d=%+v", i, ex)
		}
	}

	p1, err := fixture.store.ExecutionsPage(ctx, operator, "demo", fixture.task.ID, "", 2)
	p1 = must(t, p1, err)
	if len(p1.Executions) != 2 || !p1.Truncated || p1.NextAfter != p1.Executions[1].ID {
		t.Fatalf("p1=%+v", p1)
	}
	p2, err := fixture.store.ExecutionsPage(ctx, operator, "demo", fixture.task.ID, p1.NextAfter, 2)
	p2 = must(t, p2, err)
	if len(p2.Executions) != 1 || p2.Truncated || p2.NextAfter != "" || p2.Executions[0].ID == p1.Executions[0].ID || p2.Executions[0].ID == p1.Executions[1].ID {
		t.Fatalf("p2=%+v", p2)
	}
	_, err = fixture.store.ExecutionsPage(ctx, operator, "demo", fixture.task.ID, "missing-exec", 2)
	requireError(t, err, ErrNotFound)

	handler := NewHTTPHandler(fixture.store, func(*http.Request) (Principal, error) { return operator, nil })
	response := request(handler, "GET", "/v1/projects/demo/tasks/"+fixture.task.ID+"/executions?limit=2", "", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("HTTP status=%d body=%s", response.Code, response.Body.String())
	}
	var page ExecutionPage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if len(page.Executions) != 2 || !page.Truncated || page.NextAfter != page.Executions[1].ID {
		t.Fatalf("HTTP page=%+v", page)
	}
}

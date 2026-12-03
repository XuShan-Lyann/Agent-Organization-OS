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
	"testing"
	"time"
)

// Project cancellation must terminate a running execution, not only flip the
// task row. The execution row is made terminal in the same transaction and the
// runner is signalled after commit; finishExecution may not overwrite it.
func TestProjectCancelStopsRunningExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	type outcome struct {
		execution Execution
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-project-cancel", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- outcome{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)

	cancelled, err := fixture.store.CancelProject(ctx, operator, "cancel-with-execution", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != LifecycleCancelled {
		t.Fatalf("project = %+v", cancelled)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution after project cancel = %+v", got.execution)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after project cancel")
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].ID != running.ID || executions[0].State != ExecutionCancelled {
		t.Fatalf("executions = %+v err=%v", executions, err)
	}
	task, err := fixture.store.GetTask(ctx, operator, "demo", fixture.task.ID)
	if err != nil || task.State != Cancelled {
		t.Fatalf("task = %+v err=%v", task, err)
	}
}

func TestTaskCancelStopsRunningExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	type outcome struct {
		execution Execution
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-task-cancel", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- outcome{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)

	cancelled, err := fixture.store.Cancel(ctx, operator, "task-force-cancel", "demo", fixture.task.ID, Versioned{Version: fixture.task.Version})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != Cancelled || cancelled.Claimant != "" || cancelled.LeaseID != "" {
		t.Fatalf("task after cancel = %+v", cancelled)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution after task cancel = %+v", got.execution)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after single-task cancel")
	}
	replayed, err := fixture.store.Cancel(ctx, operator, "task-force-cancel", "demo", fixture.task.ID, Versioned{Version: fixture.task.Version})
	if err != nil || replayed != cancelled {
		t.Fatalf("cancel replay = %+v err=%v", replayed, err)
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].ID != running.ID || executions[0].State != ExecutionCancelled {
		t.Fatalf("executions = %+v err=%v", executions, err)
	}
	budget, err := fixture.store.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	if err != nil || budget.Reserved != 0 || budget.Available != DefaultWorkspaceBudget {
		t.Fatalf("budget after cancel = %+v err=%v", budget, err)
	}
}

func TestCancellationAckStopsRunningExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	type outcome struct {
		execution Execution
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-ack-cancel", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- outcome{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)

	requested, err := fixture.store.RequestCancel(ctx, operator, "ack-cancel-req", "demo", fixture.task.ID, Versioned{Version: fixture.task.Version})
	if err != nil {
		t.Fatal(err)
	}
	acked, err := fixture.store.AcknowledgeCancellation(ctx, mock, "ack-cancel-confirm", "demo", fixture.task.ID, CancellationAck{
		LeaseCommand: LeaseCommand{Version: requested.Version, LeaseID: requested.LeaseID},
		Acknowledged: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if acked.State != Cancelled || acked.LeaseID != "" {
		t.Fatalf("task after cancellation ack = %+v", acked)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution after cancellation ack = %+v", got.execution)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after cancellation ack")
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].ID != running.ID || executions[0].State != ExecutionCancelled {
		t.Fatalf("executions = %+v err=%v", executions, err)
	}
}

func TestDisableAgentStopsRunningExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	type outcome struct {
		execution Execution
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-disable-agent", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- outcome{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)

	disabled, err := fixture.store.DisableAgent(ctx, operator, "disable-agent-inflight", DefaultWorkspace, mock.ActorID)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Active {
		t.Fatalf("agent = %+v", disabled)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution after disable agent = %+v", got.execution)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after disabling agent")
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].ID != running.ID || executions[0].State != ExecutionCancelled {
		t.Fatalf("executions = %+v err=%v", executions, err)
	}
	_, err = fixture.store.Execute(ctx, mock, "exec-after-disable-agent", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "denied"))
	requireError(t, err, ErrDenied)
	events, err := fixture.store.Events(ctx, operator, "demo", 0, 100)
	if err != nil || !hasEventType(events, "task.execution_cancel_requested") {
		t.Fatalf("missing cancel_requested event: %+v err=%v", events, err)
	}
}

func TestDisableAdapterStopsRunningExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	type outcome struct {
		execution Execution
		err       error
	}
	done := make(chan outcome, 1)
	go func() {
		execution, err := fixture.store.Execute(ctx, mock, "exec-disable-adapter", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- outcome{execution, err}
	}()
	running := waitForRunning(t, fixture.store, fixture.task.ID)

	disabled, err := fixture.store.DisableAdapter(ctx, operator, "disable-adapter-inflight", DefaultWorkspace, fixture.adapter.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled {
		t.Fatalf("adapter = %+v", disabled)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.execution.State != ExecutionCancelled {
			t.Fatalf("execution after disable adapter = %+v", got.execution)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after disabling adapter")
	}
	executions, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].ID != running.ID || executions[0].State != ExecutionCancelled {
		t.Fatalf("executions = %+v err=%v", executions, err)
	}
	_, err = fixture.store.Execute(ctx, mock, "exec-after-disable-adapter", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "conflict"))
	requireError(t, err, ErrConflict)
	events, err := fixture.store.Events(ctx, operator, "demo", 0, 100)
	if err != nil || !hasEventType(events, "task.execution_cancel_requested") {
		t.Fatalf("missing cancel_requested event: %+v err=%v", events, err)
	}
}

func TestDisableAdapterStopsInFlightVerifierCheck(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	verTask := mustTask(t)(s.CreateTask(ctx, operator, "ver-disable-task", "demo", NewTask{
		ID: "ver-disable-task", Title: "Verify disable", Objective: "Verify", Acceptance: "Verified", Budget: 5,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:        fixture.adapter.ID,
				Argv:             []string{fixture.program, "sleep", "5000"},
				ExpectedExitCode: 0,
			},
		},
	}))
	submitted := submitCustomResult(t, s, "ver-disable-submit", start(t, s, verTask), []byte("ok"), "done")

	errCh := make(chan error, 1)
	go func() {
		_, err := s.VerifyTask(ctx, operator, "ver-disable-run", "demo", verTask.ID, VerifyTaskInput{
			Version:         submitted.Version,
			ArtifactVersion: submitted.ArtifactVersion,
			ArtifactHash:    submitted.ArtifactHash,
		})
		errCh <- err
	}()

	deadline := time.Now().Add(5 * time.Second)
	active := false
	for time.Now().Before(deadline) {
		for _, bp := range s.Backpressure() {
			if bp.AdapterID == fixture.adapter.ID && bp.Active > 0 {
				active = true
				break
			}
		}
		if active {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !active {
		t.Fatal("verifier adapter check did not become active")
	}

	if _, err := s.DisableAdapter(ctx, operator, "disable-during-verify", DefaultWorkspace, fixture.adapter.ID); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-errCh:
		requireError(t, err, ErrConflict)
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight verifier check did not stop after disabling adapter")
	}

	_, err := s.Review(ctx, operator, "ver-disable-approve", "demo", verTask.ID, Review{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
		Approve:         true,
		Reason:          "should be blocked",
	})
	requireError(t, err, ErrVerification)
}

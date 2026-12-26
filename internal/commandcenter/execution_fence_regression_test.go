// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// A released lock proves exit, but a refused command or a receipt replay
// must not be the operation that changes the durable fence or removes the file.
func TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands(t *testing.T) {
	f := newLocalFixture(t)
	s, task := f.store, f.task
	viewer := secondHuman(t, s, "read-only", RoleViewer)
	submit := MockResult(task, "fixture", 1)
	orphan := func(id string) {
		t.Helper()
		insertUnconfirmedExecutionForRecovery(t, s, f.adapter.ID, task.ID, id, ExecutionCancelled, -1)
		lock := okVal[*heldLifetimeLock](t)(s.prepareLocalLifetimeLock(id, false))
		lock.close()
	}
	check := func(id string, fenced bool) {
		t.Helper()
		err := taskExecutionIdleForRecovery(t, s, task.ID)
		_, fileErr := os.Stat(s.localLifetimeLockPath(id))
		if fenced && (err != ErrBusy || fileErr != nil) {
			t.Errorf("%s: refused/replayed operation changed fence: idle=%v lock=%v", id, err, fileErr)
		}
		if !fenced && (err != nil || !os.IsNotExist(fileErr)) {
			t.Fatalf("%s: fresh authorized command did not reconcile: idle=%v lock=%v", id, err, fileErr)
		}
	}

	orphan("before-submit")
	wrong := submit
	wrong.LeaseID = "wrong-lease"
	_, err := s.SubmitResult(ctx, mock, "wrong", "demo", task.ID, wrong)
	requireError(t, err, ErrDenied)
	check("before-submit", true)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "submit", "demo", task.ID, submit))
	check("before-submit", false)

	orphan("before-review")
	mustTask(t)(s.SubmitResult(ctx, mock, "submit", "demo", task.ID, submit))
	check("before-review", true)
	review := Review{Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Reason: "revise"}
	_, err = s.Review(ctx, viewer, "denied-review", "demo", task.ID, review)
	requireError(t, err, ErrDenied)
	check("before-review", true)
	rejected := mustTask(t)(s.Review(ctx, operator, "review", "demo", task.ID, review))
	check("before-review", false)

	orphan("before-revision")
	mustTask(t)(s.Review(ctx, operator, "review", "demo", task.ID, review))
	check("before-revision", true)
	revision := Revision{Version: rejected.Version, Reason: "next"}
	_, err = s.RequestRevision(ctx, viewer, "denied-revision", "demo", task.ID, revision)
	requireError(t, err, ErrDenied)
	check("before-revision", true)
	mustTask(t)(s.RequestRevision(ctx, operator, "revision", "demo", task.ID, revision))
	check("before-revision", false)
}

func TestLifecycleReplayAndDenialPreserveTerminationFence(t *testing.T) {
	for _, op := range []string{"claim-replay", "recover", "retry", "reassign", "handoff"} {
		t.Run(op, func(t *testing.T) {
			f := newLocalFixture(t)
			s, task := f.store, f.task
			viewer := secondHuman(t, s, "read-only", RoleViewer)
			id := "prior-" + op
			insertUnconfirmedExecutionForRecovery(t, s, f.adapter.ID, task.ID, id, ExecutionCancelled, -1)
			lock := okVal[*heldLifetimeLock](t)(s.prepareLocalLifetimeLock(id, false))
			lock.close()
			var err error
			switch op {
			case "claim-replay":
				// start() created this receipt before the orphan was recorded.
				got := mustTask(t)(s.Claim(ctx, mock, "claim-"+task.ID, "demo", task.ID, Claim{Version: task.Version - 2, LeaseSeconds: 60}))
				if got.State != Claimed || got.LeaseID != task.LeaseID {
					t.Fatal("expected the original claim receipt")
				}
			case "recover":
				_, err = s.RecoverExpired(ctx, viewer, op, "demo", task.ID, Versioned{Version: task.Version})
			case "retry":
				_, err = s.RetryTask(ctx, viewer, op, "demo", task.ID, Versioned{Version: task.Version})
			case "reassign":
				_, err = s.ReassignTask(ctx, viewer, op, "demo", task.ID, ReassignRequest{Version: task.Version, TargetActor: mock.ActorID, Reason: "fixture"})
			case "handoff":
				_, err = s.HandoffExecution(ctx, viewer, op, "demo", task.ID, HarnessHandoffInput{Version: task.Version, TargetActor: mock.ActorID, TargetAdapterID: f.adapter.ID, Reason: "fixture"})
			}
			if op != "claim-replay" {
				requireError(t, err, ErrDenied)
			}
			_, fileErr := os.Stat(s.localLifetimeLockPath(id))
			if err := taskExecutionIdleForRecovery(t, s, task.ID); err != ErrBusy || fileErr != nil {
				t.Fatalf("operation changed termination evidence: idle=%v lock=%v", err, fileErr)
			}
		})
	}
}

func TestCancelExecutionReplayBeforeRunnerExitStaysUnconfirmed(t *testing.T) {
	f := newLocalFixture(t)
	s := f.store
	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "start", "fixture", "demo", f.task.ID,
		executionRequest(f.task, f.adapter, f.program, "echo", "synthetic")))
	defer started.release()
	id := started.Execution.ID
	signalled, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	done := make(chan struct{})
	s.mu.Lock()
	s.running[id] = &runningExecution{cancel: cancel, done: done}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, id)
		s.mu.Unlock()
	}()
	cancelOnce := func() (Execution, error) {
		return s.CancelExecution(ctx, operator, "cancel", "demo", f.task.ID, id, CancelExecution{})
	}
	// The signal marks the exact boundary between receipt commit and Wait.
	result := make(chan cancelTestRun, 1)
	go func() {
		ex, err := cancelOnce()
		result <- cancelTestRun{exec: ex, err: err}
	}()
	select {
	case <-signalled.Done():
	case <-time.After(5 * time.Second):
		close(done)
		t.Fatal("cancellation was not signalled")
	}
	replay, err := cancelOnce()
	idle := taskExecutionIdleForRecovery(t, s, f.task.ID)
	started.lifetime.close()
	close(done)
	final := <-result
	if err != nil || replay.State != ExecutionCancelled || !replay.TerminationUnconfirmed || idle != ErrBusy {
		t.Errorf("intermediate replay state=%s unconfirmed=%t idle=%v err=%v", replay.State, replay.TerminationUnconfirmed, idle, err)
	}
	if final.err != nil || final.exec.State != ExecutionCancelled || final.exec.TerminationUnconfirmed {
		t.Fatalf("settled cancellation state=%s unconfirmed=%t err=%v", final.exec.State, final.exec.TerminationUnconfirmed, final.err)
	}
	if got := okVal[Execution](t)(cancelOnce()); !reflect.DeepEqual(got, final.exec) {
		t.Fatal("settled replay changed")
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM cc_event WHERE task_id=? AND type='task.execution_cancel_requested'", f.task.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("cancel events=%d err=%v", count, err)
	}
}

func TestExecutionStartReplayAfterRestartAndCancellation(t *testing.T) {
	f := newLocalFixture(t)
	req, _, _, err := normalizeExecutionRequest(executionRequest(f.task, f.adapter, f.program, "echo", "synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	fp := okVal[string](t)(commandFingerprint("execution.start", struct {
		Project, Task string
		Request       ExecutionRequest
	}{"demo", f.task.ID, req}))
	s := f.store
	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "start", fp, "demo", f.task.ID, req))
	started.release()
	var path string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = okVal[*Store](t)(Open(path))
	defer s.Close()
	cancelled := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel", "demo", f.task.ID, started.Execution.ID, CancelExecution{}))
	replay := okVal[Execution](t)(s.Execute(ctx, mock, "start", "demo", f.task.ID, req))
	rows := okVal[[]Execution](t)(s.Executions(ctx, operator, "demo", f.task.ID))
	if len(rows) != 1 || cancelled.State != ExecutionCancelled || cancelled.TerminationUnconfirmed || !reflect.DeepEqual(replay, rows[0]) || !reflect.DeepEqual(replay, cancelled) {
		t.Fatalf("cancel=%s replay=%s executions=%d", cancelled.State, replay.State, len(rows))
	}
}

func TestMigrationV38ContainerReconfirmationSurvivesReopen(t *testing.T) {
	path, _ := buildP04LegacyV35Fixture(t)
	applyLegacyV36Migration3a605210(t, path)
	applyLegacyReleasedV37OnV36(t, path)
	s := okVal[*Store](t)(Open(path))
	t.Cleanup(func() { _ = s.Close() })
	mode := filepath.Join(t.TempDir(), "mode")
	rt := buildStatefulMockContainerRuntime(t, t.TempDir(), "podman", mode)
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: rt}); err != nil {
		t.Fatal(err)
	}
	const task = "p04-ctr-failed-125"
	cancel := func(key, status string, pending bool) {
		t.Helper()
		if err := os.WriteFile(mode, []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
		got := okVal[Execution](t)(s.CancelExecution(ctx, operator, key, "demo", task, "p04-exec-ctr-failed-125", CancelExecution{}))
		if got.TerminationUnconfirmed != pending || got.State != ExecutionFailed {
			t.Fatalf("%s: state=%s unconfirmed=%t", status, got.State, got.TerminationUnconfirmed)
		}
	}
	cancel("probe", "still-present", true)
	cancel("probe", "removed", true)
	requireError(t, taskExecutionIdleForRecovery(t, s, task), ErrBusy)
	cancel("fresh-probe", "removed", false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := okVal[*Store](t)(Open(path))
	defer reopened.Close()
	if err := taskExecutionIdleForRecovery(t, reopened, task); err != nil {
		t.Fatal(err)
	}
	requireError(t, taskExecutionIdleForRecovery(t, reopened, "p04-ctr-timeout"), ErrBusy)
}

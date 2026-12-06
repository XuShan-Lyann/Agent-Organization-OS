// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutoRecoveryWaitsForDurableTerminationAcrossStores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.db")
	owner := okVal[*Store](t)(Open(path))
	t.Cleanup(func() { _ = owner.Close() })
	okVal[Organization](t)(owner.CreateOrganization(ctx, operator, "org", "Demo organization"))
	okVal[Project](t)(owner.CreateProject(ctx, operator, "project", "demo", "Demo"))
	okVal[AgentIdentity](t)(owner.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"))
	if err := owner.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	observer := okVal[*Store](t)(Open(path))
	t.Cleanup(func() { _ = observer.Close() })

	task := mustTask(t)(owner.CreateTask(ctx, operator, "create-recovery", "demo", NewTask{
		ID: "durable-retry", Title: "Retryable", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
	}))
	running := start(t, owner, task)
	adapter, program := registerNamedLocalAdapter(t, owner, "recovery-local")
	request := executionRequest(running, adapter, program, "echo", "fixture")
	execution := okVal[executionStart](t)(owner.beginExecution(ctx, mock, "admit-recovery", "synthetic-execution", "demo", task.ID, request))
	t.Cleanup(execution.release)

	failed := mustTask(t)(observer.FailTask(ctx, mock, "report-recovery", "demo", task.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		Reason:       "fixture failed",
		Retryable:    true,
	}))
	if failed.State != FailedRetryable {
		t.Fatalf("failed task state = %q", failed.State)
	}
	report := okVal[AutoRecoveryReport](t)(observer.ReconcileAutoRecoveryOnce(ctx))
	if report.RetriedTasks != 0 {
		t.Fatalf("observer retried before durable termination: %+v", report)
	}

	final := okVal[Execution](t)(owner.finishExecution(ctx, mock, "admit-recovery", execution, executionOutcome{State: ExecutionCancelled}))
	if final.State != ExecutionCancelled {
		t.Fatalf("final execution state = %q", final.State)
	}
	report = okVal[AutoRecoveryReport](t)(observer.ReconcileAutoRecoveryOnce(ctx))
	if report.RetriedTasks != 1 {
		t.Fatalf("observer did not retry after confirmed termination: %+v", report)
	}
}

func TestAutoRecoveryRetainsRedactedAttemptFailure(t *testing.T) {
	s := setup(t)
	task := mustTask(t)(s.CreateTask(ctx, operator, "create-failure-audit", "demo", NewTask{
		ID: "failure-audit", Title: "Retryable", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
	}))
	running := start(t, s, task)
	const syntheticSecret = "fixture-secret-value"
	mustTask(t)(s.FailTask(ctx, mock, "report-failure-audit", "demo", task.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		Reason:       "upstream timed out token=" + syntheticSecret,
		Retryable:    true,
	}))
	report := okVal[AutoRecoveryReport](t)(s.ReconcileAutoRecoveryOnce(ctx))
	if report.RetriedTasks != 1 {
		t.Fatalf("retry report: %+v", report)
	}
	events := okVal[[]GovernanceEvent](t)(s.GovernanceEvents(ctx, operator, 0, 100))
	for _, event := range events {
		if event.SubjectID == task.ID && event.Action == "task.auto_retried" {
			if !strings.Contains(event.Detail, "upstream timed out") || !strings.Contains(event.Detail, "[REDACTED:credential]") || strings.Contains(event.Detail, syntheticSecret) {
				t.Fatalf("unexpected failure audit detail: %s", event.Detail)
			}
			return
		}
	}
	t.Fatal("automatic retry audit event was not recorded")
}

func TestExecutionTerminationMigrationKeepsUnsettledLegacyCancellationBlocked(t *testing.T) {
	s := setup(t)
	var path string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	adapter, program := registerNamedLocalAdapter(t, s, "migration-local")
	admit := func(id string) executionStart {
		t.Helper()
		task := start(t, s, create(t, s, id))
		execution := okVal[executionStart](t)(s.beginExecution(ctx, mock, "execute-"+id, "execution-"+id, "demo", id,
			executionRequest(task, adapter, program, "echo", "fixture")))
		okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-"+id, "demo", id, execution.Execution.ID, CancelExecution{}))
		return execution
	}
	confirmed := admit("legacy-confirmed")
	okVal[Execution](t)(s.finishExecution(ctx, mock, "execute-legacy-confirmed", confirmed, executionOutcome{State: ExecutionCancelled}))
	confirmed.release()
	unknown := admit("legacy-unknown")
	unknown.release()
	for _, statement := range []string{
		"DROP INDEX cc_execution_unconfirmed",
		"ALTER TABLE cc_execution DROP COLUMN termination_confirmed",
		"PRAGMA user_version = 35",
	} {
		if _, err := s.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := okVal[*Store](t)(Open(path))
	t.Cleanup(func() { _ = reopened.Close() })
	for _, item := range []struct {
		execution executionStart
		want      error
	}{
		{execution: confirmed},
		{execution: unknown, want: ErrBusy},
	} {
		tx := okVal[*sql.Tx](t)(reopened.db.BeginTx(ctx, nil))
		err := reopened.requireTaskExecutionIdle(ctx, tx, operator, "demo", item.execution.Execution.TaskID)
		_ = tx.Rollback()
		requireError(t, err, item.want)
	}
}

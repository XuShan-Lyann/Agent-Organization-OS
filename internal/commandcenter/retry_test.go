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
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestIdempotentRetryTransitionsBudgetAndTraceConsistency(t *testing.T) {
	s := setup(t)

	// Invalid MaxAttempts rejected at creation.
	_, err := s.CreateTask(ctx, operator, "bad-max-neg", "demo", NewTask{
		ID: "bad-neg", Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 5, MaxAttempts: -1,
	})
	requireError(t, err, ErrInvalid)
	_, err = s.CreateTask(ctx, operator, "bad-max-over", "demo", NewTask{
		ID: "bad-over", Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 5, MaxAttempts: MaxTaskAttempts + 1,
	})
	requireError(t, err, ErrInvalid)

	// Non-idempotent task even with MaxAttempts > 1 must enter failed_terminal on failure.
	nonIdemp := mustTask(t)(s.CreateTask(ctx, operator, "create-non-idemp", "demo", NewTask{
		ID: "non-idemp", Title: "Non-idempotent", Objective: "Run once", Acceptance: "Done", Budget: 10, MaxAttempts: 3, Idempotent: false,
	}))
	if nonIdemp.MaxAttempts != 3 || nonIdemp.AttemptNo != 0 {
		t.Fatalf("nonIdemp = %+v", nonIdemp)
	}
	nonIdempRun := start(t, s, nonIdemp)
	if nonIdempRun.AttemptNo != 1 {
		t.Fatalf("AttemptNo after first claim = %d, want 1", nonIdempRun.AttemptNo)
	}
	failedNonIdemp := mustTask(t)(s.FailTask(ctx, mock, "fail-non-idemp", "demo", nonIdemp.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: nonIdempRun.Version, LeaseID: nonIdempRun.LeaseID},
		Reason:       "side-effect already occurred",
		Retryable:    true,
		Usage:        2,
	}))
	if failedNonIdemp.State != FailedTerminal {
		t.Fatalf("non-idempotent failure state = %s, want failed_terminal", failedNonIdemp.State)
	}
	b := budgetSnapshot(t, s)
	if b.Spent != 2 || b.Reserved != 0 || b.Available != DefaultWorkspaceBudget-2 {
		t.Fatalf("budget after non-idempotent terminal failure = %+v", b)
	}
	_, err = s.RetryTask(ctx, operator, "retry-terminal", "demo", nonIdemp.ID, Versioned{Version: failedNonIdemp.Version})
	requireError(t, err, ErrConflict)
	_, err = s.Cancel(ctx, operator, "cancel-terminal", "demo", nonIdemp.ID, Versioned{Version: failedNonIdemp.Version})
	requireError(t, err, ErrConflict)

	// Idempotent task with MaxAttempts=2 transitions failed_retryable -> ready -> failed_terminal.
	idem := mustTask(t)(s.CreateTask(ctx, operator, "create-idem", "demo", NewTask{
		ID: "idem-task", Title: "Idempotent", Objective: "Retry up to 2", Acceptance: "Done", Budget: 10, MaxAttempts: 2, Idempotent: true,
	}))
	run1 := start(t, s, idem)
	fail1 := mustTask(t)(s.FailTask(ctx, mock, "fail-idem-1", "demo", idem.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: run1.Version, LeaseID: run1.LeaseID},
		Reason:       "transient upstream error",
		Retryable:    true,
		Usage:        3,
	}))
	if fail1.State != FailedRetryable || fail1.AttemptNo != 1 || fail1.FailureReason != "transient upstream error" {
		t.Fatalf("fail1 = %+v", fail1)
	}
	b = budgetSnapshot(t, s)
	if b.Spent != 5 || b.Reserved != 7 || b.Available != DefaultWorkspaceBudget-12 {
		t.Fatalf("budget during failed_retryable = %+v", b)
	}

	att, err := s.Attention(ctx, operator, "demo", AttentionRequest{Limit: 20})
	att = must(t, att, err)
	if len(att.Items) != 1 || att.Items[0].TaskID != idem.ID || att.Items[0].Reason != ReasonFailedRetryable || !slices.Contains(att.Items[0].Actions, ActionRetry) || !slices.Contains(att.Items[0].Actions, ActionReassign) {
		t.Fatalf("attention = %+v", att)
	}
	if _, err := s.ArchiveProject(ctx, operator, "archive-while-retryable", "demo", LifecycleCommand{Version: 1}); err == nil {
		t.Fatal("expected ArchiveProject to reject failed_retryable task holding reserved budget")
	} else {
		requireError(t, err, ErrLifecycle)
	}

	viewer := secondHuman(t, s, "retry-viewer", RoleViewer)
	_, err = s.RetryTask(ctx, viewer, "retry-viewer", "demo", idem.ID, Versioned{Version: fail1.Version})
	requireError(t, err, ErrDenied)
	_, err = s.RetryTask(ctx, mock, "retry-mock", "demo", idem.ID, Versioned{Version: fail1.Version})
	requireError(t, err, ErrDenied)

	retried := mustTask(t)(s.RetryTask(ctx, operator, "retry-idem-1", "demo", idem.ID, Versioned{Version: fail1.Version}))
	if retried.State != Ready || retried.AttemptNo != 1 || retried.FailureReason != "" {
		t.Fatalf("retried = %+v", retried)
	}
	// Budget reservation must remain unchanged (7 reserved), never double-charged on retry.
	b = budgetSnapshot(t, s)
	if b.Spent != 5 || b.Reserved != 7 {
		t.Fatalf("budget after RetryTask = %+v", b)
	}

	claimed2 := mustTask(t)(s.Claim(ctx, mock, "claim-idem-2", "demo", idem.ID, Claim{Version: retried.Version, LeaseSeconds: 60}))
	if claimed2.AttemptNo != 2 {
		t.Fatalf("AttemptNo on second claim = %d, want 2", claimed2.AttemptNo)
	}
	started2 := mustTask(t)(s.Start(ctx, mock, "start-idem-2", "demo", idem.ID, LeaseCommand{Version: claimed2.Version, LeaseID: claimed2.LeaseID}))
	fail2 := mustTask(t)(s.FailTask(ctx, mock, "fail-idem-2", "demo", idem.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: started2.Version, LeaseID: started2.LeaseID},
		Reason:       "exhausted retries",
		Retryable:    true,
		Usage:        2,
	}))
	if fail2.State != FailedTerminal || fail2.AttemptNo != 2 {
		t.Fatalf("fail2 = %+v", fail2)
	}
	b = budgetSnapshot(t, s)
	if b.Spent != 7 || b.Reserved != 0 || b.Available != DefaultWorkspaceBudget-7 {
		t.Fatalf("budget after max attempts terminal failure = %+v", b)
	}

	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	var idemTrace string
	for _, ev := range events {
		if ev.TaskID != idem.ID {
			continue
		}
		if idemTrace == "" {
			idemTrace = ev.TraceID
		} else if ev.TraceID != idemTrace {
			t.Fatalf("retry event trace mismatch: got %q, want %q (%+v)", ev.TraceID, idemTrace, ev)
		}
	}
	if idemTrace == "" {
		t.Fatal("missing events for retried task")
	}
}

func TestReassignEnforcesRegisteredMockStopsExecutionAndPreservesHandoff(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store

	mockB := Principal{TenantID: operator.TenantID, ActorID: "mock-b", Kind: Mock}
	if _, err := s.CreateAgent(ctx, operator, "agent-b", DefaultWorkspace, mockB.ActorID, "Second mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "reg-b", "demo", mockB.ActorID); err != nil {
		t.Fatal(err)
	}

	disabled := Principal{TenantID: operator.TenantID, ActorID: "mock-disabled", Kind: Mock}
	if _, err := s.CreateAgent(ctx, operator, "agent-dis", DefaultWorkspace, disabled.ActorID, "Disabled mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "reg-dis", "demo", disabled.ActorID); err != nil {
		t.Fatal(err)
	}
	agents, err := s.Agents(ctx, operator, DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	var disVer int64
	for _, ag := range agents {
		if ag.ID == disabled.ActorID {
			disVer = 1
		}
	}
	_ = disVer
	if _, err := s.DisableAgent(ctx, operator, "dis-agent", DefaultWorkspace, disabled.ActorID); err != nil {
		t.Fatal(err)
	}

	_, err = s.ReassignTask(ctx, operator, "reassign-unregistered", "demo", fixture.task.ID, ReassignRequest{
		Version: fixture.task.Version, TargetActor: "unknown-mock", Reason: "nope",
	})
	requireError(t, err, ErrDenied)

	_, err = s.ReassignTask(ctx, operator, "reassign-disabled", "demo", fixture.task.ID, ReassignRequest{
		Version: fixture.task.Version, TargetActor: disabled.ActorID, Reason: "disabled",
	})
	requireError(t, err, ErrDenied)

	done := make(chan executionOutcome, 1)
	go func() {
		execRec, execErr := s.Execute(ctx, mock, "exec-sleep-reassign", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "5000"))
		done <- executionOutcome{State: execRec.State, Error: func() string {
			if execErr != nil {
				return execErr.Error()
			}
			return ""
		}()}
	}()

	waitForRunning(t, s, fixture.task.ID)
	current := mustTask(t)(s.GetTask(ctx, operator, "demo", fixture.task.ID))
	reassigned := mustTask(t)(s.ReassignTask(ctx, operator, "reassign-running", "demo", fixture.task.ID, ReassignRequest{
		Version: current.Version, TargetActor: mockB.ActorID, Reason: "hand over to specialist",
	}))
	if reassigned.State != Ready || reassigned.Claimant != "" || reassigned.AssignedClaimant != mockB.ActorID {
		t.Fatalf("reassigned = %+v", reassigned)
	}

	select {
	case outcome := <-done:
		if outcome.State != ExecutionCancelled {
			t.Fatalf("expected running execution cancelled on reassign, got %+v", outcome)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after reassign")
	}

	// Original mock cannot claim a task explicitly reassigned to mock-b.
	_, err = s.Claim(ctx, mock, "claim-stolen", "demo", fixture.task.ID, Claim{Version: reassigned.Version, LeaseSeconds: 60})
	requireError(t, err, ErrDenied)

	claimedByB := mustTask(t)(s.Claim(ctx, mockB, "claim-b", "demo", fixture.task.ID, Claim{Version: reassigned.Version, LeaseSeconds: 60}))
	if claimedByB.Claimant != mockB.ActorID || claimedByB.AssignedClaimant != "" || claimedByB.AttemptNo != 2 {
		t.Fatalf("claimedByB = %+v", claimedByB)
	}

	// Human handoff blocks ReassignTask until ReleaseControl.
	held := mustTask(t)(s.TakeControl(ctx, operator, "hold-for-reassign", "demo", fixture.task.ID, HandoffRequest{
		Version: claimedByB.Version, Reason: "inspect first",
	}))
	_, err = s.ReassignTask(ctx, operator, "reassign-in-handoff", "demo", fixture.task.ID, ReassignRequest{
		Version: held.Version, TargetActor: mock.ActorID, Reason: "must fail while held",
	})
	requireError(t, err, ErrConflict)
}

func TestRetryReassignHTTPAndMigrationFromVersion22(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry-migration.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}

	for _, stmt := range []string{
		`ALTER TABLE cc_task DROP COLUMN failure_reason`,
		`ALTER TABLE cc_task DROP COLUMN assigned_claimant`,
		`ALTER TABLE cc_task DROP COLUMN idempotent`,
		`ALTER TABLE cc_task DROP COLUMN max_attempts`,
		`ALTER TABLE cc_task DROP COLUMN attempt_no`,
		`PRAGMA user_version = 22`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	fkRows, err := reopened.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		t.Fatal("unexpected foreign_key_check violation after v22->v23 migration")
	}

	task := mustTask(t)(reopened.CreateTask(ctx, operator, "create-http-retry", "demo", NewTask{
		ID: "http-retry", Title: "HTTP retry", Objective: "Fail and retry", Acceptance: "Complete", Budget: 10, MaxAttempts: 2, Idempotent: true,
	}))
	running := start(t, reopened, task)

	mockHandler := NewHTTPHandler(reopened, func(r *http.Request) (Principal, error) {
		return mock, nil
	})
	humanHandler := NewHTTPHandler(reopened, func(r *http.Request) (Principal, error) {
		return operator, nil
	})

	failBody, _ := json.Marshal(FailureReport{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		Reason:       "network blip",
		Retryable:    true,
		Usage:        1,
	})
	failReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+task.ID+"/fail", bytes.NewReader(failBody))
	failReq.Header.Set("Content-Type", "application/json")
	failReq.Header.Set("Idempotency-Key", "http-fail-1")
	failRec := httptest.NewRecorder()
	mockHandler.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusOK {
		t.Fatalf("fail status=%d body=%s", failRec.Code, failRec.Body.String())
	}
	var failed Task
	if err := json.Unmarshal(failRec.Body.Bytes(), &failed); err != nil || failed.State != FailedRetryable {
		t.Fatalf("failed=%+v err=%v", failed, err)
	}

	retryBody, _ := json.Marshal(Versioned{Version: failed.Version})
	retryReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+task.ID+"/retry", bytes.NewReader(retryBody))
	retryReq.Header.Set("Content-Type", "application/json")
	retryReq.Header.Set("Idempotency-Key", "http-retry-1")
	retryRec := httptest.NewRecorder()
	humanHandler.ServeHTTP(retryRec, retryReq)
	if retryRec.Code != http.StatusOK {
		t.Fatalf("retry status=%d body=%s", retryRec.Code, retryRec.Body.String())
	}
	var retried Task
	if err := json.Unmarshal(retryRec.Body.Bytes(), &retried); err != nil || retried.State != Ready {
		t.Fatalf("retried=%+v err=%v", retried, err)
	}

	reassignBody, _ := json.Marshal(ReassignRequest{Version: retried.Version, TargetActor: mock.ActorID, Reason: "assign back"})
	reassignReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+task.ID+"/reassign", bytes.NewReader(reassignBody))
	reassignReq.Header.Set("Content-Type", "application/json")
	reassignReq.Header.Set("Idempotency-Key", "http-reassign-1")
	reassignRec := httptest.NewRecorder()
	humanHandler.ServeHTTP(reassignRec, reassignReq)
	if reassignRec.Code != http.StatusOK {
		t.Fatalf("reassign status=%d body=%s", reassignRec.Code, reassignRec.Body.String())
	}

	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	if !allowed[http.MethodPost+" "+"/v1/projects/{project}/tasks/{task}/retry"] || !allowed[http.MethodPost+" "+"/v1/projects/{project}/tasks/{task}/reassign"] {
		t.Fatal("retry or reassign route missing from HostRoutes")
	}
	if allowed[http.MethodPost+" "+"/v1/projects/{project}/tasks/{task}/fail"] {
		t.Fatal("mock fail route must not be host-allowlisted")
	}
}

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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func gateTestHash(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func TestConditionalGateBranchesAndAutoCancelReleasesBudget(t *testing.T) {
	s := setup(t)
	worker := mock

	// Case 1: root completes -> on_completed unlocks, on_failed_terminal auto-cancels
	// and releases its reserved budget; on_any_terminal join unlocks once both
	// branches reach terminal states.
	t.Run("completed_branch_auto_cancels_fallback_and_unlocks_join", func(t *testing.T) {
		p, err := s.CreateProject(ctx, operator, "proj-complete", "branch-complete", "Branch Complete")
		p = must(t, p, err)
		if err := s.RegisterMock(ctx, operator, "mock-c", p.ID, worker.ActorID); err != nil {
			t.Fatal(err)
		}
		budgetBefore, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
		budgetBefore = must(t, budgetBefore, err)

		root := mustTask(t)(s.CreateTask(ctx, operator, "c-root", p.ID, NewTask{
			ID: "root", Title: "Root", Objective: "Run root", Acceptance: "Approved", Budget: 10,
		}))
		happy := mustTask(t)(s.CreateTask(ctx, operator, "c-happy", p.ID, NewTask{
			ID: "happy", Title: "Happy", Objective: "Run on success", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnCompleted}},
			Budget:          15,
		}))
		fallback := mustTask(t)(s.CreateTask(ctx, operator, "c-fallback", p.ID, NewTask{
			ID: "fallback", Title: "Fallback", Objective: "Run on failure", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnFailedTerminal}},
			Budget:          20,
		}))
		join := mustTask(t)(s.CreateTask(ctx, operator, "c-join", p.ID, NewTask{
			ID: "join", Title: "Join", Objective: "Finalize", Acceptance: "Approved",
			DependencyGates: []DependencyGate{
				{DependsOn: "happy", Condition: DependencyOnAnyTerminal},
				{DependsOn: "fallback", Condition: DependencyOnAnyTerminal},
			},
			Budget: 5,
		}))
		if happy.State != Blocked || fallback.State != Blocked || join.State != Blocked {
			t.Fatalf("unexpected initial states: happy=%s fallback=%s join=%s", happy.State, fallback.State, join.State)
		}

		// Rejected is NOT terminal: all dependents stay blocked.
		claimed := mustTask(t)(s.Claim(ctx, worker, "c-claim", p.ID, root.ID, Claim{Version: root.Version, LeaseSeconds: 60}))
		started := mustTask(t)(s.Start(ctx, worker, "c-start", p.ID, root.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID}))
		submitted := mustTask(t)(s.SubmitResult(ctx, worker, "c-submit-1", p.ID, root.ID, Result{
			LeaseCommand: LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
			ArtifactHash: gateTestHash("v1"), Evidence: "first attempt", Usage: 2,
		}))
		rejected := mustTask(t)(s.Review(ctx, operator, "c-reject", p.ID, root.ID, Review{
			Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: false, Reason: "needs revision",
		}))
		if rejected.State != Rejected {
			t.Fatalf("expected rejected, got %s", rejected.State)
		}
		for _, id := range []string{"happy", "fallback", "join"} {
			if got := mustTask(t)(s.GetTask(ctx, operator, p.ID, id)); got.State != Blocked {
				t.Fatalf("task %s should remain blocked while prerequisite is rejected, got %s", id, got.State)
			}
		}

		// Reopen, claim, resubmit, and approve root.
		reopened := mustTask(t)(s.RequestRevision(ctx, operator, "c-reopen", p.ID, root.ID, Revision{Version: rejected.Version, Reason: "fix"}))
		reclaimed := mustTask(t)(s.Claim(ctx, worker, "c-reclaim", p.ID, root.ID, Claim{Version: reopened.Version, LeaseSeconds: 60}))
		restarted := mustTask(t)(s.Start(ctx, worker, "c-restart", p.ID, root.ID, LeaseCommand{Version: reclaimed.Version, LeaseID: reclaimed.LeaseID}))
		resubmitted := mustTask(t)(s.SubmitResult(ctx, worker, "c-submit-2", p.ID, root.ID, Result{
			LeaseCommand: LeaseCommand{Version: restarted.Version, LeaseID: restarted.LeaseID},
			ArtifactHash: gateTestHash("v2"), Evidence: "fixed", Usage: 3,
		}))
		mustTask(t)(s.Review(ctx, operator, "c-approve", p.ID, root.ID, Review{
			Version: resubmitted.Version, ArtifactVersion: resubmitted.ArtifactVersion, ArtifactHash: resubmitted.ArtifactHash, Approve: true, Reason: "approved",
		}))

		gotHappy := mustTask(t)(s.GetTask(ctx, operator, p.ID, "happy"))
		gotFallback := mustTask(t)(s.GetTask(ctx, operator, p.ID, "fallback"))
		gotJoin := mustTask(t)(s.GetTask(ctx, operator, p.ID, "join"))
		if gotHappy.State != Ready {
			t.Fatalf("expected happy=ready, got %s", gotHappy.State)
		}
		if gotFallback.State != Cancelled {
			t.Fatalf("expected fallback=cancelled, got %s", gotFallback.State)
		}
		if gotJoin.State != Blocked {
			t.Fatalf("expected join=blocked until happy finishes, got %s", gotJoin.State)
		}

		// Fallback's 20 units were released; root spent 5 and released 5; happy (15) + join (5) = 20 reserved.
		budgetMid, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
		budgetMid = must(t, budgetMid, err)
		if budgetMid.Spent != budgetBefore.Spent+5 {
			t.Fatalf("spent=%d want %d", budgetMid.Spent, budgetBefore.Spent+5)
		}
		if budgetMid.Reserved != budgetBefore.Reserved+20 {
			t.Fatalf("reserved=%d want %d", budgetMid.Reserved, budgetBefore.Reserved+20)
		}

		// Complete happy -> join unlocks because both happy (completed) and fallback (cancelled) are terminal.
		hc := mustTask(t)(s.Claim(ctx, worker, "c-h-claim", p.ID, gotHappy.ID, Claim{Version: gotHappy.Version, LeaseSeconds: 60}))
		hs := mustTask(t)(s.Start(ctx, worker, "c-h-start", p.ID, gotHappy.ID, LeaseCommand{Version: hc.Version, LeaseID: hc.LeaseID}))
		hr := mustTask(t)(s.SubmitResult(ctx, worker, "c-h-submit", p.ID, gotHappy.ID, Result{
			LeaseCommand: LeaseCommand{Version: hs.Version, LeaseID: hs.LeaseID},
			ArtifactHash: gateTestHash("happy"), Evidence: "ok", Usage: 5,
		}))
		mustTask(t)(s.Review(ctx, operator, "c-h-approve", p.ID, gotHappy.ID, Review{
			Version: hr.Version, ArtifactVersion: hr.ArtifactVersion, ArtifactHash: hr.ArtifactHash, Approve: true, Reason: "ok",
		}))

		gotJoin = mustTask(t)(s.GetTask(ctx, operator, p.ID, "join"))
		if gotJoin.State != Ready {
			t.Fatalf("expected join=ready after happy completed and fallback cancelled, got %s", gotJoin.State)
		}
	})

	// Case 2: root fails terminally -> happy AND its child cascade to cancelled
	// (releasing all dead branch budget), while fallback unlocks to ready.
	t.Run("failed_terminal_cascades_cancel_and_unlocks_fallback", func(t *testing.T) {
		p, err := s.CreateProject(ctx, operator, "proj-fail", "branch-fail", "Branch Fail")
		p = must(t, p, err)
		if err := s.RegisterMock(ctx, operator, "mock-f", p.ID, worker.ActorID); err != nil {
			t.Fatal(err)
		}
		budgetBefore, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
		budgetBefore = must(t, budgetBefore, err)

		root := mustTask(t)(s.CreateTask(ctx, operator, "f-root", p.ID, NewTask{
			ID: "root", Title: "Root", Objective: "Run root", Acceptance: "Approved", Budget: 10,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "f-happy", p.ID, NewTask{
			ID: "happy", Title: "Happy", Objective: "Success path", Acceptance: "Approved",
			Dependencies: []string{"root"}, Budget: 12,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "f-child", p.ID, NewTask{
			ID: "happy-child", Title: "Happy child", Objective: "Downstream success", Acceptance: "Approved",
			Dependencies: []string{"happy"}, Budget: 18,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "f-fallback", p.ID, NewTask{
			ID: "fallback", Title: "Fallback", Objective: "Recovery path", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnFailedTerminal}},
			Budget:          7,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "f-on-cancel", p.ID, NewTask{
			ID: "on-happy-cancel", Title: "On Happy Cancel", Objective: "Cleanup after cascade", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "happy-child", Condition: DependencyOnCancelled}},
			Budget:          3,
		}))

		claimed := mustTask(t)(s.Claim(ctx, worker, "f-claim", p.ID, root.ID, Claim{Version: root.Version, LeaseSeconds: 60}))
		started := mustTask(t)(s.Start(ctx, worker, "f-start", p.ID, root.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID}))
		failed := mustTask(t)(s.FailTask(ctx, worker, "f-fail", p.ID, root.ID, FailureReport{
			LeaseCommand: LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
			Reason:       "fatal error", Retryable: false, Usage: 4,
		}))
		if failed.State != FailedTerminal {
			t.Fatalf("expected failed_terminal, got %s", failed.State)
		}

		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "happy")).State; st != Cancelled {
			t.Fatalf("expected happy=cancelled, got %s", st)
		}
		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "happy-child")).State; st != Cancelled {
			t.Fatalf("expected happy-child=cancelled, got %s", st)
		}
		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "fallback")).State; st != Ready {
			t.Fatalf("expected fallback=ready, got %s", st)
		}
		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "on-happy-cancel")).State; st != Ready {
			t.Fatalf("expected on-happy-cancel=ready after cascade, got %s", st)
		}

		// Reserved should only hold fallback (7) + on-happy-cancel (3) = 10; root spent 4 and released 6; happy (12) + happy-child (18) released.
		budgetAfter, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
		budgetAfter = must(t, budgetAfter, err)
		if budgetAfter.Spent != budgetBefore.Spent+4 {
			t.Fatalf("spent=%d want %d", budgetAfter.Spent, budgetBefore.Spent+4)
		}
		if budgetAfter.Reserved != budgetBefore.Reserved+10 {
			t.Fatalf("reserved=%d want %d", budgetAfter.Reserved, budgetBefore.Reserved+10)
		}
	})

	// Case 3: root cancelled by human -> on_cancelled unlocks, on_completed and on_failed_terminal auto-cancel.
	t.Run("human_cancel_unlocks_on_cancelled_and_cancels_others", func(t *testing.T) {
		p, err := s.CreateProject(ctx, operator, "proj-cancel", "branch-cancel", "Branch Cancel")
		p = must(t, p, err)
		root := mustTask(t)(s.CreateTask(ctx, operator, "x-root", p.ID, NewTask{
			ID: "root", Title: "Root", Objective: "Run root", Acceptance: "Approved", Budget: 10,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "x-comp", p.ID, NewTask{
			ID: "comp", Title: "On Complete", Objective: "Success", Acceptance: "Approved",
			Dependencies: []string{"root"}, Budget: 10,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "x-fail", p.ID, NewTask{
			ID: "fail", Title: "On Fail", Objective: "Failure", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnFailedTerminal}}, Budget: 10,
		}))
		mustTask(t)(s.CreateTask(ctx, operator, "x-canc", p.ID, NewTask{
			ID: "canc", Title: "On Cancel", Objective: "Rollback", Acceptance: "Approved",
			DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnCancelled}}, Budget: 10,
		}))

		mustTask(t)(s.Cancel(ctx, operator, "x-do-cancel", p.ID, root.ID, Versioned{Version: root.Version}))

		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "comp")).State; st != Cancelled {
			t.Fatalf("expected comp=cancelled, got %s", st)
		}
		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "fail")).State; st != Cancelled {
			t.Fatalf("expected fail=cancelled, got %s", st)
		}
		if st := mustTask(t)(s.GetTask(ctx, operator, p.ID, "canc")).State; st != Ready {
			t.Fatalf("expected canc=ready, got %s", st)
		}
	})
}

func TestConditionalGateValidationCycleAndDeadOnArrival(t *testing.T) {
	s := setup(t)
	p, err := s.CreateProject(ctx, operator, "proj-val", "gate-val", "Gate Validation")
	p = must(t, p, err)
	root := mustTask(t)(s.CreateTask(ctx, operator, "v-root", p.ID, NewTask{
		ID: "root", Title: "Root", Objective: "Run", Acceptance: "Ok", Budget: 10,
	}))

	// Invalid condition rejected.
	if _, err := s.CreateTask(ctx, operator, "v-bad-cond", p.ID, NewTask{
		ID: "bad-cond", Title: "Bad", Objective: "Bad", Acceptance: "Ok", Budget: 5,
		DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyCondition("on_magic")}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown condition, got %v", err)
	}

	// Duplicate prerequisite across Dependencies and DependencyGates rejected.
	if _, err := s.CreateTask(ctx, operator, "v-dup", p.ID, NewTask{
		ID: "dup", Title: "Dup", Objective: "Dup", Acceptance: "Ok", Budget: 5,
		Dependencies:    []string{"root"},
		DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnCompleted}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate prerequisite, got %v", err)
	}

	// Cancel root so it is terminal Cancelled.
	mustTask(t)(s.Cancel(ctx, operator, "v-cancel-root", p.ID, root.ID, Versioned{Version: root.Version}))
	budgetBefore, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetBefore = must(t, budgetBefore, err)

	// Dead-on-arrival gate rejected with ErrConflict without reserving budget.
	if _, err := s.CreateTask(ctx, operator, "v-dead", p.ID, NewTask{
		ID: "dead", Title: "Dead", Objective: "Dead", Acceptance: "Ok", Budget: 15,
		DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnCompleted}},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for dead-on-arrival gate, got %v", err)
	}
	budgetAfter, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetAfter = must(t, budgetAfter, err)
	if budgetAfter.Reserved != budgetBefore.Reserved {
		t.Fatalf("dead-on-arrival task must not reserve budget: before=%d after=%d", budgetBefore.Reserved, budgetAfter.Reserved)
	}

	// Already-satisfied gate at creation time starts Ready immediately.
	satisfied := mustTask(t)(s.CreateTask(ctx, operator, "v-sat", p.ID, NewTask{
		ID: "sat", Title: "Satisfied", Objective: "Run", Acceptance: "Ok", Budget: 5,
		DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnCancelled}},
	}))
	if satisfied.State != Ready {
		t.Fatalf("expected already-satisfied conditional task to start ready, got %s", satisfied.State)
	}
}

func TestConditionalGateHTTPAndGraphContract(t *testing.T) {
	s := setup(t)
	p, err := s.CreateProject(ctx, operator, "proj-http", "gate-http", "Gate HTTP")
	p = must(t, p, err)
	mustTask(t)(s.CreateTask(ctx, operator, "h-root", p.ID, NewTask{
		ID: "root", Title: "Root", Objective: "Run", Acceptance: "Ok", Budget: 10,
	}))

	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) { return operator, nil })

	body, _ := json.Marshal(NewTask{
		ID: "fallback", Title: "Fallback", Objective: "Recover", Acceptance: "Ok", Budget: 10,
		DependencyGates: []DependencyGate{{DependsOn: "root", Condition: DependencyOnFailedTerminal}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/"+p.ID+"/tasks", bytes.NewReader(body))
	req.Header.Set("Idempotency-Key", "http-gate-create")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST task status=%d body=%s", rec.Code, rec.Body.String())
	}

	gReq := httptest.NewRequest(http.MethodGet, "/v1/projects/"+p.ID+"/graph", nil)
	gRec := httptest.NewRecorder()
	h.ServeHTTP(gRec, gReq)
	if gRec.Code != http.StatusOK {
		t.Fatalf("GET graph status=%d body=%s", gRec.Code, gRec.Body.String())
	}
	var graph Graph
	if err := json.Unmarshal(gRec.Body.Bytes(), &graph); err != nil {
		t.Fatalf("decode graph: %v", err)
	}
	if len(graph.Dependencies) != 1 || graph.Dependencies[0].TaskID != "fallback" || graph.Dependencies[0].DependsOn != "root" || graph.Dependencies[0].Condition != DependencyOnFailedTerminal {
		t.Fatalf("unexpected graph dependencies: %+v", graph.Dependencies)
	}
}

func TestDependencyConditionMigrationFromVersion26(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v26.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatalf("org: %v", err)
	}
	p, err := s.CreateProject(ctx, operator, "mig-proj", "mig-gate", "Migration Gate")
	p = must(t, p, err)
	mustTask(t)(s.CreateTask(ctx, operator, "mig-t1", p.ID, NewTask{
		ID: "t1", Title: "T1", Objective: "One", Acceptance: "Ok", Budget: 10,
	}))
	mustTask(t)(s.CreateTask(ctx, operator, "mig-t2", p.ID, NewTask{
		ID: "t2", Title: "T2", Objective: "Two", Acceptance: "Ok", Dependencies: []string{"t1"}, Budget: 10,
	}))
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Simulate a v26 database without cc_dependency.condition.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	for _, stmt := range []string{
		`PRAGMA foreign_keys = OFF`,
		`CREATE TABLE cc_dependency_v26 (
			tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
			depends_on TEXT NOT NULL, CHECK(task_id <> depends_on),
			PRIMARY KEY(tenant_id, project_id, task_id, depends_on),
			FOREIGN KEY(tenant_id, project_id, task_id) REFERENCES cc_task(tenant_id, project_id, id),
			FOREIGN KEY(tenant_id, project_id, depends_on) REFERENCES cc_task(tenant_id, project_id, id)
		)`,
		`INSERT INTO cc_dependency_v26(tenant_id,project_id,task_id,depends_on) SELECT tenant_id,project_id,task_id,depends_on FROM cc_dependency`,
		`DROP TABLE cc_dependency`,
		`ALTER TABLE cc_dependency_v26 RENAME TO cc_dependency`,
		`PRAGMA user_version = 26`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("downgrade %q: %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen migrated: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("user_version=%d err=%v, want %d", version, err, currentSchemaVersion)
	}
	graph, err := reopened.TaskGraph(ctx, operator, p.ID)
	graph = must(t, graph, err)
	if len(graph.Dependencies) != 1 || graph.Dependencies[0].Condition != DependencyOnCompleted {
		t.Fatalf("existing edge should default to on_completed, got %+v", graph.Dependencies)
	}
}

func TestDerivedDependencyTransitionsUsePlatformActor(t *testing.T) {
	s := setup(t)
	worker := mock
	root := mustTask(t)(s.CreateTask(ctx, operator, "m1-root", "demo", NewTask{
		ID: "m1-root", Title: "Root", Objective: "Run", Acceptance: "Approved", Budget: 10,
	}))
	happy := mustTask(t)(s.CreateTask(ctx, operator, "m1-happy", "demo", NewTask{
		ID: "m1-happy", Title: "Happy", Objective: "On complete", Acceptance: "Approved",
		Dependencies: []string{root.ID}, Budget: 12,
	}))
	fallback := mustTask(t)(s.CreateTask(ctx, operator, "m1-fallback", "demo", NewTask{
		ID: "m1-fallback", Title: "Fallback", Objective: "On fail", Acceptance: "Approved",
		DependencyGates: []DependencyGate{{DependsOn: root.ID, Condition: DependencyOnFailedTerminal}},
		Budget:          8,
	}))

	started := start(t, s, root)
	_, err := s.FailTask(ctx, worker, "m1-fail-root", "demo", root.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
		Reason:       "simulated terminal error",
		Retryable:    false,
	})
	if err != nil {
		t.Fatal(err)
	}

	gotHappy := mustTask(t)(s.GetTask(ctx, operator, "demo", happy.ID))
	if gotHappy.State != Cancelled || !strings.Contains(gotHappy.FailureReason, root.ID) || !strings.Contains(gotHappy.FailureReason, string(FailedTerminal)) || !strings.Contains(gotHappy.FailureReason, string(DependencyOnCompleted)) {
		t.Fatalf("gotHappy = %+v, want cancelled with structured prerequisite FailureReason", gotHappy)
	}
	gotFallback := mustTask(t)(s.GetTask(ctx, operator, "demo", fallback.ID))
	if gotFallback.State != Ready {
		t.Fatalf("gotFallback = %+v, want ready", gotFallback)
	}

	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	var foundCancelEvent, foundReadyEvent, foundRootFailEvent bool
	for _, ev := range events {
		switch {
		case ev.TaskID == root.ID && ev.Type == "task.failed_terminal":
			foundRootFailEvent = true
			if ev.Actor != "mock_harness:mock-1" {
				t.Fatalf("root fail actor = %q, want mock_harness:mock-1", ev.Actor)
			}
		case ev.TaskID == happy.ID && ev.Type == "task.cancelled":
			foundCancelEvent = true
			if ev.Actor != "platform:state-machine" {
				t.Fatalf("derived cancel actor = %q, want platform:state-machine", ev.Actor)
			}
		case ev.TaskID == fallback.ID && ev.Type == "task.ready":
			foundReadyEvent = true
			if ev.Actor != "platform:state-machine" {
				t.Fatalf("derived ready actor = %q, want platform:state-machine", ev.Actor)
			}
		}
	}
	if !foundRootFailEvent || !foundCancelEvent || !foundReadyEvent {
		t.Fatalf("missing expected events: root=%v cancel=%v ready=%v", foundRootFailEvent, foundCancelEvent, foundReadyEvent)
	}

	budgetEvents, err := s.BudgetEvents(ctx, operator, DefaultWorkspace, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var foundBudgetRelease bool
	for _, be := range budgetEvents {
		if be.TaskID == happy.ID && be.Type == "released" {
			foundBudgetRelease = true
			if be.Actor != "platform:state-machine" {
				t.Fatalf("derived budget release actor = %q, want platform:state-machine", be.Actor)
			}
		}
	}
	if !foundBudgetRelease {
		t.Fatalf("missing budget release event for %s: %+v", happy.ID, budgetEvents)
	}

	facts, err := s.TaskFacts(ctx, operator, "demo", happy.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range facts.HarnessEvents.Events {
		if ev.Type == "task.cancelled" && ev.Actor != "platform:state-machine" {
			t.Fatalf("facts cancel event actor = %q, want platform:state-machine", ev.Actor)
		}
	}
}

func TestMigrationReconcilesHistoricalBlockedTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reconcile-v26.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateOrganization(ctx, operator, "rec-org", "Org"); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, operator, "rec-proj", "demo", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	root := mustTask(t)(s.CreateTask(ctx, operator, "rec-root", p.ID, NewTask{
		ID: "rec-root", Title: "Root", Objective: "Root", Acceptance: "Approved", Budget: 10,
	}))
	child1 := mustTask(t)(s.CreateTask(ctx, operator, "rec-child1", p.ID, NewTask{
		ID: "rec-child1", Title: "Child1", Objective: "C1", Acceptance: "Approved",
		Dependencies: []string{root.ID}, Budget: 15,
	}))
	child2 := mustTask(t)(s.CreateTask(ctx, operator, "rec-child2", p.ID, NewTask{
		ID: "rec-child2", Title: "Child2", Objective: "C2", Acceptance: "Approved",
		Dependencies: []string{child1.ID}, Budget: 20,
	}))
	completedRoot := mustTask(t)(s.CreateTask(ctx, operator, "rec-done-root", p.ID, NewTask{
		ID: "rec-done-root", Title: "Done Root", Objective: "Done", Acceptance: "Approved", Budget: 5,
	}))
	unlockChild := mustTask(t)(s.CreateTask(ctx, operator, "rec-unlock", p.ID, NewTask{
		ID: "rec-unlock", Title: "Unlock Child", Objective: "Unlock", Acceptance: "Approved",
		Dependencies: []string{completedRoot.ID}, Budget: 5,
	}))

	// Also create an archived project and a cancelled project with blocked
	// tasks to ensure migration leaves both terminal project states read-only.
	archProj, err := s.CreateProject(ctx, operator, "arch-proj", "archived-p", "Archived")
	if err != nil {
		t.Fatal(err)
	}
	archRoot := mustTask(t)(s.CreateTask(ctx, operator, "arch-root", archProj.ID, NewTask{
		ID: "arch-root", Title: "Arch Root", Objective: "R", Acceptance: "Approved", Budget: 5,
	}))
	archBlocked := mustTask(t)(s.CreateTask(ctx, operator, "arch-blk", archProj.ID, NewTask{
		ID: "arch-blk", Title: "Arch Blk", Objective: "B", Acceptance: "Approved",
		Dependencies: []string{archRoot.ID}, Budget: 5,
	}))
	if _, err := s.ArchiveProject(ctx, operator, "archive-p", archProj.ID, LifecycleCommand{Version: archProj.Version}); err != nil {
		t.Fatal(err)
	}
	cancProj, err := s.CreateProject(ctx, operator, "canc-proj", "cancelled-p", "Cancelled")
	if err != nil {
		t.Fatal(err)
	}
	cancRoot := mustTask(t)(s.CreateTask(ctx, operator, "canc-root", cancProj.ID, NewTask{
		ID: "canc-root", Title: "Canc Root", Objective: "R", Acceptance: "Approved", Budget: 5,
	}))
	cancBlocked := mustTask(t)(s.CreateTask(ctx, operator, "canc-blk", cancProj.ID, NewTask{
		ID: "canc-blk", Title: "Canc Blk", Objective: "B", Acceptance: "Approved",
		Dependencies: []string{cancRoot.ID}, Budget: 5,
	}))
	if _, err := s.CancelProject(ctx, operator, "cancel-p", cancProj.ID, LifecycleCommand{Version: cancProj.Version}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	for _, stmt := range []string{
		`PRAGMA foreign_keys = OFF`,
		// Simulate legacy v26 state: rec-root is failed_terminal, while rec-child1
		// and rec-child2 remained blocked with their budget still reserved.
		`UPDATE cc_task SET state='failed_terminal', version=version+1 WHERE project_id='demo' AND id='rec-root'`,
		`UPDATE cc_task_allocation SET reserved_units=0 WHERE project_id='demo' AND task_id='rec-root'`,
		`UPDATE cc_workspace_budget SET reserved_units=reserved_units-10 WHERE workspace_id='default'`,
		// Simulate completed prereq whose child remained blocked prior to reconciliation.
		`UPDATE cc_task SET state='completed', version=version+1 WHERE project_id='demo' AND id='rec-done-root'`,
		// Simulate archived and cancelled projects having legacy blocked children.
		`UPDATE cc_task SET state='failed_terminal' WHERE project_id='archived-p' AND id='arch-root'`,
		`UPDATE cc_task SET state='blocked' WHERE project_id='cancelled-p' AND id='canc-blk'`,
		// Downgrade cc_dependency to v26.
		`CREATE TABLE cc_dependency_v26 (
			tenant_id TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
			depends_on TEXT NOT NULL, CHECK(task_id <> depends_on),
			PRIMARY KEY(tenant_id, project_id, task_id, depends_on),
			FOREIGN KEY(tenant_id, project_id, task_id) REFERENCES cc_task(tenant_id, project_id, id),
			FOREIGN KEY(tenant_id, project_id, depends_on) REFERENCES cc_task(tenant_id, project_id, id)
		)`,
		`INSERT INTO cc_dependency_v26(tenant_id,project_id,task_id,depends_on) SELECT tenant_id,project_id,task_id,depends_on FROM cc_dependency`,
		`DROP TABLE cc_dependency`,
		`ALTER TABLE cc_dependency_v26 RENAME TO cc_dependency`,
		`PRAGMA user_version = 26`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("stmt %q: %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("user_version=%d err=%v, want %d", version, err, currentSchemaVersion)
	}
	gotC1 := mustTask(t)(reopened.GetTask(ctx, operator, p.ID, child1.ID))
	gotC2 := mustTask(t)(reopened.GetTask(ctx, operator, p.ID, child2.ID))
	if gotC1.State != Cancelled || gotC2.State != Cancelled {
		t.Fatalf("reconciled states c1=%s c2=%s, want both cancelled", gotC1.State, gotC2.State)
	}
	if !strings.Contains(gotC1.FailureReason, root.ID) || !strings.Contains(gotC2.FailureReason, child1.ID) {
		t.Fatalf("expected prerequisite detail in FailureReason after reconciliation: c1=%q c2=%q", gotC1.FailureReason, gotC2.FailureReason)
	}
	gotUnlock := mustTask(t)(reopened.GetTask(ctx, operator, p.ID, unlockChild.ID))
	if gotUnlock.State != Ready {
		t.Fatalf("unlockChild state = %s, want ready", gotUnlock.State)
	}
	// V39 releases archived-p (10), independently of the v26 child reconciliation.
	// Only done-root (5) and unlock (5) retain their allocations.
	budget, err := reopened.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budget = must(t, budget, err)
	if budget.Reserved != 10 {
		t.Fatalf("budget.Reserved = %d, want 10", budget.Reserved)
	}
	events := mustEvents(t)(reopened.Events(ctx, operator, p.ID, 0, 100))
	var c1Cancel, c2Cancel, unlockReady bool
	for _, ev := range events {
		if ev.TaskID == child1.ID && ev.Type == "task.cancelled" && ev.Actor == "platform:state-machine" {
			c1Cancel = true
		}
		if ev.TaskID == child2.ID && ev.Type == "task.cancelled" && ev.Actor == "platform:state-machine" {
			c2Cancel = true
		}
		if ev.TaskID == unlockChild.ID && ev.Type == "task.ready" && ev.Actor == "platform:state-machine" {
			unlockReady = true
		}
	}
	if !c1Cancel || !c2Cancel || !unlockReady {
		t.Fatalf("missing platform events: c1=%v c2=%v unlock=%v events=%+v", c1Cancel, c2Cancel, unlockReady, events)
	}
	// Archived and cancelled projects' blocked tasks must remain untouched.
	gotArch := mustTask(t)(reopened.GetTask(ctx, operator, archProj.ID, archBlocked.ID))
	if gotArch.State != Blocked {
		t.Fatalf("archived project task changed state to %s, want blocked", gotArch.State)
	}
	gotCanc := mustTask(t)(reopened.GetTask(ctx, operator, cancProj.ID, cancBlocked.ID))
	if gotCanc.State != Blocked {
		t.Fatalf("cancelled project task changed state to %s, want blocked", gotCanc.State)
	}
}

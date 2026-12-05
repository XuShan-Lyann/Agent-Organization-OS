// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRuntimeTaskDependenciesUpdateAndStateTransition(t *testing.T) {
	s := setup(t)
	t1 := mustTask(t)(s.CreateTask(ctx, operator, "t1", "demo", NewTask{
		ID: "dyn-1", Title: "First", Objective: "obj", Acceptance: "acc", Budget: 100,
	}))
	t2 := mustTask(t)(s.CreateTask(ctx, operator, "t2", "demo", NewTask{
		ID: "dyn-2", Title: "Second", Objective: "obj", Acceptance: "acc", Budget: 100,
	}))
	if t2.State != Ready {
		t.Fatalf("expected initial Ready, got %s", t2.State)
	}

	// Dynamically add dependency dyn-2 -> dyn-1; state transitions Ready -> Blocked.
	updated, err := s.UpdateTaskDependencies(ctx, operator, "upd-1", "demo", t2.ID, UpdateTaskDependenciesInput{
		Version:      t2.Version,
		Dependencies: []string{t1.ID},
	})
	if err != nil {
		t.Fatalf("UpdateTaskDependencies add dep err=%v", err)
	}
	if updated.State != Blocked || updated.Version != t2.Version+1 {
		t.Fatalf("expected Blocked v+1, got %+v", updated)
	}

	// Complete dyn-1 -> dyn-2 automatically releases Blocked -> Ready.
	claimed1 := mustTask(t)(s.Claim(ctx, mock, "c1", "demo", t1.ID, Claim{Version: t1.Version, LeaseSeconds: 60}))
	running1 := mustTask(t)(s.Start(ctx, mock, "s1", "demo", t1.ID, LeaseCommand{Version: claimed1.Version, LeaseID: claimed1.LeaseID}))
	sub1 := mustTask(t)(s.SubmitResult(ctx, mock, "r1", "demo", t1.ID, MockResult(running1, "done", 1)))
	reviewer := Principal{TenantID: "org-a", ActorID: "reviewer", Kind: Human}
	if _, err := s.SetWorkspaceRole(ctx, operator, "rev-role", DefaultWorkspace, reviewer.ActorID, RoleReviewer); err != nil {
		t.Fatalf("SetWorkspaceRole: %v", err)
	}
	_ = mustTask(t)(s.Review(ctx, reviewer, "rev1", "demo", t1.ID, Review{sub1.Version, sub1.ArtifactVersion, sub1.ArtifactHash, true, "approved"}))

	released, err := s.GetTask(ctx, operator, "demo", t2.ID)
	if err != nil || released.State != Ready {
		t.Fatalf("expected dyn-2 released to Ready, got %+v err=%v", released, err)
	}

	// Create dyn-3 blocked on dyn-4, then remove its dependency -> transitions Blocked -> Ready.
	t4 := mustTask(t)(s.CreateTask(ctx, operator, "t4", "demo", NewTask{
		ID: "dyn-4", Title: "Fourth", Objective: "obj", Acceptance: "acc", Budget: 100,
	}))
	t3 := mustTask(t)(s.CreateTask(ctx, operator, "t3", "demo", NewTask{
		ID: "dyn-3", Title: "Third", Objective: "obj", Acceptance: "acc", Budget: 100, Dependencies: []string{t4.ID},
	}))
	if t3.State != Blocked {
		t.Fatalf("expected dyn-3 Blocked, got %s", t3.State)
	}
	unblocked, err := s.UpdateTaskDependencies(ctx, operator, "upd-clear", "demo", t3.ID, UpdateTaskDependenciesInput{
		Version: t3.Version,
	})
	if err != nil || unblocked.State != Ready {
		t.Fatalf("expected dyn-3 unblocked to Ready, got %+v err=%v", unblocked, err)
	}
}

func TestRuntimeTaskDependenciesRejectsCyclesUnsatisfiableAndInvalidStates(t *testing.T) {
	s := setup(t)
	a := mustTask(t)(s.CreateTask(ctx, operator, "ta", "demo", NewTask{
		ID: "cyc-a", Title: "A", Objective: "obj", Acceptance: "acc", Budget: 100,
	}))
	b := mustTask(t)(s.CreateTask(ctx, operator, "tb", "demo", NewTask{
		ID: "cyc-b", Title: "B", Objective: "obj", Acceptance: "acc", Budget: 100, Dependencies: []string{a.ID},
	}))

	// Mock cannot mutate task dependencies.
	_, err := s.UpdateTaskDependencies(ctx, mock, "mock-upd", "demo", a.ID, UpdateTaskDependenciesInput{
		Version:      a.Version,
		Dependencies: []string{b.ID},
	})
	requireError(t, err, ErrDenied)

	// Cycle cyc-a -> cyc-b -> cyc-a is rejected before write.
	_, err = s.UpdateTaskDependencies(ctx, operator, "cyc-upd", "demo", a.ID, UpdateTaskDependenciesInput{
		Version:      a.Version,
		Dependencies: []string{b.ID},
	})
	requireError(t, err, ErrInvalid)

	// Stale version is rejected.
	_, err = s.UpdateTaskDependencies(ctx, operator, "stale-upd", "demo", b.ID, UpdateTaskDependenciesInput{
		Version: 999,
	})
	requireError(t, err, ErrConflict)

	// Claimed task cannot have dependencies mutated.
	claimedA := mustTask(t)(s.Claim(ctx, mock, "ca", "demo", a.ID, Claim{Version: a.Version, LeaseSeconds: 60}))
	_, err = s.UpdateTaskDependencies(ctx, operator, "claimed-upd", "demo", a.ID, UpdateTaskDependenciesInput{
		Version: claimedA.Version,
	})
	requireError(t, err, ErrConflict)

	// HTTP endpoint contract check.
	handler := NewHTTPHandler(s, func(_ *http.Request) (Principal, error) { return operator, nil })
	body, _ := json.Marshal(UpdateTaskDependenciesInput{Version: b.Version})
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/cyc-b/dependencies", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "http-dep-clear")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP dependencies update status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got Task
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if got.State != Ready || got.Version != b.Version+1 {
		t.Fatalf("expected HTTP Ready v+1, got %+v", got)
	}
}

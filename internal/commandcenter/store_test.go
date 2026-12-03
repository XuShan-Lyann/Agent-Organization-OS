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
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var (
	ctx      = context.Background()
	operator = Principal{TenantID: "org-a", ActorID: "operator", Kind: Human}
	mock     = Principal{TenantID: "org-a", ActorID: "mock-1", Kind: Mock}
)

func must[T any](t *testing.T, value T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func requireError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func setup(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	s = must(t, s, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.CreateOrganization(ctx, operator, "org", "Demo organization")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateProject(ctx, operator, "project", "demo", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	return s
}

func taskInput(id string, dependencies ...string) NewTask {
	return NewTask{ID: id, Title: "Synthetic task", Objective: "Produce a mock fixture", Acceptance: "Human checks the fixture", Dependencies: dependencies, Budget: 10}
}

func create(t *testing.T, s *Store, id string, dependencies ...string) Task {
	t.Helper()
	task, err := s.CreateTask(ctx, operator, "create-"+id, "demo", taskInput(id, dependencies...))
	return must(t, task, err)
}

func start(t *testing.T, s *Store, task Task) Task {
	t.Helper()
	claimed, err := s.Claim(ctx, mock, "claim-"+task.ID, "demo", task.ID, Claim{task.Version, 60})
	claimed = must(t, claimed, err)
	running, err := s.Start(ctx, mock, "start-"+task.ID, "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID})
	return must(t, running, err)
}

func TestStoreTaskDistinguishesMissingRowFromVersionConflict(t *testing.T) {
	s := setup(t)
	task := create(t, s, "stored-task")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	missing := Task{ProjectID: "demo", ID: "missing-task", State: Ready, Version: 2}
	requireError(t, storeTask(ctx, tx, operator, missing, 1), ErrNotFound)
	requireError(t, storeTask(ctx, tx, operator, task, task.Version+99), ErrConflict)
}

func TestMockLifecycleAndDependencyRelease(t *testing.T) {
	s := setup(t)
	first := create(t, s, "first")
	second := create(t, s, "second", first.ID)
	if first.State != Ready || second.State != Blocked {
		t.Fatal(first, second)
	}
	_, err := s.Claim(ctx, mock, "blocked-claim", "demo", second.ID, Claim{second.Version, 60})
	requireError(t, err, ErrConflict)
	_, err = s.CreateTask(ctx, operator, "self", "demo", taskInput("self", "self"))
	requireError(t, err, ErrInvalid)
	_, err = s.CreateTask(ctx, operator, "missing-dep", "demo", taskInput("missing-dep", "future"))
	requireError(t, err, ErrNotFound)
	running := start(t, s, first)
	result := MockResult(running, "expected text", 2)
	review, err := s.SubmitResult(ctx, mock, "result", "demo", first.ID, result)
	review = must(t, review, err)
	if review.State != AwaitingReview || review.LeaseID != "" {
		t.Fatal(review)
	}
	_, err = s.Review(ctx, mock, "mock-review", "demo", first.ID, Review{review.Version, review.ArtifactVersion, review.ArtifactHash, true, "not authorized"})
	requireError(t, err, ErrDenied)
	_, err = s.Review(ctx, operator, "wrong-hash", "demo", first.ID, Review{review.Version, review.ArtifactVersion, MockResult(running, "different", 2).ArtifactHash, true, "wrong version"})
	requireError(t, err, ErrConflict)
	completed, err := s.Review(ctx, operator, "human-review", "demo", first.ID, Review{review.Version, review.ArtifactVersion, review.ArtifactHash, true, "checked fixture"})
	completed = must(t, completed, err)
	if completed.State != Completed || completed.ReviewReason != "checked fixture" {
		t.Fatal(completed)
	}
	second, err = s.GetTask(ctx, operator, "demo", second.ID)
	second = must(t, second, err)
	if second.State != Ready || second.Version != 2 {
		t.Fatal(second)
	}
	graph, err := s.TaskGraph(ctx, operator, "demo")
	graph = must(t, graph, err)
	if len(graph.Tasks) != 2 || len(graph.Dependencies) != 1 || graph.Dependencies[0] != (Dependency{TaskID: "second", DependsOn: "first", Condition: DependencyOnCompleted}) {
		t.Fatal(graph)
	}
	events, err := s.Events(ctx, operator, "demo", 0, 100)
	events = must(t, events, err)
	if len(events) != 9 || events[len(events)-1].Type != "task.ready" {
		t.Fatal(events)
	}
	for i := 1; i < len(events); i++ {
		if events[i].Sequence <= events[i-1].Sequence || events[i].ID == events[i-1].ID || events[i].TraceID == "" {
			t.Fatal(events)
		}
	}
	page, err := s.Events(ctx, operator, "demo", events[2].Sequence, 2)
	page = must(t, page, err)
	if len(page) != 2 || page[0].ID != events[3].ID {
		t.Fatal(page)
	}
}

func TestIdempotencyAndLeaseConcurrency(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	duplicate, err := s.CreateTask(ctx, operator, "create-one", "demo", taskInput("one"))
	duplicate = must(t, duplicate, err)
	if duplicate != task {
		t.Fatal(duplicate)
	}
	_, err = s.CreateTask(ctx, operator, "create-one", "demo", taskInput("other"))
	requireError(t, err, ErrConflict)
	const workers = 8
	type outcome struct {
		Task Task
		Err  error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := s.Claim(ctx, mock, "claim-concurrent", "demo", task.ID, Claim{task.Version, 60})
			results <- outcome{claimed, err}
		}()
	}
	wg.Wait()
	close(results)
	var lease string
	for result := range results {
		claimed := must(t, result.Task, result.Err)
		if lease == "" {
			lease = claimed.LeaseID
		}
		if lease != claimed.LeaseID || claimed.Version != 2 {
			t.Fatal(claimed)
		}
	}
	if lease == "" {
		t.Fatal("no lease")
	}
	_, err = s.Claim(ctx, mock, "different-claim", "demo", task.ID, Claim{task.Version, 60})
	requireError(t, err, ErrConflict)
	events, err := s.Events(ctx, operator, "demo", 0, 100)
	events = must(t, events, err)
	if len(events) != 4 {
		t.Fatalf("duplicate side effects: %v", events)
	}
}

func TestMockIsolationBudgetAndCancellation(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	foreign := Principal{TenantID: "org-b", ActorID: "operator", Kind: Human}
	_, err := s.GetTask(ctx, foreign, "demo", task.ID)
	requireError(t, err, ErrDenied)
	_, err = s.TaskGraph(ctx, foreign, "demo")
	requireError(t, err, ErrDenied)
	unknown := Principal{TenantID: operator.TenantID, ActorID: "unknown", Kind: Mock}
	_, err = s.Claim(ctx, unknown, "unknown", "demo", task.ID, Claim{task.Version, 60})
	requireError(t, err, ErrDenied)
	running := start(t, s, task)
	bad := MockResult(running, "within fixture", 11)
	_, err = s.SubmitResult(ctx, mock, "over-budget", "demo", task.ID, bad)
	requireError(t, err, ErrDenied)
	bad = MockResult(running, "within fixture", 1)
	bad.LeaseID = "wrong"
	_, err = s.SubmitResult(ctx, mock, "wrong-lease", "demo", task.ID, bad)
	requireError(t, err, ErrDenied)
	cancelled, err := s.Cancel(ctx, operator, "cancel", "demo", task.ID, Versioned{running.Version})
	cancelled = must(t, cancelled, err)
	if cancelled.State != Cancelled || cancelled.LeaseID != "" {
		t.Fatal(cancelled)
	}
	_, err = s.SubmitResult(ctx, mock, "late-result", "demo", task.ID, MockResult(running, "late", 1))
	requireError(t, err, ErrConflict)
}

func TestDifferentMockClaimersCannotBothWin(t *testing.T) {
	s := setup(t)
	second := Principal{TenantID: operator.TenantID, ActorID: "mock-2", Kind: Mock}
	if _, err := s.CreateAgent(ctx, operator, "second-identity", DefaultWorkspace, second.ActorID, "Second mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "second-mock", "demo", second.ActorID); err != nil {
		t.Fatal(err)
	}
	task := create(t, s, "one")
	results := make(chan error, 2)
	for _, p := range []Principal{mock, second} {
		go func(p Principal) {
			_, err := s.Claim(ctx, p, "claim-"+p.ActorID, "demo", task.ID, Claim{task.Version, 60})
			results <- err
		}(p)
	}
	wins := 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("expected one claim, got %d", wins)
	}
}

func TestRejectedResultDoesNotReleaseDependencies(t *testing.T) {
	s := setup(t)
	first := create(t, s, "first")
	second := create(t, s, "second", first.ID)
	running := start(t, s, first)
	in := MockResult(running, "unacceptable fixture", 2)
	result, err := s.SubmitResult(ctx, mock, "submit", "demo", first.ID, in)
	result = must(t, result, err)
	duplicate, err := s.SubmitResult(ctx, mock, "submit", "demo", first.ID, in)
	duplicate = must(t, duplicate, err)
	if result != duplicate {
		t.Fatal("result replay changed the receipt")
	}
	rejected, err := s.Review(ctx, operator, "reject", "demo", first.ID, Review{result.Version, result.ArtifactVersion, result.ArtifactHash, false, "fixture did not meet acceptance"})
	rejected = must(t, rejected, err)
	if rejected.State != Rejected {
		t.Fatal(rejected)
	}
	blocked, err := s.GetTask(ctx, operator, "demo", second.ID)
	blocked = must(t, blocked, err)
	if blocked.State != Blocked || blocked.Version != second.Version {
		t.Fatal(blocked)
	}
}

func TestExpiredLeaseRequiresHumanRecovery(t *testing.T) {
	s := setup(t)
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	task := create(t, s, "one")
	claimed, err := s.Claim(ctx, mock, "claim", "demo", task.ID, Claim{task.Version, 5})
	claimed = must(t, claimed, err)
	_, err = s.RecoverExpired(ctx, operator, "early", "demo", task.ID, Versioned{claimed.Version})
	requireError(t, err, ErrConflict)
	now = now.Add(6 * time.Second)
	_, err = s.Start(ctx, mock, "expired", "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID})
	requireError(t, err, ErrExpired)
	recovered, err := s.RecoverExpired(ctx, operator, "recover", "demo", task.ID, Versioned{claimed.Version})
	recovered = must(t, recovered, err)
	if recovered.State != Ready || recovered.Claimant != "" {
		t.Fatal(recovered)
	}
	newClaim, err := s.Claim(ctx, mock, "claim-again", "demo", task.ID, Claim{recovered.Version, 5})
	newClaim = must(t, newClaim, err)
	if newClaim.LeaseID == claimed.LeaseID {
		t.Fatal("reused lease")
	}
}

func TestPersistenceAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persistent.db")
	s, err := Open(path)
	s = must(t, s, err)
	_, err = s.CreateOrganization(ctx, operator, "org", "Demo organization")
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, operator, "project", "demo", "Demo")
	project = must(t, project, err)
	task := create(t, s, "one")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	defer s.Close()
	actual, err := s.GetTask(ctx, operator, project.ID, task.ID)
	actual = must(t, actual, err)
	if actual != task {
		t.Fatal(actual)
	}
	duplicate, err := s.CreateProject(ctx, operator, "project", "demo", "Demo")
	duplicate = must(t, duplicate, err)
	if duplicate != project {
		t.Fatal(duplicate)
	}
	events, err := s.Events(ctx, operator, "demo", 0, 100)
	events = must(t, events, err)
	if len(events) != 2 {
		t.Fatal(events)
	}
}

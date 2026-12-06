// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func TestDraftTaskPublicationReservesBudgetOnce(t *testing.T) {
	s := setup(t)
	prerequisite := create(t, s, "draft-upstream")
	before := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, DefaultWorkspace))
	spec := taskInput("draft-work")
	spec.Draft, spec.Budget = true, before.Available+1
	draft := mustTask(t)(s.CreateTask(ctx, operator, "draft-create", "demo", spec))
	if draft.State != Draft || draft.Version != 1 {
		t.Fatalf("draft=%+v", draft)
	}
	if budget := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, DefaultWorkspace)); budget != before {
		t.Fatalf("draft changed budget: %+v", budget)
	}
	_, err := s.Claim(ctx, mock, "draft-claim", "demo", draft.ID, Claim{draft.Version, 60})
	requireError(t, err, ErrConflict)
	_, err = s.PublishDraftTask(ctx, operator, "draft-over-budget", "demo", draft.ID, Versioned{draft.Version})
	requireError(t, err, ErrQuota)
	if stored := mustTask(t)(s.GetTask(ctx, operator, "demo", draft.ID)); stored.State != Draft || stored.Version != draft.Version {
		t.Fatal("unsuccessful publication changed draft")
	}
	spec.Budget = 7
	spec.Dependencies = []string{prerequisite.ID}
	spec.Title = "Updated fixture"
	edited := mustTask(t)(s.EditDraftTask(ctx, operator, "draft-edit", "demo", draft.ID, DraftTaskUpdate{Version: draft.Version, NewTask: spec}))
	if edited.State != Draft || edited.Version != draft.Version+1 || edited.Title != spec.Title || edited.Budget != 7 {
		t.Fatalf("edited=%+v", edited)
	}
	_, err = s.EditDraftTask(ctx, operator, "draft-stale", "demo", draft.ID, DraftTaskUpdate{Version: draft.Version, NewTask: spec})
	requireError(t, err, ErrConflict)
	published := mustTask(t)(s.PublishDraftTask(ctx, operator, "draft-publish", "demo", draft.ID, Versioned{edited.Version}))
	if published.State != Blocked || published.Version != edited.Version+1 {
		t.Fatalf("published=%+v", published)
	}
	reserved := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, DefaultWorkspace))
	if reserved.Reserved != before.Reserved+7 || reserved.Spent != before.Spent {
		t.Fatalf("publication budget=%+v before=%+v", reserved, before)
	}
	_ = mustTask(t)(s.PublishDraftTask(ctx, operator, "draft-publish", "demo", draft.ID, Versioned{edited.Version}))
	if budget := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, DefaultWorkspace)); budget != reserved {
		t.Fatal("publication replay charged budget again")
	}
	_, err = s.EditDraftTask(ctx, operator, "draft-after-publish", "demo", draft.ID, DraftTaskUpdate{Version: published.Version, NewTask: spec})
	requireError(t, err, ErrConflict)
}

func TestDraftDependencyReplacementPreservesDAG(t *testing.T) {
	s := setup(t)
	firstSpec := taskInput("draft-first")
	firstSpec.Draft = true
	first := mustTask(t)(s.CreateTask(ctx, operator, "draft-first-create", "demo", firstSpec))
	secondSpec := taskInput("draft-second", first.ID)
	secondSpec.Draft = true
	second := mustTask(t)(s.CreateTask(ctx, operator, "draft-second-create", "demo", secondSpec))
	firstSpec.Dependencies = []string{second.ID}
	_, err := s.EditDraftTask(ctx, operator, "draft-invalid-graph", "demo", first.ID, DraftTaskUpdate{Version: first.Version, NewTask: firstSpec})
	requireError(t, err, ErrInvalid)
	graph := okVal[Graph](t)(s.TaskGraph(ctx, operator, "demo"))
	if len(graph.Dependencies) != 1 || graph.Dependencies[0].TaskID != second.ID {
		t.Fatalf("failed draft edit changed graph: %+v", graph.Dependencies)
	}
	secondSpec.Dependencies = nil
	second = mustTask(t)(s.EditDraftTask(ctx, operator, "draft-replace-second", "demo", second.ID, DraftTaskUpdate{Version: second.Version, NewTask: secondSpec}))
	first = mustTask(t)(s.EditDraftTask(ctx, operator, "draft-replace-first", "demo", first.ID, DraftTaskUpdate{Version: first.Version, NewTask: firstSpec}))
	first = mustTask(t)(s.PublishDraftTask(ctx, operator, "draft-publish-first", "demo", first.ID, Versioned{first.Version}))
	if first.State != Blocked {
		t.Fatal("unpublished prerequisite must keep published task blocked")
	}
	second = mustTask(t)(s.PublishDraftTask(ctx, operator, "draft-publish-second", "demo", second.ID, Versioned{second.Version}))
	if second.State != Ready {
		t.Fatal("draft without prerequisites should publish as ready")
	}
}

func TestDraftTaskHTTPAndCancellation(t *testing.T) {
	s := okVal[*Store](t)(Open(filepath.Join(t.TempDir(), "draft-http.db")))
	defer s.Close()
	h := okVal[http.Handler](t)(NewHostHTTPHandler(s, verifyFixtureSession, ""))
	const origin = "http://localhost:14000"
	for _, fixture := range []struct{ path, key, body string }{
		{"/v1/organizations", "draft-org", `{"name":"Draft fixture"}`},
		{"/v1/projects", "draft-project", `{"id":"demo","name":"Demo"}`},
		{"/v1/projects/demo/tasks", "draft-http-create", `{"id":"one","title":"One","objective":"Fixture","acceptance":"Done","budget":1,"draft":true}`},
		{"/v1/projects/demo/tasks/one/draft/edit", "draft-http-edit", `{"version":1,"title":"Updated","objective":"Fixture","acceptance":"Done","budget":2}`},
	} {
		response := hostRequest(h, http.MethodPost, fixture.path, "owner", origin, fixture.key, fixture.body, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", fixture.path, response.Code, response.Body.String())
		}
	}
	response := hostRequest(h, http.MethodPost, "/v1/projects/demo/tasks/one/cancel", "owner", origin, "draft-http-cancel", `{"version":2}`, nil)
	var cancelled Task
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &cancelled) != nil || cancelled.State != Cancelled {
		t.Fatalf("draft cancel status=%d body=%s", response.Code, response.Body.String())
	}
	response = hostRequest(h, http.MethodPost, "/v1/projects/demo/tasks", "owner", origin, "draft-http-second", `{"id":"two","title":"Two","objective":"Fixture","acceptance":"Done","budget":2,"draft":true}`, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("second draft=%d", response.Code)
	}
	response = hostRequest(h, http.MethodPost, "/v1/projects/demo/tasks/two/publish", "owner", origin, "draft-http-publish", `{"version":1}`, nil)
	var published Task
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &published) != nil || published.State != Ready {
		t.Fatalf("draft publish status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDraftEditAndPublishEnforceTaskCreateTenantPolicy(t *testing.T) {
	s := setup(t)
	if _, err := s.UpsertTenantPolicy(ctx, operator, "draft-pol-create", NewTenantPolicy{
		ID:               "draft-task-pol",
		WorkspaceID:      DefaultWorkspace,
		Action:           PolicyActionTaskCreate,
		Effect:           PolicyEffectAllow,
		MaxBudgetCents:   200,
		MaxRatePerMinute: 1,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy: %v", err)
	}

	spec := taskInput("draft-pol-work")
	spec.Draft, spec.Budget = true, 100
	draft := mustTask(t)(s.CreateTask(ctx, operator, "draft-pol-init", "demo", spec))

	// Raising a draft's budget past the active task.create policy must fail closed.
	over := spec
	over.Budget = 250
	_, err := s.EditDraftTask(ctx, operator, "draft-pol-over-edit", "demo", draft.ID, DraftTaskUpdate{Version: draft.Version, NewTask: over})
	requireError(t, err, ErrDenied)

	// Editing a draft within the budget ceiling remains allowed under MaxRatePerMinute=1.
	within := spec
	within.Budget = 150
	edited := mustTask(t)(s.EditDraftTask(ctx, operator, "draft-pol-ok-edit", "demo", draft.ID, DraftTaskUpdate{Version: draft.Version, NewTask: within}))

	// Tightening the budget policy after draft creation must block PublishDraftTask.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "draft-pol-tighten", NewTenantPolicy{
		ID:               "draft-task-pol",
		WorkspaceID:      DefaultWorkspace,
		Action:           PolicyActionTaskCreate,
		Effect:           PolicyEffectAllow,
		MaxBudgetCents:   120,
		MaxRatePerMinute: 1,
		Version:          1,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy tighten: %v", err)
	}
	_, err = s.PublishDraftTask(ctx, operator, "draft-pol-tight-pub", "demo", draft.ID, Versioned{edited.Version})
	requireError(t, err, ErrDenied)
	if stored := mustTask(t)(s.GetTask(ctx, operator, "demo", draft.ID)); stored.State != Draft {
		t.Fatalf("denied publish mutated state: %+v", stored)
	}

	// An explicit deny policy blocks both draft edits and publication.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "draft-pol-deny", NewTenantPolicy{
		ID:          "draft-task-pol",
		WorkspaceID: DefaultWorkspace,
		Action:      PolicyActionTaskCreate,
		Effect:      PolicyEffectDeny,
		Version:     2,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy deny: %v", err)
	}
	_, err = s.EditDraftTask(ctx, operator, "draft-pol-deny-edit", "demo", draft.ID, DraftTaskUpdate{Version: edited.Version, NewTask: spec})
	requireError(t, err, ErrDenied)
	_, err = s.PublishDraftTask(ctx, operator, "draft-pol-deny-pub", "demo", draft.ID, Versioned{edited.Version})
	requireError(t, err, ErrDenied)

	// Restoring ceiling >= draft budget admits the draft within the original rate budget.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "draft-pol-relax", NewTenantPolicy{
		ID:               "draft-task-pol",
		WorkspaceID:      DefaultWorkspace,
		Action:           PolicyActionTaskCreate,
		Effect:           PolicyEffectAllow,
		MaxBudgetCents:   200,
		MaxRatePerMinute: 1,
		Version:          3,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy relax: %v", err)
	}
	published := mustTask(t)(s.PublishDraftTask(ctx, operator, "draft-pol-ok-pub", "demo", draft.ID, Versioned{edited.Version}))
	if published.State != Ready || published.Budget != 150 {
		t.Fatalf("expected published Ready task with budget 150, got %+v", published)
	}
}

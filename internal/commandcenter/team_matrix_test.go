// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
)

func matrixRole(t *testing.T, s *Store, workspace, id string, budget int64) AgentRole {
	t.Helper()
	return okVal[AgentRole](t)(s.CreateRole(ctx, operator, "matrix-role-"+id, workspace, NewAgentRole{ID: id, Name: id, Objective: "Synthetic planning fixture", MaxBudget: budget}))
}

func matrixInput(project, agent, role string, version int64, active bool) SetTeamAssignmentInput {
	return SetTeamAssignmentInput{ProjectID: project, AgentID: agent, RoleID: role, Version: version, Active: &active}
}

func TestTeamMatrixDynamicAssignmentsDoNotGrantExecutionAuthority(t *testing.T) {
	s := setup(t)
	const workspace = DefaultWorkspace
	bound := matrixRole(t, s, workspace, "bound", 10)
	planned := matrixRole(t, s, workspace, "planned", 1000)
	binding := okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "matrix-bind", workspace, mock.ActorID, BindAgentRoleInput{RoleID: bound.ID}))
	second := okVal[Project](t)(s.CreateProjectInWorkspace(ctx, operator, "matrix-second", workspace, "second", "Second"))
	alpha := okVal[Team](t)(s.CreateTeam(ctx, operator, "matrix-alpha", workspace, NewTeam{ID: "alpha", Name: "Alpha"}))
	beta := okVal[Team](t)(s.CreateTeam(ctx, operator, "matrix-beta", workspace, NewTeam{ID: "beta", Name: "Beta", Description: "Fixture planning"}))
	budgetBefore := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, workspace))
	input := matrixInput("demo", mock.ActorID, planned.ID, 0, true)
	first := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "matrix-first", workspace, alpha.ID, input))
	if replay := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "matrix-first", workspace, alpha.ID, input)); !reflect.DeepEqual(first, replay) || first.Version != 1 {
		t.Fatalf("assignment replay=%+v original=%+v", replay, first)
	}
	_, err := s.SetTeamAssignment(ctx, operator, "matrix-duplicate", workspace, alpha.ID, input)
	requireError(t, err, ErrConflict)
	_ = okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "matrix-second-cell", workspace, beta.ID, matrixInput(second.ID, mock.ActorID, bound.ID, 0, true)))
	view := okVal[TeamMatrix](t)(s.TeamMatrix(ctx, operator, workspace))
	if view.Authority != TeamMatrixAuthority || view.SideEffects || len(view.Teams) != 2 || len(view.Assignments) != 2 || view.Assignments[0].RoleID != planned.ID || view.Assignments[1].ProjectID != second.ID || !view.Assignments[0].AvailableForPlanning || !view.Assignments[1].AvailableForPlanning {
		t.Fatalf("matrix=%+v", view)
	}
	if after := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, workspace)); !reflect.DeepEqual(budgetBefore, after) {
		t.Fatalf("matrix changed budget: before=%+v after=%+v", budgetBefore, after)
	}
	if after := okVal[AgentRoleBinding](t)(s.AgentRoleBinding(ctx, operator, workspace, mock.ActorID)); !reflect.DeepEqual(binding, after) {
		t.Fatalf("planning role changed effective binding: before=%+v after=%+v", binding, after)
	}
	tooLarge := taskInput("matrix-denied-claim")
	tooLarge.Budget = 30
	denied := okVal[Task](t)(s.CreateTask(ctx, operator, "matrix-create-denied", "demo", tooLarge))
	_, err = s.Claim(ctx, mock, "matrix-claim-denied", "demo", denied.ID, Claim{Version: denied.Version, LeaseSeconds: 60})
	requireError(t, err, ErrDenied)
	running := start(t, s, create(t, s, "matrix-running"))
	budgetBefore = okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, workspace))
	inactive := false
	updated := okVal[Team](t)(s.UpdateTeam(ctx, operator, "matrix-disable-alpha", workspace, alpha.ID, UpdateTeam{Version: alpha.Version, Name: "Alpha revised", Active: &inactive}))
	if updated.Active || updated.Version != 2 {
		t.Fatalf("updated team=%+v", updated)
	}
	view = okVal[TeamMatrix](t)(s.TeamMatrix(ctx, operator, workspace))
	if view.Assignments[0].AvailableForPlanning || !view.Assignments[0].Active || !view.Assignments[1].AvailableForPlanning {
		t.Fatalf("deactivation lost history or affected another team: %+v", view)
	}
	// The Human API deliberately masks the harness lease secret; compare the
	// persisted synthetic row instead of comparing a redacted API response.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := okVal[Task](t)(readTask(ctx, tx, operator, "demo", running.ID))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(running, after) {
		t.Fatal("team change modified running task or persisted lease")
	}
	if after := okVal[WorkspaceBudget](t)(s.WorkspaceBudget(ctx, operator, workspace)); !reflect.DeepEqual(budgetBefore, after) {
		t.Fatalf("team change modified running task budget: before=%+v after=%+v", budgetBefore, after)
	}
}

func TestTeamMatrixVersionScopeAndRevocation(t *testing.T) {
	s := setup(t)
	const workspace = DefaultWorkspace
	viewer := secondHuman(t, s, "matrix-viewer", RoleViewer)
	editor := secondHuman(t, s, "matrix-editor", RoleOperator)
	role := matrixRole(t, s, workspace, "matrix-role", 10)
	otherRole := matrixRole(t, s, workspace, "matrix-other-role", 15)
	team := okVal[Team](t)(s.CreateTeam(ctx, editor, "matrix-team", workspace, NewTeam{ID: "team", Name: "Team"}))
	_ = okVal[Workspace](t)(s.CreateWorkspace(ctx, operator, "matrix-other-workspace", "other", "Other"))
	_ = okVal[Project](t)(s.CreateProjectInWorkspace(ctx, operator, "matrix-hidden-project", "other", "hidden", "Hidden"))
	_ = okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "matrix-hidden-agent", "other", "hidden-agent", "Hidden"))
	hiddenRole := matrixRole(t, s, "other", "hidden-role", 10)
	active := true
	_, err := s.CreateTeam(ctx, viewer, "matrix-viewer-team", workspace, NewTeam{ID: "denied", Name: "Denied"})
	requireError(t, err, ErrDenied)
	_, err = s.TeamMatrix(ctx, mock, workspace)
	requireError(t, err, ErrDenied)
	_, err = s.SetTeamAssignment(ctx, mock, "matrix-mock", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, 0, true))
	requireError(t, err, ErrDenied)
	_, err = s.SetTeamAssignment(ctx, viewer, "matrix-viewer", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, 0, true))
	requireError(t, err, ErrDenied)
	_, err = s.TeamMatrix(ctx, editor, "other")
	requireError(t, err, ErrDenied)
	for _, in := range []SetTeamAssignmentInput{
		matrixInput("hidden", mock.ActorID, role.ID, 0, true),
		matrixInput("demo", "hidden-agent", role.ID, 0, true),
		matrixInput("demo", mock.ActorID, hiddenRole.ID, 0, true),
	} {
		_, err = s.SetTeamAssignment(ctx, editor, "matrix-cross-scope", workspace, team.ID, in)
		requireError(t, err, ErrNotFound)
	}
	_, err = s.SetTeamAssignment(ctx, editor, "matrix-missing-active", workspace, team.ID, SetTeamAssignmentInput{ProjectID: "demo", AgentID: mock.ActorID, RoleID: role.ID})
	requireError(t, err, ErrInvalid)
	_, err = s.SetTeamAssignment(ctx, editor, "matrix-inactive-create", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, 0, false))
	requireError(t, err, ErrInvalid)
	in := matrixInput("demo", mock.ActorID, role.ID, 0, true)
	first := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, editor, "matrix-cell", workspace, team.ID, in))
	changed := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, editor, "matrix-change", workspace, team.ID, matrixInput("demo", mock.ActorID, otherRole.ID, first.Version, true)))
	if changed.Version != 2 || changed.RoleID != otherRole.ID {
		t.Fatalf("changed=%+v", changed)
	}
	_, err = s.SetTeamAssignment(ctx, editor, "matrix-stale", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, first.Version, true))
	requireError(t, err, ErrConflict)
	_, err = s.SetTeamAssignment(ctx, editor, "matrix-deactivate-change", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, changed.Version, false))
	requireError(t, err, ErrConflict)
	deactivated := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, editor, "matrix-deactivate", workspace, team.ID, matrixInput("demo", mock.ActorID, otherRole.ID, changed.Version, false)))
	view := okVal[TeamMatrix](t)(s.TeamMatrix(ctx, viewer, workspace))
	if deactivated.Active || len(view.Assignments) != 1 || view.Assignments[0].AvailableForPlanning {
		t.Fatalf("deactivated=%+v view=%+v", deactivated, view)
	}
	restored := okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, editor, "matrix-restore", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, deactivated.Version, true)))
	if !restored.Active || restored.Version != 4 {
		t.Fatalf("restored=%+v", restored)
	}
	_, err = s.UpdateTeam(ctx, editor, "matrix-stale-team", workspace, team.ID, UpdateTeam{Version: team.Version + 1, Name: "Stale"})
	requireError(t, err, ErrConflict)
	_ = okVal[Team](t)(s.UpdateTeam(ctx, editor, "matrix-rename", workspace, team.ID, UpdateTeam{Version: team.Version, Name: "Renamed", Active: &active}))
	grant(t, s, workspace, editor.ActorID, RoleViewer)
	_, err = s.SetTeamAssignment(ctx, editor, "matrix-cell", workspace, team.ID, in)
	requireError(t, err, ErrDenied)
	events := okVal[[]GovernanceEvent](t)(s.GovernanceEvents(ctx, operator, 0, 100))
	count := 0
	for _, event := range events {
		if event.Action == "team.assignment_set" {
			count++
		}
	}
	if count != 4 {
		t.Fatalf("assignment audit events=%d, want 4", count)
	}
	// Other lifecycle controls keep their own authority. They only affect the
	// derived planning availability; they do not rewrite assignment history.
	_ = okVal[Project](t)(s.PauseProject(ctx, operator, "matrix-pause", "demo", LifecycleCommand{Version: 1}))
	view = okVal[TeamMatrix](t)(s.TeamMatrix(ctx, viewer, workspace))
	if view.Assignments[0].AvailableForPlanning || view.Assignments[0].Version != restored.Version {
		t.Fatalf("paused project matrix=%+v", view)
	}
	_, err = s.SetTeamAssignment(ctx, operator, "matrix-paused", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, restored.Version, true))
	requireError(t, err, ErrLifecycle)
	_ = okVal[Project](t)(s.ResumeProject(ctx, operator, "matrix-resume", "demo", LifecycleCommand{Version: 2}))
	_ = okVal[AgentIdentity](t)(s.DisableAgent(ctx, operator, "matrix-disable-agent", workspace, mock.ActorID))
	view = okVal[TeamMatrix](t)(s.TeamMatrix(ctx, viewer, workspace))
	if view.Assignments[0].AvailableForPlanning || !view.Assignments[0].Active {
		t.Fatalf("disabled identity matrix=%+v", view)
	}
	_, err = s.SetTeamAssignment(ctx, operator, "matrix-disabled-agent-update", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, restored.Version, true))
	requireError(t, err, ErrConflict)
	_ = okVal[TeamAssignment](t)(s.SetTeamAssignment(ctx, operator, "matrix-retire-inactive", workspace, team.ID, matrixInput("demo", mock.ActorID, role.ID, restored.Version, false)))
}

func TestTeamMatrixSchemaMigrationFromVersion33(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v33.db")
	s := okVal[*Store](t)(Open(path))
	_ = okVal[Organization](t)(s.CreateOrganization(ctx, operator, "matrix-old-org", "Existing"))
	_ = okVal[Project](t)(s.CreateProject(ctx, operator, "matrix-old-project", "demo", "Existing"))
	// Downgrade only a synthetic, otherwise current fixture to the v33 layout.
	for _, statement := range []string{"DROP TABLE cc_team_assignment", "DROP TABLE cc_team", "DROP INDEX cc_agent_identity_workspace_binding", "PRAGMA user_version=33"} {
		if _, err := s.db.Exec(statement); err != nil {
			s.Close()
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = okVal[*Store](t)(Open(path))
	defer s.Close()
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("version=%d want=%d err=%v", version, currentSchemaVersion, err)
	}
	projects := okVal[[]Project](t)(s.Projects(ctx, operator))
	if len(projects) != 1 || projects[0].ID != "demo" {
		t.Fatalf("migration lost project: %+v", projects)
	}
	matrix := okVal[TeamMatrix](t)(s.TeamMatrix(ctx, operator, DefaultWorkspace))
	if matrix.Teams == nil || matrix.Assignments == nil || len(matrix.Teams)+len(matrix.Assignments) != 0 {
		t.Fatalf("migration must start with an empty explicit planning matrix: %+v", matrix)
	}
	_ = okVal[Team](t)(s.CreateTeam(ctx, operator, "matrix-new-team", DefaultWorkspace, NewTeam{ID: "new-team", Name: "New team"}))
}

func TestTeamMatrixHostRoutesAndAuthorization(t *testing.T) {
	s := okVal[*Store](t)(Open(filepath.Join(t.TempDir(), "matrix-host.db")))
	defer s.Close()
	h := okVal[http.Handler](t)(NewHostHTTPHandler(s, verifyFixtureSession, ""))
	const origin = "http://localhost:14000"
	check := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status {
			t.Fatalf("status=%d want=%d: %s", w.Code, status, w.Body.String())
		}
	}
	post := func(endpoint, actor, key, body string) *httptest.ResponseRecorder {
		return hostRequest(h, http.MethodPost, endpoint, actor, origin, key, body, nil)
	}
	orgResp := post("/v1/organizations", "owner", "matrix-org", `{"name":"Matrix fixture"}`)
	check(orgResp, 200)
	var org Organization
	if err := json.Unmarshal(orgResp.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	owner := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	viewerOrg := func(r *http.Request) { r.Header.Set(OrganizationHeader, org.ID) }
	meResp := hostRequest(h, "GET", "/v1/me", "viewer", "", "", "", nil)
	check(meResp, 200)
	var viewerIdentity struct {
		ActorID string `json:"actor_id"`
	}
	if err := json.Unmarshal(meResp.Body.Bytes(), &viewerIdentity); err != nil {
		t.Fatal(err)
	}
	check(post("/v1/projects", "owner", "matrix-project", `{"id":"demo","name":"Demo"}`), 200)
	check(post("/v1/workspaces/default/members", "owner", "matrix-viewer", `{"actor_id":"`+viewerIdentity.ActorID+`","role":"viewer"}`), 200)
	_ = okVal[AgentIdentity](t)(s.CreateAgent(ctx, owner, "matrix-agent", DefaultWorkspace, "fixture-agent", "Fixture"))
	check(post("/v1/workspaces/default/roles", "owner", "matrix-role", `{"id":"role","name":"Role","objective":"Synthetic fixture"}`), 200)
	const teams = "/v1/workspaces/default/teams"
	const matrix = "/v1/workspaces/default/team-matrix"
	check(hostRequest(h, "GET", matrix, "", "", "", "", viewerOrg), 401)
	check(hostRequest(h, "POST", teams, "owner", "", "matrix-no-origin", `{"id":"team","name":"Team"}`, nil), 403)
	check(hostRequest(h, http.MethodPost, teams, "viewer", origin, "matrix-denied", `{"id":"team","name":"Team"}`, viewerOrg), 403)
	check(post(teams, "owner", "matrix-team", `{"id":"team","name":"Team"}`), 200)
	check(post(teams+"/team", "owner", "matrix-rename", `{"version":1,"name":"Renamed"}`), 200)
	const cell = `{"project_id":"demo","agent_id":"fixture-agent","role_id":"role","version":0,"active":true}`
	check(post(teams+"/team/assignments", "owner", "", cell), 400)
	check(hostRequest(h, http.MethodPost, teams+"/team/assignments", "viewer", origin, "matrix-denied-cell", cell, viewerOrg), 403)
	check(post(teams+"/team/assignments", "owner", "matrix-cell", cell), 200)
	check(post(teams+"/team/assignments", "owner", "matrix-cell", cell), 200)
	result := hostRequest(h, "GET", matrix, "viewer", "", "", "", viewerOrg)
	check(result, 200)
	var view TeamMatrix
	if err := json.Unmarshal(result.Body.Bytes(), &view); err != nil || view.Authority != TeamMatrixAuthority || view.SideEffects || len(view.Teams) != 1 || view.Teams[0].Name != "Renamed" || len(view.Assignments) != 1 || view.Assignments[0].Version != 1 || !view.Assignments[0].AvailableForPlanning {
		t.Fatalf("host matrix=%+v err=%v", view, err)
	}
}

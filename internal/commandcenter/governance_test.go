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
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func grant(t *testing.T, s *Store, workspace, member string, role WorkspaceRole) {
	t.Helper()
	_, err := s.SetWorkspaceRole(ctx, operator, "grant-"+workspace+"-"+member+"-"+string(role), workspace, member, role)
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceIsolationAndRoles(t *testing.T) {
	s := setup(t)
	_, err := s.CreateWorkspace(ctx, operator, "private", "private", "Private")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateProjectInWorkspace(ctx, operator, "hidden", "private", "hidden", "Hidden")
	if err != nil {
		t.Fatal(err)
	}
	viewer := Principal{TenantID: operator.TenantID, ActorID: "viewer", Kind: Human}
	editor := Principal{TenantID: operator.TenantID, ActorID: "editor", Kind: Human}
	reviewer := Principal{TenantID: operator.TenantID, ActorID: "reviewer", Kind: Human}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleViewer)
	grant(t, s, DefaultWorkspace, editor.ActorID, RoleOperator)
	grant(t, s, DefaultWorkspace, reviewer.ActorID, RoleReviewer)
	workspaces, err := s.Workspaces(ctx, viewer)
	workspaces = must(t, workspaces, err)
	if len(workspaces) != 1 || workspaces[0].ID != DefaultWorkspace || workspaces[0].Role != RoleViewer {
		t.Fatal(workspaces)
	}
	projects, err := s.Projects(ctx, editor)
	projects = must(t, projects, err)
	if len(projects) != 1 || projects[0].ID != "demo" || projects[0].WorkspaceID != DefaultWorkspace {
		t.Fatal(projects)
	}
	_, err = s.TaskGraph(ctx, viewer, "hidden")
	requireError(t, err, ErrDenied)
	_, err = s.Events(ctx, viewer, "hidden", 0, 10)
	requireError(t, err, ErrDenied)
	_, err = s.CreateTask(ctx, viewer, "viewer-task", "demo", taskInput("viewer-task"))
	requireError(t, err, ErrDenied)
	_, err = s.CreateTask(ctx, editor, "hidden-task", "hidden", taskInput("hidden-task"))
	requireError(t, err, ErrDenied)
	_, err = s.SetWorkspaceRole(ctx, editor, "self-escalate", DefaultWorkspace, viewer.ActorID, RoleOperator)
	requireError(t, err, ErrDenied)
	_, err = s.WorkspaceMembers(ctx, viewer, DefaultWorkspace)
	requireError(t, err, ErrDenied)
	task, err := s.CreateTask(ctx, editor, "editor-task", "demo", taskInput("one"))
	task = must(t, task, err)
	_, err = s.GetTask(ctx, viewer, "demo", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	running := start(t, s, task)
	submitted, err := s.SubmitResult(ctx, mock, "submit-role", "demo", task.ID, MockResult(running, "fixture", 1))
	submitted = must(t, submitted, err)
	review := Review{Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "checked"}
	_, err = s.Review(ctx, editor, "editor-review", "demo", task.ID, review)
	requireError(t, err, ErrDenied)
	_, err = s.Review(ctx, viewer, "viewer-review", "demo", task.ID, review)
	requireError(t, err, ErrDenied)
	completed, err := s.Review(ctx, reviewer, "reviewer-review", "demo", task.ID, review)
	completed = must(t, completed, err)
	if completed.State != Completed {
		t.Fatal(completed)
	}
	_, err = s.GovernanceEvents(ctx, editor, 0, 100)
	requireError(t, err, ErrDenied)
	audit, err := s.GovernanceEvents(ctx, operator, 0, 100)
	audit = must(t, audit, err)
	if len(audit) != 6 || audit[len(audit)-1].Detail != string(RoleReviewer) {
		t.Fatal(audit)
	}
}

func TestRevokedRoleCannotReplayReceipt(t *testing.T) {
	s := setup(t)
	editor := Principal{TenantID: operator.TenantID, ActorID: "editor", Kind: Human}
	grant(t, s, DefaultWorkspace, editor.ActorID, RoleOperator)
	input := taskInput("one")
	_, err := s.CreateTask(ctx, editor, "edit", "demo", input)
	if err != nil {
		t.Fatal(err)
	}
	grant(t, s, DefaultWorkspace, editor.ActorID, RoleViewer)
	_, err = s.CreateTask(ctx, editor, "edit", "demo", input)
	requireError(t, err, ErrDenied)
	_, err = s.GetTask(ctx, editor, "demo", "one")
	if err != nil {
		t.Fatal(err)
	}
	grant(t, s, DefaultWorkspace, editor.ActorID, RoleNone)
	_, err = s.GetTask(ctx, editor, "demo", "one")
	requireError(t, err, ErrDenied)
	organizations, err := s.Organizations(ctx, editor)
	organizations = must(t, organizations, err)
	if len(organizations) != 0 {
		t.Fatal(organizations)
	}
}

func TestUnprovisionedIdentityCannotAccessTenant(t *testing.T) {
	s := setup(t)
	outsider := Principal{TenantID: operator.TenantID, ActorID: "outsider", Kind: Human}
	_, err := s.Projects(ctx, outsider)
	requireError(t, err, ErrDenied)
	_, err = s.CreateOrganization(ctx, outsider, "organization-takeover", "Other")
	requireError(t, err, ErrDenied)
	_, err = s.CreateProject(ctx, outsider, "new-project", "other", "Other")
	requireError(t, err, ErrDenied)
}

func TestDisabledAgentCannotReplayClaim(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	claim := Claim{Version: task.Version, LeaseSeconds: 60}
	claimed, err := s.Claim(ctx, mock, "claim", "demo", task.ID, claim)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.LeaseID == "" {
		t.Fatal("missing mock lease")
	}
	visible, err := s.GetTask(ctx, operator, "demo", task.ID)
	visible = must(t, visible, err)
	if visible.LeaseID != "" {
		t.Fatal("human read leaked the lease")
	}
	_, err = s.DisableAgent(ctx, operator, "disable", DefaultWorkspace, mock.ActorID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Claim(ctx, mock, "claim", "demo", task.ID, claim)
	requireError(t, err, ErrDenied)
}

func TestMigrationRejectsUnrelatedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unrelated.db")
	db, err := sql.Open("sqlite", path)
	db = must(t, db, err)
	if _, err := db.Exec("CREATE TABLE unrelated(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err == nil {
		s.Close()
		t.Fatal("accepted unrelated database")
	}
	db, err = sql.Open("sqlite", path)
	db = must(t, db, err)
	defer db.Close()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 0 {
		t.Fatalf("version=%d err=%v", version, err)
	}
}

func TestMigrationPreservesUnboundLegacyProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	db = must(t, db, err)
	for _, query := range strings.Split(schema, ";") {
		if strings.TrimSpace(query) != "" {
			if _, err := db.Exec(query); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO cc_project(tenant_id,id,name,created_at) VALUES('org-a','old','Old',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	s = must(t, s, err)
	defer s.Close()
	var version, count int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("version=%d err=%v", version, err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_project WHERE tenant_id='org-a' AND id='old'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	_, err = s.CreateOrganization(ctx, operator, "org", "New organization")
	if err != nil {
		t.Fatal(err)
	}
	projects, err := s.Projects(ctx, operator)
	projects = must(t, projects, err)
	if len(projects) != 0 {
		t.Fatal(projects)
	}
	_, err = s.TaskGraph(ctx, operator, "old")
	requireError(t, err, ErrNotFound)
	_, err = s.CreateProject(ctx, operator, "old-project", "old", "Replacement")
	requireError(t, err, ErrConflict)
}

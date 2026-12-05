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
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgentRoleCRUDAndValidation(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "role-viewer", RoleViewer)

	// Viewer cannot create or update roles.
	_, err := s.CreateRole(ctx, viewer, "role-v-denied", DefaultWorkspace, NewAgentRole{
		ID: "coder", Name: "Coder", Objective: "Write code",
	})
	requireError(t, err, ErrDenied)

	// Invalid role fields are rejected.
	for idx, bad := range []NewAgentRole{
		{ID: "bad id", Name: "N", Objective: "Obj"},
		{ID: "ok", Name: "", Objective: "Obj"},
		{ID: "ok", Name: "N", Objective: ""},
		{ID: "ok", Name: "N", Objective: "Obj", MaxBudget: -1},
		{ID: "ok", Name: "N", Objective: "Obj", ToolsAllowlist: []string{""}},
		{ID: "ok", Name: "N", Objective: "Obj", IOContract: RoleIOContract{RequiredInputTerms: []string{" "}}},
	} {
		_, err := s.CreateRole(ctx, operator, fmt.Sprintf("bad-role-%d", idx), DefaultWorkspace, bad)
		requireError(t, err, ErrInvalid)
	}

	created, err := s.CreateRole(ctx, operator, "create-coder", DefaultWorkspace, NewAgentRole{
		ID:             "coder",
		Name:           "Software Coder",
		Objective:      "Implement scoped module changes",
		ToolsAllowlist: []string{"helper", "lint"},
		MaxBudget:      25,
		IOContract: RoleIOContract{
			RequiredInputTerms:  []string{"spec"},
			RequiredOutputTerms: []string{"tested"},
		},
	})
	created = must(t, created, err)
	if created.Version != 1 || !created.Active || created.MaxBudget != 25 || !slices.Equal(created.ToolsAllowlist, []string{"helper", "lint"}) {
		t.Fatalf("created = %+v", created)
	}
	// Idempotent replay succeeds; duplicate ID with another key conflicts.
	replayed := must(t, created, nil)
	gotReplay, err := s.CreateRole(ctx, operator, "create-coder", DefaultWorkspace, NewAgentRole{
		ID:             "coder",
		Name:           "Software Coder",
		Objective:      "Implement scoped module changes",
		ToolsAllowlist: []string{"helper", "lint"},
		MaxBudget:      25,
		IOContract: RoleIOContract{
			RequiredInputTerms:  []string{"spec"},
			RequiredOutputTerms: []string{"tested"},
		},
	})
	if err != nil || gotReplay.ID != replayed.ID {
		t.Fatalf("replay = %+v err=%v", gotReplay, err)
	}
	_, err = s.CreateRole(ctx, operator, "dup-coder", DefaultWorkspace, NewAgentRole{
		ID: "coder", Name: "Duplicate", Objective: "Other",
	})
	requireError(t, err, ErrConflict)

	roles, err := s.Roles(ctx, viewer, DefaultWorkspace)
	roles = must(t, roles, err)
	if len(roles) != 1 || roles[0].ID != "coder" {
		t.Fatalf("roles = %+v", roles)
	}

	inactive := false
	updated, err := s.UpdateRole(ctx, operator, "update-coder", DefaultWorkspace, "coder", UpdateAgentRole{
		Name:           "Senior Coder",
		Objective:      "Implement and verify changes",
		ToolsAllowlist: []string{"helper"},
		MaxBudget:      40,
		IOContract: RoleIOContract{
			RequiredInputTerms:  []string{"spec"},
			RequiredOutputTerms: []string{"tested"},
		},
		Active:  &inactive,
		Version: created.Version,
	})
	updated = must(t, updated, err)
	if updated.Version != 2 || updated.Active || updated.MaxBudget != 40 {
		t.Fatalf("updated = %+v", updated)
	}
	// Stale version conflicts.
	_, err = s.UpdateRole(ctx, operator, "update-stale", DefaultWorkspace, "coder", UpdateAgentRole{
		Name: "Stale", Objective: "Stale", Version: created.Version,
	})
	requireError(t, err, ErrConflict)
}

func TestAgentRoleDynamicBindingAndConstraints(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	progAllowed := filepath.Join(root, "tool-allowed"+executableSuffix())
	progBlocked := filepath.Join(root, "tool-blocked"+executableSuffix())
	copyFile(t, helperProgram(t), progAllowed)
	copyFile(t, helperProgram(t), progBlocked)

	adapter := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-role-adp", DefaultWorkspace, NewAdapter{
		ID: "role-local", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{progAllowed, progBlocked}},
	}))
	adapter = checkHealth(t, s, "probe-role-adp", adapter.ID)

	scopedRole, err := s.CreateRole(ctx, operator, "role-scoped", DefaultWorkspace, NewAgentRole{
		ID:             "scoped-dev",
		Name:           "Scoped Developer",
		Objective:      "Deliver scoped patches within budget",
		ToolsAllowlist: []string{filepath.Base(progAllowed)},
		MaxBudget:      20,
		IOContract: RoleIOContract{
			RequiredInputTerms:  []string{"spec"},
			RequiredOutputTerms: []string{"verified"},
		},
	})
	scopedRole = must(t, scopedRole, err)

	highRole, err := s.CreateRole(ctx, operator, "role-high", DefaultWorkspace, NewAgentRole{
		ID:        "lead-dev",
		Name:      "Lead Developer",
		Objective: "Handle larger tasks",
		MaxBudget: 50,
	})
	highRole = must(t, highRole, err)

	// Bind scoped-dev to mock-1.
	binding, err := s.BindAgentRole(ctx, operator, "bind-role-1", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: scopedRole.ID, Version: 0, Reason: "assign scoped role",
	})
	binding = must(t, binding, err)
	if binding.Version != 1 || binding.RoleID != scopedRole.ID || binding.Role == nil || binding.Role.MaxBudget != 20 {
		t.Fatalf("binding = %+v", binding)
	}
	agents := okVal[[]AgentIdentity](t)(s.Agents(ctx, operator, DefaultWorkspace))
	if len(agents) != 1 || agents[0].RoleID != scopedRole.ID || agents[0].RoleVersion != 1 {
		t.Fatalf("agents = %+v", agents)
	}

	// Task exceeding role MaxBudget (30 > 20) cannot be claimed.
	overBudget := mustTask(t)(s.CreateTask(ctx, operator, "over-budget", "demo", NewTask{
		ID: "over-budget", Title: "Over", Objective: "Has spec", Acceptance: "Approved", Budget: 30,
	}))
	_, err = s.Claim(ctx, mock, "claim-over", "demo", overBudget.ID, Claim{Version: overBudget.Version, LeaseSeconds: 60})
	requireError(t, err, ErrDenied)

	// Task violating input IO contract (missing "spec") cannot be claimed.
	missingInput := mustTask(t)(s.CreateTask(ctx, operator, "missing-input", "demo", NewTask{
		ID: "missing-input", Title: "Missing", Objective: "Just run", Acceptance: "Approved", Budget: 10,
	}))
	_, err = s.Claim(ctx, mock, "claim-bad-input", "demo", missingInput.ID, Claim{Version: missingInput.Version, LeaseSeconds: 60})
	requireError(t, err, ErrDenied)

	// Compliant task can be claimed and started.
	okTask := mustTask(t)(s.CreateTask(ctx, operator, "ok-role-task", "demo", NewTask{
		ID: "ok-role-task", Title: "OK", Objective: "Implement per spec", Acceptance: "Approved", Budget: 15,
	}))
	started := start(t, s, okTask)

	// Execution using an adapter program outside role ToolsAllowlist is denied;
	// execution using allowlisted tool succeeds.
	_, err = s.Execute(ctx, mock, "exec-disallowed-tool", "demo", started.ID, executionRequest(started, adapter, progBlocked, "echo", "nope"))
	requireError(t, err, ErrDenied)
	execOK := okVal[Execution](t)(s.Execute(ctx, mock, "exec-allowed-tool", "demo", started.ID, executionRequest(started, adapter, progAllowed, "echo", "ok")))
	if execOK.State != ExecutionSucceeded {
		t.Fatalf("execOK = %+v", execOK)
	}

	// SubmitResult missing output IO contract ("verified") is denied without
	// settling budget or incrementing artifact version.
	_, err = s.SubmitResult(ctx, mock, "submit-bad-output", "demo", started.ID, Result{
		LeaseCommand: LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
		ArtifactHash: gateTestHash("bad-out"),
		Evidence:     "ran without proof",
		Usage:        2,
	})
	requireError(t, err, ErrDenied)
	stillRunning := mustTask(t)(s.GetTask(ctx, operator, "demo", started.ID))
	if stillRunning.ArtifactVersion != 0 || stillRunning.Usage != 0 {
		t.Fatalf("rejected output mutated task: %+v", stillRunning)
	}

	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "submit-ok-output", "demo", started.ID, Result{
		LeaseCommand: LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
		ArtifactHash: gateTestHash("good-out"),
		Evidence:     "verified unit tests",
		Usage:        2,
	}))
	if submitted.State != AwaitingReview {
		t.Fatalf("submitted = %+v", submitted)
	}

	// Dynamic rebind to lead-dev now allows claiming the 30-budget task.
	rebound := okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "rebind-lead", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: highRole.ID, Version: binding.Version, Reason: "promote to lead",
	}))
	if rebound.Version != 2 || rebound.RoleID != highRole.ID {
		t.Fatalf("rebound = %+v", rebound)
	}
	claimedOver := mustTask(t)(s.Claim(ctx, mock, "claim-over-now-ok", "demo", overBudget.ID, Claim{Version: overBudget.Version, LeaseSeconds: 60}))
	if claimedOver.State != Claimed {
		t.Fatalf("claimedOver = %+v", claimedOver)
	}

	// Unbinding requires current version and removes role restrictions.
	unbound := okVal[AgentRoleBinding](t)(s.UnbindAgentRole(ctx, operator, "unbind-role", DefaultWorkspace, mock.ActorID, UnbindAgentRoleInput{
		Version: rebound.Version, Reason: "clear role",
	}))
	if unbound.RoleID != "" || unbound.Version != 3 {
		t.Fatalf("unbound = %+v", unbound)
	}
	claimedMissing := mustTask(t)(s.Claim(ctx, mock, "claim-missing-now-unbound", "demo", missingInput.ID, Claim{Version: missingInput.Version, LeaseSeconds: 60}))
	if claimedMissing.State != Claimed {
		t.Fatalf("claimedMissing = %+v", claimedMissing)
	}
}

func TestAgentRoleBindBlockedDuringRunningExecutionAndHandoff(t *testing.T) {
	s := setup(t)
	localA, progA := registerNamedLocalAdapter(t, s, "role-guard-adp")
	role1 := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "rg-r1", DefaultWorkspace, NewAgentRole{
		ID: "rg-r1", Name: "R1", Objective: "Run",
	}))
	role2 := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "rg-r2", DefaultWorkspace, NewAgentRole{
		ID: "rg-r2", Name: "R2", Objective: "Run",
	}))
	bound := okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "rg-bind", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role1.ID, Version: 0,
	}))

	task := start(t, s, create(t, s, "rg-task"))
	doneCh := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, mock, "rg-exec", "demo", task.ID, ExecutionRequest{
			Version: task.Version, LeaseID: task.LeaseID, AdapterID: localA.ID,
			Argv: []string{progA, "sleep", "5000"}, TimeoutSeconds: 15,
		})
		doneCh <- err
	}()
	runningExec := waitForRunning(t, s, task.ID)

	_, err := s.BindAgentRole(ctx, operator, "rg-bind-running", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role2.ID, Version: bound.Version,
	})
	requireError(t, err, ErrConflict)
	_, err = s.UnbindAgentRole(ctx, operator, "rg-unbind-running", DefaultWorkspace, mock.ActorID, UnbindAgentRoleInput{
		Version: bound.Version,
	})
	requireError(t, err, ErrConflict)

	if _, err := s.CancelExecution(ctx, operator, "rg-cancel-exec", "demo", task.ID, runningExec.ID, CancelExecution{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for execution cancellation")
	}

	handoff := mustTask(t)(s.TakeControl(ctx, operator, "rg-handoff", "demo", task.ID, HandoffRequest{
		Version: task.Version, Reason: "manual takeover",
	}))
	_, err = s.BindAgentRole(ctx, operator, "rg-bind-handoff", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role2.ID, Version: bound.Version,
	})
	requireError(t, err, ErrDenied)

	// CancelRequested with active human handoff also blocks role mutation.
	_ = mustTask(t)(s.RequestCancel(ctx, operator, "rg-cancel-req", "demo", handoff.ID, Versioned{Version: handoff.Version}))
	_, err = s.UnbindAgentRole(ctx, operator, "rg-unbind-cancel-handoff", DefaultWorkspace, mock.ActorID, UnbindAgentRoleInput{
		Version: bound.Version,
	})
	requireError(t, err, ErrDenied)
}

func TestAgentRoleHTTPAndHostRoutes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "host-role.db"))
	s = must(t, s, err)
	defer s.Close()
	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	h = must(t, h, err)
	const origin = "http://localhost:14000"

	w := hostRequest(h, http.MethodPost, "/v1/organizations", "owner", origin, "hr-org", `{"name":"Org"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("org=%d %s", w.Code, w.Body.String())
	}
	var org Organization
	if err := json.Unmarshal(w.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	ownerP := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	if _, err := s.CreateAgent(ctx, ownerP, "hr-agent", DefaultWorkspace, "agent-r", "Agent R"); err != nil {
		t.Fatal(err)
	}

	w = hostRequest(h, http.MethodPost, "/v1/workspaces/default/roles", "owner", origin, "hr-create-role",
		`{"id":"auditor","name":"Auditor","objective":"Audit outputs","tools_allowlist":["check"],"max_budget":15,"io_contract":{"required_input_terms":["audit"],"required_output_terms":["report"]}}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("create role status=%d body=%s", w.Code, w.Body.String())
	}
	w = hostRequest(h, http.MethodGet, "/v1/workspaces/default/roles", "owner", "", "", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list roles status=%d body=%s", w.Code, w.Body.String())
	}
	w = hostRequest(h, http.MethodPost, "/v1/workspaces/default/roles/auditor", "owner", origin, "hr-upd-role",
		`{"name":"Lead Auditor","objective":"Audit outputs deeply","tools_allowlist":["check"],"max_budget":20,"version":1}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("update role status=%d body=%s", w.Code, w.Body.String())
	}
	w = hostRequest(h, http.MethodPost, "/v1/workspaces/default/agents/agent-r/role", "owner", origin, "hr-bind-role",
		`{"role_id":"auditor","version":0,"reason":"assign auditor"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bind role status=%d body=%s", w.Code, w.Body.String())
	}
	w = hostRequest(h, http.MethodGet, "/v1/workspaces/default/agents/agent-r/role", "owner", "", "", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get role binding status=%d body=%s", w.Code, w.Body.String())
	}
	w = hostRequest(h, http.MethodPost, "/v1/workspaces/default/agents/agent-r/role/unbind", "owner", origin, "hr-unbind-role",
		`{"version":1,"reason":"release"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("unbind role status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAgentRoleMigrationFromVersion29(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v29-role.db")
	s := okVal[*Store](t)(Open(path))
	if _, err := s.CreateOrganization(ctx, operator, "mr-org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "mr-ag", DefaultWorkspace, mock.ActorID, "Mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw := okVal[*sql.DB](t)(sql.Open("sqlite", path))
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS cc_agent_role`,
		`DROP TABLE IF EXISTS cc_role`,
		`PRAGMA user_version = 29`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := okVal[*Store](t)(Open(path))
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d err=%v", version, err)
	}
	role := okVal[AgentRole](t)(reopened.CreateRole(ctx, operator, "mr-role", DefaultWorkspace, NewAgentRole{
		ID: "migrated-role", Name: "Migrated Role", Objective: "Run safely", MaxBudget: 25,
	}))
	bound := okVal[AgentRoleBinding](t)(reopened.BindAgentRole(ctx, operator, "mr-bind", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role.ID, Version: 0,
	}))
	if bound.Version != 1 || bound.RoleID != role.ID {
		t.Fatalf("bound = %+v", bound)
	}
}

func TestReassignTaskEnforcesTargetAgentRoleConstraints(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateAgent(ctx, operator, "ag-limited", DefaultWorkspace, "mock-limited", "Limited"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mk-limited", "demo", "mock-limited"); err != nil {
		t.Fatal(err)
	}
	limitedRole := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "r-limited", DefaultWorkspace, NewAgentRole{
		ID: "limited-role", Name: "Limited", Objective: "Small budget", MaxBudget: 5,
		IOContract: RoleIOContract{RequiredInputTerms: []string{"spec"}},
	}))
	okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "b-limited", DefaultWorkspace, "mock-limited", BindAgentRoleInput{
		RoleID: limitedRole.ID, Version: 0,
	}))

	// Over-budget task cannot be reassigned to mock-limited.
	bigTask := mustTask(t)(s.CreateTask(ctx, operator, "t-big", "demo", NewTask{
		ID: "t-big", Title: "Big", Objective: "With spec", Acceptance: "Approved", Budget: 20,
	}))
	_, err := s.ReassignTask(ctx, operator, "reas-over", "demo", bigTask.ID, ReassignRequest{
		Version: bigTask.Version, TargetActor: "mock-limited", Reason: "should reject over-budget role",
	})
	requireError(t, err, ErrDenied)

	// Compliant task reassigns cleanly and mock-limited can claim it.
	smallTask := mustTask(t)(s.CreateTask(ctx, operator, "t-small", "demo", NewTask{
		ID: "t-small", Title: "Small", Objective: "Follow spec", Acceptance: "Approved", Budget: 5,
	}))
	reassigned := mustTask(t)(s.ReassignTask(ctx, operator, "reas-ok", "demo", smallTask.ID, ReassignRequest{
		Version: smallTask.Version, TargetActor: "mock-limited", Reason: "fits limited role",
	}))
	claimed := mustTask(t)(s.Claim(ctx, Principal{TenantID: operator.TenantID, ActorID: "mock-limited", Kind: Mock}, "claim-limited", "demo", reassigned.ID, Claim{
		Version: reassigned.Version, LeaseSeconds: 60,
	}))
	if claimed.Claimant != "mock-limited" {
		t.Fatalf("claimed = %+v", claimed)
	}
}

func TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages(t *testing.T) {
	s := setup(t)
	localA, progA := registerNamedLocalAdapter(t, s, "role-deact-adp")
	role := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "r-deact", DefaultWorkspace, NewAgentRole{
		ID:             "r-deact",
		Name:           "Active Worker",
		Objective:      "Run scoped tools",
		ToolsAllowlist: []string{filepath.Base(progA), "posix-tool"},
		MaxBudget:      20,
		IOContract:     RoleIOContract{RequiredInputTerms: []string{"spec"}},
	}))
	okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "b-deact", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role.ID, Version: 0,
	}))

	// Claimed task cannot start if role is switched to a stricter incompatible role.
	stricter := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "r-strict", DefaultWorkspace, NewAgentRole{
		ID: "r-strict", Name: "Strict", Objective: "Lower budget", MaxBudget: 5,
	}))
	tClaimed := mustTask(t)(s.CreateTask(ctx, operator, "t-mid-claim", "demo", NewTask{
		ID: "t-mid-claim", Title: "Mid", Objective: "Has spec", Acceptance: "Ok", Budget: 15,
	}))
	claimed := mustTask(t)(s.Claim(ctx, mock, "claim-mid", "demo", tClaimed.ID, Claim{Version: tClaimed.Version, LeaseSeconds: 60}))
	boundStrict := okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "rebind-strict", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: stricter.ID, Version: 1, Reason: "tighten budget mid-claim",
	}))
	_, err := s.Start(ctx, mock, "start-after-strict", "demo", claimed.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	requireError(t, err, ErrDenied)

	// Rebind back to r-deact and start execution.
	okVal[AgentRoleBinding](t)(s.BindAgentRole(ctx, operator, "rebind-active", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID: role.ID, Version: boundStrict.Version,
	}))
	started := mustTask(t)(s.Start(ctx, mock, "start-ok", "demo", claimed.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID}))

	type execOutcome struct {
		exec Execution
		err  error
	}
	done := make(chan execOutcome, 1)
	go func() {
		ex, execErr := s.Execute(ctx, mock, "exec-role-deact", "demo", started.ID, ExecutionRequest{
			Version: started.Version, LeaseID: started.LeaseID, AdapterID: localA.ID,
			Argv: []string{progA, "sleep", "5000"}, TimeoutSeconds: 15,
		})
		done <- execOutcome{ex, execErr}
	}()
	_ = waitForRunning(t, s, started.ID)

	// Deactivating the bound role cancels running execution, signals the process,
	// and blocks mock collaboration messages.
	inactive := false
	deactivated := okVal[AgentRole](t)(s.UpdateRole(ctx, operator, "deact-role", DefaultWorkspace, role.ID, UpdateAgentRole{
		Name: role.Name, Objective: role.Objective, ToolsAllowlist: role.ToolsAllowlist,
		MaxBudget: role.MaxBudget, IOContract: role.IOContract, Active: &inactive, Version: role.Version,
	}))
	if deactivated.Active {
		t.Fatalf("expected role inactive, got %+v", deactivated)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.exec.State != ExecutionCancelled {
			t.Fatalf("execution after role deactivation = %+v, want cancelled", got.exec)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running execution did not stop after role deactivation")
	}

	_, err = s.SendMessage(ctx, mock, "msg-deact-role", "demo", NewMessage{
		TaskID: started.ID, Type: MessageSend, Text: "should be denied",
	})
	requireError(t, err, ErrDenied)

	// POSIX basename matching works across OS path separators.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	active := true
	tx.Rollback()
	_ = okVal[AgentRole](t)(s.UpdateRole(ctx, operator, "react-role", DefaultWorkspace, role.ID, UpdateAgentRole{
		Name: role.Name, Objective: role.Objective, ToolsAllowlist: role.ToolsAllowlist,
		MaxBudget: role.MaxBudget, IOContract: role.IOContract, Active: &active, Version: deactivated.Version,
	}))
	tx2, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	if err := checkAgentExecutionRoleInTx(ctx, tx2, operator.TenantID, DefaultWorkspace, mock.ActorID, "/usr/local/bin/posix-tool"); err != nil {
		t.Fatalf("POSIX basename tool match failed: %v", err)
	}
}

func TestRoleTemplateExportImportAndHostRoutes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "role-templates.db"))
	s = must(t, s, err)
	defer s.Close()

	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	h = must(t, h, err)
	const origin = "http://localhost:14000"

	w := hostRequest(h, http.MethodPost, "/v1/organizations", "owner", origin, "rt-org", `{"name":"RoleTemplateOrg"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("org=%d %s", w.Code, w.Body.String())
	}
	var org Organization
	if err := json.Unmarshal(w.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	ownerP := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	if _, err := s.CreateWorkspace(ctx, ownerP, "rt-ws2", "ws-target", "Target Workspace"); err != nil {
		t.Fatal(err)
	}

	// Create an active role and an inactive role in default workspace.
	_ = okVal[AgentRole](t)(s.CreateRole(ctx, ownerP, "rt-c1", DefaultWorkspace, NewAgentRole{
		ID:             "reviewer-role",
		Name:           "Reviewer Role",
		Objective:      "Audit verification artifacts",
		ToolsAllowlist: []string{"go", "grep"},
		MaxBudget:      25,
		IOContract:     RoleIOContract{RequiredInputTerms: []string{"artifact"}, RequiredOutputTerms: []string{"verdict"}},
	}))
	toDeactivate := okVal[AgentRole](t)(s.CreateRole(ctx, ownerP, "rt-c2", DefaultWorkspace, NewAgentRole{
		ID:        "retired-role",
		Name:      "Retired Role",
		Objective: "Should be excluded from export when deactivated",
	}))
	inactive := false
	_ = okVal[AgentRole](t)(s.UpdateRole(ctx, ownerP, "rt-deact", DefaultWorkspace, toDeactivate.ID, UpdateAgentRole{
		Name: toDeactivate.Name, Objective: toDeactivate.Objective, Active: &inactive, Version: toDeactivate.Version,
	}))

	// Export via HTTP HostRoutes returns only active roles with side_effects=false.
	expRes := hostRequest(h, http.MethodGet, "/v1/workspaces/default/role-templates", "owner", "", "", "", nil)
	if expRes.Code != http.StatusOK {
		t.Fatalf("export status=%d body=%s", expRes.Code, expRes.Body.String())
	}
	var bundle RoleTemplateBundle
	if err := json.Unmarshal(expRes.Body.Bytes(), &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.Schema != RoleTemplateSchema || bundle.WorkspaceID != DefaultWorkspace || bundle.SideEffects {
		t.Fatalf("unexpected bundle metadata: %+v", bundle)
	}
	if len(bundle.Roles) != 1 || bundle.Roles[0].ID != "reviewer-role" {
		t.Fatalf("exported roles = %+v, want only active reviewer-role", bundle.Roles)
	}

	// Non-human principals cannot export or import.
	_, err = s.ExportRoleTemplates(ctx, Principal{TenantID: org.ID, ActorID: "mock-1", Kind: Mock}, DefaultWorkspace)
	requireError(t, err, ErrDenied)
	_, err = s.ImportRoleTemplates(ctx, Principal{TenantID: org.ID, ActorID: "mock-1", Kind: Mock}, "rt-imp-mock", "ws-target", bundle)
	requireError(t, err, ErrDenied)

	// Invalid schema and duplicate IDs inside bundle are rejected atomically before any insert.
	badSchema := bundle
	badSchema.Schema = "wrong.schema/v1"
	_, err = s.ImportRoleTemplates(ctx, ownerP, "rt-imp-bad-schema", "ws-target", badSchema)
	requireError(t, err, ErrInvalid)

	dupBundle := RoleTemplateBundle{
		Schema: RoleTemplateSchema,
		Roles: []NewAgentRole{
			{ID: "coder", Name: "Coder", Objective: "Write code"},
			{ID: "coder", Name: "Coder Dup", Objective: "Duplicate"},
		},
	}
	_, err = s.ImportRoleTemplates(ctx, ownerP, "rt-imp-dup", "ws-target", dupBundle)
	requireError(t, err, ErrInvalid)

	// Atomic conflict test: if second item conflicts with an existing role, first item must not be left behind.
	_ = okVal[AgentRole](t)(s.CreateRole(ctx, ownerP, "rt-existing", "ws-target", NewAgentRole{
		ID: "existing-role", Name: "Existing", Objective: "Already exists",
	}))
	atomicFailBundle := RoleTemplateBundle{
		Schema: RoleTemplateSchema,
		Roles: []NewAgentRole{
			{ID: "atomic-candidate", Name: "Candidate", Objective: "Should roll back"},
			{ID: "existing-role", Name: "Existing", Objective: "Conflicts"},
		},
	}
	_, err = s.ImportRoleTemplates(ctx, ownerP, "rt-imp-conflict", "ws-target", atomicFailBundle)
	requireError(t, err, ErrConflict)
	rolesAfterConflict := okVal[[]AgentRole](t)(s.Roles(ctx, ownerP, "ws-target"))
	if len(rolesAfterConflict) != 1 || rolesAfterConflict[0].ID != "existing-role" {
		t.Fatalf("partial import leaked into ws-target: %+v", rolesAfterConflict)
	}

	// Import exported bundle directly into target workspace via HostRoutes and verify idempotent replay.
	impRes := hostRequest(h, http.MethodPost, "/v1/workspaces/ws-target/role-templates/import", "owner", origin, "rt-imp-ok", expRes.Body.String(), nil)
	if impRes.Code != http.StatusOK {
		t.Fatalf("import status=%d body=%s", impRes.Code, impRes.Body.String())
	}
	var impResult RoleTemplateImportResult
	if err := json.Unmarshal(impRes.Body.Bytes(), &impResult); err != nil {
		t.Fatal(err)
	}
	if impResult.Schema != RoleTemplateSchema || impResult.WorkspaceID != "ws-target" || impResult.ImportedCount != 1 || len(impResult.Roles) != 1 {
		t.Fatalf("unexpected import result: %+v", impResult)
	}
	if impResult.Roles[0].MaxBudget != 25 || len(impResult.Roles[0].ToolsAllowlist) != 2 || len(impResult.Roles[0].IOContract.RequiredOutputTerms) != 1 {
		t.Fatalf("imported role fidelity loss: %+v", impResult.Roles[0])
	}

	// Same idempotency key replays identically without error.
	replayRes := hostRequest(h, http.MethodPost, "/v1/workspaces/ws-target/role-templates/import", "owner", origin, "rt-imp-ok", expRes.Body.String(), nil)
	if replayRes.Code != http.StatusOK {
		t.Fatalf("replay import status=%d body=%s", replayRes.Code, replayRes.Body.String())
	}

	// HostRoutes allowlist includes both role-template routes.
	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	for _, expected := range []string{
		http.MethodGet + " /v1/workspaces/{workspace}/role-templates",
		http.MethodPost + " /v1/workspaces/{workspace}/role-templates/import",
	} {
		if !allowed[expected] {
			t.Fatalf("HostRoutes missing %q", expected)
		}
	}
}

func TestRoleTemplatePagesRoundTripThroughHostBodyLimit(t *testing.T) {
	s := okVal[*Store](t)(Open(filepath.Join(t.TempDir(), "role-pages.db")))
	defer s.Close()
	h := okVal[http.Handler](t)(NewHostHTTPHandler(s, verifyFixtureSession, ""))
	const origin = "http://localhost:14000"
	w := hostRequest(h, http.MethodPost, "/v1/organizations", "owner", origin, "pages-org", `{"name":"Role pages"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("org=%d", w.Code)
	}
	var org Organization
	if err := json.Unmarshal(w.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	_ = okVal[Workspace](t)(s.CreateWorkspace(ctx, p, "pages-target", "target", "Target"))
	const total = 110
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("role-%03d", i)
		objective := "Fixture objective"
		if i >= 70 {
			objective = strings.Repeat("<review> fixture ", 110)
		}
		_ = okVal[AgentRole](t)(s.CreateRole(ctx, p, "pages-create-"+id, DefaultWorkspace, NewAgentRole{ID: id, Name: id, Objective: objective}))
	}
	seen := map[string]bool{}
	after := ""
	countBounded, byteBounded := false, false
	for pageIndex := 0; pageIndex < total; pageIndex++ {
		path := "/v1/workspaces/default/role-templates"
		if after != "" {
			path += "?after=" + after
		}
		export := hostRequest(h, http.MethodGet, path, "owner", "", "", "", nil)
		if export.Code != http.StatusOK || int64(export.Body.Len()) > MaxHostBodyBytes {
			t.Fatalf("export page status=%d bytes=%d", export.Code, export.Body.Len())
		}
		var page RoleTemplateBundle
		if err := json.Unmarshal(export.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Roles) == 0 || len(page.Roles) > maxImportedRoleTemplates {
			t.Fatalf("invalid page length %d", len(page.Roles))
		}
		for _, role := range page.Roles {
			if seen[role.ID] {
				t.Fatalf("duplicate role %s", role.ID)
			}
			seen[role.ID] = true
		}
		imported := hostRequest(h, http.MethodPost, "/v1/workspaces/target/role-templates/import", "owner", origin, fmt.Sprintf("pages-import-%d", pageIndex), export.Body.String(), nil)
		if imported.Code != http.StatusOK {
			t.Fatalf("import page %d status=%d body=%s", pageIndex, imported.Code, imported.Body.String())
		}
		if !page.HasMore {
			break
		}
		if len(page.Roles) == maxImportedRoleTemplates {
			countBounded = true
		} else {
			byteBounded = true
		}
		if page.NextAfter != page.Roles[len(page.Roles)-1].ID || page.NextAfter <= after {
			t.Fatal("page cursor did not advance")
		}
		after = page.NextAfter
	}
	roles := okVal[[]AgentRole](t)(s.Roles(ctx, p, "target"))
	if len(seen) != total || len(roles) != total || !countBounded || !byteBounded {
		t.Fatalf("round trip roles=%d seen=%d count-limit=%v byte-limit=%v", len(roles), len(seen), countBounded, byteBounded)
	}
}

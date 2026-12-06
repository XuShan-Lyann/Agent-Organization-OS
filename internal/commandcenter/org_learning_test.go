// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"
)

func TestTenantPolicyScopeIsImmutable(t *testing.T) {
	s := setup(t)
	other := okVal[Workspace](t)(s.CreateWorkspace(ctx, operator, "policy-workspace", "other", "Other workspace"))
	input := NewTenantPolicy{
		ID: "workspace-budget", WorkspaceID: other.ID,
		Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 100,
	}
	original := okVal[TenantPolicy](t)(s.UpsertTenantPolicy(ctx, operator, "policy-create", input))
	input.Version = original.Version
	input.WorkspaceID = DefaultWorkspace
	input.MaxBudgetCents = 200

	_, err := s.UpsertTenantPolicy(ctx, operator, "policy-rescope", input)
	requireError(t, err, ErrConflict)

	proposal := okVal[OrgProposal](t)(s.CreateOrgProposal(ctx, operator, "policy-propose-rescope", DefaultWorkspace, NewOrgProposal{
		ID: "proposal-budget", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "low_completion_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: input.ID, Summary: "Review the task creation budget", Policy: &input,
	}))
	_, err = s.DecideOrgProposal(ctx, operator, "policy-approve-rescope", DefaultWorkspace, proposal.ID, DecideOrgProposalInput{
		Version: proposal.Version, Approve: true, Reason: "Review requested",
	})
	requireError(t, err, ErrConflict)

	policies := okVal[[]TenantPolicy](t)(s.ListTenantPolicies(ctx, operator, other.ID))
	if len(policies) != 1 || policies[0].Version != original.Version || policies[0].MaxBudgetCents != original.MaxBudgetCents {
		t.Fatalf("scope conflict changed the stored policy: %+v", policies)
	}
	proposals := okVal[[]OrgProposal](t)(s.OrgProposals(ctx, operator, DefaultWorkspace))
	if len(proposals) != 1 || proposals[0].Status != OrgProposalPending || proposals[0].Version != proposal.Version {
		t.Fatalf("scope conflict settled the proposal: %+v", proposals)
	}

	input.WorkspaceID = other.ID
	updated := okVal[TenantPolicy](t)(s.UpsertTenantPolicy(ctx, operator, "policy-update", input))
	if updated.WorkspaceID != original.WorkspaceID || updated.Version != original.Version+1 || updated.MaxBudgetCents != input.MaxBudgetCents {
		t.Fatalf("same-scope policy update = %+v", updated)
	}
}

func TestOrgProposalsRequireHumanApprovalAndApplyAtomically(t *testing.T) {
	s := setup(t)
	reviewer := Principal{TenantID: "org-a", ActorID: "reviewer", Kind: Human}
	if _, err := s.SetWorkspaceRole(ctx, operator, "prop-rev", DefaultWorkspace, reviewer.ActorID, RoleReviewer); err != nil {
		t.Fatalf("SetWorkspaceRole: %v", err)
	}
	role := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "prop-role-create", DefaultWorkspace, NewAgentRole{
		ID: "coder", Name: "Coder", Objective: "Build safely", ToolsAllowlist: []string{"go"}, MaxBudget: 200,
	}))

	// Mock/agent cannot create or decide organizational proposals.
	_, err := s.CreateOrgProposal(ctx, mock, "prop-mock", DefaultWorkspace, NewOrgProposal{
		ID: "p-mock", Kind: OrgProposalKindRoleUpdate, ProjectID: "demo",
		AdvisoryCode: "high_rework_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: role.ID, Summary: "Tighten budget",
		RoleUpdate: &UpdateAgentRole{
			Name: role.Name, Objective: role.Objective, ToolsAllowlist: role.ToolsAllowlist,
			MaxBudget: 100, IOContract: role.IOContract, Version: role.Version,
		},
	})
	requireError(t, err, ErrDenied)

	// Workspace proposal cannot escalate to tenant-wide (empty workspace_id) policy.
	_, err = s.CreateOrgProposal(ctx, operator, "prop-esc", DefaultWorkspace, NewOrgProposal{
		ID: "p-esc", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "missing_objective_evidence", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: "pol-esc", Summary: "Escalate scope",
		Policy: &NewTenantPolicy{
			ID: "pol-esc", WorkspaceID: "", Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 50,
		},
	})
	requireError(t, err, ErrInvalid)

	// Create a pending role_update proposal; role itself remains unchanged until approved.
	roleProp := okVal[OrgProposal](t)(s.CreateOrgProposal(ctx, operator, "prop-create-role", DefaultWorkspace, NewOrgProposal{
		ID: "prop-role-1", Kind: OrgProposalKindRoleUpdate, ProjectID: "demo",
		AdvisoryCode: "high_rework_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: role.ID, Summary: "Lower role budget ceiling from 200 to 120",
		EvidenceRefs: []string{"stats:demo:v1"},
		RoleUpdate: &UpdateAgentRole{
			Name: role.Name, Objective: role.Objective, ToolsAllowlist: role.ToolsAllowlist,
			MaxBudget: 120, IOContract: role.IOContract, Version: role.Version,
		},
	}))
	if roleProp.Status != OrgProposalPending || roleProp.Version != 1 {
		t.Fatalf("roleProp = %+v", roleProp)
	}
	rolesNow := okVal[[]AgentRole](t)(s.Roles(ctx, operator, DefaultWorkspace))
	if rolesNow[0].MaxBudget != 200 {
		t.Fatalf("pending proposal mutated role budget: %d", rolesNow[0].MaxBudget)
	}

	// Non-owner reviewer cannot approve or reject proposals.
	_, err = s.DecideOrgProposal(ctx, reviewer, "prop-rev-decide", DefaultWorkspace, roleProp.ID, DecideOrgProposalInput{
		Version: roleProp.Version, Approve: true, Reason: "try approve",
	})
	requireError(t, err, ErrDenied)

	// Owner approves role proposal -> atomically updates cc_role to MaxBudget=120, Version=2.
	approved := okVal[OrgProposal](t)(s.DecideOrgProposal(ctx, operator, "prop-approve-role", DefaultWorkspace, roleProp.ID, DecideOrgProposalInput{
		Version: roleProp.Version, Approve: true, Reason: "verified rework stats",
	}))
	if approved.Status != OrgProposalApproved || approved.Version != 2 || approved.DecidedBy != operator.ActorID {
		t.Fatalf("approved = %+v", approved)
	}
	rolesAfter := okVal[[]AgentRole](t)(s.Roles(ctx, operator, DefaultWorkspace))
	if rolesAfter[0].MaxBudget != 120 || rolesAfter[0].Version != 2 {
		t.Fatalf("approved proposal did not apply role update: %+v", rolesAfter[0])
	}

	// Idempotent replay returns identical decision without conflict.
	replayed := okVal[OrgProposal](t)(s.DecideOrgProposal(ctx, operator, "prop-approve-role", DefaultWorkspace, roleProp.ID, DecideOrgProposalInput{
		Version: roleProp.Version, Approve: true, Reason: "verified rework stats",
	}))
	if replayed.Status != OrgProposalApproved || replayed.Version != 2 {
		t.Fatalf("replayed = %+v", replayed)
	}

	// Settled proposal rejects another decision.
	_, err = s.DecideOrgProposal(ctx, operator, "prop-second-decide", DefaultWorkspace, roleProp.ID, DecideOrgProposalInput{
		Version: approved.Version, Approve: false, Reason: "too late",
	})
	requireError(t, err, ErrConflict)

	// Create a tenant_policy proposal, reject one, approve another, and verify enforcement.
	polReject := okVal[OrgProposal](t)(s.CreateOrgProposal(ctx, operator, "prop-pol-rej-c", DefaultWorkspace, NewOrgProposal{
		ID: "prop-pol-rej", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "low_completion_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: "pol-rej", Summary: "Cap budget at 10",
		Policy: &NewTenantPolicy{
			ID: "pol-rej", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 10,
		},
	}))
	rejected := okVal[OrgProposal](t)(s.DecideOrgProposal(ctx, operator, "prop-pol-rej-d", DefaultWorkspace, polReject.ID, DecideOrgProposalInput{
		Version: polReject.Version, Approve: false, Reason: "sample too small",
	}))
	if rejected.Status != OrgProposalRejected {
		t.Fatalf("rejected = %+v", rejected)
	}
	if policies := okVal[[]TenantPolicy](t)(s.ListTenantPolicies(ctx, operator, DefaultWorkspace)); len(policies) != 0 {
		t.Fatalf("rejected proposal created policy: %+v", policies)
	}

	polProp := okVal[OrgProposal](t)(s.CreateOrgProposal(ctx, operator, "prop-pol-ok-c", DefaultWorkspace, NewOrgProposal{
		ID: "prop-pol-ok", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "low_completion_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: "pol-cap-80", Summary: "Cap task creation budget at 80",
		Policy: &NewTenantPolicy{
			ID: "pol-cap-80", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 80,
		},
	}))
	_ = okVal[OrgProposal](t)(s.DecideOrgProposal(ctx, operator, "prop-pol-ok-d", DefaultWorkspace, polProp.ID, DecideOrgProposalInput{
		Version: polProp.Version, Approve: true, Reason: "confirmed cost control",
	}))
	_, err = s.CreateTask(ctx, operator, "t-over-learned", "demo", NewTask{
		ID: "t-over-learned", Title: "Over", Objective: "obj", Acceptance: "acc", Budget: 90,
	})
	requireError(t, err, ErrDenied)

	list := okVal[[]OrgProposal](t)(s.OrgProposals(ctx, reviewer, DefaultWorkspace))
	if len(list) != 3 {
		t.Fatalf("OrgProposals len=%d, want 3", len(list))
	}
}

func TestWorkspacePolicyAndProposalHTTPAndHostRoutes(t *testing.T) {
	expected := map[string]bool{
		"/v1/workspaces/{workspace}/policies":                    false,
		"/v1/workspaces/{workspace}/proposals":                   false,
		"/v1/workspaces/{workspace}/proposals/{proposal}/decide": false,
	}
	for _, route := range HostRoutes() {
		if _, ok := expected[route.Path]; ok {
			expected[route.Path] = true
		}
	}
	for route, present := range expected {
		if !present {
			t.Fatalf("HostRoutes missing %q", route)
		}
	}

	s := okVal[*Store](t)(Open(filepath.Join(t.TempDir(), "org-learning-host.db")))
	defer s.Close()
	h := okVal[http.Handler](t)(NewHostHTTPHandler(s, verifyFixtureSession, ""))
	const origin = "http://localhost:14000"
	for _, step := range []struct{ path, key, body string }{
		{"/v1/organizations", "ol-org", `{"name":"Org Learning"}`},
		{"/v1/projects", "ol-proj", `{"id":"demo","name":"Demo"}`},
		{"/v1/workspaces/default/policies", "ol-pol", `{"id":"pol-host","workspace_id":"default","action":"task.create","effect":"allow","max_budget_cents":150}`},
		{"/v1/workspaces/default/proposals", "ol-prop", `{"id":"prop-host","kind":"tenant_policy","project_id":"demo","advisory_code":"high_rework_rate","statistics_version":"openagent.capability-stats/v1","target_id":"pol-host","summary":"Tighten cap to 75","policy":{"id":"pol-host","workspace_id":"default","action":"task.create","effect":"allow","max_budget_cents":75,"version":1}}`},
		{"/v1/workspaces/default/proposals/prop-host/decide", "ol-dec", `{"version":1,"approve":true,"reason":"approved by owner"}`},
	} {
		resp := hostRequest(h, http.MethodPost, step.path, "owner", origin, step.key, step.body, nil)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", step.path, resp.Code, resp.Body.String())
		}
	}
	policiesResp := hostRequest(h, http.MethodGet, "/v1/workspaces/default/policies", "owner", origin, "", "", nil)
	if policiesResp.Code != http.StatusOK || policiesResp.Body.Len() == 0 {
		t.Fatalf("GET policies=%d body=%s", policiesResp.Code, policiesResp.Body.String())
	}
	proposalsResp := hostRequest(h, http.MethodGet, "/v1/workspaces/default/proposals", "owner", origin, "", "", nil)
	if proposalsResp.Code != http.StatusOK || proposalsResp.Body.Len() == 0 {
		t.Fatalf("GET proposals=%d body=%s", proposalsResp.Code, proposalsResp.Body.String())
	}
}

func TestSchemaMigrationFromVersion32(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v32.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql open: %v", err)
	}
	if _, err := raw.Exec(`DROP TABLE IF EXISTS cc_org_proposal; PRAGMA user_version = 32;`); err != nil {
		raw.Close()
		t.Fatalf("downgrade v32: %v", err)
	}
	raw.Close()

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen migrate v32->current: %v", err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d err=%v, want %d", version, err, currentSchemaVersion)
	}
	if _, err := reopened.CreateOrganization(ctx, operator, "mig-org", "Migrated"); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if _, err := reopened.CreateProjectInWorkspace(ctx, operator, "mig-proj", DefaultWorkspace, "demo", "Demo"); err != nil {
		t.Fatalf("CreateProjectInWorkspace: %v", err)
	}
	prop := okVal[OrgProposal](t)(reopened.CreateOrgProposal(ctx, operator, "mig-prop", DefaultWorkspace, NewOrgProposal{
		ID: "mig-p1", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "small_sample", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: "pol-mig", Summary: "Migrated policy proposal",
		Policy: &NewTenantPolicy{
			ID: "pol-mig", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 200,
		},
	}))
	if prop.Status != OrgProposalPending {
		t.Fatalf("prop = %+v", prop)
	}
}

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
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Authenticate must resolve the principal from verified session credentials.
// The handler has no fallback identity or header-based impersonation support.
type Authenticate func(*http.Request) (Principal, error)

type HTTP struct {
	store       *Store
	auth        Authenticate
	checkOrigin func(*http.Request) bool
}

// NewHTTPHandler builds the internal versioned API without opening a listener.
// Mock principals are reserved for controlled test fixtures; host applications
// should use NewHumanHTTPHandler with verified sessions instead.
//
// The returned handler is safe to mount directly: WebSocket upgrades use the
// same-origin check, not an unconditional allow. NewHostHTTPHandler overrides
// that check only because its outer wrapper already enforces a configured
// public origin.
func NewHTTPHandler(store *Store, authenticate Authenticate) http.Handler {
	return newHTTPHandler(store, authenticate, func(r *http.Request) bool {
		return allowedHostOrigin(r, nil)
	})
}

type HostCapabilities struct {
	SecretStore bool `json:"secret_store"`
}

const harnessHandoffRoute = "POST /v1/projects/{project}/tasks/{task}/harness-handoff"

func newHTTPHandler(store *Store, authenticate Authenticate, checkOrigin func(*http.Request) bool) http.Handler {
	if checkOrigin == nil {
		checkOrigin = func(r *http.Request) bool { return allowedHostOrigin(r, nil) }
	}
	a := &HTTP{store: store, auth: authenticate, checkOrigin: checkOrigin}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/me", a.route(func(_ *http.Request, p Principal) (any, error) {
		if err := authorize(p, Human); err != nil {
			return nil, err
		}
		return map[string]string{"actor_id": p.ActorID, "organization_id": p.TenantID}, nil
	}))
	mux.HandleFunc("GET /v1/capabilities", a.route(func(_ *http.Request, p Principal) (any, error) {
		if err := authorize(p, Human); err != nil {
			return nil, err
		}
		return HostCapabilities{SecretStore: store.secrets != nil}, nil
	}))
	mux.HandleFunc("GET /v1/organizations", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Organizations(r.Context(), p)
	}))
	mux.HandleFunc("POST /v1/organizations", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateOrganization(r.Context(), p, key(r), in.Name)
	}))
	mux.HandleFunc("GET /v1/workspaces", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Workspaces(r.Context(), p)
	}))
	mux.HandleFunc("POST /v1/workspaces", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateWorkspace(r.Context(), p, key(r), in.ID, in.Name)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/pause", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.PauseWorkspace(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/resume", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.ResumeWorkspace(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/archive", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.ArchiveWorkspace(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/cancel", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CancelWorkspace(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/members", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.WorkspaceMembers(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/members", a.route(func(r *http.Request, p Principal) (any, error) {
		var in WorkspaceMember
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SetWorkspaceRole(r.Context(), p, key(r), r.PathValue("workspace"), in.ActorID, in.Role)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/agents", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Agents(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/agents/{agent}/runtime", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.AgentRuntime(r.Context(), p, r.PathValue("workspace"), r.PathValue("agent"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents/{agent}/runtime", a.route(func(r *http.Request, p Principal) (any, error) {
		var in BindAgentRuntimeInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.BindAgentRuntime(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("agent"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents/{agent}/runtime/switch", a.route(func(r *http.Request, p Principal) (any, error) {
		var in SwitchAgentRuntimeInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SwitchAgentRuntime(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("agent"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/roles", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Roles(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/roles", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewAgentRole
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateRole(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/roles/{role}", a.route(func(r *http.Request, p Principal) (any, error) {
		var in UpdateAgentRole
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.UpdateRole(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("role"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/role-templates", a.route(func(r *http.Request, p Principal) (any, error) {
		for name := range r.URL.Query() {
			if name != "after" && name != "limit" {
				return nil, ErrInvalid
			}
		}
		after, limit, err := stringPage(r, maxImportedRoleTemplates)
		if err != nil {
			return nil, err
		}
		return store.ExportRoleTemplatesPage(r.Context(), p, r.PathValue("workspace"), after, limit)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/role-templates/import", a.route(func(r *http.Request, p Principal) (any, error) {
		var in RoleTemplateBundle
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.ImportRoleTemplates(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/agents/{agent}/role", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.AgentRoleBinding(r.Context(), p, r.PathValue("workspace"), r.PathValue("agent"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents/{agent}/role", a.route(func(r *http.Request, p Principal) (any, error) {
		var in BindAgentRoleInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.BindAgentRole(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("agent"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents/{agent}/role/unbind", a.route(func(r *http.Request, p Principal) (any, error) {
		var in UnbindAgentRoleInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.UnbindAgentRole(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("agent"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/notifications", a.route(func(r *http.Request, p Principal) (any, error) {
		query := r.URL.Query()
		if len(query["after"]) > 1 || len(query["limit"]) > 1 {
			return nil, ErrInvalid
		}
		limit := 50
		if value := query.Get("limit"); value != "" {
			var err error
			limit, err = strconv.Atoi(value)
			if err != nil {
				return nil, ErrInvalid
			}
		}
		return store.NotificationSummary(r.Context(), p, r.PathValue("workspace"), query.Get("after"), limit)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/devices", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Devices(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/devices", a.route(func(r *http.Request, p Principal) (any, error) {
		var in RegisterDevice
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RegisterDevice(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/devices/{device}/revoke", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.RevokeDevice(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("device"))
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/devices/{device}/deliveries", a.route(func(r *http.Request, p Principal) (any, error) {
		query := r.URL.Query()
		if len(query["limit"]) > 1 {
			return nil, ErrInvalid
		}
		for name := range query {
			if name != "limit" {
				return nil, ErrInvalid
			}
		}
		limit := 0
		if value := query.Get("limit"); value != "" {
			var err error
			limit, err = strconv.Atoi(value)
			if err != nil {
				return nil, ErrInvalid
			}
		}
		return store.Deliveries(r.Context(), p, r.PathValue("workspace"), r.PathValue("device"), limit)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/devices/{device}/deliveries/ack", a.route(func(r *http.Request, p Principal) (any, error) {
		var in AcknowledgeDeliveries
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.AcknowledgeDeliveries(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("device"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateAgent(r.Context(), p, key(r), r.PathValue("workspace"), in.ID, in.Name)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/agents/{agent}/disable", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.DisableAgent(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("agent"))
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/budget", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.WorkspaceBudget(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/budget", a.route(func(r *http.Request, p Principal) (any, error) {
		var in BudgetLimit
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SetWorkspaceBudget(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/tokens", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.AccessTokens(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/tokens", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewAccessToken
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateAccessToken(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/tokens/{token}/revoke", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.RevokeAccessToken(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("token"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/tokens/{token}/rotate", a.route(func(r *http.Request, p Principal) (any, error) {
		var in AccessTokenRotation
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RotateAccessToken(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("token"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/mcp-calls", a.route(func(r *http.Request, p Principal) (any, error) {
		filter, err := mcpCallFilter(r)
		if err != nil {
			return nil, err
		}
		return store.MCPCallsFiltered(r.Context(), p, r.PathValue("workspace"), filter)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/mcp-calls/archive", a.route(func(r *http.Request, p Principal) (any, error) {
		filter, err := mcpCallArchiveFilter(r)
		if err != nil {
			return nil, err
		}
		return store.MCPCallArchive(r.Context(), p, r.PathValue("workspace"), filter)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/mcp-calls/archive/purge", a.route(func(r *http.Request, p Principal) (any, error) {
		var in PurgeMCPCallArchiveInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.PurgeMCPCallArchive(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/policies", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.ListTenantPolicies(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/policies", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewTenantPolicy
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		ws := r.PathValue("workspace")
		if strings.TrimSpace(in.WorkspaceID) == "" {
			in.WorkspaceID = ws
		} else if strings.TrimSpace(in.WorkspaceID) != ws {
			return nil, ErrInvalid
		}
		return store.UpsertTenantPolicy(r.Context(), p, key(r), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/proposals", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.OrgProposals(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/proposals", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewOrgProposal
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateOrgProposal(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/proposals/{proposal}/decide", a.route(func(r *http.Request, p Principal) (any, error) {
		var in DecideOrgProposalInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DecideOrgProposal(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("proposal"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/knowledge", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.KnowledgeEntries(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/knowledge/{entry}/decide", a.route(func(r *http.Request, p Principal) (any, error) {
		var in DecideKnowledgeEntryInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DecideKnowledgeEntry(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("entry"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/knowledge/{entry}/deprecate", a.route(func(r *http.Request, p Principal) (any, error) {
		var in KnowledgeTransitionInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DeprecateKnowledgeEntry(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("entry"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/knowledge/{entry}/revoke", a.route(func(r *http.Request, p Principal) (any, error) {
		var in KnowledgeTransitionInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RevokeKnowledgeEntry(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("entry"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/knowledge/{entry}/redact", a.route(func(r *http.Request, p Principal) (any, error) {
		var in KnowledgePrivacyRedaction
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RedactKnowledgeEntry(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("entry"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/knowledge/{entry}/versions", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.KnowledgeEntryVersions(r.Context(), p, r.PathValue("workspace"), r.PathValue("entry"))
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/team-matrix", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.TeamMatrix(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/teams", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewTeam
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateTeam(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/teams/{team}", a.route(func(r *http.Request, p Principal) (any, error) {
		var in UpdateTeam
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.UpdateTeam(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("team"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/teams/{team}/assignments", a.route(func(r *http.Request, p Principal) (any, error) {
		var in SetTeamAssignmentInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SetTeamAssignment(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("team"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/budget/events", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.BudgetEvents(r.Context(), p, r.PathValue("workspace"), after, limit)
	}))
	mux.HandleFunc("GET /v1/governance-events", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.GovernanceEvents(r.Context(), p, after, limit)
	}))
	mux.HandleFunc("GET /v1/projects", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Projects(r.Context(), p)
	}))
	mux.HandleFunc("POST /v1/projects", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			WorkspaceID string `json:"workspace_id"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.WorkspaceID == "" {
			in.WorkspaceID = DefaultWorkspace
		}
		return store.CreateProjectInWorkspace(r.Context(), p, key(r), in.WorkspaceID, in.ID, in.Name)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/pause", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.PauseProject(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/resume", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.ResumeProject(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/archive", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.ArchiveProject(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/cancel", a.route(func(r *http.Request, p Principal) (any, error) {
		var in LifecycleCommand
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CancelProject(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/mock-harnesses", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		err := store.RegisterMock(r.Context(), p, key(r), r.PathValue("project"), in.ID)
		return struct {
			ID string `json:"id"`
		}{in.ID}, err
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewTask
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateTask(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/knowledge", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewKnowledgeDraft
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SubmitKnowledgeDraft(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/graph", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := stringPage(r, MaxGraphTasks)
		if err != nil {
			return nil, err
		}
		if after == "" && limit == 0 {
			return store.TaskGraph(r.Context(), p, r.PathValue("project"))
		}
		return store.TaskGraphPage(r.Context(), p, r.PathValue("project"), after, limit)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.GetTask(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/deliverables", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.TaskDeliverables(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/facts", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.TaskFacts(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/recovery-evidence", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.TaskRecoveryEvidence(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/recovery-evidence/compare", a.route(func(r *http.Request, p Principal) (any, error) {
		var in RecoveryCompareRequest
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Before.TaskState == "" && in.Before.TaskVersion == 0 && len(in.Before.AuditRefs) == 0 {
			return nil, ErrInvalid
		}
		if !recoveryPointMatchesTask(in.Before, r.PathValue("project"), r.PathValue("task")) ||
			(in.After != nil && !recoveryPointMatchesTask(*in.After, r.PathValue("project"), r.PathValue("task"))) {
			return nil, ErrInvalid
		}
		live, err := store.TaskRecoveryEvidence(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
		if err != nil {
			return nil, err
		}
		after := live
		if in.After != nil {
			after = *in.After
		}
		return DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: in.Before, After: after}), nil
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/diagnostics/evidence", a.route(func(r *http.Request, p Principal) (any, error) {
		var in TaskEvidenceDiagnosticRequest
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DiagnoseTaskEvidence(r.Context(), p, r.PathValue("project"), r.PathValue("task"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/artifacts/{version}/content", a.route(func(r *http.Request, p Principal) (any, error) {
		version, err := artifactVersion(r)
		if err != nil {
			return nil, err
		}
		return store.ArtifactContent(r.Context(), p, r.PathValue("project"), r.PathValue("task"), version)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/artifacts/{version}/content", a.route(func(r *http.Request, p Principal) (any, error) {
		version, err := artifactVersion(r)
		if err != nil {
			return nil, err
		}
		var in ArtifactContentUpload
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.AttachArtifactContent(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), version, in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/events", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.Events(r.Context(), p, r.PathValue("project"), after, limit)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/replay", a.route(func(r *http.Request, p Principal) (any, error) {
		in, err := replayRequest(r)
		if err != nil {
			return nil, err
		}
		return store.Replay(r.Context(), p, r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/ide-workspace", a.route(func(r *http.Request, p Principal) (any, error) {
		for name := range r.URL.Query() {
			if name != "task" {
				return nil, ErrInvalid
			}
		}
		values := r.URL.Query()["task"]
		if len(values) > 1 {
			return nil, ErrInvalid
		}
		taskID := ""
		if len(values) == 1 {
			taskID = values[0]
			if !validID(taskID) {
				return nil, ErrInvalid
			}
		}
		return store.IDEWorkspace(r.Context(), p, r.PathValue("project"), taskID)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/traces", a.route(func(r *http.Request, p Principal) (any, error) {
		in, err := traceRequest(r)
		if err != nil {
			return nil, err
		}
		return store.Traces(r.Context(), p, r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/metrics", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Metrics(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/attention", a.route(func(r *http.Request, p Principal) (any, error) {
		in, err := attentionRequest(r)
		if err != nil {
			return nil, err
		}
		return store.Attention(r.Context(), p, r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/capability-stats", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.ProjectCapabilityStats(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/diagnostics/conflicts", a.route(func(r *http.Request, p Principal) (any, error) {
		var in ProjectConflictDiagnosticRequest
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DiagnoseProjectConflicts(r.Context(), p, r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/messages", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		task, err := optionalTask(r)
		if err != nil {
			return nil, err
		}
		return store.Messages(r.Context(), p, r.PathValue("project"), after, limit, task)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/messages", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewMessage
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SendMessage(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/messages/{message}/redact", a.route(func(r *http.Request, p Principal) (any, error) {
		var in RedactMessageInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RedactMessage(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("message"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/message-retention", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.GetMessageRetention(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/message-retention", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			RetentionDays *int   `json:"retention_days"`
			Version       *int64 `json:"version"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.RetentionDays == nil || in.Version == nil {
			return nil, ErrInvalid
		}
		return store.UpdateMessageRetention(r.Context(), p, key(r), r.PathValue("project"), SetMessageRetentionPolicy{RetentionDays: *in.RetentionDays, Version: *in.Version})
	}))
	mux.HandleFunc("GET /v1/projects/{project}/message-retention/candidates", a.route(func(r *http.Request, p Principal) (any, error) {
		query := r.URL.Query()
		if len(query["after"]) > 1 || len(query["limit"]) > 1 {
			return nil, ErrInvalid
		}
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.ListRetentionCandidates(r.Context(), p, r.PathValue("project"), after, limit)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/messages/read-state", a.route(func(r *http.Request, p Principal) (any, error) {
		task, err := optionalTask(r)
		if err != nil {
			return nil, err
		}
		return store.GetMessageReadState(r.Context(), p, r.PathValue("project"), task)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/notification-preference", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.GetNotificationPreference(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/notification-preference", a.route(func(r *http.Request, p Principal) (any, error) {
		var in struct {
			Mode    NotificationMode `json:"mode"`
			Version *int64           `json:"version"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Version == nil {
			return nil, ErrInvalid
		}
		return store.UpdateNotificationPreference(r.Context(), p, key(r), r.PathValue("project"), SetNotificationPreference{Mode: in.Mode, Version: *in.Version})
	}))
	mux.HandleFunc("POST /v1/projects/{project}/messages/read-state", a.route(func(r *http.Request, p Principal) (any, error) {
		// Version zero is meaningful, so reject a missing/null version instead
		// of treating it as an explicit first acknowledgement.
		var in struct {
			TaskID  string `json:"task_id,omitempty"`
			Cursor  *int64 `json:"cursor"`
			Version *int64 `json:"version"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Cursor == nil || in.Version == nil {
			return nil, ErrInvalid
		}
		return store.MarkMessagesRead(r.Context(), p, key(r), r.PathValue("project"), MarkMessagesRead{TaskID: in.TaskID, Cursor: *in.Cursor, Version: *in.Version})
	}))
	mux.HandleFunc("GET /v1/projects/{project}/stream", a.stream)
	mux.HandleFunc("GET /v1/projects/{project}/subscriptions", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Subscriptions(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/subscriptions", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewSubscription
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateSubscription(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/subscriptions/{subscription}", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Subscription(r.Context(), p, r.PathValue("project"), r.PathValue("subscription"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/subscriptions/{subscription}/poll", a.route(func(r *http.Request, p Principal) (any, error) {
		var in PollSubscription
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.PollEvents(r.Context(), p, r.PathValue("project"), r.PathValue("subscription"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/subscriptions/{subscription}/ack", a.route(func(r *http.Request, p Principal) (any, error) {
		var in AcknowledgeEvents
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.AcknowledgeSubscription(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("subscription"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/claim", a.route(taskCommand(store.Claim)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/draft/edit", a.route(taskCommand(store.EditDraftTask)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/publish", a.route(taskCommand(store.PublishDraftTask)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/dependencies", a.route(taskCommand(store.UpdateTaskDependencies)))
	mux.HandleFunc(harnessHandoffRoute, a.route(func(r *http.Request, p Principal) (any, error) {
		var in HarnessHandoffInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.HandoffExecution(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/harness-handoffs", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.ListHarnessHandoffs(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/start", a.route(taskCommand(store.Start)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/result", a.route(taskCommand(store.SubmitResult)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/review", a.route(taskCommand(store.Review)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/verify", a.route(func(r *http.Request, p Principal) (any, error) {
		var in VerifyTaskInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.VerifyTask(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/revision", a.route(taskCommand(store.RequestRevision)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/cancel", a.route(taskCommand(store.Cancel)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/cancel-request", a.route(taskCommand(store.RequestCancel)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/cancellation-ack", a.route(taskCommand(store.AcknowledgeCancellation)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/control", a.route(taskCommand(store.TakeControl)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/control/release", a.route(taskCommand(store.ReleaseControl)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/recover", a.route(taskCommand(store.RecoverExpired)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/fail", a.route(taskCommand(store.FailTask)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/increase-budget", a.route(taskCommand(store.IncreaseTaskBudget)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/retry", a.route(taskCommand(store.RetryTask)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/reassign", a.route(taskCommand(store.ReassignTask)))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/defer-quota", a.route(taskCommand(store.DeferTaskOnQuota)))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/objections", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.ListObjections(r.Context(), p, r.PathValue("project"), r.PathValue("task"), after, limit)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/objections/{objection}/disposition", a.route(func(r *http.Request, p Principal) (any, error) {
		var in ObjectionDispositionInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.DisposeObjection(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), r.PathValue("objection"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/context-notes", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.TaskContextNotes(r.Context(), p, r.PathValue("project"), r.PathValue("task"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/context-notes", a.route(func(r *http.Request, p Principal) (any, error) {
		var in PromoteContextNoteInput
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.PromoteMessageToTaskContext(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/subscriptions/quotas", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.SubscriptionQuotas(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/subscriptions/{subscription}/quota", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewSubscriptionQuota
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.SetSubscriptionQuota(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("subscription"), in)
	}))
	mux.HandleFunc("GET /v1/workspaces/{workspace}/adapters", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Adapters(r.Context(), p, r.PathValue("workspace"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/adapters", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewAdapter
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.RegisterAdapter(r.Context(), p, key(r), r.PathValue("workspace"), in)
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/adapters/{adapter}/disable", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.DisableAdapter(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("adapter"))
	}))
	mux.HandleFunc("POST /v1/workspaces/{workspace}/adapters/{adapter}/health", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.CheckAdapterHealth(r.Context(), p, key(r), r.PathValue("workspace"), r.PathValue("adapter"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/executions", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := stringPage(r, MaxExecutionList)
		if err != nil {
			return nil, err
		}
		return store.ExecutionsPage(r.Context(), p, r.PathValue("project"), r.PathValue("task"), after, limit)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/executions", a.route(func(r *http.Request, p Principal) (any, error) {
		var in ExecutionRequest
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.Execute(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/tasks/{task}/executions/{execution}/output", a.route(func(r *http.Request, p Principal) (any, error) {
		query := r.URL.Query()
		if len(query["after"]) > 1 {
			return nil, ErrInvalid
		}
		after := 0
		if value := query.Get("after"); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return nil, ErrInvalid
			}
			after = parsed
		}
		return store.ReadExecutionOutput(r.Context(), p, r.PathValue("project"), r.PathValue("task"), r.PathValue("execution"), after)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/tasks/{task}/executions/{execution}/cancel", a.route(func(r *http.Request, p Principal) (any, error) {
		var in CancelExecution
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CancelExecution(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), r.PathValue("execution"), in)
	}))
	mux.HandleFunc("GET /v1/projects/{project}/webhooks", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.Webhooks(r.Context(), p, r.PathValue("project"))
	}))
	mux.HandleFunc("POST /v1/projects/{project}/webhooks", a.route(func(r *http.Request, p Principal) (any, error) {
		var in NewWebhook
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return store.CreateWebhook(r.Context(), p, key(r), r.PathValue("project"), in)
	}))
	mux.HandleFunc("POST /v1/projects/{project}/webhooks/{webhook}/disable", a.route(func(r *http.Request, p Principal) (any, error) {
		return store.DisableWebhook(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("webhook"))
	}))
	mux.HandleFunc("GET /v1/projects/{project}/webhooks/deliveries", a.route(func(r *http.Request, p Principal) (any, error) {
		after, limit, err := page(r)
		if err != nil {
			return nil, err
		}
		return store.WebhookDeliveries(r.Context(), p, r.PathValue("project"), after, limit)
	}))
	// The MCP, Webhook, and A2A endpoints perform their own token or HMAC
	// authentication because external clients do not hold a host session.
	mux.Handle("POST /v1/mcp", NewMCPHandler(store))
	mux.Handle("POST /v1/webhooks/{webhook}", NewWebhookHandler(store))
	a2a := NewA2AHandler(store)
	mux.Handle("GET /v1/a2a/agent-card", a2a)
	mux.Handle("POST /v1/a2a/tasks", a2a)
	mux.Handle("GET /v1/a2a/tasks/{project}/{task}", a2a)
	mux.Handle("GET /v1/a2a/projects/{project}/replay", a2a)
	mux.Handle("GET /v1/a2a/projects/{project}/traces", a2a)
	mux.Handle("GET /v1/a2a/projects/{project}/metrics", a2a)
	mux.Handle("GET /v1/a2a/projects/{project}/attention", a2a)
	return mux
}

func stringPage(r *http.Request, maxLimit int) (string, int, error) {
	query := r.URL.Query()
	if len(query["after"]) > 1 || len(query["limit"]) > 1 {
		return "", 0, ErrInvalid
	}
	after := query.Get("after")
	limit := 0
	if v := query.Get("limit"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil || parsed < 1 || parsed > maxLimit {
			return "", 0, ErrInvalid
		}
		limit = parsed
	}
	return after, limit, nil
}

func page(r *http.Request) (int64, int, error) {
	query := r.URL.Query()
	if len(query["after"]) > 1 || len(query["limit"]) > 1 {
		return 0, 0, ErrInvalid
	}
	after, limit := int64(0), 100
	var err error
	if v := query.Get("after"); v != "" {
		after, err = strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, 0, ErrInvalid
		}
	}
	if v := query.Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil {
			return 0, 0, ErrInvalid
		}
	}
	return after, limit, nil
}

// optionalTask rejects repeated filter values instead of silently choosing one.
func optionalTask(r *http.Request) (string, error) {
	values := r.URL.Query()["task"]
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 {
		return "", ErrInvalid
	}
	return values[0], nil
}

// replayRequest rejects repeated values instead of silently choosing one: an
// ambiguous cursor would let a replay report a window it never actually read.
func replayRequest(r *http.Request) (ReplayRequest, error) {
	query := r.URL.Query()
	var in ReplayRequest
	for _, name := range []string{"task", "after", "through", "state_after", "message_after", "message_through", "limit"} {
		if len(query[name]) > 1 {
			return ReplayRequest{}, ErrInvalid
		}
	}
	in.Task = query.Get("task")
	in.StateAfter = query.Get("state_after")
	for _, field := range []struct {
		name string
		dst  *int64
	}{
		{"after", &in.After},
		{"through", &in.Through},
		{"message_after", &in.MessageAfter},
		{"message_through", &in.MessageThrough},
	} {
		if value := query.Get(field.name); value != "" {
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return ReplayRequest{}, ErrInvalid
			}
			*field.dst = parsed
		}
	}
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return ReplayRequest{}, ErrInvalid
		}
		in.Limit = parsed
	}
	return in, nil
}

// traceRequest rejects repeated values for the same reason replayRequest does:
// an ambiguous keyset cursor would export a window the caller never asked for.
func traceRequest(r *http.Request) (TraceRequest, error) {
	query := r.URL.Query()
	var in TraceRequest
	for _, name := range []string{"after", "after_id", "limit"} {
		if len(query[name]) > 1 {
			return TraceRequest{}, ErrInvalid
		}
	}
	in.AfterID = query.Get("after_id")
	if value := query.Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return TraceRequest{}, ErrInvalid
		}
		in.After = parsed
	}
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return TraceRequest{}, ErrInvalid
		}
		in.Limit = parsed
	}
	return in, nil
}

// attentionRequest accepts a single optional limit. A repeated parameter is
// rejected rather than resolved by first-wins, matching the fail-closed parsing
// used by the other read surfaces.
func attentionRequest(r *http.Request) (AttentionRequest, error) {
	query := r.URL.Query()
	var in AttentionRequest
	if len(query["limit"]) > 1 {
		return AttentionRequest{}, ErrInvalid
	}
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return AttentionRequest{}, ErrInvalid
		}
		in.Limit = parsed
	}
	return in, nil
}

func mcpCallFilter(r *http.Request) (MCPCallFilter, error) {
	query := r.URL.Query()
	filter := MCPCallFilter{
		TokenID: query.Get("token_id"),
		ActorID: query.Get("actor_id"),
		Tool:    query.Get("tool"),
		Project: query.Get("project"),
		Outcome: query.Get("outcome"),
	}
	for _, field := range []struct {
		name string
		dst  *int64
	}{{"after", &filter.After}, {"before", &filter.Before}} {
		if value := query.Get(field.name); value != "" {
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return MCPCallFilter{}, ErrInvalid
			}
			*field.dst = parsed
		}
	}
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return MCPCallFilter{}, ErrInvalid
		}
		filter.Limit = parsed
	}
	// Repeated filters are ambiguous for an audit export; reject instead of
	// silently taking the first value.
	for _, name := range []string{"token_id", "actor_id", "tool", "project", "outcome", "after", "before", "limit"} {
		if len(query[name]) > 1 {
			return MCPCallFilter{}, ErrInvalid
		}
	}
	return filter, nil
}

func mcpCallArchiveFilter(r *http.Request) (MCPCallArchiveFilter, error) {
	query := r.URL.Query()
	for _, name := range []string{"after", "through", "limit"} {
		if len(query[name]) > 1 {
			return MCPCallArchiveFilter{}, ErrInvalid
		}
	}
	for name := range query {
		if name != "after" && name != "through" && name != "limit" {
			return MCPCallArchiveFilter{}, ErrInvalid
		}
	}
	var filter MCPCallArchiveFilter
	for _, field := range []struct {
		name string
		dst  *int64
	}{{"after", &filter.After}, {"through", &filter.Through}} {
		if value := query.Get(field.name); value != "" {
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return MCPCallArchiveFilter{}, ErrInvalid
			}
			*field.dst = parsed
		}
	}
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return MCPCallArchiveFilter{}, ErrInvalid
		}
		filter.Limit = parsed
	}
	return filter, nil
}

func key(r *http.Request) string { return r.Header.Get("Idempotency-Key") }

func artifactVersion(r *http.Request) (int64, error) {
	version, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || version < 1 || version > MaxArtifactVersions {
		return 0, ErrInvalid
	}
	return version, nil
}

// RecoveryCompareRequest compares a supplied baseline recovery snapshot
// against either a supplied second point or the task's live persisted objective evidence.
type RecoveryCompareRequest struct {
	Before RecoveryEvidencePoint  `json:"before"`
	After  *RecoveryEvidencePoint `json:"after,omitempty"`
}

func decode(r *http.Request, target any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return ErrInvalid
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return ErrInvalid
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

type endpoint func(*http.Request, Principal) (any, error)

func taskCommand[T any](command func(context.Context, Principal, string, string, string, T) (Task, error)) endpoint {
	return func(r *http.Request, p Principal) (any, error) {
		var in T
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return command(r.Context(), p, key(r), r.PathValue("project"), r.PathValue("task"), in)
	}
}

func (a *HTTP) route(run endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if a.store == nil || a.auth == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		p, err := a.auth(r)
		if err != nil || !validID(p.TenantID) || !validID(p.ActorID) || (p.Kind != Human && p.Kind != Mock) {
			writeError(w, http.StatusUnauthorized, "authentication_required")
			return
		}
		if r.Method == http.MethodPost {
			limit := int64(64 << 10)
			// Base64-encoded content needs a larger envelope, but the decoded
			// bytes are still bounded by MaxArtifactContentBytes in the store.
			if strings.HasSuffix(r.URL.Path, "/content") {
				limit = 256 << 10
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		result, err := run(r, p)
		if err != nil {
			if r.Pattern == harnessHandoffRoute && errors.Is(err, ErrBusy) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "execution_busy",
					"hint":  "Wait for the current execution or ask an operator to stop it with ccctl execution-cancel. Confirm termination, refresh the task version and control lease, then retry handoff.",
				})
				return
			}
			writeStoreError(w, err)
			return
		}
		encoder := json.NewEncoder(w)
		if _, ok := result.(RoleTemplateBundle); ok {
			// Preserve the export page's compact byte-budget guarantee.
			encoder.SetEscapeHTML(false)
		}
		_ = encoder.Encode(result)
	}
}

// writeStoreError maps the domain's sentinel errors to the stable HTTP error
// contract. It is shared by the JSON command routes and the event stream, which
// writes its own protocol after a successful upgrade.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, "validation")
	case errors.Is(err, ErrDenied):
		writeError(w, http.StatusForbidden, "authorization")
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrQuota):
		writeError(w, http.StatusConflict, "budget_exhausted")
	case errors.Is(err, ErrSubscriptionLimit):
		writeError(w, http.StatusConflict, "subscription_limit")
	case errors.Is(err, ErrTokenLimit):
		writeError(w, http.StatusConflict, "token_limit")
	case errors.Is(err, ErrWebhookLimit):
		writeError(w, http.StatusConflict, "webhook_limit")
	case errors.Is(err, ErrStreamLimit):
		writeError(w, http.StatusTooManyRequests, "stream_limit")
	case errors.Is(err, ErrUnsupported):
		writeError(w, http.StatusNotImplemented, "unsupported")
	case errors.Is(err, ErrUnhealthy):
		writeError(w, http.StatusConflict, "adapter_unhealthy")
	case errors.Is(err, ErrAuthRequired):
		writeError(w, http.StatusConflict, "adapter_auth_required")
	case errors.Is(err, ErrQuotaExhausted):
		writeError(w, http.StatusConflict, "adapter_quota_exhausted")
	case errors.Is(err, ErrBusy):
		writeError(w, http.StatusConflict, "execution_busy")
	case errors.Is(err, ErrProvenanceRequired):
		writeError(w, http.StatusConflict, "token_provenance_required")
	case errors.Is(err, ErrSecretStoreUnavailable):
		writeError(w, http.StatusConflict, "secret_store_unavailable")
	case errors.Is(err, ErrVerification):
		writeError(w, http.StatusConflict, "verification_failed")
	case errors.Is(err, ErrLifecycle):
		writeError(w, http.StatusConflict, "lifecycle")
	case errors.Is(err, ErrConflict), errors.Is(err, ErrExpired):
		writeError(w, http.StatusConflict, "conflict")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error")
	}
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxRoleTools             = 32
	maxRoleIOTerms           = 16
	maxImportedRoleTemplates = 64
	// Leave transport headroom under the existing 64 KiB host body cap.
	maxRoleTemplatePageBytes = 60 << 10
)

func normalizeRoleTerms(items []string, maxItems, maxBytes int) ([]string, error) {
	if len(items) > maxItems {
		return nil, ErrInvalid
	}
	seen := make(map[string]bool, len(items))
	clean := make([]string, 0, len(items))
	for _, raw := range items {
		term := strings.TrimSpace(raw)
		if !utf8.ValidString(term) || !validText(term, maxBytes) {
			return nil, ErrInvalid
		}
		if seen[term] {
			continue
		}
		seen[term] = true
		clean = append(clean, term)
	}
	return clean, nil
}

func normalizeRoleSpec(name, objective string, tools []string, maxBudget int64, ioContract RoleIOContract) (string, string, []string, string, RoleIOContract, string, error) {
	cleanName := strings.TrimSpace(name)
	cleanObjective := strings.TrimSpace(objective)
	if !utf8.ValidString(cleanName) || !utf8.ValidString(cleanObjective) || !validText(cleanName, 200) || !validText(cleanObjective, 2000) || maxBudget < 0 {
		return "", "", nil, "", RoleIOContract{}, "", ErrInvalid
	}
	cleanTools, err := normalizeRoleTerms(tools, maxRoleTools, 300)
	if err != nil {
		return "", "", nil, "", RoleIOContract{}, "", err
	}
	inTerms, err := normalizeRoleTerms(ioContract.RequiredInputTerms, maxRoleIOTerms, 200)
	if err != nil {
		return "", "", nil, "", RoleIOContract{}, "", err
	}
	outTerms, err := normalizeRoleTerms(ioContract.RequiredOutputTerms, maxRoleIOTerms, 200)
	if err != nil {
		return "", "", nil, "", RoleIOContract{}, "", err
	}
	cleanIO := RoleIOContract{
		RequiredInputTerms:  inTerms,
		RequiredOutputTerms: outTerms,
	}
	encodedTools, err := json.Marshal(cleanTools)
	if err != nil {
		return "", "", nil, "", RoleIOContract{}, "", err
	}
	encodedIO, err := json.Marshal(cleanIO)
	if err != nil {
		return "", "", nil, "", RoleIOContract{}, "", err
	}
	return cleanName, cleanObjective, cleanTools, string(encodedTools), cleanIO, string(encodedIO), nil
}

const agentRoleColumns = `workspace_id, id, name, objective, tools_allowlist, max_budget, io_contract_json, active, version, created_by, created_at, updated_at`

func scanAgentRole(row rowScanner) (AgentRole, error) {
	var (
		role      AgentRole
		toolsJSON string
		ioJSON    string
		activeInt int
	)
	err := row.Scan(
		&role.WorkspaceID, &role.ID, &role.Name, &role.Objective,
		&toolsJSON, &role.MaxBudget, &ioJSON, &activeInt,
		&role.Version, &role.CreatedBy, &role.CreatedAt, &role.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRole{}, ErrNotFound
	}
	if err != nil {
		return AgentRole{}, err
	}
	role.Active = activeInt != 0
	if err := json.Unmarshal([]byte(toolsJSON), &role.ToolsAllowlist); err != nil {
		return AgentRole{}, fmt.Errorf("decode role tools_allowlist: %w", err)
	}
	if role.ToolsAllowlist == nil {
		role.ToolsAllowlist = make([]string, 0)
	}
	if strings.TrimSpace(ioJSON) != "" {
		if err := json.Unmarshal([]byte(ioJSON), &role.IOContract); err != nil {
			return AgentRole{}, fmt.Errorf("decode role io_contract: %w", err)
		}
	}
	return role, nil
}

func readAgentRole(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, roleID string) (AgentRole, error) {
	return scanAgentRole(tx.QueryRowContext(ctx,
		`SELECT `+agentRoleColumns+` FROM cc_role WHERE tenant_id=? AND workspace_id=? AND id=?`,
		tenantID, workspaceID, roleID,
	))
}

func readAgentRoleBinding(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID string) (AgentRoleBinding, bool, error) {
	var b AgentRoleBinding
	err := tx.QueryRowContext(ctx,
		`SELECT workspace_id, agent_id, role_id, version, reason, bound_by, bound_at
		 FROM cc_agent_role WHERE tenant_id=? AND workspace_id=? AND agent_id=?`,
		tenantID, workspaceID, agentID,
	).Scan(&b.WorkspaceID, &b.AgentID, &b.RoleID, &b.Version, &b.Reason, &b.BoundBy, &b.BoundAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRoleBinding{}, false, nil
	}
	if err != nil {
		return AgentRoleBinding{}, false, err
	}
	if b.RoleID != "" {
		role, err := readAgentRole(ctx, tx, tenantID, workspaceID, b.RoleID)
		if err != nil {
			return AgentRoleBinding{}, false, err
		}
		b.Role = &role
	}
	return b, true, nil
}

// CreateRole defines a workspace-scoped agent role with explicit objective,
// tool allowlist, budget ceiling, and input/output contract.
func (s *Store) CreateRole(ctx context.Context, p Principal, key, workspace string, in NewAgentRole) (AgentRole, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRole{}, err
	}
	if !validID(workspace) || !validID(in.ID) {
		return AgentRole{}, ErrInvalid
	}
	name, objective, _, toolsJSON, _, ioJSON, err := normalizeRoleSpec(in.Name, in.Objective, in.ToolsAllowlist, in.MaxBudget, in.IOContract)
	if err != nil {
		return AgentRole{}, err
	}
	return mutate(ctx, s, p, key, "role.create", struct {
		Workspace string
		Role      NewAgentRole
	}{workspace, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRole, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_role WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, in.ID)
		if err != nil {
			return AgentRole{}, err
		}
		if present {
			return AgentRole{}, ErrConflict
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO cc_role(tenant_id,workspace_id,id,name,objective,tools_allowlist,max_budget,io_contract_json,active,version,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,1,1,?,?,?)`,
			p.TenantID, workspace, in.ID, name, objective, toolsJSON, in.MaxBudget, ioJSON, p.ActorID, now, now,
		); err != nil {
			return AgentRole{}, err
		}
		role, err := readAgentRole(ctx, tx, p.TenantID, workspace, in.ID)
		if err != nil {
			return AgentRole{}, err
		}
		return role, s.governanceEvent(ctx, tx, p, workspace, in.ID, "role.created", fmt.Sprintf("max_budget=%d", in.MaxBudget))
	})
}

func (s *Store) applyRoleUpdateTx(ctx context.Context, tx *sql.Tx, p Principal, workspace, roleID string, in UpdateAgentRole, name, objective, toolsJSON, ioJSON string) (AgentRole, []string, error) {
	current, err := readAgentRole(ctx, tx, p.TenantID, workspace, roleID)
	if err != nil {
		return AgentRole{}, nil, err
	}
	if current.Version != in.Version {
		return AgentRole{}, nil, ErrConflict
	}
	active := current.Active
	if in.Active != nil {
		active = *in.Active
	}
	now := s.now().Unix()
	res, err := tx.ExecContext(ctx,
		`UPDATE cc_role SET name=?, objective=?, tools_allowlist=?, max_budget=?, io_contract_json=?, active=?, version=version+1, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=? AND version=?`,
		name, objective, toolsJSON, in.MaxBudget, ioJSON, boolInt(active), now, p.TenantID, workspace, roleID, in.Version,
	)
	if err != nil {
		return AgentRole{}, nil, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return AgentRole{}, nil, ErrConflict
	}
	var executionIDs []string
	if current.Active && !active {
		ids, err := s.cancelWorkspaceExecutions(ctx, tx, p, workspace, "role_id", roleID, "cancelled by role deactivation")
		if err != nil {
			return AgentRole{}, nil, err
		}
		executionIDs = append(executionIDs, ids...)
	}
	updated, err := readAgentRole(ctx, tx, p.TenantID, workspace, roleID)
	if err != nil {
		return AgentRole{}, nil, err
	}
	if err := s.governanceEvent(ctx, tx, p, workspace, roleID, "role.updated", fmt.Sprintf("version=%d active=%t", updated.Version, updated.Active)); err != nil {
		return AgentRole{}, nil, err
	}
	return updated, executionIDs, nil
}

// UpdateRole updates an existing workspace role with optimistic version checking.
// Deactivating an active role cancels any running executions owned by agents
// currently bound to that role and signals their runners after commit.
func (s *Store) UpdateRole(ctx context.Context, p Principal, key, workspace, roleID string, in UpdateAgentRole) (AgentRole, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRole{}, err
	}
	if !validID(workspace) || !validID(roleID) || in.Version <= 0 {
		return AgentRole{}, ErrInvalid
	}
	name, objective, _, toolsJSON, _, ioJSON, err := normalizeRoleSpec(in.Name, in.Objective, in.ToolsAllowlist, in.MaxBudget, in.IOContract)
	if err != nil {
		return AgentRole{}, err
	}
	var executionIDs []string
	updated, err := mutate(ctx, s, p, key, "role.update", struct {
		Workspace string
		RoleID    string
		Input     UpdateAgentRole
	}{workspace, roleID, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRole, error) {
		role, ids, err := s.applyRoleUpdateTx(ctx, tx, p, workspace, roleID, in, name, objective, toolsJSON, ioJSON)
		if err != nil {
			return AgentRole{}, err
		}
		executionIDs = append(executionIDs, ids...)
		return role, nil
	})
	if err != nil {
		return AgentRole{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return updated, nil
}

// Roles lists workspace agent roles ordered by id.
func (s *Store) Roles(ctx context.Context, p Principal, workspace string) ([]AgentRole, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+agentRoleColumns+` FROM cc_role WHERE tenant_id=? AND workspace_id=? ORDER BY id`, p.TenantID, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]AgentRole, 0)
	for rows.Next() {
		role, err := scanAgentRole(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, role)
	}
	return result, rows.Err()
}

// AgentRoleBinding returns one agent's current role binding (Version 0 when unbound).
func (s *Store) AgentRoleBinding(ctx context.Context, p Principal, workspace, agentID string) (AgentRoleBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRoleBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) {
		return AgentRoleBinding{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentRoleBinding{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return AgentRoleBinding{}, err
	}
	present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, agentID)
	if err != nil {
		return AgentRoleBinding{}, err
	}
	if !present {
		return AgentRoleBinding{}, ErrNotFound
	}
	binding, found, err := readAgentRoleBinding(ctx, tx, p.TenantID, workspace, agentID)
	if err != nil {
		return AgentRoleBinding{}, err
	}
	if !found {
		return AgentRoleBinding{WorkspaceID: workspace, AgentID: agentID, Version: 0}, nil
	}
	return binding, nil
}

// BindAgentRole dynamically binds or switches an agent identity's role within a
// workspace. Mutations are blocked while the agent has a running execution or
// holds a task under an active human handoff lease.
func (s *Store) BindAgentRole(ctx context.Context, p Principal, key, workspace, agentID string, in BindAgentRoleInput) (AgentRoleBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRoleBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) || !validID(in.RoleID) || in.Version < 0 || (in.Reason != "" && !validText(in.Reason, 1000)) {
		return AgentRoleBinding{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "agent.role.bind", struct {
		Workspace string
		Agent     string
		Input     BindAgentRoleInput
	}{workspace, agentID, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRoleBinding, error) {
		if err := requireAgentRuntimeMutable(ctx, tx, p.TenantID, workspace, agentID); err != nil {
			return AgentRoleBinding{}, err
		}
		role, err := readAgentRole(ctx, tx, p.TenantID, workspace, in.RoleID)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		if !role.Active {
			return AgentRoleBinding{}, ErrConflict
		}
		existing, found, err := readAgentRoleBinding(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		now := s.now().Unix()
		reason := strings.TrimSpace(in.Reason)
		if !found {
			if in.Version != 0 {
				return AgentRoleBinding{}, ErrConflict
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO cc_agent_role(tenant_id,workspace_id,agent_id,role_id,version,reason,bound_by,bound_at) VALUES(?,?,?,?,1,?,?,?)`,
				p.TenantID, workspace, agentID, in.RoleID, reason, p.ActorID, now,
			); err != nil {
				return AgentRoleBinding{}, err
			}
		} else {
			if existing.Version != in.Version {
				return AgentRoleBinding{}, ErrConflict
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE cc_agent_role SET role_id=?, version=version+1, reason=?, bound_by=?, bound_at=? WHERE tenant_id=? AND workspace_id=? AND agent_id=? AND version=?`,
				in.RoleID, reason, p.ActorID, now, p.TenantID, workspace, agentID, in.Version,
			)
			if err != nil {
				return AgentRoleBinding{}, err
			}
			n, err := res.RowsAffected()
			if err != nil || n != 1 {
				return AgentRoleBinding{}, ErrConflict
			}
		}
		updated, _, err := readAgentRoleBinding(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, agentID, "agent.role_bound", fmt.Sprintf("role=%s version=%d", in.RoleID, updated.Version))
	})
}

// UnbindAgentRole clears an agent's active role binding under optimistic
// version control while respecting running-execution and handoff guards.
func (s *Store) UnbindAgentRole(ctx context.Context, p Principal, key, workspace, agentID string, in UnbindAgentRoleInput) (AgentRoleBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRoleBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) || in.Version <= 0 || (in.Reason != "" && !validText(in.Reason, 1000)) {
		return AgentRoleBinding{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "agent.role.unbind", struct {
		Workspace string
		Agent     string
		Input     UnbindAgentRoleInput
	}{workspace, agentID, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRoleBinding, error) {
		if err := requireAgentRuntimeMutable(ctx, tx, p.TenantID, workspace, agentID); err != nil {
			return AgentRoleBinding{}, err
		}
		existing, found, err := readAgentRoleBinding(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		if !found || existing.Version != in.Version {
			return AgentRoleBinding{}, ErrConflict
		}
		now := s.now().Unix()
		reason := strings.TrimSpace(in.Reason)
		res, err := tx.ExecContext(ctx,
			`UPDATE cc_agent_role SET role_id='', version=version+1, reason=?, bound_by=?, bound_at=? WHERE tenant_id=? AND workspace_id=? AND agent_id=? AND version=?`,
			reason, p.ActorID, now, p.TenantID, workspace, agentID, in.Version,
		)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return AgentRoleBinding{}, ErrConflict
		}
		updated, _, err := readAgentRoleBinding(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRoleBinding{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, agentID, "agent.role_unbound", fmt.Sprintf("version=%d", updated.Version))
	})
}

func readActiveBoundRoleForAgent(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID string) (AgentRole, bool, error) {
	binding, found, err := readAgentRoleBinding(ctx, tx, tenantID, workspaceID, agentID)
	if err != nil || !found || binding.RoleID == "" || binding.Role == nil {
		return AgentRole{}, false, err
	}
	return *binding.Role, true, nil
}

func containsAllTermsCI(haystack string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	lower := strings.ToLower(haystack)
	for _, term := range terms {
		if !strings.Contains(lower, strings.ToLower(term)) {
			return false
		}
	}
	return true
}

func checkAgentClaimRoleInTx(ctx context.Context, tx *sql.Tx, tenantID, projectID, agentID string, t Task) error {
	workspace, err := projectWorkspace(ctx, tx, Principal{TenantID: tenantID}, projectID)
	if err != nil {
		return err
	}
	role, bound, err := readActiveBoundRoleForAgent(ctx, tx, tenantID, workspace, agentID)
	if err != nil || !bound {
		return err
	}
	if !role.Active {
		return ErrDenied
	}
	if role.MaxBudget > 0 && t.Budget > role.MaxBudget {
		return ErrDenied
	}
	if !containsAllTermsCI(t.Objective+"\n"+t.Acceptance, role.IOContract.RequiredInputTerms) {
		return ErrDenied
	}
	return nil
}

func checkAgentSubmitRoleInTx(ctx context.Context, tx *sql.Tx, tenantID, projectID, agentID, evidence string) error {
	workspace, err := projectWorkspace(ctx, tx, Principal{TenantID: tenantID}, projectID)
	if err != nil {
		return err
	}
	role, bound, err := readActiveBoundRoleForAgent(ctx, tx, tenantID, workspace, agentID)
	if err != nil || !bound {
		return err
	}
	if !role.Active {
		return ErrDenied
	}
	if !containsAllTermsCI(evidence, role.IOContract.RequiredOutputTerms) {
		return ErrDenied
	}
	return nil
}

func checkAgentExecutionRoleInTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID, program string) error {
	role, bound, err := readActiveBoundRoleForAgent(ctx, tx, tenantID, workspaceID, agentID)
	if err != nil || !bound {
		return err
	}
	if !role.Active {
		return ErrDenied
	}
	if len(role.ToolsAllowlist) > 0 {
		baseOS := filepath.Base(program)
		basePOSIX := path.Base(program)
		if !slices.Contains(role.ToolsAllowlist, program) &&
			!slices.Contains(role.ToolsAllowlist, baseOS) &&
			!slices.Contains(role.ToolsAllowlist, basePOSIX) {
			return ErrDenied
		}
	}
	return nil
}

func checkAgentMessageRoleInTx(ctx context.Context, tx *sql.Tx, tenantID, projectID, agentID string) error {
	workspace, err := projectWorkspace(ctx, tx, Principal{TenantID: tenantID}, projectID)
	if err != nil {
		return err
	}
	role, bound, err := readActiveBoundRoleForAgent(ctx, tx, tenantID, workspace, agentID)
	if err != nil || !bound {
		return err
	}
	if !role.Active {
		return ErrDenied
	}
	return nil
}

// ExportRoleTemplates returns the first portable page of active workspace
// roles. Every page fits the import count and host body limits.
func (s *Store) ExportRoleTemplates(ctx context.Context, p Principal, workspace string) (RoleTemplateBundle, error) {
	return s.ExportRoleTemplatesPage(ctx, p, workspace, "", 0)
}

// roleTemplateWireSize uses the same compact JSON encoding as the export
// response. JSON is not rendered as HTML, so avoid unnecessary HTML escaping
// that could otherwise turn a legal single role into an oversized page.
func roleTemplateWireSize(bundle RoleTemplateBundle) (int, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(bundle); err != nil {
		return 0, err
	}
	return buf.Len(), nil
}

func (s *Store) ExportRoleTemplatesPage(ctx context.Context, p Principal, workspace, after string, limit int) (RoleTemplateBundle, error) {
	if err := authorize(p, Human); err != nil {
		return RoleTemplateBundle{}, err
	}
	if !validID(workspace) || (after != "" && !validID(after)) || limit < 0 || limit > maxImportedRoleTemplates {
		return RoleTemplateBundle{}, ErrInvalid
	}
	if limit == 0 {
		limit = maxImportedRoleTemplates
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RoleTemplateBundle{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return RoleTemplateBundle{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+agentRoleColumns+` FROM cc_role WHERE tenant_id=? AND workspace_id=? AND active=1 AND id>? ORDER BY id LIMIT ?`, p.TenantID, workspace, after, limit+1)
	if err != nil {
		return RoleTemplateBundle{}, err
	}
	defer rows.Close()
	bundle := RoleTemplateBundle{Schema: RoleTemplateSchema, WorkspaceID: workspace, ExportedAt: s.now().Unix(), Roles: make([]NewAgentRole, 0)}
	for rows.Next() {
		if len(bundle.Roles) == limit {
			bundle.HasMore = true
			break
		}
		role, err := scanAgentRole(rows)
		if err != nil {
			return RoleTemplateBundle{}, err
		}
		entry := NewAgentRole{
			ID:             role.ID,
			Name:           role.Name,
			Objective:      role.Objective,
			ToolsAllowlist: slices.Clone(role.ToolsAllowlist),
			MaxBudget:      role.MaxBudget,
			IOContract: RoleIOContract{
				RequiredInputTerms:  slices.Clone(role.IOContract.RequiredInputTerms),
				RequiredOutputTerms: slices.Clone(role.IOContract.RequiredOutputTerms),
			},
		}
		candidate := bundle
		candidate.Roles = append(candidate.Roles, entry)
		candidate.HasMore = true
		candidate.NextAfter = entry.ID
		size, err := roleTemplateWireSize(candidate)
		if err != nil {
			return RoleTemplateBundle{}, err
		}
		if size > maxRoleTemplatePageBytes {
			if len(bundle.Roles) == 0 {
				return RoleTemplateBundle{}, ErrInvalid
			}
			bundle.HasMore = true
			break
		}
		bundle.Roles = candidate.Roles
	}
	if err := rows.Err(); err != nil {
		return RoleTemplateBundle{}, err
	}
	if bundle.HasMore {
		bundle.NextAfter = bundle.Roles[len(bundle.Roles)-1].ID
	}
	return bundle, nil
}

type preparedRoleTemplate struct {
	raw       NewAgentRole
	toolsJSON string
	ioJSON    string
}

func prepareRoleTemplates(bundle RoleTemplateBundle) ([]preparedRoleTemplate, error) {
	if bundle.Schema != RoleTemplateSchema || bundle.SideEffects || len(bundle.Roles) == 0 || len(bundle.Roles) > maxImportedRoleTemplates {
		return nil, ErrInvalid
	}
	seen := make(map[string]bool, len(bundle.Roles))
	prepared := make([]preparedRoleTemplate, 0, len(bundle.Roles))
	for _, entry := range bundle.Roles {
		if !validID(entry.ID) || seen[entry.ID] {
			return nil, ErrInvalid
		}
		seen[entry.ID] = true
		name, objective, cleanTools, toolsJSON, cleanIO, ioJSON, err := normalizeRoleSpec(entry.Name, entry.Objective, entry.ToolsAllowlist, entry.MaxBudget, entry.IOContract)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, preparedRoleTemplate{
			raw: NewAgentRole{
				ID:             entry.ID,
				Name:           name,
				Objective:      objective,
				ToolsAllowlist: cleanTools,
				MaxBudget:      entry.MaxBudget,
				IOContract:     cleanIO,
			},
			toolsJSON: toolsJSON,
			ioJSON:    ioJSON,
		})
	}
	return prepared, nil
}

// ImportRoleTemplates atomically creates workspace agent roles from a validated
// role template bundle with idempotency and conflict protection.
func (s *Store) ImportRoleTemplates(ctx context.Context, p Principal, key, workspace string, bundle RoleTemplateBundle) (RoleTemplateImportResult, error) {
	if err := authorize(p, Human); err != nil {
		return RoleTemplateImportResult{}, err
	}
	if !validID(workspace) {
		return RoleTemplateImportResult{}, ErrInvalid
	}
	prepared, err := prepareRoleTemplates(bundle)
	if err != nil {
		return RoleTemplateImportResult{}, err
	}
	canonical := make([]NewAgentRole, len(prepared))
	for i, item := range prepared {
		canonical[i] = item.raw
	}
	return mutate(ctx, s, p, key, "role.templates.import", struct {
		Workspace string
		Schema    string
		Roles     []NewAgentRole
	}{workspace, bundle.Schema, canonical}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (RoleTemplateImportResult, error) {
		for _, item := range prepared {
			present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_role WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, item.raw.ID)
			if err != nil {
				return RoleTemplateImportResult{}, err
			}
			if present {
				return RoleTemplateImportResult{}, ErrConflict
			}
		}
		now := s.now().Unix()
		created := make([]AgentRole, 0, len(prepared))
		ids := make([]string, 0, len(prepared))
		for _, item := range prepared {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO cc_role(tenant_id,workspace_id,id,name,objective,tools_allowlist,max_budget,io_contract_json,active,version,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,1,1,?,?,?)`,
				p.TenantID, workspace, item.raw.ID, item.raw.Name, item.raw.Objective, item.toolsJSON, item.raw.MaxBudget, item.ioJSON, p.ActorID, now, now,
			); err != nil {
				return RoleTemplateImportResult{}, err
			}
			role, err := readAgentRole(ctx, tx, p.TenantID, workspace, item.raw.ID)
			if err != nil {
				return RoleTemplateImportResult{}, err
			}
			created = append(created, role)
			ids = append(ids, role.ID)
		}
		detail := fmt.Sprintf("count=%d ids=%s", len(created), strings.Join(ids, ","))
		return RoleTemplateImportResult{
			Schema:        RoleTemplateSchema,
			WorkspaceID:   workspace,
			ImportedCount: len(created),
			Roles:         created,
		}, s.governanceEvent(ctx, tx, p, workspace, workspace, "role.templates_imported", detail)
	})
}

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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const maxAllowedAdaptersPerAgent = 16

func normalizeAllowedAdapters(allowed []string, active string) ([]string, string, error) {
	if len(allowed) == 0 || len(allowed) > maxAllowedAdaptersPerAgent {
		return nil, "", ErrInvalid
	}
	seen := make(map[string]bool, len(allowed))
	clean := make([]string, 0, len(allowed))
	for _, raw := range allowed {
		id := strings.TrimSpace(raw)
		if !validID(id) || seen[id] {
			return nil, "", ErrInvalid
		}
		seen[id] = true
		clean = append(clean, id)
	}
	activeID := strings.TrimSpace(active)
	if activeID == "" {
		activeID = clean[0]
	}
	if !validID(activeID) || !seen[activeID] {
		return nil, "", ErrInvalid
	}
	return clean, activeID, nil
}

func readAgentRuntime(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID string) (AgentRuntimeBinding, bool, error) {
	var (
		binding     AgentRuntimeBinding
		allowedJSON string
	)
	err := tx.QueryRowContext(ctx,
		`SELECT workspace_id, agent_id, active_adapter_id, allowed_adapters, version, updated_by, updated_at
		 FROM cc_agent_runtime WHERE tenant_id=? AND workspace_id=? AND agent_id=?`,
		tenantID, workspaceID, agentID,
	).Scan(&binding.WorkspaceID, &binding.AgentID, &binding.ActiveAdapterID, &allowedJSON, &binding.Version, &binding.UpdatedBy, &binding.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRuntimeBinding{}, false, nil
	}
	if err != nil {
		return AgentRuntimeBinding{}, false, err
	}
	if err := json.Unmarshal([]byte(allowedJSON), &binding.AllowedAdapters); err != nil {
		return AgentRuntimeBinding{}, false, fmt.Errorf("decode agent runtime adapters: %w", err)
	}
	if binding.AllowedAdapters == nil {
		binding.AllowedAdapters = make([]string, 0)
	}
	return binding, true, nil
}

func requireActiveAgentIdentity(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID string) error {
	var active int
	err := tx.QueryRowContext(ctx,
		`SELECT active FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=?`,
		tenantID, workspaceID, agentID,
	).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if active != 1 {
		return ErrConflict
	}
	return nil
}

// requireAgentRuntimeMutable ensures an identity's runtime binding is never
// mutated mid-flight while an execution is running or while a human holds an
// exclusive session-control handoff lease on any task claimed by that agent.
func requireAgentRuntimeMutable(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID string) error {
	if err := requireActiveAgentIdentity(ctx, tx, tenantID, workspaceID, agentID); err != nil {
		return err
	}
	running, err := exists(ctx, tx,
		`SELECT EXISTS(SELECT 1 FROM cc_execution WHERE tenant_id=? AND workspace_id=? AND requested_by=? AND state=?)`,
		tenantID, workspaceID, string(Mock)+":"+agentID, ExecutionRunning,
	)
	if err != nil {
		return err
	}
	if running {
		return ErrConflict
	}
	inHandoff, err := exists(ctx, tx,
		`SELECT EXISTS(
			SELECT 1 FROM cc_task t
			JOIN cc_project_workspace pw ON pw.tenant_id=t.tenant_id AND pw.project_id=t.project_id
			WHERE t.tenant_id=? AND pw.workspace_id=? AND t.claimant=? AND t.control_owner<>'' AND t.control_lease_id<>''
		)`,
		tenantID, workspaceID, agentID,
	)
	if err != nil {
		return err
	}
	if inHandoff {
		return ErrDenied
	}
	return nil
}

// AgentRuntime reads one agent identity's current workspace runtime binding.
// Unbound identities return version 0 with an empty allowlist.
func (s *Store) AgentRuntime(ctx context.Context, p Principal, workspace, agentID string) (AgentRuntimeBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRuntimeBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) {
		return AgentRuntimeBinding{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentRuntimeBinding{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return AgentRuntimeBinding{}, err
	}
	present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, agentID)
	if err != nil {
		return AgentRuntimeBinding{}, err
	}
	if !present {
		return AgentRuntimeBinding{}, ErrNotFound
	}
	binding, found, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, agentID)
	if err != nil {
		return AgentRuntimeBinding{}, err
	}
	if !found {
		return AgentRuntimeBinding{
			WorkspaceID:     workspace,
			AgentID:         agentID,
			AllowedAdapters: make([]string, 0),
			Version:         0,
		}, nil
	}
	return binding, nil
}

// BindAgentRuntime declares the workspace adapters an agent identity is
// permitted to execute on and selects its active adapter. Once bound,
// executions are restricted to the active adapter until an explicit switch.
func (s *Store) BindAgentRuntime(ctx context.Context, p Principal, key, workspace, agentID string, in BindAgentRuntimeInput) (AgentRuntimeBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRuntimeBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) || in.Version < 0 || (in.Reason != "" && !validText(in.Reason, 1000)) {
		return AgentRuntimeBinding{}, ErrInvalid
	}
	allowed, activeID, err := normalizeAllowedAdapters(in.AllowedAdapters, in.ActiveAdapterID)
	if err != nil {
		return AgentRuntimeBinding{}, err
	}
	encodedAllowed, err := json.Marshal(allowed)
	if err != nil {
		return AgentRuntimeBinding{}, err
	}
	return mutate(ctx, s, p, key, "agent.runtime.bind", struct {
		Workspace string
		Agent     string
		Allowed   []string
		Active    string
		Version   int64
		Reason    string
	}{workspace, agentID, allowed, activeID, in.Version, in.Reason}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRuntimeBinding, error) {
		if err := requireAgentRuntimeMutable(ctx, tx, p.TenantID, workspace, agentID); err != nil {
			return AgentRuntimeBinding{}, err
		}
		for _, adapterID := range allowed {
			adapter, err := readAdapter(ctx, tx, p, workspace, adapterID)
			if err != nil {
				return AgentRuntimeBinding{}, err
			}
			if !adapter.Enabled {
				return AgentRuntimeBinding{}, ErrConflict
			}
		}
		existing, found, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		now := s.now().Unix()
		if !found {
			if in.Version != 0 {
				return AgentRuntimeBinding{}, ErrConflict
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO cc_agent_runtime(tenant_id,workspace_id,agent_id,active_adapter_id,allowed_adapters,version,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
				p.TenantID, workspace, agentID, activeID, string(encodedAllowed), 1, p.ActorID, now,
			); err != nil {
				return AgentRuntimeBinding{}, err
			}
		} else {
			if existing.Version != in.Version {
				return AgentRuntimeBinding{}, ErrConflict
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE cc_agent_runtime SET active_adapter_id=?, allowed_adapters=?, version=version+1, updated_by=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND agent_id=? AND version=?`,
				activeID, string(encodedAllowed), p.ActorID, now, p.TenantID, workspace, agentID, in.Version,
			)
			if err != nil {
				return AgentRuntimeBinding{}, err
			}
			n, err := res.RowsAffected()
			if err != nil || n != 1 {
				return AgentRuntimeBinding{}, ErrConflict
			}
		}
		updated, _, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		detail := fmt.Sprintf("active=%s allowed=%s", activeID, strings.Join(allowed, ","))
		if strings.TrimSpace(in.Reason) != "" {
			detail += " reason=" + strings.TrimSpace(in.Reason)
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, agentID, "agent.runtime_bound", detail)
	})
}

// SwitchAgentRuntime moves a bound agent identity to another healthy adapter in
// its declared allowlist without changing the identity or task lease.
func (s *Store) SwitchAgentRuntime(ctx context.Context, p Principal, key, workspace, agentID string, in SwitchAgentRuntimeInput) (AgentRuntimeBinding, error) {
	if err := authorize(p, Human); err != nil {
		return AgentRuntimeBinding{}, err
	}
	if !validID(workspace) || !validID(agentID) || !validID(in.AdapterID) || in.Version <= 0 || !validText(in.Reason, 1000) {
		return AgentRuntimeBinding{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "agent.runtime.switch", struct {
		Workspace string
		Agent     string
		Input     SwitchAgentRuntimeInput
	}{workspace, agentID, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentRuntimeBinding, error) {
		if err := requireAgentRuntimeMutable(ctx, tx, p.TenantID, workspace, agentID); err != nil {
			return AgentRuntimeBinding{}, err
		}
		existing, found, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		if !found || existing.Version != in.Version {
			return AgentRuntimeBinding{}, ErrConflict
		}
		if !slices.Contains(existing.AllowedAdapters, in.AdapterID) {
			return AgentRuntimeBinding{}, ErrDenied
		}
		adapter, err := readAdapter(ctx, tx, p, workspace, in.AdapterID)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		nowTime := s.now()
		if err := checkAdapterAdmissible(adapter, nowTime.Unix()); err != nil {
			return AgentRuntimeBinding{}, err
		}
		now := nowTime.Unix()
		res, err := tx.ExecContext(ctx,
			`UPDATE cc_agent_runtime SET active_adapter_id=?, version=version+1, updated_by=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND agent_id=? AND version=?`,
			in.AdapterID, p.ActorID, now, p.TenantID, workspace, agentID, in.Version,
		)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return AgentRuntimeBinding{}, ErrConflict
		}
		updated, _, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, agentID)
		if err != nil {
			return AgentRuntimeBinding{}, err
		}
		detail := fmt.Sprintf("from=%s to=%s reason=%s", existing.ActiveAdapterID, in.AdapterID, strings.TrimSpace(in.Reason))
		return updated, s.governanceEvent(ctx, tx, p, workspace, agentID, "agent.runtime_switched", detail)
	})
}

// checkAgentExecutionRuntimeInTx enforces explicit runtime bindings on
// execution. Unbound identities preserve backward compatibility across
// workspace adapters; bound identities fail closed unless the requested adapter
// matches both the active adapter and the declared allowlist.
func checkAgentExecutionRuntimeInTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, agentID, adapterID string) error {
	binding, found, err := readAgentRuntime(ctx, tx, tenantID, workspaceID, agentID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if binding.ActiveAdapterID != adapterID || !slices.Contains(binding.AllowedAdapters, adapterID) {
		return ErrDenied
	}
	return nil
}

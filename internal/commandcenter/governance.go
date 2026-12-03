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
)

type permission int

const (
	readPermission permission = iota
	writePermission
	reviewPermission
)

func roleAllows(role WorkspaceRole, action permission) bool {
	return role == RoleOwner ||
		action == readPermission && (role == RoleOperator || role == RoleReviewer || role == RoleViewer) ||
		action == writePermission && role == RoleOperator ||
		action == reviewPermission && role == RoleReviewer
}

func organizationFor(ctx context.Context, tx *sql.Tx, p Principal) (Organization, error) {
	var o Organization
	err := tx.QueryRowContext(ctx, `SELECT o.id,o.name,o.owner_id,o.created_at FROM cc_organization o JOIN cc_org_member m ON m.tenant_id=o.id WHERE o.id=? AND m.actor_id=?`, p.TenantID, p.ActorID).Scan(&o.ID, &o.Name, &o.OwnerID, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Organization{}, ErrDenied
	}
	return o, err
}

func requireOwner(ctx context.Context, tx *sql.Tx, p Principal) error {
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return err
	}
	if o.OwnerID != p.ActorID {
		return ErrDenied
	}
	return nil
}

func workspaceExists(ctx context.Context, tx *sql.Tx, p Principal, workspace string) error {
	ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_workspace WHERE tenant_id=? AND id=?)`, p.TenantID, workspace)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func workspaceRole(ctx context.Context, tx *sql.Tx, p Principal, workspace string) (WorkspaceRole, error) {
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return RoleNone, err
	}
	if o.OwnerID == p.ActorID {
		if err := workspaceExists(ctx, tx, p, workspace); err != nil {
			return RoleNone, err
		}
		return RoleOwner, nil
	}
	var role WorkspaceRole
	err = tx.QueryRowContext(ctx, `SELECT role FROM cc_workspace_member WHERE tenant_id=? AND workspace_id=? AND actor_id=?`, p.TenantID, workspace, p.ActorID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return RoleNone, ErrDenied
	}
	return role, err
}

func requireWorkspace(ctx context.Context, tx *sql.Tx, p Principal, workspace string, action permission) error {
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return err
	}
	if !roleAllows(role, action) {
		return ErrDenied
	}
	return nil
}

func projectWorkspace(ctx context.Context, tx *sql.Tx, p Principal, project string) (string, error) {
	var workspace string
	err := tx.QueryRowContext(ctx, `SELECT workspace_id FROM cc_project_workspace WHERE tenant_id=? AND project_id=?`, p.TenantID, project).Scan(&workspace)
	if errors.Is(err, sql.ErrNoRows) {
		// Legacy projects not explicitly associated with a workspace remain
		// inaccessible, including to newly created organizations.
		return "", ErrNotFound
	}
	return workspace, err
}

func requireProject(ctx context.Context, tx *sql.Tx, p Principal, project string, action permission) error {
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		if errors.Is(err, ErrNotFound) && o.OwnerID != p.ActorID {
			return ErrDenied
		}
		return err
	}
	return requireWorkspace(ctx, tx, p, workspace, action)
}

func (s *Store) governanceEvent(ctx context.Context, tx *sql.Tx, p Principal, workspace, subject, action, detail string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cc_governance_event(tenant_id,workspace_id,actor_id,subject_id,action,detail,created_at) VALUES(?,?,?,?,?,?,?)`, p.TenantID, workspace, p.ActorID, subject, action, detail, s.now().Unix())
	return err
}

// CreateOrganization bootstraps an explicit, authenticated owner and a default
// workspace. The selected tenant id must come from a trusted boundary.
func (s *Store) CreateOrganization(ctx context.Context, p Principal, key, name string) (Organization, error) {
	if err := authorize(p, Human); err != nil {
		return Organization{}, err
	}
	if !validText(name, 300) {
		return Organization{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "organization.create", name, func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT owner_id FROM cc_organization WHERE id=?`, p.TenantID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if owner != p.ActorID {
			return ErrDenied
		}
		return nil
	}, func(tx *sql.Tx) (Organization, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_organization WHERE id=?)`, p.TenantID)
		if err != nil {
			return Organization{}, err
		}
		if present {
			return Organization{}, ErrConflict
		}
		o := Organization{ID: p.TenantID, Name: name, OwnerID: p.ActorID, CreatedAt: s.now().Unix()}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_organization(id,name,owner_id,created_at) VALUES(?,?,?,?)`, o.ID, o.Name, o.OwnerID, o.CreatedAt); err != nil {
			return Organization{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_org_member(tenant_id,actor_id) VALUES(?,?)`, p.TenantID, p.ActorID); err != nil {
			return Organization{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_workspace(tenant_id,id,name,created_at) VALUES(?,?,?,?)`, p.TenantID, DefaultWorkspace, "Default", o.CreatedAt); err != nil {
			return Organization{}, err
		}
		if err := s.initWorkspaceBudget(ctx, tx, p, DefaultWorkspace); err != nil {
			return Organization{}, err
		}
		return o, s.governanceEvent(ctx, tx, p, DefaultWorkspace, o.ID, "organization.created", "")
	})
}

func (s *Store) Organizations(ctx context.Context, p Principal) ([]Organization, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.id,o.name,o.owner_id,o.created_at FROM cc_organization o JOIN cc_org_member m ON m.tenant_id=o.id WHERE m.actor_id=? ORDER BY o.id`, p.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Organization, 0)
	for rows.Next() {
		var organization Organization
		if err := rows.Scan(&organization.ID, &organization.Name, &organization.OwnerID, &organization.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, organization)
	}
	return result, rows.Err()
}

func (s *Store) CreateWorkspace(ctx context.Context, p Principal, key, id, name string) (Workspace, error) {
	if err := authorize(p, Human); err != nil {
		return Workspace{}, err
	}
	if !validID(id) || !validText(name, 300) {
		return Workspace{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "workspace.create", []string{id, name}, func(tx *sql.Tx) error {
		return requireOwner(ctx, tx, p)
	}, func(tx *sql.Tx) (Workspace, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_workspace WHERE tenant_id=? AND id=?)`, p.TenantID, id)
		if err != nil {
			return Workspace{}, err
		}
		if present {
			return Workspace{}, ErrConflict
		}
		w := Workspace{ID: id, Name: name, Role: RoleOwner, State: LifecycleActive, Version: 1, CreatedAt: s.now().Unix()}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_workspace(tenant_id,id,name,created_at) VALUES(?,?,?,?)`, p.TenantID, id, name, w.CreatedAt); err != nil {
			return Workspace{}, err
		}
		if err := s.initWorkspaceBudget(ctx, tx, p, id); err != nil {
			return Workspace{}, err
		}
		return w, s.governanceEvent(ctx, tx, p, id, id, "workspace.created", "")
	})
}

func (s *Store) Workspaces(ctx context.Context, p Principal) ([]Workspace, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT w.id,w.name,CASE WHEN ?=? THEN 'owner' ELSE m.role END AS role,w.created_at,w.state,w.version FROM cc_workspace w LEFT JOIN cc_workspace_member m ON m.tenant_id=w.tenant_id AND m.workspace_id=w.id AND m.actor_id=? WHERE w.tenant_id=? AND (?=? OR m.actor_id IS NOT NULL) ORDER BY w.id`, p.ActorID, o.OwnerID, p.ActorID, p.TenantID, p.ActorID, o.OwnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Workspace, 0)
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.Role, &w.CreatedAt, &w.State, &w.Version); err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

// SetWorkspaceRole grants, changes or revokes one human's workspace role.
// The owner is immutable; a member with no remaining grants loses organization
// membership. The member id denotes a verified identity in the host adapter.
func (s *Store) SetWorkspaceRole(ctx context.Context, p Principal, key, workspace, member string, role WorkspaceRole) (WorkspaceMember, error) {
	if err := authorize(p, Human); err != nil {
		return WorkspaceMember{}, err
	}
	if !validID(workspace) || !validID(member) || member == p.ActorID || (role != RoleOperator && role != RoleReviewer && role != RoleViewer && role != RoleNone) {
		return WorkspaceMember{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "workspace.role.set", []string{workspace, member, string(role)}, func(tx *sql.Tx) error {
		if err := requireOwner(ctx, tx, p); err != nil {
			return err
		}
		return workspaceExists(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (WorkspaceMember, error) {
		if role == RoleNone {
			r, err := tx.ExecContext(ctx, `DELETE FROM cc_workspace_member WHERE tenant_id=? AND workspace_id=? AND actor_id=?`, p.TenantID, workspace, member)
			if err != nil {
				return WorkspaceMember{}, err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return WorkspaceMember{}, err
			}
			if n != 1 {
				return WorkspaceMember{}, ErrNotFound
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM cc_org_member WHERE tenant_id=? AND actor_id=? AND NOT EXISTS(SELECT 1 FROM cc_workspace_member WHERE tenant_id=? AND actor_id=?)`, p.TenantID, member, p.TenantID, member); err != nil {
				return WorkspaceMember{}, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cc_org_member(tenant_id,actor_id) VALUES(?,?)`, p.TenantID, member); err != nil {
				return WorkspaceMember{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_workspace_member(tenant_id,workspace_id,actor_id,role) VALUES(?,?,?,?) ON CONFLICT(tenant_id,workspace_id,actor_id) DO UPDATE SET role=excluded.role`, p.TenantID, workspace, member, role); err != nil {
				return WorkspaceMember{}, err
			}
		}
		return WorkspaceMember{ActorID: member, Role: role}, s.governanceEvent(ctx, tx, p, workspace, member, "workspace.role_set", string(role))
	})
}

func (s *Store) WorkspaceMembers(ctx context.Context, p Principal, workspace string) ([]WorkspaceMember, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireOwner(ctx, tx, p); err != nil {
		return nil, err
	}
	if err := workspaceExists(ctx, tx, p, workspace); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT actor_id,role FROM cc_workspace_member WHERE tenant_id=? AND workspace_id=? ORDER BY actor_id`, p.TenantID, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []WorkspaceMember{{ActorID: p.ActorID, Role: RoleOwner}}
	for rows.Next() {
		var m WorkspaceMember
		if err := rows.Scan(&m.ActorID, &m.Role); err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func (s *Store) CreateAgent(ctx context.Context, p Principal, key, workspace, id, name string) (AgentIdentity, error) {
	if err := authorize(p, Human); err != nil {
		return AgentIdentity{}, err
	}
	if !validID(workspace) || !validID(id) || !validText(name, 300) {
		return AgentIdentity{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "agent.create", []string{workspace, id, name}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (AgentIdentity, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_agent_identity WHERE tenant_id=? AND id=?)`, p.TenantID, id)
		if err != nil {
			return AgentIdentity{}, err
		}
		if present {
			return AgentIdentity{}, ErrConflict
		}
		a := AgentIdentity{ID: id, WorkspaceID: workspace, Name: name, Active: true, CreatedAt: s.now().Unix()}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_agent_identity(tenant_id,id,workspace_id,name,active,created_at) VALUES(?,?,?,?,?,?)`, p.TenantID, id, workspace, name, 1, a.CreatedAt); err != nil {
			return AgentIdentity{}, err
		}
		return a, s.governanceEvent(ctx, tx, p, workspace, id, "agent.created", "")
	})
}

func (s *Store) DisableAgent(ctx context.Context, p Principal, key, workspace, id string) (AgentIdentity, error) {
	if err := authorize(p, Human); err != nil {
		return AgentIdentity{}, err
	}
	if !validID(workspace) || !validID(id) {
		return AgentIdentity{}, ErrInvalid
	}
	var executionIDs []string
	agent, err := mutate(ctx, s, p, key, "agent.disable", []string{workspace, id}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, writePermission)
	}, func(tx *sql.Tx) (AgentIdentity, error) {
		var a AgentIdentity
		err := tx.QueryRowContext(ctx, `SELECT id,workspace_id,name,active,created_at FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id).Scan(&a.ID, &a.WorkspaceID, &a.Name, &a.Active, &a.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return AgentIdentity{}, ErrNotFound
		}
		if err != nil {
			return AgentIdentity{}, err
		}
		if !a.Active {
			return AgentIdentity{}, ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_agent_identity SET active=0 WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id); err != nil {
			return AgentIdentity{}, err
		}
		ids, err := s.cancelWorkspaceExecutions(ctx, tx, p, workspace, "requested_by", string(Mock)+":"+id, "cancelled by agent disable")
		if err != nil {
			return AgentIdentity{}, err
		}
		executionIDs = append(executionIDs, ids...)
		a.Active = false
		return a, s.governanceEvent(ctx, tx, p, workspace, id, "agent.disabled", "")
	})
	if err != nil {
		return AgentIdentity{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return agent, nil
}

func (s *Store) Agents(ctx context.Context, p Principal, workspace string) ([]AgentIdentity, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id,a.workspace_id,a.name,a.active,a.created_at,COALESCE(r.active_adapter_id,''),COALESCE(r.allowed_adapters,''),COALESCE(r.version,0),COALESCE(r.updated_at,0),COALESCE(ar.role_id,''),COALESCE(ar.version,0) FROM cc_agent_identity a LEFT JOIN cc_agent_runtime r ON r.tenant_id=a.tenant_id AND r.workspace_id=a.workspace_id AND r.agent_id=a.id LEFT JOIN cc_agent_role ar ON ar.tenant_id=a.tenant_id AND ar.workspace_id=a.workspace_id AND ar.agent_id=a.id WHERE a.tenant_id=? AND a.workspace_id=? ORDER BY a.id`, p.TenantID, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]AgentIdentity, 0)
	for rows.Next() {
		var (
			a           AgentIdentity
			allowedJSON string
		)
		if err := rows.Scan(&a.ID, &a.WorkspaceID, &a.Name, &a.Active, &a.CreatedAt, &a.ActiveAdapterID, &allowedJSON, &a.RuntimeVersion, &a.RuntimeUpdatedAt, &a.RoleID, &a.RoleVersion); err != nil {
			return nil, err
		}
		if allowedJSON != "" {
			if err := json.Unmarshal([]byte(allowedJSON), &a.AllowedAdapters); err != nil {
				return nil, fmt.Errorf("decode agent allowed adapters: %w", err)
			}
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

func (s *Store) GovernanceEvents(ctx context.Context, p Principal, after int64, limit int) ([]GovernanceEvent, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if after < 0 || limit < 1 || limit > 500 {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireOwner(ctx, tx, p); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,workspace_id,actor_id,subject_id,action,detail,created_at FROM cc_governance_event WHERE tenant_id=? AND sequence>? ORDER BY sequence LIMIT ?`, p.TenantID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]GovernanceEvent, 0)
	for rows.Next() {
		var event GovernanceEvent
		if err := rows.Scan(&event.Sequence, &event.WorkspaceID, &event.ActorID, &event.SubjectID, &event.Action, &event.Detail, &event.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// TeamMatrixAuthority marks the team matrix as an explicit human planning view
// rather than execution-time authorization or role-binding state.
const TeamMatrixAuthority = "human_planning_non_authoritative"

// Team is a workspace-scoped human planning group used to organize matrix
// assignments without altering effective runtime role bindings or budgets.
type Team struct {
	TenantID    string `json:"tenant_id"`
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Active      bool   `json:"active"`
	Version     int64  `json:"version"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// NewTeam defines a workspace-scoped planning team.
type NewTeam struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// UpdateTeam modifies mutable planning metadata or active state for a team.
type UpdateTeam struct {
	Version     int64   `json:"version"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Active      *bool   `json:"active,omitempty"`
}

// TeamAssignment associates an agent and planning role with a team and project.
type TeamAssignment struct {
	TenantID             string `json:"tenant_id"`
	WorkspaceID          string `json:"workspace_id"`
	TeamID               string `json:"team_id"`
	ProjectID            string `json:"project_id"`
	AgentID              string `json:"agent_id"`
	RoleID               string `json:"role_id"`
	Active               bool   `json:"active"`
	Version              int64  `json:"version"`
	UpdatedBy            string `json:"updated_by"`
	UpdatedAt            int64  `json:"updated_at"`
	AvailableForPlanning bool   `json:"available_for_planning"`
}

// SetTeamAssignmentInput creates, updates, or retires one matrix assignment cell.
type SetTeamAssignmentInput struct {
	ProjectID string `json:"project_id"`
	AgentID   string `json:"agent_id"`
	RoleID    string `json:"role_id"`
	Version   int64  `json:"version"`
	Active    *bool  `json:"active"`
}

// TeamMatrix is the human-only planning projection across teams and assignments
// within a single workspace.
type TeamMatrix struct {
	WorkspaceID string           `json:"workspace_id"`
	Authority   string           `json:"authority"`
	SideEffects bool             `json:"side_effects"`
	Teams       []Team           `json:"teams"`
	Assignments []TeamAssignment `json:"assignments"`
}

func requireHumanWorkspaceRole(ctx context.Context, tx *sql.Tx, p Principal, workspace string, action permission, needActive bool) error {
	if p.Kind != Human {
		return ErrDenied
	}
	if err := requireWorkspace(ctx, tx, p, workspace, action); err != nil {
		return err
	}
	if needActive {
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}
	return nil
}

func boolToSQLiteInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func getTeamTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, teamID string) (Team, error) {
	var team Team
	var active int
	err := tx.QueryRowContext(ctx, `
		SELECT tenant_id, workspace_id, id, name, description, active, version, created_by, created_at, updated_at
		FROM cc_team
		WHERE tenant_id=? AND workspace_id=? AND id=?`, tenantID, workspaceID, teamID).Scan(
		&team.TenantID, &team.WorkspaceID, &team.ID, &team.Name, &team.Description,
		&active, &team.Version, &team.CreatedBy, &team.CreatedAt, &team.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, ErrNotFound
	}
	team.Active = active != 0
	return team, err
}

func getTeamAssignmentTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, teamID, projectID, agentID string) (TeamAssignment, bool, error) {
	var out TeamAssignment
	var active, teamActive, agentActive, roleActive int
	var projectState, workspaceState LifecycleState
	err := tx.QueryRowContext(ctx, `
		SELECT a.tenant_id, a.workspace_id, a.team_id, a.project_id, a.agent_id, a.role_id,
		       a.active, a.version, a.updated_by, a.updated_at,
		       t.active, w.state, p.state, ag.active, r.active
		FROM cc_team_assignment a
		JOIN cc_team t ON t.tenant_id=a.tenant_id AND t.workspace_id=a.workspace_id AND t.id=a.team_id
		JOIN cc_workspace w ON w.tenant_id=a.tenant_id AND w.id=a.workspace_id
		JOIN cc_project p ON p.tenant_id=a.tenant_id AND p.id=a.project_id
		JOIN cc_agent_identity ag ON ag.tenant_id=a.tenant_id AND ag.workspace_id=a.workspace_id AND ag.id=a.agent_id
		JOIN cc_role r ON r.tenant_id=a.tenant_id AND r.workspace_id=a.workspace_id AND r.id=a.role_id
		WHERE a.tenant_id=? AND a.workspace_id=? AND a.team_id=? AND a.project_id=? AND a.agent_id=?`,
		tenantID, workspaceID, teamID, projectID, agentID).Scan(
		&out.TenantID, &out.WorkspaceID, &out.TeamID, &out.ProjectID, &out.AgentID, &out.RoleID,
		&active, &out.Version, &out.UpdatedBy, &out.UpdatedAt,
		&teamActive, &workspaceState, &projectState, &agentActive, &roleActive,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TeamAssignment{}, false, nil
	}
	if err != nil {
		return TeamAssignment{}, false, err
	}
	out.Active = active != 0
	out.AvailableForPlanning = out.Active && teamActive != 0 && workspaceState == LifecycleActive && projectState == LifecycleActive && agentActive != 0 && roleActive != 0
	return out, true, nil
}

// CreateTeam creates a workspace-scoped human planning team.
func (s *Store) CreateTeam(ctx context.Context, p Principal, operationID, workspaceID string, in NewTeam) (Team, error) {
	teamID := strings.TrimSpace(in.ID)
	name := strings.TrimSpace(in.Name)
	description := strings.TrimSpace(in.Description)
	if !validID(workspaceID) || !validID(teamID) || !validText(name, 200) || (description != "" && !validText(description, 1000)) {
		return Team{}, ErrInvalid
	}
	payload := struct {
		Workspace string
		Team      NewTeam
	}{workspaceID, NewTeam{ID: teamID, Name: name, Description: description}}
	return mutate(ctx, s, p, operationID, "team.create", payload,
		func(tx *sql.Tx) error {
			return requireHumanWorkspaceRole(ctx, tx, p, workspaceID, writePermission, true)
		},
		func(tx *sql.Tx) (Team, error) {
			existsRow, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_team WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspaceID, teamID)
			if err != nil {
				return Team{}, err
			}
			if existsRow {
				return Team{}, ErrConflict
			}
			now := s.now().Unix()
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cc_team(tenant_id,workspace_id,id,name,description,active,version,created_by,created_at,updated_at)
				VALUES(?,?,?,?,?,1,1,?,?,?)`,
				p.TenantID, workspaceID, teamID, name, description, p.ActorID, now, now); err != nil {
				return Team{}, err
			}
			team, err := getTeamTx(ctx, tx, p.TenantID, workspaceID, teamID)
			if err != nil {
				return Team{}, err
			}
			if err := s.governanceEvent(ctx, tx, p, workspaceID, teamID, "team.created", team.Name); err != nil {
				return Team{}, err
			}
			return team, nil
		})
}

// UpdateTeam updates a team's name, description, or active status.
func (s *Store) UpdateTeam(ctx context.Context, p Principal, operationID, workspaceID, teamID string, in UpdateTeam) (Team, error) {
	name := strings.TrimSpace(in.Name)
	if !validID(workspaceID) || !validID(teamID) || in.Version <= 0 || !validText(name, 200) {
		return Team{}, ErrInvalid
	}
	if in.Description != nil && strings.TrimSpace(*in.Description) != "" && !validText(*in.Description, 1000) {
		return Team{}, ErrInvalid
	}
	payload := struct {
		Workspace string
		TeamID    string
		Input     UpdateTeam
	}{workspaceID, teamID, in}
	return mutate(ctx, s, p, operationID, "team.update", payload,
		func(tx *sql.Tx) error {
			return requireHumanWorkspaceRole(ctx, tx, p, workspaceID, writePermission, true)
		},
		func(tx *sql.Tx) (Team, error) {
			current, err := getTeamTx(ctx, tx, p.TenantID, workspaceID, teamID)
			if err != nil {
				return Team{}, err
			}
			if current.Version != in.Version {
				return Team{}, ErrConflict
			}
			nextDesc := current.Description
			if in.Description != nil {
				nextDesc = strings.TrimSpace(*in.Description)
			}
			nextActive := current.Active
			if in.Active != nil {
				nextActive = *in.Active
			}
			now := s.now().Unix()
			if _, err := tx.ExecContext(ctx, `
				UPDATE cc_team
				SET name=?, description=?, active=?, version=version+1, updated_at=?
				WHERE tenant_id=? AND workspace_id=? AND id=? AND version=?`,
				name, nextDesc, boolToSQLiteInt(nextActive), now, p.TenantID, workspaceID, teamID, in.Version); err != nil {
				return Team{}, err
			}
			updated, err := getTeamTx(ctx, tx, p.TenantID, workspaceID, teamID)
			if err != nil {
				return Team{}, err
			}
			if err := s.governanceEvent(ctx, tx, p, workspaceID, teamID, "team.updated", fmt.Sprintf("active=%t v=%d", updated.Active, updated.Version)); err != nil {
				return Team{}, err
			}
			return updated, nil
		})
}

// SetTeamAssignment creates, updates, or deactivates a single team matrix cell.
func (s *Store) SetTeamAssignment(ctx context.Context, p Principal, operationID, workspaceID, teamID string, in SetTeamAssignmentInput) (TeamAssignment, error) {
	projectID := strings.TrimSpace(in.ProjectID)
	agentID := strings.TrimSpace(in.AgentID)
	roleID := strings.TrimSpace(in.RoleID)
	if !validID(workspaceID) || !validID(teamID) || !validID(projectID) || !validID(agentID) || !validID(roleID) || in.Active == nil || in.Version < 0 {
		return TeamAssignment{}, ErrInvalid
	}
	payload := struct {
		Workspace string
		TeamID    string
		Input     SetTeamAssignmentInput
	}{workspaceID, teamID, in}
	return mutate(ctx, s, p, operationID, "team.assignment_set", payload,
		func(tx *sql.Tx) error {
			return requireHumanWorkspaceRole(ctx, tx, p, workspaceID, writePermission, *in.Active)
		},
		func(tx *sql.Tx) (TeamAssignment, error) {
			team, err := getTeamTx(ctx, tx, p.TenantID, workspaceID, teamID)
			if err != nil {
				return TeamAssignment{}, err
			}
			var projectState, workspaceState LifecycleState
			err = tx.QueryRowContext(ctx, `
				SELECT p.state, w.state
				FROM cc_project p
				JOIN cc_project_workspace pw ON pw.tenant_id=p.tenant_id AND pw.project_id=p.id
				JOIN cc_workspace w ON w.tenant_id=pw.tenant_id AND w.id=pw.workspace_id
				WHERE p.tenant_id=? AND pw.workspace_id=? AND p.id=?`,
				p.TenantID, workspaceID, projectID).Scan(&projectState, &workspaceState)
			if errors.Is(err, sql.ErrNoRows) {
				return TeamAssignment{}, ErrNotFound
			}
			if err != nil {
				return TeamAssignment{}, err
			}
			if lifecycleClosed(projectState) || lifecycleClosed(workspaceState) || (*in.Active && projectState != LifecycleActive) {
				return TeamAssignment{}, ErrLifecycle
			}
			var agentActiveInt int
			err = tx.QueryRowContext(ctx, `
				SELECT active FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=?`,
				p.TenantID, workspaceID, agentID).Scan(&agentActiveInt)
			if errors.Is(err, sql.ErrNoRows) {
				return TeamAssignment{}, ErrNotFound
			}
			if err != nil {
				return TeamAssignment{}, err
			}
			var roleActiveInt int
			err = tx.QueryRowContext(ctx, `
				SELECT active FROM cc_role WHERE tenant_id=? AND workspace_id=? AND id=?`,
				p.TenantID, workspaceID, roleID).Scan(&roleActiveInt)
			if errors.Is(err, sql.ErrNoRows) {
				return TeamAssignment{}, ErrNotFound
			}
			if err != nil {
				return TeamAssignment{}, err
			}
			existing, found, err := getTeamAssignmentTx(ctx, tx, p.TenantID, workspaceID, teamID, projectID, agentID)
			if err != nil {
				return TeamAssignment{}, err
			}
			now := s.now().Unix()
			if !found {
				if !*in.Active {
					return TeamAssignment{}, ErrInvalid
				}
				if in.Version != 0 {
					return TeamAssignment{}, ErrConflict
				}
				if !team.Active || agentActiveInt == 0 || roleActiveInt == 0 {
					return TeamAssignment{}, ErrConflict
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO cc_team_assignment(tenant_id,workspace_id,team_id,project_id,agent_id,role_id,active,version,updated_by,updated_at)
					VALUES(?,?,?,?,?,?,1,1,?,?)`,
					p.TenantID, workspaceID, teamID, projectID, agentID, roleID, p.ActorID, now); err != nil {
					return TeamAssignment{}, err
				}
			} else {
				if in.Version != existing.Version {
					return TeamAssignment{}, ErrConflict
				}
				if !*in.Active {
					if roleID != existing.RoleID {
						return TeamAssignment{}, ErrConflict
					}
				} else if !team.Active || agentActiveInt == 0 || roleActiveInt == 0 {
					return TeamAssignment{}, ErrConflict
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE cc_team_assignment
					SET role_id=?, active=?, version=version+1, updated_by=?, updated_at=?
					WHERE tenant_id=? AND workspace_id=? AND team_id=? AND project_id=? AND agent_id=? AND version=?`,
					roleID, boolToSQLiteInt(*in.Active), p.ActorID, now,
					p.TenantID, workspaceID, teamID, projectID, agentID, in.Version); err != nil {
					return TeamAssignment{}, err
				}
			}

			updated, _, err := getTeamAssignmentTx(ctx, tx, p.TenantID, workspaceID, teamID, projectID, agentID)
			if err != nil {
				return TeamAssignment{}, err
			}
			if err := s.governanceEvent(ctx, tx, p, workspaceID, teamID, "team.assignment_set",
				fmt.Sprintf("project=%s agent=%s role=%s active=%t v=%d", projectID, agentID, roleID, updated.Active, updated.Version)); err != nil {
				return TeamAssignment{}, err
			}
			return updated, nil
		})
}

// TeamMatrix returns the non-authoritative human planning view for a workspace.
func (s *Store) TeamMatrix(ctx context.Context, p Principal, workspaceID string) (TeamMatrix, error) {
	if !validID(workspaceID) {
		return TeamMatrix{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return TeamMatrix{}, err
	}
	defer tx.Rollback()
	if err := requireHumanWorkspaceRole(ctx, tx, p, workspaceID, readPermission, false); err != nil {
		return TeamMatrix{}, err
	}

	view := TeamMatrix{
		WorkspaceID: workspaceID,
		Authority:   TeamMatrixAuthority,
		SideEffects: false,
		Teams:       []Team{},
		Assignments: []TeamAssignment{},
	}

	teamRows, err := tx.QueryContext(ctx, `
		SELECT tenant_id, workspace_id, id, name, description, active, version, created_by, created_at, updated_at
		FROM cc_team
		WHERE tenant_id=? AND workspace_id=?
		ORDER BY created_at, id`, p.TenantID, workspaceID)
	if err != nil {
		return TeamMatrix{}, err
	}
	defer teamRows.Close()
	for teamRows.Next() {
		var team Team
		var active int
		if err := teamRows.Scan(&team.TenantID, &team.WorkspaceID, &team.ID, &team.Name, &team.Description, &active, &team.Version, &team.CreatedBy, &team.CreatedAt, &team.UpdatedAt); err != nil {
			return TeamMatrix{}, err
		}
		team.Active = active != 0
		view.Teams = append(view.Teams, team)
	}
	if err := teamRows.Err(); err != nil {
		return TeamMatrix{}, err
	}

	assignRows, err := tx.QueryContext(ctx, `
		SELECT a.tenant_id, a.workspace_id, a.team_id, a.project_id, a.agent_id, a.role_id,
		       a.active, a.version, a.updated_by, a.updated_at,
		       t.active, w.state, p.state, ag.active, r.active
		FROM cc_team_assignment a
		JOIN cc_team t ON t.tenant_id=a.tenant_id AND t.workspace_id=a.workspace_id AND t.id=a.team_id
		JOIN cc_workspace w ON w.tenant_id=a.tenant_id AND w.id=a.workspace_id
		JOIN cc_project p ON p.tenant_id=a.tenant_id AND p.id=a.project_id
		JOIN cc_agent_identity ag ON ag.tenant_id=a.tenant_id AND ag.workspace_id=a.workspace_id AND ag.id=a.agent_id
		JOIN cc_role r ON r.tenant_id=a.tenant_id AND r.workspace_id=a.workspace_id AND r.id=a.role_id
		WHERE a.tenant_id=? AND a.workspace_id=?
		ORDER BY a.team_id, a.project_id, a.agent_id`, p.TenantID, workspaceID)
	if err != nil {
		return TeamMatrix{}, err
	}
	defer assignRows.Close()
	for assignRows.Next() {
		var item TeamAssignment
		var active, teamActive, agentActive, roleActive int
		var workspaceState, projectState LifecycleState
		if err := assignRows.Scan(
			&item.TenantID, &item.WorkspaceID, &item.TeamID, &item.ProjectID, &item.AgentID, &item.RoleID,
			&active, &item.Version, &item.UpdatedBy, &item.UpdatedAt,
			&teamActive, &workspaceState, &projectState, &agentActive, &roleActive,
		); err != nil {
			return TeamMatrix{}, err
		}
		item.Active = active != 0
		item.AvailableForPlanning = item.Active && teamActive != 0 && workspaceState == LifecycleActive && projectState == LifecycleActive && agentActive != 0 && roleActive != 0
		view.Assignments = append(view.Assignments, item)
	}
	if err := assignRows.Err(); err != nil {
		return TeamMatrix{}, err
	}
	return view, nil
}

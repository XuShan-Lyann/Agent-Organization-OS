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
	"errors"
	"fmt"
)

// LifecycleState is the admission state of a workspace or project. It is
// deliberately separate from task.State: pausing a container never rewrites the
// state of work already inside it.
type LifecycleState string

const (
	LifecycleActive    LifecycleState = "active"
	LifecyclePaused    LifecycleState = "paused"
	LifecycleArchived  LifecycleState = "archived"
	LifecycleCancelled LifecycleState = "cancelled"
)

// lifecycleClosed reports whether a container is terminal for admission. A
// cancelled container is not an archived one: it records an aborted lifecycle
// while keeping every task, message, artifact and audit row readable.
func lifecycleClosed(state LifecycleState) bool {
	return state == LifecycleArchived || state == LifecycleCancelled
}

// LifecycleCommand carries the observed lifecycle version. A stale version is a
// conflict, never a silent last-writer-wins update.
type LifecycleCommand struct {
	Version int64 `json:"version"`
}

func readProjectLifecycle(ctx context.Context, tx *sql.Tx, p Principal, project string) (LifecycleState, int64, error) {
	var state LifecycleState
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT state,version FROM cc_project WHERE tenant_id=? AND id=?`, p.TenantID, project).Scan(&state, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return state, version, err
}

func readWorkspaceLifecycle(ctx context.Context, tx *sql.Tx, p Principal, workspace string) (LifecycleState, int64, error) {
	var state LifecycleState
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT state,version FROM cc_workspace WHERE tenant_id=? AND id=?`, p.TenantID, workspace).Scan(&state, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return state, version, err
}

func requireWorkspaceActive(ctx context.Context, tx *sql.Tx, p Principal, workspace string) error {
	state, _, err := readWorkspaceLifecycle(ctx, tx, p, workspace)
	if err != nil {
		return err
	}
	if state != LifecycleActive {
		return ErrLifecycle
	}
	return nil
}

// requireProjectActive admits new work: task creation, claiming, starting and
// execution. Both the project and its workspace must be active.
func requireProjectActive(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	state, _, err := readProjectLifecycle(ctx, tx, p, project)
	if err != nil {
		return err
	}
	if state != LifecycleActive {
		return ErrLifecycle
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	return requireWorkspaceActive(ctx, tx, p, workspace)
}

// requireProjectOpen blocks both terminal containers. A paused project still
// accepts the drain operations that let in-flight work reach a terminal state.
func requireProjectOpen(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	state, _, err := readProjectLifecycle(ctx, tx, p, project)
	if err != nil {
		return err
	}
	if lifecycleClosed(state) {
		return ErrLifecycle
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	state, _, err = readWorkspaceLifecycle(ctx, tx, p, workspace)
	if err != nil {
		return err
	}
	if lifecycleClosed(state) {
		return ErrLifecycle
	}
	return nil
}

func lifecycleTransitionAllowed(from, to LifecycleState) bool {
	switch to {
	case LifecyclePaused:
		return from == LifecycleActive
	case LifecycleActive:
		return from == LifecyclePaused
	case LifecycleArchived:
		return from == LifecycleActive || from == LifecyclePaused
	case LifecycleCancelled:
		return from == LifecycleActive || from == LifecyclePaused
	default:
		return false
	}
}

func inFlightTasks(ctx context.Context, tx *sql.Tx, p Principal, project string) (int64, error) {
	return countValue(ctx, tx, `SELECT COUNT(*) FROM cc_task WHERE tenant_id=? AND project_id=? AND state IN ('claimed','running','awaiting_review','failed_retryable','cancel_requested','handoff')`, p.TenantID, project)
}

func nonTerminalProjects(ctx context.Context, tx *sql.Tx, p Principal, workspace string) (int64, error) {
	return countValue(ctx, tx, `SELECT COUNT(*) FROM cc_project p JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id WHERE w.tenant_id=? AND w.workspace_id=? AND p.state NOT IN (?,?)`, p.TenantID, workspace, LifecycleArchived, LifecycleCancelled)
}

func (s *Store) projectSnapshot(ctx context.Context, tx *sql.Tx, p Principal, project string) (Project, error) {
	var result Project
	err := tx.QueryRowContext(ctx, `SELECT p.id,p.name,w.workspace_id,p.created_at,p.state,p.version FROM cc_project p JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id WHERE p.tenant_id=? AND p.id=?`, p.TenantID, project).Scan(&result.ID, &result.Name, &result.WorkspaceID, &result.CreatedAt, &result.State, &result.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return result, err
}

func (s *Store) workspaceSnapshot(ctx context.Context, tx *sql.Tx, p Principal, workspace string) (Workspace, error) {
	var result Workspace
	err := tx.QueryRowContext(ctx, `SELECT id,name,created_at,state,version FROM cc_workspace WHERE tenant_id=? AND id=?`, p.TenantID, workspace).Scan(&result.ID, &result.Name, &result.CreatedAt, &result.State, &result.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	result.Role = RoleOwner
	return result, err
}

func (s *Store) PauseProject(ctx context.Context, p Principal, key, project string, in LifecycleCommand) (Project, error) {
	return s.changeProjectLifecycle(ctx, p, key, project, "project.pause", "project.paused", LifecyclePaused, in, nil)
}

func (s *Store) ResumeProject(ctx context.Context, p Principal, key, project string, in LifecycleCommand) (Project, error) {
	return s.changeProjectLifecycle(ctx, p, key, project, "project.resume", "project.resumed", LifecycleActive, in, nil)
}

func (s *Store) ArchiveProject(ctx context.Context, p Principal, key, project string, in LifecycleCommand) (Project, error) {
	return s.changeProjectLifecycle(ctx, p, key, project, "project.archive", "project.archived", LifecycleArchived, in, nil)
}

// CancelProject terminates the project without deleting anything. All
// non-terminal tasks are cancelled, their reserved budget is released and any
// running execution is asked to stop after the transaction commits.
func (s *Store) CancelProject(ctx context.Context, p Principal, key, project string, in LifecycleCommand) (Project, error) {
	var executionIDs []string
	result, err := s.changeProjectLifecycle(ctx, p, key, project, "project.cancel", "project.cancelled", LifecycleCancelled, in, &executionIDs)
	if err != nil {
		return Project{}, err
	}
	for _, id := range executionIDs {
		s.signalExecution(id)
	}
	return result, nil
}

func (s *Store) changeProjectLifecycle(ctx context.Context, p Principal, key, project, operation, eventType string, target LifecycleState, in LifecycleCommand, executionIDs *[]string) (Project, error) {
	if err := authorize(p, Human); err != nil {
		return Project{}, err
	}
	if !validID(project) || in.Version <= 0 {
		return Project{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, operation, struct {
		Project string
		Version int64
	}{project, in.Version}, func(tx *sql.Tx) error {
		return requireProject(ctx, tx, p, project, writePermission)
	}, func(tx *sql.Tx) (Project, error) {
		current, version, err := readProjectLifecycle(ctx, tx, p, project)
		if err != nil {
			return Project{}, err
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return Project{}, err
		}
		workspaceState, _, err := readWorkspaceLifecycle(ctx, tx, p, workspace)
		if err != nil {
			return Project{}, err
		}
		if lifecycleClosed(workspaceState) {
			return Project{}, ErrLifecycle
		}
		if version != in.Version || !lifecycleTransitionAllowed(current, target) {
			return Project{}, ErrConflict
		}
		if target == LifecycleArchived {
			active, err := inFlightTasks(ctx, tx, p, project)
			if err != nil {
				return Project{}, err
			}
			if active > 0 {
				return Project{}, ErrLifecycle
			}
			if err := s.releaseProjectReservations(ctx, tx, p, project); err != nil {
				return Project{}, err
			}
		}
		if target == LifecycleCancelled {
			ids, err := s.cancelProjectTasks(ctx, tx, p, project)
			if err != nil {
				return Project{}, err
			}
			if executionIDs != nil {
				*executionIDs = append(*executionIDs, ids...)
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE cc_project SET state=?,version=version+1 WHERE tenant_id=? AND id=? AND version=?`, target, p.TenantID, project, in.Version)
		if err != nil {
			return Project{}, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return Project{}, err
		}
		if changed != 1 {
			return Project{}, ErrConflict
		}
		updated, err := s.projectSnapshot(ctx, tx, p, project)
		if err != nil {
			return Project{}, err
		}
		return updated, s.event(ctx, tx, p, project, "", eventType, "", 0)
	})
}

func (s *Store) PauseWorkspace(ctx context.Context, p Principal, key, workspace string, in LifecycleCommand) (Workspace, error) {
	return s.changeWorkspaceLifecycle(ctx, p, key, workspace, "workspace.pause", "workspace.paused", LifecyclePaused, in, nil)
}

func (s *Store) ResumeWorkspace(ctx context.Context, p Principal, key, workspace string, in LifecycleCommand) (Workspace, error) {
	return s.changeWorkspaceLifecycle(ctx, p, key, workspace, "workspace.resume", "workspace.resumed", LifecycleActive, in, nil)
}

func (s *Store) ArchiveWorkspace(ctx context.Context, p Principal, key, workspace string, in LifecycleCommand) (Workspace, error) {
	return s.changeWorkspaceLifecycle(ctx, p, key, workspace, "workspace.archive", "workspace.archived", LifecycleArchived, in, nil)
}

// CancelWorkspace is the terminal alternative to archive. It leaves archived
// projects untouched, cancels every other project and all their non-terminal
// tasks, and then marks the workspace cancelled.
func (s *Store) CancelWorkspace(ctx context.Context, p Principal, key, workspace string, in LifecycleCommand) (Workspace, error) {
	var executionIDs []string
	result, err := s.changeWorkspaceLifecycle(ctx, p, key, workspace, "workspace.cancel", "workspace.cancelled", LifecycleCancelled, in, &executionIDs)
	if err != nil {
		return Workspace{}, err
	}
	for _, id := range executionIDs {
		s.signalExecution(id)
	}
	return result, nil
}

func (s *Store) changeWorkspaceLifecycle(ctx context.Context, p Principal, key, workspace, operation, eventType string, target LifecycleState, in LifecycleCommand, executionIDs *[]string) (Workspace, error) {
	if err := authorize(p, Human); err != nil {
		return Workspace{}, err
	}
	if !validID(workspace) || in.Version <= 0 {
		return Workspace{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, operation, struct {
		Workspace string
		Version   int64
	}{workspace, in.Version}, func(tx *sql.Tx) error {
		return requireOwner(ctx, tx, p)
	}, func(tx *sql.Tx) (Workspace, error) {
		current, version, err := readWorkspaceLifecycle(ctx, tx, p, workspace)
		if err != nil {
			return Workspace{}, err
		}
		if version != in.Version || !lifecycleTransitionAllowed(current, target) {
			return Workspace{}, ErrConflict
		}
		if target == LifecycleArchived {
			open, err := nonTerminalProjects(ctx, tx, p, workspace)
			if err != nil {
				return Workspace{}, err
			}
			if open > 0 {
				return Workspace{}, ErrLifecycle
			}
		}
		if target == LifecycleCancelled {
			ids, err := s.cancelWorkspaceWork(ctx, tx, p, workspace)
			if err != nil {
				return Workspace{}, err
			}
			if executionIDs != nil {
				*executionIDs = append(*executionIDs, ids...)
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE cc_workspace SET state=?,version=version+1 WHERE tenant_id=? AND id=? AND version=?`, target, p.TenantID, workspace, in.Version)
		if err != nil {
			return Workspace{}, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return Workspace{}, err
		}
		if changed != 1 {
			return Workspace{}, ErrConflict
		}
		updated, err := s.workspaceSnapshot(ctx, tx, p, workspace)
		if err != nil {
			return Workspace{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, workspace, eventType, fmt.Sprintf("version=%d", updated.Version))
	})
}

// cancelProjectTasks cancels every non-terminal task in one project. The rows
// are collected before any write so the SQLite connection is not asked to keep
// a SELECT cursor open while the same transaction updates the task rows.
func (s *Store) cancelProjectTasks(ctx context.Context, tx *sql.Tx, p Principal, project string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+taskColumns+` FROM cc_task WHERE tenant_id=? AND project_id=? AND state NOT IN (?,?,?,?) ORDER BY id`,
		p.TenantID, project, Completed, Cancelled, Rejected, FailedTerminal)
	if err != nil {
		return nil, err
	}
	var tasks []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var executionIDs []string
	for _, t := range tasks {
		ids, err := s.cancelTaskForLifecycle(ctx, tx, p, t, "cancelled by project lifecycle")
		if err != nil {
			return nil, err
		}
		executionIDs = append(executionIDs, ids...)
	}
	// Keep rejected review history intact, but release any owner top-ups.
	if err := s.releaseProjectReservations(ctx, tx, p, project); err != nil {
		return nil, err
	}
	return executionIDs, nil
}

// cancelTaskForLifecycle is the bulk-cancel equivalent of Cancel. It releases
// reserved budget, clears the claim and human control, marks the task cancelled
// and audits the change. Running executions become terminal in the same
// transaction; the caller signals them after commit.
func (s *Store) cancelTaskForLifecycle(ctx context.Context, tx *sql.Tx, p Principal, t Task, reason string) ([]string, error) {
	present, err := allocationPresent(ctx, tx, p, t)
	if err != nil {
		return nil, err
	}
	if present {
		if err := s.releaseTaskBudget(ctx, tx, p, t); err != nil {
			return nil, err
		}
	}
	executionIDs, err := s.cancelTaskExecutions(ctx, tx, p, t, reason)
	if err != nil {
		return nil, err
	}
	previous := t.Version
	t.State = Cancelled
	t.Claimant, t.LeaseID, t.LeaseExpires = "", "", 0
	if t.FailureReason == "" {
		t.FailureReason = reason
	}
	clearControl(&t)
	t.Version++
	if err := storeTask(ctx, tx, p, t, previous); err != nil {
		return nil, err
	}
	if err := s.event(ctx, tx, p, t.ProjectID, t.ID, "task.cancelled", Cancelled, t.Version); err != nil {
		return nil, err
	}
	return executionIDs, nil
}

func allocationPresent(ctx context.Context, tx *sql.Tx, p Principal, t Task) (bool, error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_task_allocation WHERE tenant_id=? AND project_id=? AND task_id=?`,
		p.TenantID, t.ProjectID, t.ID).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

type executionCancelTarget struct {
	id          string
	projectID   string
	taskID      string
	taskState   State
	taskVersion int64
}

func (s *Store) cancelExecutionTargets(ctx context.Context, tx *sql.Tx, p Principal, targets []executionCancelTarget, reason string) ([]string, error) {
	now := s.now().Unix()
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		if _, err := tx.ExecContext(ctx, `UPDATE cc_execution SET state=?, error=?, finished_at=? WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state=?`,
			ExecutionCancelled, reason, now, p.TenantID, target.projectID, target.taskID, target.id, ExecutionRunning); err != nil {
			return nil, err
		}
		if err := s.event(ctx, tx, p, target.projectID, target.taskID, "task.execution_cancel_requested", target.taskState, target.taskVersion); err != nil {
			return nil, err
		}
		ids = append(ids, target.id)
	}
	return ids, nil
}

// cancelTaskExecutions terminates the task's running execution records. The
// runner observes the terminal row through signalExecution and cannot overwrite
// it in finishExecution, which only updates rows still in running state.
func (s *Store) cancelTaskExecutions(ctx context.Context, tx *sql.Tx, p Principal, t Task, reason string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND state=? ORDER BY id`,
		p.TenantID, t.ProjectID, t.ID, ExecutionRunning)
	if err != nil {
		return nil, err
	}
	var targets []executionCancelTarget
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, executionCancelTarget{
			id: id, projectID: t.ProjectID, taskID: t.ID, taskState: t.State, taskVersion: t.Version,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return s.cancelExecutionTargets(ctx, tx, p, targets, reason)
}

func (s *Store) cancelWorkspaceExecutions(ctx context.Context, tx *sql.Tx, p Principal, workspace, column, value, reason string) ([]string, error) {
	var query string
	switch column {
	case "requested_by":
		query = `SELECT e.id, e.project_id, e.task_id, t.state, t.version FROM cc_execution e JOIN cc_task t ON t.tenant_id=e.tenant_id AND t.project_id=e.project_id AND t.id=e.task_id WHERE e.tenant_id=? AND e.workspace_id=? AND e.requested_by=? AND e.state=? ORDER BY e.id`
	case "adapter_id":
		query = `SELECT e.id, e.project_id, e.task_id, t.state, t.version FROM cc_execution e JOIN cc_task t ON t.tenant_id=e.tenant_id AND t.project_id=e.project_id AND t.id=e.task_id WHERE e.tenant_id=? AND e.workspace_id=? AND e.adapter_id=? AND e.state=? ORDER BY e.id`
	case "role_id":
		query = `SELECT e.id, e.project_id, e.task_id, t.state, t.version FROM cc_execution e JOIN cc_task t ON t.tenant_id=e.tenant_id AND t.project_id=e.project_id AND t.id=e.task_id JOIN cc_agent_role ar ON ar.tenant_id=e.tenant_id AND ar.workspace_id=e.workspace_id AND e.requested_by=('mock_harness:' || ar.agent_id) WHERE e.tenant_id=? AND e.workspace_id=? AND ar.role_id=? AND e.state=? ORDER BY e.id`
	default:
		return nil, ErrInvalid
	}
	rows, err := tx.QueryContext(ctx, query, p.TenantID, workspace, value, ExecutionRunning)
	if err != nil {
		return nil, err
	}
	var targets []executionCancelTarget
	for rows.Next() {
		var target executionCancelTarget
		if err := rows.Scan(&target.id, &target.projectID, &target.taskID, &target.taskState, &target.taskVersion); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return s.cancelExecutionTargets(ctx, tx, p, targets, reason)
}

// cancelWorkspaceWork cancels every project that is neither archived nor
// already cancelled. Archived projects are retained as read-only history and
// are deliberately not reopened by a workspace cancellation.
func (s *Store) cancelWorkspaceWork(ctx context.Context, tx *sql.Tx, p Principal, workspace string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.id FROM cc_project p JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id WHERE w.tenant_id=? AND w.workspace_id=? AND p.state NOT IN (?,?) ORDER BY p.id`,
		p.TenantID, workspace, LifecycleArchived, LifecycleCancelled)
	if err != nil {
		return nil, err
	}
	var projects []string
	for rows.Next() {
		var project string
		if err := rows.Scan(&project); err != nil {
			rows.Close()
			return nil, err
		}
		projects = append(projects, project)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var executionIDs []string
	for _, project := range projects {
		state, version, err := readProjectLifecycle(ctx, tx, p, project)
		if err != nil {
			return nil, err
		}
		if lifecycleClosed(state) {
			continue
		}
		ids, err := s.cancelProjectTasks(ctx, tx, p, project)
		if err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE cc_project SET state=?,version=version+1 WHERE tenant_id=? AND id=? AND version=?`, LifecycleCancelled, p.TenantID, project, version)
		if err != nil {
			return nil, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if changed != 1 {
			return nil, ErrConflict
		}
		if err := s.event(ctx, tx, p, project, "", "project.cancelled", "", version+1); err != nil {
			return nil, err
		}
		executionIDs = append(executionIDs, ids...)
	}
	return executionIDs, nil
}

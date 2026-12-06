// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// IDEArtifactRef describes one persisted, immutable artifact version inside
// the project without exposing arbitrary host filesystem paths or raw binary
// payloads.
type IDEArtifactRef struct {
	TaskID      string `json:"task_id"`
	Version     int64  `json:"version"`
	Hash        string `json:"hash"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	CreatedAt   int64  `json:"created_at"`
}

// IDEWorkspaceView is a read-only, secret-free multi-panel projection uniting
// project DAG context, scoped artifact references, message transcripts, runtime
// adapters, executions, and cross-harness handoff history (FR-005).
type IDEWorkspaceView struct {
	ProtocolVersion string                 `json:"protocol_version"`
	WorkspaceID     string                 `json:"workspace_id"`
	Project         Project                `json:"project"`
	TaskID          string                 `json:"task_id,omitempty"`
	Graph           Graph                  `json:"graph"`
	ScopedArtifacts []IDEArtifactRef       `json:"scoped_artifacts"`
	Transcripts     []Message              `json:"transcripts"`
	Adapters        []Adapter              `json:"adapters"`
	Executions      []Execution            `json:"executions"`
	HarnessHandoffs []HarnessHandoffRecord `json:"harness_handoffs"`
	SideEffects     bool                   `json:"side_effects"`
}

// IDEWorkspace returns a read-only multi-panel projection for a project and
// optional selected task without accessing arbitrary host filesystem paths,
// exposing credential material, or bypassing existing RBAC and redaction rules.
func (s *Store) IDEWorkspace(ctx context.Context, p Principal, project, taskID string) (IDEWorkspaceView, error) {
	if err := authorize(p, Human); err != nil {
		return IDEWorkspaceView{}, err
	}
	if !validID(project) || (taskID != "" && !validID(taskID)) {
		return IDEWorkspaceView{}, ErrInvalid
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	defer tx.Rollback()

	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return IDEWorkspaceView{}, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return IDEWorkspaceView{}, err
	}

	var proj Project
	err = tx.QueryRowContext(ctx,
		`SELECT id, name, state, version, created_at FROM cc_project WHERE tenant_id=? AND id=?`,
		p.TenantID, project,
	).Scan(&proj.ID, &proj.Name, &proj.State, &proj.Version, &proj.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return IDEWorkspaceView{}, ErrNotFound
	}
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	proj.WorkspaceID = workspace

	if taskID != "" {
		if _, err := readTask(ctx, tx, p, project, taskID); err != nil {
			return IDEWorkspaceView{}, err
		}
	}

	graph := Graph{Tasks: make([]Task, 0), Dependencies: make([]Dependency, 0)}
	taskRows, err := tx.QueryContext(ctx,
		`SELECT `+taskColumns+` FROM cc_task WHERE tenant_id=? AND project_id=? ORDER BY id LIMIT ?`,
		p.TenantID, project, MaxGraphTasks,
	)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	for taskRows.Next() {
		t, err := scanTask(taskRows)
		if err != nil {
			taskRows.Close()
			return IDEWorkspaceView{}, err
		}
		graph.Tasks = append(graph.Tasks, maskHumanTask(p, t))
	}
	if err := taskRows.Err(); err != nil {
		taskRows.Close()
		return IDEWorkspaceView{}, err
	}
	taskRows.Close()
	if err := attachTaskVerifiers(ctx, tx, p, project, graph.Tasks); err != nil {
		return IDEWorkspaceView{}, err
	}

	depRows, err := tx.QueryContext(ctx,
		`SELECT task_id, depends_on, condition FROM cc_dependency WHERE tenant_id=? AND project_id=? ORDER BY task_id, depends_on`,
		p.TenantID, project,
	)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	for depRows.Next() {
		var dep Dependency
		if err := depRows.Scan(&dep.TaskID, &dep.DependsOn, &dep.Condition); err != nil {
			depRows.Close()
			return IDEWorkspaceView{}, err
		}
		graph.Dependencies = append(graph.Dependencies, dep)
	}
	if err := depRows.Err(); err != nil {
		depRows.Close()
		return IDEWorkspaceView{}, err
	}
	depRows.Close()

	artQuery := `SELECT task_id, version, hash, size, content_type, created_at FROM cc_artifact_content WHERE tenant_id=? AND project_id=?`
	artArgs := []any{p.TenantID, project}
	if taskID != "" {
		artQuery += ` AND task_id=?`
		artArgs = append(artArgs, taskID)
	}
	artQuery += ` ORDER BY task_id, version DESC LIMIT 50`
	artRows, err := tx.QueryContext(ctx, artQuery, artArgs...)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	artifacts := make([]IDEArtifactRef, 0)
	for artRows.Next() {
		var ref IDEArtifactRef
		if err := artRows.Scan(&ref.TaskID, &ref.Version, &ref.Hash, &ref.Size, &ref.ContentType, &ref.CreatedAt); err != nil {
			artRows.Close()
			return IDEWorkspaceView{}, err
		}
		artifacts = append(artifacts, ref)
	}
	if err := artRows.Err(); err != nil {
		artRows.Close()
		return IDEWorkspaceView{}, err
	}
	artRows.Close()

	msgQuery := `SELECT ` + messageColumns + messageSource + ` WHERE m.tenant_id=? AND m.project_id=?`
	msgArgs := []any{p.TenantID, project}
	if taskID != "" {
		msgQuery += ` AND m.task_id=?`
		msgArgs = append(msgArgs, taskID)
	}
	msgQuery += ` ORDER BY m.sequence DESC LIMIT 50`
	msgRows, err := tx.QueryContext(ctx, msgQuery, msgArgs...)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	transcripts := make([]Message, 0)
	for msgRows.Next() {
		msg, err := scanMessage(msgRows)
		if err != nil {
			msgRows.Close()
			return IDEWorkspaceView{}, err
		}
		transcripts = append(transcripts, msg)
	}
	if err := msgRows.Err(); err != nil {
		msgRows.Close()
		return IDEWorkspaceView{}, err
	}
	msgRows.Close()
	for i, j := 0, len(transcripts)-1; i < j; i, j = i+1, j-1 {
		transcripts[i], transcripts[j] = transcripts[j], transcripts[i]
	}

	adpRows, err := tx.QueryContext(ctx, `SELECT `+adapterColumns+` FROM cc_adapter WHERE tenant_id=? AND workspace_id=? ORDER BY id`, p.TenantID, workspace)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	adapters := make([]Adapter, 0)
	for adpRows.Next() {
		adp, err := scanAdapter(adpRows)
		if err != nil {
			adpRows.Close()
			return IDEWorkspaceView{}, err
		}
		// Never surface credential references in the IDE projection.
		adp.CredentialRef = ""
		if !roleAllows(role, writePermission) {
			adp.HealthDetail = ""
		}
		adapters = append(adapters, adp)
	}
	if err := adpRows.Err(); err != nil {
		adpRows.Close()
		return IDEWorkspaceView{}, err
	}
	adpRows.Close()

	execQuery := `SELECT ` + executionColumns() + ` FROM cc_execution WHERE tenant_id=? AND project_id=?`
	execArgs := []any{p.TenantID, project}
	if taskID != "" {
		execQuery += ` AND task_id=?`
		execArgs = append(execArgs, taskID)
	}
	execQuery += ` ORDER BY created_at DESC, rowid DESC LIMIT 25`
	execRows, err := tx.QueryContext(ctx, execQuery, execArgs...)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	executions := make([]Execution, 0)
	for execRows.Next() {
		ex, err := scanExecution(execRows)
		if err != nil {
			execRows.Close()
			return IDEWorkspaceView{}, err
		}
		executions = append(executions, ex)
	}
	if err := execRows.Err(); err != nil {
		execRows.Close()
		return IDEWorkspaceView{}, err
	}
	execRows.Close()

	hoffQuery := `SELECT tenant_id, project_id, task_id, id, from_actor, from_adapter_id, to_actor, to_adapter_id, prior_state, reason, control_lease_cleared, checkpoint_json, task_version, created_by, created_at FROM cc_harness_handoff WHERE tenant_id=? AND project_id=?`
	hoffArgs := []any{p.TenantID, project}
	if taskID != "" {
		hoffQuery += ` AND task_id=?`
		hoffArgs = append(hoffArgs, taskID)
	}
	hoffQuery += ` ORDER BY created_at DESC, rowid DESC LIMIT 25`
	hoffRows, err := tx.QueryContext(ctx, hoffQuery, hoffArgs...)
	if err != nil {
		return IDEWorkspaceView{}, err
	}
	handoffs := make([]HarnessHandoffRecord, 0)
	for hoffRows.Next() {
		var rec HarnessHandoffRecord
		var clearedInt int
		var checkpointRaw string
		if err := hoffRows.Scan(
			&rec.TenantID, &rec.ProjectID, &rec.TaskID, &rec.ID,
			&rec.FromActor, &rec.FromAdapterID, &rec.ToActor, &rec.ToAdapterID,
			&rec.PriorState, &rec.Reason, &clearedInt, &checkpointRaw,
			&rec.TaskVersion, &rec.CreatedBy, &rec.CreatedAt,
		); err != nil {
			hoffRows.Close()
			return IDEWorkspaceView{}, err
		}
		rec.ControlLeaseCleared = clearedInt != 0
		if err := json.Unmarshal([]byte(checkpointRaw), &rec.Checkpoint); err != nil {
			hoffRows.Close()
			return IDEWorkspaceView{}, err
		}
		rec.Checkpoint.ContextText = ""
		rec.Checkpoint.FileSnapshot = nil
		rec.Checkpoint.AgentClaimInObjective = false
		handoffs = append(handoffs, rec)
	}
	if err := hoffRows.Err(); err != nil {
		hoffRows.Close()
		return IDEWorkspaceView{}, err
	}
	hoffRows.Close()

	return IDEWorkspaceView{
		ProtocolVersion: ProtocolVersion,
		WorkspaceID:     workspace,
		Project:         proj,
		TaskID:          taskID,
		Graph:           graph,
		ScopedArtifacts: artifacts,
		Transcripts:     transcripts,
		Adapters:        adapters,
		Executions:      executions,
		HarnessHandoffs: handoffs,
		SideEffects:     false,
	}, nil
}

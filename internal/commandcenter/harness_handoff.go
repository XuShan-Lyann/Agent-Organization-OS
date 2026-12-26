// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

// HarnessHandoffInput requests a governed human transfer of task execution to
// an admissible target agent identity and harness adapter using an objective
// recovery checkpoint. Caller-supplied context, file snapshots, and promoted
// agent claims are rejected.
type HarnessHandoffInput struct {
	Version               int64    `json:"version"`
	TargetActor           string   `json:"target_actor"`
	TargetAdapterID       string   `json:"target_adapter_id"`
	Reason                string   `json:"reason"`
	ControlLeaseID        string   `json:"control_lease_id,omitempty"`
	ContextText           string   `json:"context_text,omitempty"`
	FileSnapshot          []string `json:"file_snapshot,omitempty"`
	AgentClaimInObjective bool     `json:"agent_claim_in_objective,omitempty"`
}

// HarnessHandoffRecord is an immutable audit record of a governed cross-harness
// transfer bound to an objective RecoveryEvidencePoint.
type HarnessHandoffRecord struct {
	TenantID            string                `json:"tenant_id"`
	ProjectID           string                `json:"project_id"`
	TaskID              string                `json:"task_id"`
	ID                  string                `json:"id"`
	FromActor           string                `json:"from_actor,omitempty"`
	FromAdapterID       string                `json:"from_adapter_id,omitempty"`
	ToActor             string                `json:"to_actor"`
	ToAdapterID         string                `json:"to_adapter_id"`
	PriorState          State                 `json:"prior_state"`
	Reason              string                `json:"reason"`
	ControlLeaseCleared bool                  `json:"control_lease_cleared"`
	Checkpoint          RecoveryEvidencePoint `json:"checkpoint"`
	Task                Task                  `json:"task,omitempty"`
	TaskVersion         int64                 `json:"task_version"`
	CreatedBy           string                `json:"created_by"`
	CreatedAt           int64                 `json:"created_at"`
}

func readRuntimeActiveAdapter(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, actorID string) (string, error) {
	if actorID == "" {
		return "", nil
	}
	binding, found, err := readAgentRuntime(ctx, tx, tenantID, workspaceID, actorID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return binding.ActiveAdapterID, nil
}

// HandoffExecution transfers a task across agents/harness adapters inside an
// atomic transaction: verifying human authority and single-writer control
// lease ownership, validating target role and adapter health, stopping any
// active execution, recording an objective-only recovery checkpoint, and
// moving the task to Ready for TargetActor via the platform state machine.
func (s *Store) HandoffExecution(ctx context.Context, p Principal, key, project, id string, in HarnessHandoffInput) (HarnessHandoffRecord, error) {
	if err := authorize(p, Human); err != nil {
		return HarnessHandoffRecord{}, err
	}
	if !validID(project) || !validID(id) || in.Version <= 0 || !validID(in.TargetActor) || !validID(in.TargetAdapterID) || !validText(in.Reason, 1000) {
		return HarnessHandoffRecord{}, ErrInvalid
	}
	if strings.TrimSpace(in.ContextText) != "" || len(in.FileSnapshot) > 0 || in.AgentClaimInObjective {
		return HarnessHandoffRecord{}, ErrInvalid
	}

	var locks localTerminationLocks
	defer locks.close()
	var executionIDs []string
	record, err := mutate(ctx, s, p, key, "task.harness_handoff", struct {
		Project, ID string
		Input       HarnessHandoffInput
	}{project, id, in},
		func(tx *sql.Tx) error {
			if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
				return err
			}
			return requireProjectActive(ctx, tx, p, project)
		},
		func(tx *sql.Tx) (HarnessHandoffRecord, error) {
			t, err := readTask(ctx, tx, p, project, id)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			if t.Version != in.Version || t.Version == math.MaxInt64 {
				return HarnessHandoffRecord{}, ErrConflict
			}
			switch t.State {
			case Ready, Claimed, Running, FailedRetryable, Handoff:
			default:
				return HarnessHandoffRecord{}, ErrConflict
			}
			if t.State == FailedRetryable && (!t.Idempotent || t.AttemptNo >= t.MaxAttempts) {
				return HarnessHandoffRecord{}, ErrConflict
			}

			// Single-writer session control lease protection: a handoff while held
			// requires matching control ownership and lease ID, and clears the
			// lease on completion so two writers never co-exist.
			controlCleared := false
			if sessionControlHeld(t) || t.State == Handoff {
				if t.ControlOwner != p.ActorID || in.ControlLeaseID == "" || in.ControlLeaseID != t.ControlLeaseID {
					return HarnessHandoffRecord{}, ErrDenied
				}
				controlCleared = true
			}

			workspace, err := projectWorkspace(ctx, tx, p, project)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			targetPrincipal := Principal{TenantID: p.TenantID, ActorID: in.TargetActor, Kind: Mock}
			if err := mockRegistered(ctx, tx, targetPrincipal, project); err != nil {
				return HarnessHandoffRecord{}, err
			}
			if err := checkAgentClaimRoleInTx(ctx, tx, p.TenantID, project, in.TargetActor, t); err != nil {
				return HarnessHandoffRecord{}, err
			}
			adapter, err := readAdapter(ctx, tx, p, workspace, in.TargetAdapterID)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			nowTime := s.now()
			if err := checkAdapterAdmissible(adapter, nowTime.Unix()); err != nil {
				return HarnessHandoffRecord{}, err
			}
			targetBinding, bound, err := readAgentRuntime(ctx, tx, p.TenantID, workspace, in.TargetActor)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			if !bound || !slices.Contains(targetBinding.AllowedAdapters, in.TargetAdapterID) {
				return HarnessHandoffRecord{}, ErrDenied
			}

			fromActor := t.Claimant
			if fromActor == "" {
				fromActor = t.AssignedClaimant
			}
			fromAdapterID, err := readRuntimeActiveAdapter(ctx, tx, p.TenantID, workspace, fromActor)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}

			reason := strings.TrimSpace(in.Reason)
			if err := s.stageLocalTerminations(ctx, tx, &locks, p.TenantID, project, id); err != nil {
				return HarnessHandoffRecord{}, err
			}
			if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
				return HarnessHandoffRecord{}, err
			}
			if t.State == Claimed || t.State == Running || t.State == Handoff {
				ids, err := s.cancelTaskExecutions(ctx, tx, p, t, "harness handoff: "+reason)
				if err != nil {
					return HarnessHandoffRecord{}, err
				}
				executionIDs = append(executionIDs, ids...)
			}

			checkpoint, err := buildTaskRecoveryEvidenceTx(ctx, tx, p, project, id)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			if checkpoint.ContextText != "" || len(checkpoint.FileSnapshot) > 0 || checkpoint.AgentClaimInObjective {
				return HarnessHandoffRecord{}, ErrInvalid
			}
			checkpointJSON, err := json.Marshal(checkpoint)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}

			priorState := t.State
			prevVersion := t.Version
			t.State = Ready
			t.Claimant, t.LeaseID, t.LeaseExpires, t.FailureReason = "", "", 0, ""
			t.DeferredUntil = 0
			t.AssignedClaimant = in.TargetActor
			clearControl(&t)
			t.Version++

			if err := storeTask(ctx, tx, p, t, prevVersion); err != nil {
				return HarnessHandoffRecord{}, err
			}

			// Verify and switch the target actor's runtime adapter binding after
			// clearing this task's lease/execution so same-actor harness hops work
			// cleanly while concurrent executions on other tasks still block.
			if targetBinding.ActiveAdapterID != in.TargetAdapterID {
				if err := requireAgentRuntimeMutable(ctx, tx, p.TenantID, workspace, in.TargetActor); err != nil {
					return HarnessHandoffRecord{}, err
				}
				res, err := tx.ExecContext(ctx,
					`UPDATE cc_agent_runtime SET active_adapter_id=?, version=version+1, updated_by=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND agent_id=? AND version=?`,
					in.TargetAdapterID, p.ActorID, nowTime.Unix(), p.TenantID, workspace, in.TargetActor, targetBinding.Version,
				)
				if err != nil {
					return HarnessHandoffRecord{}, err
				}
				if n, err := res.RowsAffected(); err != nil || n != 1 {
					return HarnessHandoffRecord{}, ErrConflict
				}
			}

			handoffID, err := newID()
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			nowUnix := nowTime.Unix()
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO cc_harness_handoff(
					tenant_id, project_id, task_id, id, from_actor, from_adapter_id,
					to_actor, to_adapter_id, prior_state, reason, control_lease_cleared,
					checkpoint_json, task_version, created_by, created_at
				) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				p.TenantID, project, id, handoffID, fromActor, fromAdapterID,
				in.TargetActor, in.TargetAdapterID, priorState, reason, boolInt(controlCleared),
				string(checkpointJSON), t.Version, p.ActorID, nowUnix,
			); err != nil {
				return HarnessHandoffRecord{}, err
			}

			if err := s.event(ctx, tx, p, project, id, "task.harness_handoff", t.State, t.Version); err != nil {
				return HarnessHandoffRecord{}, err
			}
			if err := s.governanceEvent(ctx, tx, p, workspace, id, "task.harness_handoff",
				fmt.Sprintf("from=%s(%s) to=%s(%s) reason=%s", fromActor, fromAdapterID, in.TargetActor, in.TargetAdapterID, reason)); err != nil {
				return HarnessHandoffRecord{}, err
			}

			verifier, err := readTaskVerifier(ctx, tx, p, project, id)
			if err != nil {
				return HarnessHandoffRecord{}, err
			}
			t.Verifier = verifier

			return HarnessHandoffRecord{
				TenantID:            p.TenantID,
				ProjectID:           project,
				TaskID:              id,
				ID:                  handoffID,
				FromActor:           fromActor,
				FromAdapterID:       fromAdapterID,
				ToActor:             in.TargetActor,
				ToAdapterID:         in.TargetAdapterID,
				PriorState:          priorState,
				Reason:              reason,
				ControlLeaseCleared: controlCleared,
				Checkpoint:          checkpoint,
				Task:                maskHumanTask(p, t),
				TaskVersion:         t.Version,
				CreatedBy:           p.ActorID,
				CreatedAt:           nowUnix,
			}, nil
		},
	)
	locks.committed = err == nil
	if err != nil {
		return HarnessHandoffRecord{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return record, nil
}

// ListHarnessHandoffs returns recorded cross-harness handoffs for a task.
func (s *Store) ListHarnessHandoffs(ctx context.Context, p Principal, project, id string) ([]HarnessHandoffRecord, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(project) || !validID(id) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return nil, err
	}
	if _, err := readTask(ctx, tx, p, project, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT tenant_id, project_id, task_id, id, from_actor, from_adapter_id,
		       to_actor, to_adapter_id, prior_state, reason, control_lease_cleared,
		       checkpoint_json, task_version, created_by, created_at
		FROM cc_harness_handoff
		WHERE tenant_id=? AND project_id=? AND task_id=?
		ORDER BY created_at DESC, rowid DESC`, p.TenantID, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HarnessHandoffRecord, 0)
	for rows.Next() {
		var rec HarnessHandoffRecord
		var clearedInt int
		var checkpointRaw string
		if err := rows.Scan(
			&rec.TenantID, &rec.ProjectID, &rec.TaskID, &rec.ID,
			&rec.FromActor, &rec.FromAdapterID, &rec.ToActor, &rec.ToAdapterID,
			&rec.PriorState, &rec.Reason, &clearedInt, &checkpointRaw,
			&rec.TaskVersion, &rec.CreatedBy, &rec.CreatedAt,
		); err != nil {
			return nil, err
		}
		rec.ControlLeaseCleared = clearedInt != 0
		if err := json.Unmarshal([]byte(checkpointRaw), &rec.Checkpoint); err != nil {
			return nil, err
		}
		rec.Checkpoint.ContextText = ""
		rec.Checkpoint.FileSnapshot = nil
		rec.Checkpoint.AgentClaimInObjective = false
		out = append(out, rec)
	}
	return out, rows.Err()
}

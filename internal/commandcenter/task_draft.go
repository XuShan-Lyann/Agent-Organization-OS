// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"math"
)

type preparedTaskSpecification struct {
	input        NewTask
	gates        []DependencyGate
	depIDs       []string
	verifierJSON string
}

// ValidTaskID shares the task creation rule with first-party client hosts.
func ValidTaskID(id string) bool { return validID(id) }

func prepareTaskSpecification(in NewTask) (preparedTaskSpecification, error) {
	if !ValidTaskID(in.ID) || !validText(in.Title, 300) || !validText(in.Objective, 4000) || !validText(in.Acceptance, 4000) || in.Budget <= 0 || in.MaxAttempts < 0 || in.MaxAttempts > MaxTaskAttempts || in.MaxRounds < 0 || in.MaxRounds > MaxTaskMessageRounds {
		return preparedTaskSpecification{}, ErrInvalid
	}
	gates, depIDs, err := normalizeTaskDependencies(in.ID, in.Dependencies, in.DependencyGates)
	if err != nil {
		return preparedTaskSpecification{}, err
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 1
	}
	if in.MaxRounds == 0 {
		in.MaxRounds = DefaultTaskMessageRounds
	}
	var verifierJSON string
	if in.Verifier != nil {
		normalized, encoded, err := normalizeVerifierSpec(*in.Verifier)
		if err != nil {
			return preparedTaskSpecification{}, err
		}
		in.Verifier, verifierJSON = &normalized, encoded
	}
	return preparedTaskSpecification{input: in, gates: gates, depIDs: depIDs, verifierJSON: verifierJSON}, nil
}

func validateTaskVerifierInTx(ctx context.Context, tx *sql.Tx, p Principal, project string, verifier *VerifierSpec) error {
	if verifier == nil || verifier.AdapterCheck == nil {
		return nil
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	return validateVerifierAdapter(ctx, tx, p, workspace, verifier.AdapterCheck)
}

// Drafts can record existing prerequisite identities without acquiring a
// scheduling or budget grant. Publication recomputes every gate from current
// platform state and rejects a permanently unsatisfiable branch.
func taskAdmissionState(ctx context.Context, tx *sql.Tx, p Principal, project string, gates []DependencyGate, draft bool) (State, error) {
	state := Ready
	if draft {
		state = Draft
	}
	for _, gate := range gates {
		prerequisite, err := readTask(ctx, tx, p, project, gate.DependsOn)
		if err != nil {
			return "", err
		}
		if !validTaskState(prerequisite.State) {
			return "", ErrConflict
		}
		if draft {
			continue
		}
		if dependencyConditionUnsatisfiable(gate.Condition, prerequisite.State) {
			return "", ErrConflict
		}
		if !dependencyConditionSatisfied(gate.Condition, prerequisite.State) {
			state = Blocked
		}
	}
	return state, nil
}

func ensureUnallocatedDraft(ctx context.Context, tx *sql.Tx, p Principal, task Task) error {
	if task.State != Draft || task.Usage != 0 || task.AttemptNo != 0 || task.ArtifactVersion != 0 || task.ArtifactHash != "" || task.Claimant != "" || task.LeaseID != "" || task.ControlOwner != "" || task.ControlLeaseID != "" || task.QuotaDeferred {
		return ErrConflict
	}
	allocated, err := allocationPresent(ctx, tx, p, task)
	if err != nil {
		return err
	}
	if allocated {
		return ErrConflict
	}
	return nil
}

// EditDraftTask replaces only the unpublished specification and dependency
// edges. Every edit is versioned, idempotent, human-authorized and checked for
// cycles before any replacement is written.
func (s *Store) EditDraftTask(ctx context.Context, p Principal, key, project, id string, in DraftTaskUpdate) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(project) || !validID(id) || in.Version <= 0 || (in.ID != "" && in.ID != id) {
		return Task{}, ErrInvalid
	}
	in.NewTask.ID, in.NewTask.Draft = id, true
	prepared, err := prepareTaskSpecification(in.NewTask)
	if err != nil {
		return Task{}, err
	}
	in.NewTask = prepared.input
	return mutate(ctx, s, p, key, "task.draft.update", struct {
		Project string
		Input   DraftTaskUpdate
	}{project, in}, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		if err := requireProjectActive(ctx, tx, p, project); err != nil {
			return err
		}
		return s.evaluateTaskCreatePolicyTx(ctx, tx, p, project, in.Budget, true)
	}, func(tx *sql.Tx) (Task, error) {
		task, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		if task.Version != in.Version || task.Version == math.MaxInt64 {
			return Task{}, ErrConflict
		}
		if err := ensureUnallocatedDraft(ctx, tx, p, task); err != nil {
			return Task{}, err
		}
		if _, err := taskAdmissionState(ctx, tx, p, project, prepared.gates, true); err != nil {
			return Task{}, err
		}
		cyclic, err := dependencyCycleAfter(ctx, tx, p, project, id, prepared.depIDs, true)
		if err != nil {
			return Task{}, err
		}
		if cyclic {
			return Task{}, ErrInvalid
		}
		if err := validateTaskVerifierInTx(ctx, tx, p, project, in.Verifier); err != nil {
			return Task{}, err
		}
		messages, err := countActiveTaskMessagesInTx(ctx, tx, p.TenantID, project, id)
		if err != nil {
			return Task{}, err
		}
		if messages > int64(in.MaxRounds) {
			return Task{}, ErrConflict
		}
		res, err := tx.ExecContext(ctx, `UPDATE cc_task SET title=?,objective=?,acceptance=?,budget=?,max_attempts=?,max_rounds=?,idempotent=?,version=version+1 WHERE tenant_id=? AND project_id=? AND id=? AND state=? AND version=?`, in.Title, in.Objective, in.Acceptance, in.Budget, in.MaxAttempts, in.MaxRounds, boolInt(in.Idempotent), p.TenantID, project, id, Draft, in.Version)
		if err != nil {
			return Task{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return Task{}, ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cc_dependency WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, project, id); err != nil {
			return Task{}, err
		}
		for _, gate := range prepared.gates {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_dependency(tenant_id,project_id,task_id,depends_on,condition) VALUES(?,?,?,?,?)`, p.TenantID, project, id, gate.DependsOn, gate.Condition); err != nil {
				return Task{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cc_task_verifier WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, project, id); err != nil {
			return Task{}, err
		}
		if in.Verifier != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_task_verifier(tenant_id,project_id,task_id,spec_json,created_at) VALUES(?,?,?,?,?)`, p.TenantID, project, id, prepared.verifierJSON, s.now().Unix()); err != nil {
				return Task{}, err
			}
		}
		updated, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		updated.Verifier = in.Verifier
		return updated, s.event(ctx, tx, p, project, id, "task.draft_updated", Draft, updated.Version)
	})
}

func draftGates(ctx context.Context, tx *sql.Tx, p Principal, project, id string) ([]DependencyGate, error) {
	rows, err := tx.QueryContext(ctx, `SELECT depends_on,condition FROM cc_dependency WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY depends_on`, p.TenantID, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var gates []DependencyGate
	for rows.Next() {
		var gate DependencyGate
		if err := rows.Scan(&gate.DependsOn, &gate.Condition); err != nil {
			return nil, err
		}
		gates = append(gates, gate)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	clean, _, err := normalizeTaskDependencies(id, nil, gates)
	return clean, err
}

// PublishDraftTask is the only draft-to-admitted transition. It reserves the
// workspace budget, validates the current DAG and verifier, and advances the
// version and task event in the same transaction. No adapter is called.
func (s *Store) PublishDraftTask(ctx context.Context, p Principal, key, project, id string, in Versioned) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	return s.transition(ctx, p, key, project, id, "task.published", in.Version, in, func(tx *sql.Tx, task *Task) error {
		if err := ensureUnallocatedDraft(ctx, tx, p, *task); err != nil {
			return err
		}
		gates, err := draftGates(ctx, tx, p, project, id)
		if err != nil {
			return err
		}
		state, err := taskAdmissionState(ctx, tx, p, project, gates, false)
		if err != nil {
			return err
		}
		cyclic, err := dependencyCycle(ctx, tx, p, project, id, nil)
		if err != nil {
			return err
		}
		if cyclic {
			return ErrInvalid
		}
		verifier, err := readTaskVerifier(ctx, tx, p, project, id)
		if err != nil {
			return err
		}
		if err := validateTaskVerifierInTx(ctx, tx, p, project, verifier); err != nil {
			return err
		}
		if err := s.evaluateTaskCreatePolicyTx(ctx, tx, p, project, task.Budget, true); err != nil {
			return err
		}
		if err := s.reserveNewTask(ctx, tx, p, *task); err != nil {
			return err
		}
		task.State, task.Verifier = state, verifier
		return nil
	})
}

func (s *Store) evaluateTaskCreatePolicyTx(ctx context.Context, tx *sql.Tx, p Principal, project string, budget int64, skipRate bool) error {
	ws, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	return evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, ws, PolicyActionTaskCreate, PolicyEvalContext{
		BudgetCents: budget,
		SkipRate:    skipRate,
	})
}

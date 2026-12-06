// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
)

// UpdateTaskDependenciesInput replaces the dependency gates of a non-terminal,
// unallocated/unclaimed runtime task (blocked or ready) after pre-write DAG
// cycle detection and gate satisfiability evaluation.
type UpdateTaskDependenciesInput struct {
	Version         int64            `json:"version"`
	Dependencies    []string         `json:"dependencies,omitempty"`
	DependencyGates []DependencyGate `json:"dependency_gates,omitempty"`
}

// UpdateTaskDependencies dynamically replaces a ready or blocked task's
// dependency edges at runtime, enforcing human authorization, optimistic
// version checks, pre-write full-graph DAG cycle detection, and deterministic
// blocked/ready state recomputation.
func (s *Store) UpdateTaskDependencies(ctx context.Context, p Principal, key, project, id string, in UpdateTaskDependenciesInput) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(project) || !validID(id) || in.Version <= 0 {
		return Task{}, ErrInvalid
	}
	gates, depIDs, err := normalizeTaskDependencies(id, in.Dependencies, in.DependencyGates)
	if err != nil {
		return Task{}, err
	}
	in.Dependencies = depIDs
	in.DependencyGates = gates

	return mutate(ctx, s, p, key, "task.dependencies.update", struct {
		Project string
		TaskID  string
		Input   UpdateTaskDependenciesInput
	}{project, id, in}, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		return requireProjectActive(ctx, tx, p, project)
	}, func(tx *sql.Tx) (Task, error) {
		task, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		if task.Version != in.Version {
			return Task{}, ErrConflict
		}
		if sessionControlHeld(task) {
			return Task{}, ErrDenied
		}
		if task.State != Ready && task.State != Blocked {
			return Task{}, ErrConflict
		}
		// A ready task may already have a designated next claimant (for
		// example, after a human reassignment). Its dependency graph must
		// not change underneath that explicit allocation either.
		if task.AssignedClaimant != "" || task.Claimant != "" || task.LeaseID != "" {
			return Task{}, ErrConflict
		}
		cyclic, err := dependencyCycleAfter(ctx, tx, p, project, id, depIDs, true)
		if err != nil {
			return Task{}, err
		}
		if cyclic {
			return Task{}, ErrInvalid
		}
		newState, err := taskAdmissionState(ctx, tx, p, project, gates, false)
		if err != nil {
			return Task{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cc_dependency WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, project, id); err != nil {
			return Task{}, err
		}
		for _, gate := range gates {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO cc_dependency(tenant_id,project_id,task_id,depends_on,condition) VALUES(?,?,?,?,?)`,
				p.TenantID, project, id, gate.DependsOn, string(gate.Condition),
			); err != nil {
				return Task{}, err
			}
		}
		res, err := tx.ExecContext(
			ctx,
			`UPDATE cc_task SET state=?, version=version+1 WHERE tenant_id=? AND project_id=? AND id=? AND version=?`,
			newState, p.TenantID, project, id, in.Version,
		)
		if err != nil {
			return Task{}, err
		}
		if rows, _ := res.RowsAffected(); rows != 1 {
			return Task{}, ErrConflict
		}
		updated, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		return updated, s.event(ctx, tx, p, project, id, "task.dependencies_updated", newState, updated.Version)
	})
}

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
	"fmt"
	"strings"
	"time"
)

func validDependencyCondition(c DependencyCondition) bool {
	switch c {
	case DependencyOnCompleted, DependencyOnFailedTerminal, DependencyOnCancelled, DependencyOnAnyTerminal:
		return true
	default:
		return false
	}
}

func isTerminalTaskState(state State) bool {
	switch state {
	case Completed, FailedTerminal, Cancelled:
		return true
	default:
		return false
	}
}

func dependencyConditionSatisfied(cond DependencyCondition, prereq State) bool {
	switch cond {
	case DependencyOnCompleted:
		return prereq == Completed
	case DependencyOnFailedTerminal:
		return prereq == FailedTerminal
	case DependencyOnCancelled:
		return prereq == Cancelled
	case DependencyOnAnyTerminal:
		return isTerminalTaskState(prereq)
	default:
		return false
	}
}

func dependencyConditionUnsatisfiable(cond DependencyCondition, prereq State) bool {
	if !isTerminalTaskState(prereq) {
		return false
	}
	return !dependencyConditionSatisfied(cond, prereq)
}

func normalizeTaskDependencies(taskID string, dependencies []string, gates []DependencyGate) ([]DependencyGate, []string, error) {
	total := len(dependencies) + len(gates)
	if total > 100 {
		return nil, nil, ErrInvalid
	}
	seen := make(map[string]bool, total)
	normalized := make([]DependencyGate, 0, total)
	depIDs := make([]string, 0, total)
	for _, dep := range dependencies {
		if !validID(dep) || dep == taskID || seen[dep] {
			return nil, nil, ErrInvalid
		}
		seen[dep] = true
		normalized = append(normalized, DependencyGate{DependsOn: dep, Condition: DependencyOnCompleted})
		depIDs = append(depIDs, dep)
	}
	for _, gate := range gates {
		if !validID(gate.DependsOn) || gate.DependsOn == taskID || !validDependencyCondition(gate.Condition) || seen[gate.DependsOn] {
			return nil, nil, ErrInvalid
		}
		seen[gate.DependsOn] = true
		normalized = append(normalized, gate)
		depIDs = append(depIDs, gate.DependsOn)
	}
	return normalized, depIDs, nil
}

func (s *Store) applyDependencyGateEvaluation(ctx context.Context, tx *sql.Tx, derivedActor Principal, project, candID, reasonPrefix string, checkAlloc bool) (transitioned bool, cancelled bool, err error) {
	unsatisfiable, allSatisfied, unsatisfiableDetail, err := evaluateTaskGates(ctx, tx, derivedActor, project, candID)
	if err != nil {
		return false, false, err
	}
	if !unsatisfiable && !allSatisfied {
		return false, false, nil
	}
	t, err := readTask(ctx, tx, derivedActor, project, candID)
	if err != nil {
		return false, false, err
	}
	if t.State != Blocked {
		return false, false, nil
	}
	if unsatisfiable {
		release := true
		if checkAlloc {
			hasAllocTable, err := tableExists(tx, "cc_task_allocation")
			if err != nil {
				return false, false, err
			}
			hasBudgetTable, err := tableExists(tx, "cc_workspace_budget")
			if err != nil {
				return false, false, err
			}
			hasBudgetEventTable, err := tableExists(tx, "cc_budget_event")
			if err != nil {
				return false, false, err
			}
			if !hasAllocTable || !hasBudgetTable || !hasBudgetEventTable {
				release = false
			} else {
				present, err := allocationPresent(ctx, tx, derivedActor, t)
				if err != nil {
					return false, false, err
				}
				release = present
			}
		}
		if release {
			if err := s.releaseTaskBudget(ctx, tx, derivedActor, t); err != nil {
				return false, false, err
			}
		}
		t.State, t.Version = Cancelled, t.Version+1
		if reasonPrefix != "" {
			t.FailureReason = reasonPrefix + ": " + unsatisfiableDetail
		} else {
			t.FailureReason = unsatisfiableDetail
		}
		if err := storeTask(ctx, tx, derivedActor, t, t.Version-1); err != nil {
			return false, false, err
		}
		if err := s.event(ctx, tx, derivedActor, project, candID, "task.cancelled", t.State, t.Version); err != nil {
			return false, false, err
		}
		return true, true, nil
	}
	t.State, t.Version = Ready, t.Version+1
	if err := storeTask(ctx, tx, derivedActor, t, t.Version-1); err != nil {
		return false, false, err
	}
	if err := s.event(ctx, tx, derivedActor, project, candID, "task.ready", t.State, t.Version); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// resolveDependents evaluates blocked downstream tasks whenever a task enters a
// terminal state (completed, failed_terminal, or cancelled). Tasks whose
// dependency gates are all satisfied transition to ready; tasks with any
// permanently unsatisfiable gate are automatically cancelled and release their
// remaining reserved budget, propagating further downstream in the same
// transaction.
func (s *Store) resolveDependents(ctx context.Context, tx *sql.Tx, p Principal, project, changedID string) error {
	derivedActor := platformPrincipal(p.TenantID)
	queue := []string{changedID}
	processed := make(map[string]bool)
	for len(queue) > 0 {
		prereqID := queue[0]
		queue = queue[1:]

		rows, err := tx.QueryContext(ctx, `SELECT t.id FROM cc_task t JOIN cc_dependency d ON d.tenant_id=t.tenant_id AND d.project_id=t.project_id AND d.task_id=t.id WHERE t.tenant_id=? AND t.project_id=? AND t.state=? AND d.depends_on=? ORDER BY t.id`, p.TenantID, project, Blocked, prereqID)
		if err != nil {
			return err
		}
		var candidates []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			candidates = append(candidates, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}

		for _, candID := range candidates {
			if processed[candID] {
				continue
			}
			transitioned, cancelled, err := s.applyDependencyGateEvaluation(ctx, tx, derivedActor, project, candID, "", false)
			if err != nil {
				return err
			}
			if !transitioned {
				continue
			}
			processed[candID] = true
			if cancelled {
				queue = append(queue, candID)
			}
		}
	}
	return nil
}

// reconcileBlockedTasksInTx re-evaluates historical blocked tasks in active or
// paused projects so upgrades past v26 release dead-branch reservations and
// unlock satisfied gates without mutating archived or cancelled projects.
func reconcileBlockedTasksInTx(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []string{"cc_task", "cc_dependency", "cc_project", "cc_event"} {
		ok, err := tableExists(tx, table)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
	}
	hasProjState, err := tableHasColumn(tx, "cc_project", "state")
	if err != nil {
		return err
	}
	if !hasProjState {
		return nil
	}
	hasWorkspaceTable, err := tableExists(tx, "cc_project_workspace")
	if err != nil {
		return err
	}
	hasWorkspaceState := false
	if hasWorkspaceTable {
		hasW, err := tableExists(tx, "cc_workspace")
		if err != nil {
			return err
		}
		if hasW {
			hasWorkspaceState, err = tableHasColumn(tx, "cc_workspace", "state")
			if err != nil {
				return err
			}
		}
	}
	query := `SELECT t.tenant_id, t.project_id, t.id FROM cc_task t
		JOIN cc_project pr ON pr.tenant_id=t.tenant_id AND pr.id=t.project_id`
	args := []any{Blocked, LifecycleActive, LifecyclePaused}
	if hasWorkspaceState {
		query += ` JOIN cc_project_workspace pw ON pw.tenant_id=t.tenant_id AND pw.project_id=t.project_id
			JOIN cc_workspace w ON w.tenant_id=pw.tenant_id AND w.id=pw.workspace_id
			WHERE t.state=? AND pr.state IN (?,?) AND w.state IN (?,?)`
		args = append(args, LifecycleActive, LifecyclePaused)
	} else {
		query += ` WHERE t.state=? AND pr.state IN (?,?)`
	}
	query += ` ORDER BY t.tenant_id, t.project_id, t.id`
	s := &Store{now: time.Now}
	for {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		type target struct{ tenant, project, id string }
		var targets []target
		for rows.Next() {
			var item target
			if err := rows.Scan(&item.tenant, &item.project, &item.id); err != nil {
				rows.Close()
				return err
			}
			targets = append(targets, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		changed := false
		for _, item := range targets {
			transitioned, _, err := s.applyDependencyGateEvaluation(ctx, tx, platformPrincipal(item.tenant), item.project, item.id, "migration reconciliation", true)
			if err != nil {
				return err
			}
			if transitioned {
				changed = true
			}
		}
		if !changed {
			return nil
		}
	}
}

func evaluateTaskGates(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) (unsatisfiable bool, allSatisfied bool, unsatisfiableDetail string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.depends_on, d.condition, prereq.state FROM cc_dependency d JOIN cc_task prereq ON prereq.tenant_id=d.tenant_id AND prereq.project_id=d.project_id AND prereq.id=d.depends_on WHERE d.tenant_id=? AND d.project_id=? AND d.task_id=? ORDER BY d.depends_on`, p.TenantID, project, taskID)
	if err != nil {
		return false, false, "", err
	}
	defer rows.Close()
	allSatisfied = true
	edgeCount := 0
	var failures []string
	for rows.Next() {
		var depID string
		var cond DependencyCondition
		var prereqState State
		if err := rows.Scan(&depID, &cond, &prereqState); err != nil {
			return false, false, "", err
		}
		edgeCount++
		if dependencyConditionUnsatisfiable(cond, prereqState) {
			unsatisfiable = true
			failures = append(failures, fmt.Sprintf("%s is %s (requires %s)", depID, prereqState, cond))
		}
		if !dependencyConditionSatisfied(cond, prereqState) {
			allSatisfied = false
		}
	}
	if err := rows.Err(); err != nil {
		return false, false, "", err
	}
	if edgeCount == 0 {
		return false, false, "", nil
	}
	if unsatisfiable {
		unsatisfiableDetail = "dependency gate unsatisfiable: " + strings.Join(failures, "; ")
	}
	return unsatisfiable, allSatisfied, unsatisfiableDetail, nil
}

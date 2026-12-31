// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"math"
)

// Preserve the public budget_exhausted response while distinguishing the two
// limits for callers of the store.
type taskBudgetError struct{}

func (taskBudgetError) Error() string { return "task budget exhausted" }
func (taskBudgetError) Unwrap() error { return ErrQuota }

var ErrTaskBudgetExhausted error = taskBudgetError{}

func (t Task) budgetExhausted() bool { return t.Usage >= t.Budget }

type TaskBudgetIncrease struct {
	Version int64 `json:"version"`
	Delta   int64 `json:"delta"`
}

// IncreaseTaskBudget reserves the increment in the same transaction as the
// task version, ledger, event and receipt. It never advances the task state.
func (s *Store) IncreaseTaskBudget(ctx context.Context, p Principal, key, project, id string, in TaskBudgetIncrease) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(project) || !ValidTaskID(id) || in.Version <= 0 || in.Delta <= 0 {
		return Task{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "task.budget_increased", struct {
		Project, ID string
		Input       TaskBudgetIncrease
	}{project, id, in}, func(tx *sql.Tx) error {
		if err := requireOwner(ctx, tx, p); err != nil {
			return err
		}
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		return requireProjectActive(ctx, tx, p, project)
	}, func(tx *sql.Tx) (Task, error) {
		t, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		if t.Version != in.Version || t.Version == math.MaxInt64 {
			return Task{}, ErrConflict
		}
		switch t.State {
		case Ready, Blocked, Claimed, Running, FailedRetryable, AwaitingReview, Rejected, Handoff:
		default:
			return Task{}, ErrConflict
		}
		if sessionControlHeld(t) && t.ControlOwner != p.ActorID {
			return Task{}, ErrDenied
		}
		if in.Delta > math.MaxInt64-t.Budget {
			return Task{}, ErrInvalid
		}
		total := t.Budget + in.Delta
		if err := s.evaluateTaskCreatePolicyTx(ctx, tx, p, project, total, false); err != nil {
			return Task{}, err
		}
		a, err := readAllocation(ctx, tx, p, t)
		if err != nil {
			return Task{}, err
		}
		// Submission settles the previous allocation. A later revision reserves
		// only its uncovered part, which must also fit at the time of this change.
		if uncovered := t.Budget - t.Usage - a.Reserved; uncovered != 0 {
			if t.State != Rejected && t.State != AwaitingReview {
				return Task{}, ErrConflict
			}
			b, err := readBudget(ctx, tx, p.TenantID, a.Workspace)
			if err != nil {
				return Task{}, err
			}
			if in.Delta > b.Available-uncovered {
				return Task{}, ErrQuota
			}
		}
		if err := s.changeBudget(ctx, tx, p, a.Workspace, project, id, "task_budget_increased", in.Delta, 0); err != nil {
			return Task{}, err
		}
		if err := updateAllocation(ctx, tx, p, t, a, a.Reserved+in.Delta, a.Spent); err != nil {
			return Task{}, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE cc_task SET budget=?,version=version+1 WHERE tenant_id=? AND project_id=? AND id=? AND version=?`, total, p.TenantID, project, id, in.Version)
		if err != nil {
			return Task{}, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return Task{}, err
		}
		if n != 1 {
			return Task{}, ErrConflict
		}
		t.Budget, t.Version = total, t.Version+1
		t.Verifier, err = readTaskVerifier(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		return maskHumanTask(p, t), s.event(ctx, tx, p, project, id, "task.budget_increased", t.State, t.Version)
	})
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// AutoRecoveryReport summarizes deterministic platform state-machine recovery
// actions applied in one reconciliation pass.
type AutoRecoveryReport struct {
	CooldownCleared int `json:"cooldown_cleared"`
	RetriedTasks    int `json:"retried_tasks"`
}

// ReconcileAutoRecoveryOnce executes one bounded, invariant-safe recovery pass
// under platform:state-machine authority. It only:
//  1. Clears elapsed quota cooldowns (ready + quota_deferred + deferred_until <= now),
//     preserving the single-use quota_deferred exemption until Claim.
//  2. Re-queues explicitly idempotent failed_retryable tasks within max_attempts.
//
// It never touches tasks under human session_control_lease (control_owner != ”),
// paused/archived/cancelled workspaces or projects, tasks with active executions,
// or expired claim leases (which remain explicit human recovery per RecoverExpired).
func (s *Store) ReconcileAutoRecoveryOnce(ctx context.Context) (AutoRecoveryReport, error) {
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	var locks localTerminationLocks
	defer locks.close()
	var report AutoRecoveryReport
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()

	next, err := s.recoverLocalPage(ctx, tx, &locks)
	if err != nil {
		return report, err
	}
	if cleared, err := s.clearElapsedQuotaCooldownsTx(ctx, tx, now); err != nil {
		return report, err
	} else {
		report.CooldownCleared = cleared
	}
	if retried, err := s.retryEligibleTasksTx(ctx, tx); err != nil {
		return AutoRecoveryReport{}, err
	} else {
		report.RetriedTasks = retried
	}
	if err := tx.Commit(); err != nil {
		return AutoRecoveryReport{}, err
	}
	locks.committed = true
	s.recoveryAfter = next
	return report, nil
}

const recoveryPageSize = 100

type autoRecoveryCandidate struct {
	tenantID, workspaceID, projectID, taskID string
}

// A missing lifetime file can keep a task fenced indefinitely. Seek past the
// last examined key, even if none of the page's executions could be confirmed.
// The cursor only schedules probes. Eligibility always comes from this transaction.
func (s *Store) recoverLocalPage(ctx context.Context, tx *sql.Tx, locks *localTerminationLocks) (autoRecoveryCandidate, error) {
	var start autoRecoveryCandidate
	if s.lifetimeDir == "" {
		return start, nil
	}
	page := func(after autoRecoveryCandidate) ([]autoRecoveryCandidate, error) {
		return queryAutoRecoveryCandidatesTx(ctx, tx,
			`t.state=? AND t.idempotent=1 AND t.attempt_no < t.max_attempts
			  AND (t.tenant_id,t.project_id,t.id) > (?,?,?)
			  AND EXISTS (SELECT 1 FROM cc_execution e WHERE e.tenant_id=t.tenant_id
			    AND e.project_id=t.project_id AND e.task_id=t.id AND e.state<>? AND e.termination_confirmed=0)`,
			FailedRetryable, after.tenantID, after.projectID, after.taskID, ExecutionRunning)
	}
	candidates, err := page(s.recoveryAfter)
	if err == nil && len(candidates) == 0 && s.recoveryAfter != start {
		candidates, err = page(start)
	}
	if err != nil {
		return start, err
	}
	for _, c := range candidates {
		if err := s.stageLocalTerminations(ctx, tx, locks, c.tenantID, c.projectID, c.taskID); err != nil {
			return start, err
		}
	}
	if len(candidates) == recoveryPageSize {
		return candidates[len(candidates)-1], nil
	}
	return start, nil
}

func queryAutoRecoveryCandidatesTx(ctx context.Context, tx *sql.Tx, whereClause string, args ...any) ([]autoRecoveryCandidate, error) {
	query := `
		SELECT t.tenant_id, pw.workspace_id, t.project_id, t.id
		FROM cc_task t
		JOIN cc_project p ON p.tenant_id=t.tenant_id AND p.id=t.project_id
		JOIN cc_project_workspace pw ON pw.tenant_id=t.tenant_id AND pw.project_id=t.project_id
		JOIN cc_workspace w ON w.tenant_id=pw.tenant_id AND w.id=pw.workspace_id
		WHERE ` + whereClause + `
		  AND t.control_owner='' AND p.state='active' AND w.state='active'
		ORDER BY t.tenant_id ASC, t.project_id ASC, t.id ASC
		LIMIT ?`
	rows, err := tx.QueryContext(ctx, query, append(args, recoveryPageSize)...)
	if err != nil {
		return nil, err
	}
	var candidates []autoRecoveryCandidate
	for rows.Next() {
		var c autoRecoveryCandidate
		if err := rows.Scan(&c.tenantID, &c.workspaceID, &c.projectID, &c.taskID); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return candidates, nil
}

func (s *Store) clearElapsedQuotaCooldownsTx(ctx context.Context, tx *sql.Tx, now int64) (int, error) {
	candidates, err := queryAutoRecoveryCandidatesTx(
		ctx,
		tx,
		`t.state=? AND t.quota_deferred=1 AND t.deferred_until>0 AND t.deferred_until<=?`,
		Ready,
		now,
	)
	if err != nil {
		return 0, err
	}

	cleared := 0
	for _, c := range candidates {
		actor := platformPrincipal(c.tenantID)
		t, err := readTask(ctx, tx, actor, c.projectID, c.taskID)
		if err != nil {
			return cleared, err
		}
		if t.State != Ready || !t.QuotaDeferred || t.DeferredUntil <= 0 || t.DeferredUntil > now || sessionControlHeld(t) {
			continue
		}
		prevVersion := t.Version
		t.Version++
		t.DeferredUntil = 0
		if err := storeTask(ctx, tx, actor, t, prevVersion); err != nil {
			return cleared, err
		}
		if err := s.event(ctx, tx, actor, c.projectID, c.taskID, "task.cooldown_elapsed", t.State, t.Version); err != nil {
			return cleared, err
		}
		if err := s.governanceEvent(ctx, tx, actor, c.workspaceID, c.taskID, "task.cooldown_elapsed", fmt.Sprintf("attempt_no=%d", t.AttemptNo)); err != nil {
			return cleared, err
		}
		cleared++
	}
	return cleared, nil
}

func (s *Store) retryEligibleTasksTx(ctx context.Context, tx *sql.Tx) (int, error) {
	candidates, err := queryAutoRecoveryCandidatesTx(
		ctx,
		tx,
		`t.state=? AND t.idempotent=1 AND t.attempt_no < t.max_attempts AND t.usage < t.budget
		  AND NOT EXISTS (SELECT 1 FROM cc_execution e WHERE e.tenant_id=t.tenant_id
		    AND e.project_id=t.project_id AND e.task_id=t.id AND e.termination_confirmed=0)`,
		FailedRetryable,
	)
	if err != nil {
		return 0, err
	}

	retried := 0
	for _, c := range candidates {
		actor := platformPrincipal(c.tenantID)
		t, err := readTask(ctx, tx, actor, c.projectID, c.taskID)
		if err != nil {
			return retried, err
		}
		if t.State != FailedRetryable || !t.Idempotent || t.AttemptNo >= t.MaxAttempts || t.budgetExhausted() || sessionControlHeld(t) {
			continue
		}
		if err := s.requireTaskExecutionIdle(ctx, tx, actor, c.projectID, c.taskID); errors.Is(err, ErrBusy) {
			continue
		} else if err != nil {
			return retried, err
		}
		failureReason := redactExecutionOutput(t.FailureReason)
		prevVersion := t.Version
		t.Version++
		t.State = Ready
		t.Claimant, t.LeaseID, t.LeaseExpires, t.FailureReason = "", "", 0, ""
		if err := storeTask(ctx, tx, actor, t, prevVersion); err != nil {
			return retried, err
		}
		if err := s.event(ctx, tx, actor, c.projectID, c.taskID, "task.auto_retried", t.State, t.Version); err != nil {
			return retried, err
		}
		detail := fmt.Sprintf("project=%s attempt_no=%d max_attempts=%d failure_reason=%q", c.projectID, t.AttemptNo, t.MaxAttempts, failureReason)
		if err := s.governanceEvent(ctx, tx, actor, c.workspaceID, c.taskID, "task.auto_retried", detail); err != nil {
			return retried, err
		}
		retried++
	}
	return retried, nil
}

// StartAutoRecovery launches a background ticker that periodically invokes
// ReconcileAutoRecoveryOnce until ctx is canceled or the returned stop func
// is called. Callers must invoke stop (or cancel ctx) before closing Store.
func (s *Store) StartAutoRecovery(ctx context.Context, interval time.Duration) func() {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				_, _ = s.ReconcileAutoRecoveryOnce(runCtx)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}

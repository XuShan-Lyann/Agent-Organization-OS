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
)

// FailTask records an execution failure reported by the lease-owning mock
// harness. The platform state machine decides the destination state: only tasks
// declared idempotent at creation with attempt_no < max_attempts may move to
// failed_retryable (retaining remaining reserved budget); all other failures
// enter failed_terminal and release remaining reserved budget.
func (s *Store) FailTask(ctx context.Context, p Principal, key, project, id string, in FailureReport) (Task, error) {
	if err := authorize(p, Mock); err != nil {
		return Task{}, err
	}
	if !validText(in.Reason, 1000) || in.Usage < 0 {
		return Task{}, ErrInvalid
	}
	if in.ErrorClass == "quota_exhausted" || in.ErrorClass == "rate_limit" || in.ErrorClass == "auth_required" {
		return Task{}, ErrInvalid
	}
	reason := redactExecutionOutput(in.Reason)
	var executionIDs []string
	task, err := s.transition(ctx, p, key, project, id, "", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if err := s.checkLease(p, t, in.LeaseID); err != nil {
			return err
		}
		if t.State != Claimed && t.State != Running {
			return ErrConflict
		}
		if in.Usage > t.Budget-t.Usage {
			return ErrDenied
		}
		if in.Usage > 0 {
			if err := s.consumeReservedBudget(ctx, tx, p, *t, in.Usage); err != nil {
				return err
			}
			t.Usage += in.Usage
		}
		ids, err := s.cancelTaskExecutions(ctx, tx, p, *t, "failed: "+reason)
		if err != nil {
			return err
		}
		executionIDs = append(executionIDs, ids...)
		t.Claimant, t.LeaseID, t.LeaseExpires = "", "", 0
		t.FailureReason = reason

		eventKind := "task.failed_terminal"
		if in.Retryable && t.Idempotent && t.AttemptNo < t.MaxAttempts {
			t.State = FailedRetryable
			eventKind = "task.failed_retryable"
		} else {
			t.State = FailedTerminal
			if err := s.releaseTaskBudget(ctx, tx, p, *t); err != nil {
				return err
			}
		}
		return s.event(ctx, tx, p, project, id, eventKind, t.State, t.Version+1)
	})
	if err != nil {
		return Task{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return task, nil
}

// RetryTask returns a failed_retryable idempotent task to ready without
// re-reserving or double-charging budget. The subsequent Claim increments
// attempt_no while keeping the task's deterministic trace_id.
func (s *Store) RetryTask(ctx context.Context, p Principal, key, project, id string, in Versioned) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.retried", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != FailedRetryable || !t.Idempotent || t.AttemptNo >= t.MaxAttempts {
			return ErrConflict
		}
		if t.budgetExhausted() {
			return ErrTaskBudgetExhausted
		}
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		t.State = Ready
		t.Claimant, t.LeaseID, t.LeaseExpires, t.FailureReason = "", "", 0, ""
		return nil
	})
}

// ReassignTask clears an active or retryable task lease (stopping any running
// execution), assigns TargetActor as the required next claimant, and returns
// the task to ready without bypassing handoff or pending cancellation.
func (s *Store) ReassignTask(ctx context.Context, p Principal, key, project, id string, in ReassignRequest) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(in.TargetActor) || !validText(in.Reason, 1000) {
		return Task{}, ErrInvalid
	}
	var executionIDs []string
	task, err := s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.reassigned", in.Version, in, func(tx *sql.Tx, t *Task) error {
		switch t.State {
		case Ready, Claimed, Running, FailedRetryable:
		default:
			return ErrConflict
		}
		if t.State == FailedRetryable && (!t.Idempotent || t.AttemptNo >= t.MaxAttempts) {
			return ErrConflict
		}
		if t.budgetExhausted() {
			return ErrTaskBudgetExhausted
		}
		unconfirmed, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND state<>? AND termination_confirmed=0)`, p.TenantID, project, id, ExecutionRunning)
		if err != nil {
			return err
		}
		if unconfirmed {
			return ErrBusy
		}
		targetPrincipal := Principal{TenantID: p.TenantID, ActorID: in.TargetActor, Kind: Mock}
		if err := mockRegistered(ctx, tx, targetPrincipal, project); err != nil {
			return err
		}
		if err := checkAgentClaimRoleInTx(ctx, tx, p.TenantID, project, in.TargetActor, *t); err != nil {
			return err
		}
		if t.State == Claimed || t.State == Running {
			ids, err := s.cancelTaskExecutions(ctx, tx, p, *t, "reassigned: "+in.Reason)
			if err != nil {
				return err
			}
			executionIDs = append(executionIDs, ids...)
		}
		t.State = Ready
		t.Claimant, t.LeaseID, t.LeaseExpires, t.FailureReason = "", "", 0, ""
		t.DeferredUntil = 0
		t.AssignedClaimant = in.TargetActor
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return task, nil
}

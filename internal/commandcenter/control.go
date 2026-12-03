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

// RequestCancel is the protocol's task.cancel.requested command. It asks for
// controlled termination and does not release budget or clear a lease until
// the harness acknowledges or a human explicitly forces cancellation.
func (s *Store) RequestCancel(ctx context.Context, p Principal, key, project, id string, in Versioned) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	return s.transition(ctx, p, key, project, id, "task.cancel_requested", in.Version, in, func(_ *sql.Tx, t *Task) error {
		if t.State != Claimed && t.State != Running && t.State != Handoff {
			return ErrConflict
		}
		// The lease stays intact so an acknowledgement can be bound to the
		// same execution that received the request.
		t.State = CancelRequested
		return nil
	})
}

// AcknowledgeCancellation accepts cancellation_ack or cancellation_unknown
// from the lease-owning mock harness. An acknowledged cancellation terminates
// any running execution in the same transaction and signals the runner after
// commit; an unknown result never advances the task to a terminal state.
func (s *Store) AcknowledgeCancellation(ctx context.Context, p Principal, key, project, id string, in CancellationAck) (Task, error) {
	if err := authorize(p, Mock); err != nil {
		return Task{}, err
	}
	if in.LeaseID == "" || (!in.Acknowledged && !validText(in.Reason, 1000)) {
		return Task{}, ErrInvalid
	}
	var executionIDs []string
	task, err := s.transition(ctx, p, key, project, id, "", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != CancelRequested {
			return ErrConflict
		}
		if err := checkLeaseIdentity(p, *t, in.LeaseID); err != nil {
			return err
		}
		if in.Acknowledged {
			if err := s.releaseTaskBudget(ctx, tx, p, *t); err != nil {
				return err
			}
			ids, err := s.cancelTaskExecutions(ctx, tx, p, *t, "cancelled by cancellation ack")
			if err != nil {
				return err
			}
			executionIDs = append(executionIDs, ids...)
			t.State = Cancelled
			t.Claimant, t.LeaseID, t.LeaseExpires = "", "", 0
			clearControl(t)
			return s.event(ctx, tx, p, project, id, "task.cancellation_ack", t.State, t.Version+1)
		}
		// cancellation_unknown: no side effects, no state claim. The recorded
		// event is the audit trail for an unresponsive harness.
		return s.event(ctx, tx, p, project, id, "task.cancellation_unknown", t.State, t.Version+1)
	})
	if err != nil {
		return Task{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return task, nil
}

func checkLeaseIdentity(p Principal, t Task, lease string) error {
	if lease == "" || t.Claimant != p.ActorID || t.LeaseID != lease {
		return ErrDenied
	}
	return nil
}

func clearControl(t *Task) {
	t.ControlOwner, t.ControlLeaseID, t.ControlExpires, t.PriorState = "", "", 0, ""
}

// TakeControl creates a human-owned session control lease. While it is held,
// all automatic task transitions are denied even if the harness still owns a
// claim lease. This implements the single-writer rule for human handoff.
func (s *Store) TakeControl(ctx context.Context, p Principal, key, project, id string, in HandoffRequest) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validText(in.Reason, 1000) {
		return Task{}, ErrInvalid
	}
	return s.transition(ctx, p, key, project, id, "task.control_taken", in.Version, in, func(_ *sql.Tx, t *Task) error {
		if (t.State != Claimed && t.State != Running) || sessionControlHeld(*t) {
			return ErrConflict
		}
		lease, err := newID()
		if err != nil {
			return err
		}
		t.ControlOwner, t.ControlLeaseID = p.ActorID, lease
		t.ControlExpires = s.now().Add(maxHandoff).Unix()
		t.PriorState = t.State
		t.State = Handoff
		return nil
	})
}

// ReleaseControl restores automatic control only after the same verified
// human supplies the lease ID and a reason. No background process releases a
// handoff, so an expired deadline cannot silently resume execution.
func (s *Store) ReleaseControl(ctx context.Context, p Principal, key, project, id string, in HandoffRelease) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(in.LeaseID) || !validText(in.Reason, 1000) {
		return Task{}, ErrInvalid
	}
	return s.transition(ctx, p, key, project, id, "task.control_released", in.Version, in, func(_ *sql.Tx, t *Task) error {
		if t.State != Handoff && t.State != CancelRequested {
			return ErrConflict
		}
		if t.ControlOwner != p.ActorID || t.ControlLeaseID != in.LeaseID {
			return ErrDenied
		}
		if t.State == Handoff {
			if t.PriorState != Claimed && t.PriorState != Running {
				return ErrConflict
			}
			t.State = t.PriorState
		}
		// A pending cancellation remains pending after handoff release; only
		// the harness acknowledgement or an explicit human Cancel is terminal.
		clearControl(t)
		return nil
	})
}

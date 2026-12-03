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
	"math"
)

// MessageReadState is the current human's private acknowledgement cursor, not
// proof of delivery or comprehension. It is independent of event subscriptions.
type MessageReadState struct {
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id,omitempty"`
	Cursor         int64  `json:"cursor"`
	Version        int64  `json:"version"`
	UpdatedAt      int64  `json:"updated_at"`
	LatestSequence int64  `json:"latest_sequence"`
	UnreadCount    int64  `json:"unread_count"`
}

type MarkMessagesRead struct {
	TaskID  string `json:"task_id,omitempty"`
	Cursor  int64  `json:"cursor"`
	Version int64  `json:"version"`
}

func checkMessageReadScope(p Principal, project, task string) error {
	if err := authorize(p, Human); err != nil {
		return err
	}
	if !validID(project) || (task != "" && !validID(task)) {
		return ErrInvalid
	}
	return nil
}

func requireMessageReadScope(ctx context.Context, tx *sql.Tx, p Principal, project, task string) error {
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return err
	}
	if task != "" {
		_, err := readTask(ctx, tx, p, project, task)
		return err
	}
	return nil
}

func readMessageState(ctx context.Context, tx *sql.Tx, p Principal, project, task string) (MessageReadState, error) {
	state := MessageReadState{ProjectID: project, TaskID: task}
	err := tx.QueryRowContext(ctx, `SELECT cursor,version,updated_at FROM cc_message_read_state WHERE tenant_id=? AND project_id=? AND actor_id=? AND task_id=?`, p.TenantID, project, p.ActorID, task).Scan(&state.Cursor, &state.Version, &state.UpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MessageReadState{}, err
	}

	where := ` FROM cc_message WHERE tenant_id=? AND project_id=?`
	args := []any{p.TenantID, project}
	if task != "" {
		where += ` AND task_id=?`
		args = append(args, task)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0)`+where, args...).Scan(&state.LatestSequence); err != nil {
		return MessageReadState{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+where+` AND sequence>?`, append(args, state.Cursor)...).Scan(&state.UnreadCount); err != nil {
		return MessageReadState{}, err
	}
	return state, nil
}

// GetMessageReadState is a read-only snapshot scoped to the current human.
func (s *Store) GetMessageReadState(ctx context.Context, p Principal, project, task string) (MessageReadState, error) {
	if err := checkMessageReadScope(p, project, task); err != nil {
		return MessageReadState{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MessageReadState{}, err
	}
	defer tx.Rollback()
	if err := requireMessageReadScope(ctx, tx, p, project, task); err != nil {
		return MessageReadState{}, err
	}
	return readMessageState(ctx, tx, p, project, task)
}

// MarkMessagesRead advances a private cursor to an actual message in the scope.
// A version of zero denotes an uninitialized cursor. Replays return the original
// snapshot after current access is checked; a fresh GET returns current counts.
// This action emits no project event and has no effect on tasks or approvals.
func (s *Store) MarkMessagesRead(ctx context.Context, p Principal, key, project string, in MarkMessagesRead) (MessageReadState, error) {
	if err := checkMessageReadScope(p, project, in.TaskID); err != nil {
		return MessageReadState{}, err
	}
	if in.Cursor <= 0 || in.Version < 0 {
		return MessageReadState{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "message.read", struct {
		Project string
		Input   MarkMessagesRead
	}{project, in}, func(tx *sql.Tx) error {
		return requireMessageReadScope(ctx, tx, p, project, in.TaskID)
	}, func(tx *sql.Tx) (MessageReadState, error) {
		state, err := readMessageState(ctx, tx, p, project, in.TaskID)
		if err != nil {
			return MessageReadState{}, err
		}
		if state.Version != in.Version || in.Cursor < state.Cursor {
			return MessageReadState{}, ErrConflict
		}
		if in.Cursor == state.Cursor {
			return state, nil
		}
		if in.Cursor > state.LatestSequence || state.Version == math.MaxInt64 {
			return MessageReadState{}, ErrInvalid
		}
		query := `SELECT EXISTS(SELECT 1 FROM cc_message WHERE tenant_id=? AND project_id=? AND sequence=?`
		args := []any{p.TenantID, project, in.Cursor}
		if in.TaskID != "" {
			query += ` AND task_id=?`
			args = append(args, in.TaskID)
		}
		ok, err := exists(ctx, tx, query+`)`, args...)
		if err != nil {
			return MessageReadState{}, err
		}
		if !ok {
			return MessageReadState{}, ErrInvalid
		}
		now := s.now().Unix()
		if state.Version == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO cc_message_read_state(tenant_id,project_id,actor_id,task_id,cursor,version,updated_at) VALUES(?,?,?,?,?,1,?)`, p.TenantID, project, p.ActorID, in.TaskID, in.Cursor, now)
		} else {
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE cc_message_read_state SET cursor=?,version=version+1,updated_at=? WHERE tenant_id=? AND project_id=? AND actor_id=? AND task_id=? AND version=?`, in.Cursor, now, p.TenantID, project, p.ActorID, in.TaskID, in.Version)
			if err == nil {
				var changed int64
				changed, err = result.RowsAffected()
				if err == nil && changed != 1 {
					return MessageReadState{}, ErrConflict
				}
			}
		}
		if err != nil {
			return MessageReadState{}, err
		}
		return readMessageState(ctx, tx, p, project, in.TaskID)
	})
}

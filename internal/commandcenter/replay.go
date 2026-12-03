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

// Replay bounds. A replay page is bounded on both logs independently so a long
// session cannot be pulled into memory in one request.
const (
	DefaultReplayFrames = 200
	MaxReplayFrames     = 500
	MaxReplayStates     = 1000
)

// ReplayRequest selects a window of the append-only logs.
//
// Through is an inclusive event-sequence upper bound; zero (or a value past the
// end) resolves to the latest committed sequence, and the resolved value is
// always reported back. After pages forward inside that window.
//
// Task narrows the replay to one task's session and additionally returns that
// task's message transcript. The message log has its own sequence space, so it
// is bounded by MessageAfter/MessageThrough rather than being folded into the
// event ordering: the two logs are never interleaved by timestamp, because a
// shared second-granular clock could not order them truthfully.
type ReplayRequest struct {
	Task           string
	After          int64
	Through        int64
	StateAfter     string
	MessageAfter   int64
	MessageThrough int64
	Limit          int
}

// ReplayState is one task's state reconstructed from its last event at or
// before the cursor. It is derived from cc_event, never read from cc_task, so
// replaying an old cursor cannot accidentally show today's row. Budget and
// usage are deliberately absent: the event log does not carry them, and a
// replay must not invent numbers it cannot prove.
type ReplayState struct {
	TaskID      string `json:"task_id"`
	State       State  `json:"state"`
	TaskVersion int64  `json:"task_version"`
	Sequence    int64  `json:"sequence"`
	EventType   string `json:"event_type"`
	UpdatedAt   int64  `json:"updated_at"`
}

// Replay is a read-only reconstruction. SideEffects is always false and is
// serialized explicitly so a client can assert the contract instead of
// inferring it from the absence of writes.
type Replay struct {
	ProjectID         string        `json:"project_id"`
	TaskID            string        `json:"task_id,omitempty"`
	ProtocolVersion   string        `json:"protocol_version"`
	After             int64         `json:"after"`
	Through           int64         `json:"through"`
	Latest            int64         `json:"latest"`
	Frames            []Event       `json:"frames"`
	States            []ReplayState `json:"states"`
	NextAfter         int64         `json:"next_after,omitempty"`
	Truncated         bool          `json:"truncated"`
	NextStateAfter    string        `json:"next_state_after,omitempty"`
	StatesTruncated   bool          `json:"states_truncated,omitempty"`
	MessageAfter      int64         `json:"message_after,omitempty"`
	MessageThrough    int64         `json:"message_through,omitempty"`
	Messages          []Message     `json:"messages,omitempty"`
	NextMessageAfter  int64         `json:"next_message_after,omitempty"`
	MessagesTruncated bool          `json:"messages_truncated,omitempty"`
	SideEffects       bool          `json:"side_effects"`
}

// Replay reconstructs project state (or one task's session) at a cursor.
//
// It is a pure read: no mutation, no idempotency receipt, no outbox event, no
// budget movement and no Adapter call. Replaying a completed task therefore
// never re-runs its work, which is the FR-033 guarantee. Messages are read
// through the same redaction join as the live transcript, so a replay cannot
// resurrect redacted content.
func (s *Store) Replay(ctx context.Context, p Principal, project string, in ReplayRequest) (Replay, error) {
	if err := authorize(p, Human); err != nil {
		return Replay{}, err
	}
	if !validID(project) || in.After < 0 || in.Through < 0 || in.MessageAfter < 0 || in.MessageThrough < 0 {
		return Replay{}, ErrInvalid
	}
	if in.Task != "" && !validID(in.Task) {
		return Replay{}, ErrInvalid
	}
	if in.StateAfter != "" && !validID(in.StateAfter) {
		return Replay{}, ErrInvalid
	}
	if in.Limit == 0 {
		in.Limit = DefaultReplayFrames
	}
	if in.Limit < 1 || in.Limit > MaxReplayFrames {
		return Replay{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Replay{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return Replay{}, err
	}
	if in.Task != "" {
		if _, err := readTask(ctx, tx, p, project, in.Task); err != nil {
			return Replay{}, err
		}
	}
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0) FROM cc_event WHERE tenant_id=? AND project_id=?`, p.TenantID, project).Scan(&latest); err != nil {
		return Replay{}, err
	}
	through := in.Through
	if through == 0 || through > latest {
		through = latest
	}
	out := Replay{
		ProjectID:       project,
		TaskID:          in.Task,
		ProtocolVersion: ProtocolVersion,
		After:           in.After,
		Through:         through,
		Latest:          latest,
		MessageAfter:    in.MessageAfter,
	}
	frames, truncated, err := replayFrames(ctx, tx, p, project, in.Task, in.After, through, in.Limit)
	if err != nil {
		return Replay{}, err
	}
	out.Frames, out.Truncated = frames, truncated
	if truncated && len(frames) > 0 {
		out.NextAfter = frames[len(frames)-1].Sequence
	}
	states, statesTruncated, err := replayStates(ctx, tx, p, project, in.Task, through, in.StateAfter, MaxReplayStates)
	if err != nil {
		return Replay{}, err
	}
	out.States, out.StatesTruncated = states, statesTruncated
	if statesTruncated && len(states) > 0 {
		out.NextStateAfter = states[len(states)-1].TaskID
	}
	if in.Task == "" {
		return out, nil
	}
	messages, messageThrough, messagesTruncated, err := replayMessages(ctx, tx, p, project, in.Task, in.MessageAfter, in.MessageThrough, in.Limit)
	if err != nil {
		return Replay{}, err
	}
	out.Messages, out.MessageThrough, out.MessagesTruncated = messages, messageThrough, messagesTruncated
	if messagesTruncated && len(messages) > 0 {
		out.NextMessageAfter = messages[len(messages)-1].Sequence
	}
	return out, nil
}

// replayFrames reads one extra row to detect truncation without a second
// counting query over the same window.
func replayFrames(ctx context.Context, tx *sql.Tx, p Principal, project, task string, after, through int64, limit int) ([]Event, bool, error) {
	query := `SELECT sequence,id,trace_id,project_id,task_id,actor,type,state,task_version,created_at FROM cc_event WHERE tenant_id=? AND project_id=? AND sequence>? AND sequence<=?`
	args := []any{p.TenantID, project, after, through}
	if task != "" {
		query += ` AND task_id=?`
		args = append(args, task)
	}
	query += ` ORDER BY sequence LIMIT ?`
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	frames := make([]Event, 0, limit)
	for rows.Next() {
		e := Event{Version: ProtocolVersion}
		if err := rows.Scan(&e.Sequence, &e.ID, &e.TraceID, &e.ProjectID, &e.TaskID, &e.Actor, &e.Type, &e.State, &e.TaskVersion, &e.CreatedAt); err != nil {
			return nil, false, err
		}
		frames = append(frames, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(frames) > limit {
		return frames[:limit], true, nil
	}
	return frames, false, nil
}

// replayStates takes each task's newest event at or before the cursor. Tasks
// created after the cursor have no qualifying event and are therefore absent,
// which is what makes the snapshot historical rather than current.
func replayStates(ctx context.Context, tx *sql.Tx, p Principal, project, task string, through int64, stateAfter string, limit int) ([]ReplayState, bool, error) {
	query := `SELECT task_id,state,task_version,sequence,type,created_at FROM (
SELECT task_id,state,task_version,sequence,type,created_at,ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY sequence DESC) AS rn
FROM cc_event WHERE tenant_id=? AND project_id=? AND sequence<=? AND task_id<>'') WHERE rn=1`
	args := []any{p.TenantID, project, through}
	if task != "" {
		query += ` AND task_id=?`
		args = append(args, task)
	}
	if stateAfter != "" {
		query += ` AND task_id>?`
		args = append(args, stateAfter)
	}
	query += ` ORDER BY task_id LIMIT ?`
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	states := make([]ReplayState, 0)
	for rows.Next() {
		var state ReplayState
		if err := rows.Scan(&state.TaskID, &state.State, &state.TaskVersion, &state.Sequence, &state.EventType, &state.UpdatedAt); err != nil {
			return nil, false, err
		}
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(states) > limit {
		return states[:limit], true, nil
	}
	return states, false, nil
}

// replayMessages reuses messageColumns/messageSource so the redaction join is
// applied exactly as on the live transcript path.
func replayMessages(ctx context.Context, tx *sql.Tx, p Principal, project, task string, after, through int64, limit int) ([]Message, int64, bool, error) {
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence),0) FROM cc_message WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, project, task).Scan(&latest); err != nil {
		return nil, 0, false, err
	}
	if through == 0 || through > latest {
		through = latest
	}
	query := `SELECT ` + messageColumns + messageSource + ` WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.sequence>? AND m.sequence<=? ORDER BY m.sequence LIMIT ?`
	rows, err := tx.QueryContext(ctx, query, p.TenantID, project, task, after, through, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	messages := make([]Message, 0, limit)
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, 0, false, err
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	if len(messages) > limit {
		return messages[:limit], through, true, nil
	}
	return messages, through, false, nil
}

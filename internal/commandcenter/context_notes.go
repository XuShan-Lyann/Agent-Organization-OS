// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ADR-0038 M3: hard isolation between chat and task execution context.
// Group, hall and task chat messages are never read into an executor, adapter
// input or prompt. The only task-context read model is the immutable
// cc_task_context_note row a human operator/owner explicitly promotes from a
// task-scoped message; promotion redacts known credential shapes before
// storage and never changes task state, budget, permissions or verifier spec.
const (
	MaxTaskContextNoteBytes = 8000
	MaxTaskContextNotes     = 200
)

type PromoteContextNoteInput struct {
	MessageID      string `json:"message_id"`
	MessageVersion int64  `json:"message_version"`
}

// TaskContextNote is the immutable promoted note. MessageVersion is the source
// message's append-only sequence, the only immutable version a message has.
type TaskContextNote struct {
	ProjectID      string          `json:"project_id"`
	TaskID         string          `json:"task_id"`
	ID             string          `json:"id"`
	MessageID      string          `json:"message_id"`
	MessageVersion int64           `json:"message_version"`
	Content        string          `json:"content"`
	Truncated      bool            `json:"truncated,omitempty"`
	PromotedBy     string          `json:"promoted_by"`
	CreatedAt      int64           `json:"created_at"`
	RedactedAt     int64           `json:"redacted_at,omitempty"`
	RedactedReason RedactionReason `json:"redaction_reason,omitempty"`
}

const taskContextNoteSchema = `
CREATE TABLE IF NOT EXISTS cc_task_context_note (
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  message_sequence INTEGER NOT NULL CHECK(message_sequence > 0),
  content TEXT NOT NULL,
  truncated INTEGER NOT NULL DEFAULT 0 CHECK(truncated IN (0,1)),
  promoted_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  redacted_at INTEGER NOT NULL DEFAULT 0,
  redacted_reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, project_id, task_id, id),
  FOREIGN KEY (tenant_id, project_id, task_id) REFERENCES cc_task(tenant_id, project_id, id),
  FOREIGN KEY (tenant_id, project_id, message_id) REFERENCES cc_message(tenant_id, project_id, id)
);
CREATE UNIQUE INDEX IF NOT EXISTS cc_task_context_note_message ON cc_task_context_note(tenant_id, project_id, task_id, message_id);
CREATE INDEX IF NOT EXISTS cc_task_context_note_lookup ON cc_task_context_note(tenant_id, project_id, task_id, created_at);
`

func migrateTaskContextV41(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_task")
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	for _, query := range strings.Split(taskContextNoteSchema, ";") {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

const taskContextNoteColumns = `project_id,task_id,id,message_id,message_sequence,CASE WHEN redacted_at=0 THEN content ELSE '' END,truncated,promoted_by,created_at,redacted_at,redacted_reason`

func scanTaskContextNote(row rowScanner) (TaskContextNote, error) {
	var (
		note       TaskContextNote
		truncated  int
		reasonText string
	)
	err := row.Scan(&note.ProjectID, &note.TaskID, &note.ID, &note.MessageID, &note.MessageVersion, &note.Content, &truncated, &note.PromotedBy, &note.CreatedAt, &note.RedactedAt, &reasonText)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskContextNote{}, ErrNotFound
	}
	if err != nil {
		return TaskContextNote{}, err
	}
	note.Truncated = truncated != 0
	if reasonText != "" {
		note.RedactedReason = RedactionReason(reasonText)
	}
	return note, nil
}

// truncateUTF8Bytes keeps whole runes so a truncated note stays valid text.
func truncateUTF8Bytes(value string, max int) (string, bool) {
	if len(value) <= max {
		return value, false
	}
	cut := 0
	for i := range value {
		if i > max {
			break
		}
		cut = i
	}
	if cut == 0 {
		cut = max
	}
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut], true
}

// PromoteMessageToTaskContext promotes one task-scoped chat message into an
// immutable task context note. Only a human operator or owner (writePermission)
// may promote. The stored content is redacted first and bounded in size.
func (s *Store) PromoteMessageToTaskContext(ctx context.Context, p Principal, key, project, task string, in PromoteContextNoteInput) (TaskContextNote, error) {
	if err := authorize(p, Human); err != nil {
		return TaskContextNote{}, err
	}
	if !validID(project) || !validID(task) || !validID(in.MessageID) || in.MessageVersion <= 0 {
		return TaskContextNote{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "task.context_note_promoted", struct {
		Project, Task string
		Input         PromoteContextNoteInput
	}{project, task, in}, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		return requireProjectOpen(ctx, tx, p, project)
	}, func(tx *sql.Tx) (TaskContextNote, error) {
		t, err := readTask(ctx, tx, p, project, task)
		if err != nil {
			return TaskContextNote{}, err
		}
		message, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+messageColumns+messageSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.id=?`, p.TenantID, project, in.MessageID))
		if err != nil {
			return TaskContextNote{}, err
		}
		if message.RedactedAt != 0 {
			return TaskContextNote{}, ErrConflict
		}
		if message.TaskID != task {
			return TaskContextNote{}, ErrInvalid
		}
		if message.Sequence != in.MessageVersion {
			return TaskContextNote{}, ErrConflict
		}
		duplicate, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_task_context_note WHERE tenant_id=? AND project_id=? AND task_id=? AND message_id=?)`, p.TenantID, project, task, message.ID)
		if err != nil {
			return TaskContextNote{}, err
		}
		if duplicate {
			return TaskContextNote{}, ErrConflict
		}
		content := message.Text
		if content == "" && len(message.Payload) != 0 {
			content = string(message.Payload)
		}
		content = redactExecutionOutput(content)
		content, truncated := truncateUTF8Bytes(content, MaxTaskContextNoteBytes)
		id, err := newID()
		if err != nil {
			return TaskContextNote{}, err
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_task_context_note(tenant_id,project_id,task_id,id,message_id,message_sequence,content,truncated,promoted_by,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			p.TenantID, project, task, id, message.ID, message.Sequence, content, boolInt(truncated), p.ActorID, now); err != nil {
			return TaskContextNote{}, err
		}
		note, err := scanTaskContextNote(tx.QueryRowContext(ctx, `SELECT `+taskContextNoteColumns+` FROM cc_task_context_note WHERE tenant_id=? AND project_id=? AND task_id=? AND id=?`, p.TenantID, project, task, id))
		if err != nil {
			return TaskContextNote{}, err
		}
		if err := s.event(ctx, tx, p, project, task, "task.context_note_promoted", t.State, t.Version); err != nil {
			return TaskContextNote{}, err
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return TaskContextNote{}, err
		}
		if err := s.governanceEvent(ctx, tx, p, workspace, note.ID, "task.context_note.promoted", fmt.Sprintf("task=%s message=%s", task, message.ID)); err != nil {
			return TaskContextNote{}, err
		}
		return note, nil
	})
}

// TaskContextNotes is the only task-context read model: it returns promoted
// notes only. Chat messages are never read, merged or ordered into this list.
func (s *Store) TaskContextNotes(ctx context.Context, p Principal, project, task string) ([]TaskContextNote, error) {
	if !validID(project) || !validID(task) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireMessageAccess(ctx, tx, p, project, task, false); err != nil {
		return nil, err
	}
	if _, err := readTask(ctx, tx, p, project, task); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+taskContextNoteColumns+` FROM cc_task_context_note WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY created_at, id LIMIT ?`, p.TenantID, project, task, MaxTaskContextNotes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskContextNote, 0)
	for rows.Next() {
		note, err := scanTaskContextNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, note)
	}
	return out, rows.Err()
}

// redactDependentContextNotes clears every note promoted from messageID and
// scrubs the stored promotion receipts, so a later privacy redaction of the
// source message also removes its copies from task context and idempotency
// replay responses.
func redactDependentContextNotes(ctx context.Context, tx *sql.Tx, p Principal, project, messageID string, reason RedactionReason, now int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE cc_task_context_note SET content='', redacted_at=?, redacted_reason=? WHERE tenant_id=? AND project_id=? AND message_id=? AND redacted_at=0`,
		now, string(reason), p.TenantID, project, messageID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE cc_command SET response=json_set(response,'$.content','','$.redacted_at',?,'$.redaction_reason',?) WHERE tenant_id=? AND json_extract(response,'$.message_id')=? AND json_extract(response,'$.project_id')=? AND json_extract(response,'$.task_id') IS NOT NULL AND json_extract(response,'$.content') IS NOT NULL`,
		now, string(reason), p.TenantID, messageID, project)
	return err
}

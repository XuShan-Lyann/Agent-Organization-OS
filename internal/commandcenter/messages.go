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
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Messages are append-only collaboration records, not task commands. Keeping
// the natural-language envelope and structured payloads separate prevents a
// chat message from being mistaken for a state transition or an approval.
const (
	MaxMessageTextBytes    = 4000
	MaxMessagePayloadBytes = 8 << 10
)

type MessageType string

const (
	MessageSend        MessageType = "message.send"
	MessageHelp        MessageType = "request.help"
	MessageTool        MessageType = "request.tool"
	MessageReplan      MessageType = "proposal.replan"
	MessageObservation MessageType = "observation"
	MessageEvidence    MessageType = "evidence.submit"
	MessageApproval    MessageType = "approval.request"
	MessageObjection   MessageType = "objection.raise"
)

type NewMessage struct {
	MessageID   string          `json:"message_id,omitempty"`
	Type        MessageType     `json:"message_type"`
	TaskID      string          `json:"task_id,omitempty"`
	TraceID     string          `json:"trace_id,omitempty"`
	CausationID string          `json:"causation_id,omitempty"`
	Text        string          `json:"text,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

type MessageActor struct {
	Type ActorKind `json:"type"`
	ID   string    `json:"id"`
}

type Message struct {
	Sequence        int64           `json:"sequence"`
	ID              string          `json:"message_id"`
	ProjectID       string          `json:"project_id"`
	TaskID          string          `json:"task_id,omitempty"`
	Type            MessageType     `json:"message_type"`
	ProtocolVersion string          `json:"protocol_version"`
	TraceID         string          `json:"trace_id"`
	CausationID     string          `json:"causation_id,omitempty"`
	Actor           MessageActor    `json:"actor"`
	Text            string          `json:"text,omitempty"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	CreatedAt       int64           `json:"created_at"`
	RedactedAt      int64           `json:"redacted_at,omitempty"`
	RedactedBy      string          `json:"redacted_by,omitempty"`
	RedactionReason RedactionReason `json:"redaction_reason,omitempty"`
}

// These payloads are deliberately small and explicit. Unknown fields are
// rejected. A structured message is still only a message: evidence.submit and
// approval.request never mark a task complete or create an approval record.
type helpMessagePayload struct {
	Question string `json:"question"`
	Blocking bool   `json:"blocking,omitempty"`
}

type toolMessagePayload struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

type replanMessagePayload struct {
	Summary string   `json:"summary"`
	Changes []string `json:"changes"`
}

type observationMessagePayload struct {
	Summary  string `json:"summary"`
	Evidence string `json:"evidence,omitempty"`
}

type evidenceMessagePayload struct {
	Summary      string `json:"summary"`
	ArtifactHash string `json:"artifact_hash,omitempty"`
	Evidence     string `json:"evidence,omitempty"`
}

type approvalMessagePayload struct {
	Summary string `json:"summary"`
	Action  string `json:"action"`
	Risk    string `json:"risk"`
}

func validMessageType(t MessageType) bool {
	switch t {
	case MessageSend, MessageHelp, MessageTool, MessageReplan, MessageObservation, MessageEvidence, MessageApproval, MessageObjection:
		return true
	default:
		return false
	}
}

func decodeMessagePayload(raw json.RawMessage, target any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return ErrInvalid
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

func validSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// validateMessage returns the canonical payload that is stored and hashed for
// idempotency. Text and structured payloads are mutually exclusive by design.
func validateMessage(in *NewMessage) (json.RawMessage, error) {
	if !validMessageType(in.Type) {
		return nil, ErrInvalid
	}
	if in.MessageID != "" && !validID(in.MessageID) {
		return nil, ErrInvalid
	}
	if in.TaskID != "" && !validID(in.TaskID) {
		return nil, ErrInvalid
	}
	if in.TraceID != "" && !validID(in.TraceID) {
		return nil, ErrInvalid
	}
	if in.CausationID != "" && !validID(in.CausationID) {
		return nil, ErrInvalid
	}
	if in.Type == MessageSend {
		if len(in.Payload) != 0 || !validText(in.Text, MaxMessageTextBytes) {
			return nil, ErrInvalid
		}
		return nil, nil
	}
	if strings.TrimSpace(in.Text) != "" || len(in.Payload) == 0 || len(in.Payload) > MaxMessagePayloadBytes {
		return nil, ErrInvalid
	}
	var target any
	switch in.Type {
	case MessageHelp:
		value := helpMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validText(value.Question, 1000) {
			return nil, ErrInvalid
		}
		target = value
	case MessageTool:
		value := toolMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validID(value.Tool) || !validText(value.Reason, 1000) {
			return nil, ErrInvalid
		}
		target = value
	case MessageReplan:
		value := replanMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validText(value.Summary, 1000) || len(value.Changes) == 0 || len(value.Changes) > 20 {
			return nil, ErrInvalid
		}
		for _, change := range value.Changes {
			if !validText(change, 500) {
				return nil, ErrInvalid
			}
		}
		target = value
	case MessageObservation:
		value := observationMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validText(value.Summary, 1000) || len(value.Evidence) > 2000 {
			return nil, ErrInvalid
		}
		target = value
	case MessageEvidence:
		value := evidenceMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validText(value.Summary, 1000) || len(value.Evidence) > 2000 {
			return nil, ErrInvalid
		}
		if value.ArtifactHash != "" && !validSHA256(value.ArtifactHash) {
			return nil, ErrInvalid
		}
		target = value
	case MessageApproval:
		value := approvalMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validText(value.Summary, 1000) || !validText(value.Action, 300) {
			return nil, ErrInvalid
		}
		if value.Risk != "low" && value.Risk != "medium" && value.Risk != "high" {
			return nil, ErrInvalid
		}
		target = value
	case MessageObjection:
		// ADR-0038 M2: an objection binds one recorded human decision by kind,
		// target task and decision version, with at least one evidence ref.
		if in.TaskID == "" {
			return nil, ErrInvalid
		}
		value := objectionMessagePayload{}
		if err := decodeMessagePayload(in.Payload, &value); err != nil || !validObjectionDecisionKind(value.DecisionKind) ||
			value.TargetID != in.TaskID || value.DecisionVersion <= 0 || !validText(value.Reason, 1000) {
			return nil, ErrInvalid
		}
		refs, err := normalizeObjectionEvidence(value.EvidenceRefs)
		if err != nil {
			return nil, ErrInvalid
		}
		value.EvidenceRefs = refs
		target = value
	default:
		return nil, ErrInvalid
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		return nil, ErrInvalid
	}
	return encoded, nil
}

// requireMessageAccess deliberately uses a separate mock path: a registered
// mock identity may collaborate on its project, while a human must still hold
// the matching workspace role. A task scope is checked for existence, not used
// as an ownership shortcut.
func requireMessageAccess(ctx context.Context, tx *sql.Tx, p Principal, project, task string, write bool) error {
	if p.Kind == Human {
		action := readPermission
		if write {
			action = writePermission
		}
		return requireProject(ctx, tx, p, project, action)
	}
	if p.Kind != Mock {
		return ErrDenied
	}
	if err := mockRegistered(ctx, tx, p, project); err != nil {
		return err
	}
	if task != "" {
		record, err := readTask(ctx, tx, p, project, task)
		if err != nil {
			return err
		}
		if record.State == Draft {
			return ErrDenied
		}
	}
	return nil
}

const (
	messageColumns = `m.sequence,m.id,m.project_id,m.task_id,m.message_type,m.actor_id,m.actor_kind,m.trace_id,m.causation_id,m.protocol_version,CASE WHEN r.message_id IS NULL THEN m.text ELSE '' END,CASE WHEN r.message_id IS NULL THEN m.payload ELSE '' END,m.created_at,COALESCE(r.redacted_at,0),COALESCE(r.redacted_by,''),COALESCE(r.reason,'')`
	messageSource  = ` FROM cc_message m LEFT JOIN cc_message_redaction r ON r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id`
)

func scanMessage(row rowScanner) (Message, error) {
	var m Message
	var payload string
	err := row.Scan(&m.Sequence, &m.ID, &m.ProjectID, &m.TaskID, &m.Type, &m.Actor.ID, &m.Actor.Type, &m.TraceID, &m.CausationID, &m.ProtocolVersion, &m.Text, &payload, &m.CreatedAt, &m.RedactedAt, &m.RedactedBy, &m.RedactionReason)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	if payload != "" {
		m.Payload = json.RawMessage(payload)
	}
	return m, nil
}

// countActiveTaskMessagesInTx counts non-redacted messages bound to a task.
// Redacted tombstones remain for audit continuity but no longer consume the
// task's collaboration round budget.
func countActiveTaskMessagesInTx(ctx context.Context, tx *sql.Tx, tenantID, projectID, taskID string) (int64, error) {
	return countValue(ctx, tx,
		`SELECT COUNT(*) FROM cc_message m WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND NOT EXISTS(SELECT 1 FROM cc_message_redaction r WHERE r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id)`,
		tenantID, projectID, taskID)
}

func messageExists(ctx context.Context, tx *sql.Tx, p Principal, project, id string) (bool, error) {
	return exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_message WHERE tenant_id=? AND project_id=? AND id=?)`, p.TenantID, project, id)
}

// SendMessage appends one message and its outbox event. A replay of the same
// key returns the original envelope (with any later redaction applied); it
// never appends a second row or changes task state.
func (s *Store) SendMessage(ctx context.Context, p Principal, key, project string, in NewMessage) (Message, error) {
	if p.Kind != Human && p.Kind != Mock {
		return Message{}, ErrDenied
	}
	if !validID(project) {
		return Message{}, ErrInvalid
	}
	payload, err := validateMessage(&in)
	if err != nil {
		return Message{}, err
	}
	in.Payload = payload
	return mutate(ctx, s, p, key, "message.send", struct {
		Project string
		Message NewMessage
	}{project, in}, func(tx *sql.Tx) error {
		if err := requireMessageAccess(ctx, tx, p, project, in.TaskID, true); err != nil {
			return err
		}
		return requireProjectOpen(ctx, tx, p, project)
	}, func(tx *sql.Tx) (Message, error) {
		if p.Kind == Mock {
			if err := checkAgentMessageRoleInTx(ctx, tx, p.TenantID, project, p.ActorID); err != nil {
				return Message{}, err
			}
		}
		if in.TaskID != "" {
			t, err := readTask(ctx, tx, p, project, in.TaskID)
			if err != nil {
				return Message{}, err
			}
			if in.Type == MessageObjection {
				if err := s.checkObjectionBinding(ctx, tx, p, project, t, payload); err != nil {
					return Message{}, err
				}
			}
			rounds, err := countActiveTaskMessagesInTx(ctx, tx, p.TenantID, project, in.TaskID)
			if err != nil {
				return Message{}, err
			}
			maxRounds := t.MaxRounds
			if maxRounds <= 0 {
				maxRounds = DefaultTaskMessageRounds
			}
			if rounds >= int64(maxRounds) {
				return Message{}, ErrConflict
			}
		} else if p.Kind == Mock {
			freeMsgs, err := countValue(ctx, tx,
				`SELECT COUNT(*) FROM cc_message m WHERE m.tenant_id=? AND m.project_id=? AND m.task_id='' AND m.actor_kind=? AND NOT EXISTS(SELECT 1 FROM cc_message_redaction r WHERE r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id)`,
				p.TenantID, project, Mock)
			if err != nil {
				return Message{}, err
			}
			if freeMsgs >= MaxProjectMockFreeMessage {
				return Message{}, ErrConflict
			}
		}
		if in.MessageID != "" {
			ok, err := messageExists(ctx, tx, p, project, in.MessageID)
			if err != nil {
				return Message{}, err
			}
			if ok {
				return Message{}, ErrConflict
			}
		}
		if in.CausationID != "" {
			event, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_event WHERE tenant_id=? AND project_id=? AND id=?)`, p.TenantID, project, in.CausationID)
			if err != nil {
				return Message{}, err
			}
			message, err := messageExists(ctx, tx, p, project, in.CausationID)
			if err != nil {
				return Message{}, err
			}
			if !event && !message {
				return Message{}, ErrInvalid
			}
		}
		id := in.MessageID
		if id == "" {
			id, err = newID()
			if err != nil {
				return Message{}, err
			}
		}
		trace := in.TraceID
		if trace == "" {
			trace, err = newID()
			if err != nil {
				return Message{}, err
			}
		}
		createdAt := s.now().Unix()
		payloadText := ""
		if len(payload) != 0 {
			payloadText = string(payload)
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO cc_message(id,tenant_id,project_id,task_id,message_type,actor_id,actor_kind,trace_id,causation_id,protocol_version,text,payload,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, p.TenantID, project, in.TaskID, in.Type, p.ActorID, p.Kind, trace, in.CausationID, ProtocolVersion, in.Text, payloadText, createdAt)
		if err != nil {
			return Message{}, err
		}
		sequence, err := result.LastInsertId()
		if err != nil {
			return Message{}, err
		}
		message := Message{
			Sequence: sequence, ID: id, ProjectID: project, TaskID: in.TaskID,
			Type: in.Type, ProtocolVersion: ProtocolVersion, TraceID: trace,
			CausationID: in.CausationID, Actor: MessageActor{Type: p.Kind, ID: p.ActorID},
			Text: in.Text, Payload: payload, CreatedAt: createdAt,
		}
		if err := s.event(ctx, tx, p, project, in.TaskID, "message.sent", "", 0); err != nil {
			return Message{}, err
		}
		return message, nil
	})
}

// Messages reads a project message page. Cursor is the message sequence, not
// the event sequence: the two append-only logs have independent ordering.
func (s *Store) Messages(ctx context.Context, p Principal, project string, after int64, limit int, task string) ([]Message, error) {
	if !validID(project) || after < 0 || limit < 1 || limit > 500 {
		return nil, ErrInvalid
	}
	if task != "" && !validID(task) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireMessageAccess(ctx, tx, p, project, task, false); err != nil {
		return nil, err
	}
	if task != "" {
		if _, err := readTask(ctx, tx, p, project, task); err != nil {
			return nil, err
		}
	}
	query := `SELECT ` + messageColumns + messageSource + ` WHERE m.tenant_id=? AND m.project_id=? AND m.sequence>?`
	args := []any{p.TenantID, project, after}
	if task != "" {
		query += ` AND m.task_id=?`
		args = append(args, task)
	}
	query += ` ORDER BY m.sequence LIMIT ?`
	args = append(args, limit)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Message, 0)
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, message)
	}
	return result, rows.Err()
}

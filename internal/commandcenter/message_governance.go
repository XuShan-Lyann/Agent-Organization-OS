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
	"encoding/json"
	"errors"
	"math"
)

type RedactionReason string

const (
	RedactPrivacy       RedactionReason = "privacy"
	RedactConfidential  RedactionReason = "confidential"
	RedactInappropriate RedactionReason = "inappropriate"
	RedactRetention     RedactionReason = "retention"
	MaxRetentionDays                    = 3650
)

func validRedactionReason(reason RedactionReason) bool {
	return reason == RedactPrivacy || reason == RedactConfidential || reason == RedactInappropriate || reason == RedactRetention
}

type RedactMessageInput struct {
	Reason RedactionReason `json:"reason"`
}

type MessageRetentionPolicy struct {
	ProjectID     string `json:"project_id"`
	RetentionDays int    `json:"retention_days"`
	Version       int64  `json:"version"`
	UpdatedBy     string `json:"updated_by,omitempty"`
	UpdatedAt     int64  `json:"updated_at"`
}

type SetMessageRetentionPolicy struct {
	RetentionDays int   `json:"retention_days"`
	Version       int64 `json:"version"`
}

type RetentionCandidate struct {
	MessageID string      `json:"message_id"`
	Sequence  int64       `json:"sequence"`
	TaskID    string      `json:"task_id,omitempty"`
	Type      MessageType `json:"message_type"`
	CreatedAt int64       `json:"created_at"`
}

type RetentionCandidates struct {
	Policy    MessageRetentionPolicy `json:"policy"`
	Cutoff    int64                  `json:"cutoff"`
	Items     []RetentionCandidate   `json:"items"`
	NextAfter int64                  `json:"next_after,omitempty"`
}

func requireProjectOwner(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	return requireWorkspaceOwner(ctx, tx, p, workspace)
}

func readRetentionPolicy(ctx context.Context, tx *sql.Tx, p Principal, project string) (MessageRetentionPolicy, error) {
	policy := MessageRetentionPolicy{ProjectID: project}
	err := tx.QueryRowContext(ctx, `SELECT retention_days,version,updated_by,updated_at FROM cc_message_retention WHERE tenant_id=? AND project_id=?`, p.TenantID, project).Scan(&policy.RetentionDays, &policy.Version, &policy.UpdatedBy, &policy.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return policy, nil
	}
	return policy, err
}

// RedactMessage removes an explicitly selected message's body from the live
// store and its matching send receipt, preserving sequence, attribution and
// an immutable reason code. It is a logical privacy operation, not a physical
// erase of backups, existing client copies or audit history.
func (s *Store) RedactMessage(ctx context.Context, p Principal, key, project, messageID string, in RedactMessageInput) (Message, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return Message{}, err
	}
	if !validID(messageID) || !validRedactionReason(in.Reason) {
		return Message{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "message.redact", struct {
		Project string
		Message string
		Input   RedactMessageInput
	}{project, messageID, in}, func(tx *sql.Tx) error {
		return requireProjectOwner(ctx, tx, p, project)
	}, func(tx *sql.Tx) (Message, error) {
		message, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+messageColumns+messageSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.id=?`, p.TenantID, project, messageID))
		if err != nil {
			return Message{}, err
		}
		if message.RedactedAt != 0 {
			if message.RedactionReason != in.Reason {
				return Message{}, ErrConflict
			}
			return message, nil
		}
		now := s.now().Unix()
		if in.Reason == RedactRetention {
			policy, err := readRetentionPolicy(ctx, tx, p, project)
			if err != nil {
				return Message{}, err
			}
			if policy.RetentionDays == 0 || message.CreatedAt > now-int64(policy.RetentionDays)*86400 {
				return Message{}, ErrConflict
			}
		}
		message.Text, message.Payload = "", nil
		message.RedactedAt, message.RedactedBy, message.RedactionReason = now, p.ActorID, in.Reason
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_message_redaction(tenant_id,project_id,message_id,redacted_by,reason,redacted_at) VALUES(?,?,?,?,?,?)`, p.TenantID, project, messageID, p.ActorID, in.Reason, now); err != nil {
			return Message{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_message SET text='',payload='' WHERE tenant_id=? AND project_id=? AND id=?`, p.TenantID, project, messageID); err != nil {
			return Message{}, err
		}
		// A send receipt may contain the original body on all historical schema
		// versions. Replace the exact matching message envelope, preserving the
		// fingerprint and key so old retries cannot restore or duplicate it.
		receipt, err := json.Marshal(message)
		if err != nil {
			return Message{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cc_command SET response=? WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND json_extract(response,'$.message_id')=? AND json_extract(response,'$.project_id')=? AND json_extract(response,'$.sequence')=?`, string(receipt), p.TenantID, message.Actor.ID, message.Actor.Type, messageID, project, message.Sequence); err != nil {
			return Message{}, err
		}
		// ADR-0038 M3: a note promoted from this message is derived content and
		// must be redacted together with the source message and its receipts.
		if err := redactDependentContextNotes(ctx, tx, p, project, messageID, in.Reason, now); err != nil {
			return Message{}, err
		}
		// ADR-0038 M2: a disposition receipt embeds the objection payload and
		// must not restore redacted content through idempotency replay.
		if err := redactDependentObjectionReceipts(ctx, tx, p, project, messageID); err != nil {
			return Message{}, err
		}
		if err := s.event(ctx, tx, p, project, message.TaskID, "message.redacted", "", 0); err != nil {
			return Message{}, err
		}
		return message, nil
	})
}

func (s *Store) GetMessageRetention(ctx context.Context, p Principal, project string) (MessageRetentionPolicy, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return MessageRetentionPolicy{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MessageRetentionPolicy{}, err
	}
	defer tx.Rollback()
	if err := requireProjectOwner(ctx, tx, p, project); err != nil {
		return MessageRetentionPolicy{}, err
	}
	return readRetentionPolicy(ctx, tx, p, project)
}

// UpdateMessageRetention changes the review threshold only. It schedules no
// work and never redacts any messages by itself.
func (s *Store) UpdateMessageRetention(ctx context.Context, p Principal, key, project string, in SetMessageRetentionPolicy) (MessageRetentionPolicy, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return MessageRetentionPolicy{}, err
	}
	if in.Version < 0 || in.RetentionDays < 0 || in.RetentionDays > MaxRetentionDays {
		return MessageRetentionPolicy{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "message.retention", struct {
		Project string
		Input   SetMessageRetentionPolicy
	}{project, in}, func(tx *sql.Tx) error {
		return requireProjectOwner(ctx, tx, p, project)
	}, func(tx *sql.Tx) (MessageRetentionPolicy, error) {
		policy, err := readRetentionPolicy(ctx, tx, p, project)
		if err != nil {
			return MessageRetentionPolicy{}, err
		}
		if policy.Version != in.Version {
			return MessageRetentionPolicy{}, ErrConflict
		}
		if policy.RetentionDays == in.RetentionDays {
			return policy, nil
		}
		if policy.Version == math.MaxInt64 {
			return MessageRetentionPolicy{}, ErrInvalid
		}
		now := s.now().Unix()
		if policy.Version == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO cc_message_retention(tenant_id,project_id,retention_days,version,updated_by,updated_at) VALUES(?,?,?,1,?,?)`, p.TenantID, project, in.RetentionDays, p.ActorID, now)
		} else {
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE cc_message_retention SET retention_days=?,version=version+1,updated_by=?,updated_at=? WHERE tenant_id=? AND project_id=? AND version=?`, in.RetentionDays, p.ActorID, now, p.TenantID, project, in.Version)
			if err == nil {
				var changed int64
				changed, err = result.RowsAffected()
				if err == nil && changed != 1 {
					return MessageRetentionPolicy{}, ErrConflict
				}
			}
		}
		if err != nil {
			return MessageRetentionPolicy{}, err
		}
		if err := s.event(ctx, tx, p, project, "", "message.retention_changed", "", 0); err != nil {
			return MessageRetentionPolicy{}, err
		}
		return MessageRetentionPolicy{ProjectID: project, RetentionDays: in.RetentionDays, Version: policy.Version + 1, UpdatedAt: now, UpdatedBy: p.ActorID}, nil
	})
}

// ListRetentionCandidates is a content-free review preview, not a deletion
// job. Eligibility is re-evaluated in the actual redaction transaction.
func (s *Store) ListRetentionCandidates(ctx context.Context, p Principal, project string, after int64, limit int) (RetentionCandidates, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return RetentionCandidates{}, err
	}
	if after < 0 || limit < 1 || limit > 100 {
		return RetentionCandidates{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RetentionCandidates{}, err
	}
	defer tx.Rollback()
	if err := requireProjectOwner(ctx, tx, p, project); err != nil {
		return RetentionCandidates{}, err
	}
	policy, err := readRetentionPolicy(ctx, tx, p, project)
	if err != nil {
		return RetentionCandidates{}, err
	}
	page := RetentionCandidates{Policy: policy, Items: make([]RetentionCandidate, 0, limit)}
	if policy.RetentionDays == 0 {
		return page, nil
	}
	page.Cutoff = s.now().Unix() - int64(policy.RetentionDays)*86400
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.sequence,m.task_id,m.message_type,m.created_at`+messageSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.sequence>? AND m.created_at<=? AND r.message_id IS NULL ORDER BY m.sequence LIMIT ?`, p.TenantID, project, after, page.Cutoff, limit+1)
	if err != nil {
		return RetentionCandidates{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item RetentionCandidate
		if err := rows.Scan(&item.MessageID, &item.Sequence, &item.TaskID, &item.Type, &item.CreatedAt); err != nil {
			return RetentionCandidates{}, err
		}
		if len(page.Items) == limit {
			page.NextAfter = page.Items[limit-1].Sequence
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ADR-0038 M2: an agent may raise one structured objection against a recorded
// human decision. The objection is an append-only message of type
// `objection.raise`; the only other write is a human disposition. Neither ever
// changes task state, budget, permissions or the original decision.
const (
	MaxTaskObjections        = 5
	MaxObjectionEvidenceRefs = 16
	MaxObjectionPage         = 100
)

// Objection decision kinds that can be the target of an objection. Each binds
// to the task version produced by that decision.
const (
	ObjectionDecisionReviewReject    = "review_reject"
	ObjectionDecisionRequestRevision = "request_revision"
	ObjectionDecisionReassignment    = "reassignment"
	ObjectionDecisionCancelRequest   = "cancel_request"
)

const (
	ObjectionPending  = "pending"
	ObjectionAccepted = "accepted"
	ObjectionRejected = "rejected"
)

// objectionMessagePayload is the strict canonical payload stored for an
// `objection.raise` message. TargetID must equal the message task_id and the
// referenced decision must exist at DecisionVersion.
type objectionMessagePayload struct {
	DecisionKind    string   `json:"decision_kind"`
	TargetID        string   `json:"target_id"`
	DecisionVersion int64    `json:"decision_version"`
	Reason          string   `json:"reason"`
	EvidenceRefs    []string `json:"evidence_refs"`
}

func validObjectionDecisionKind(kind string) bool {
	switch kind {
	case ObjectionDecisionReviewReject, ObjectionDecisionRequestRevision, ObjectionDecisionReassignment, ObjectionDecisionCancelRequest:
		return true
	default:
		return false
	}
}

func normalizeObjectionEvidence(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, ErrInvalid
	}
	return normalizeRoleTerms(items, MaxObjectionEvidenceRefs, 200)
}

type ObjectionDispositionInput struct {
	Version int64  `json:"version"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
}

// Objection is the read model joining one `objection.raise` message with its
// (optional) human disposition. Redacted messages expose no reason or refs.
type Objection struct {
	ProjectID          string    `json:"project_id"`
	TaskID             string    `json:"task_id"`
	MessageID          string    `json:"message_id"`
	MessageSequence    int64     `json:"message_sequence"`
	DecisionKind       string    `json:"decision_kind"`
	DecisionVersion    int64     `json:"decision_version"`
	Reason             string    `json:"reason,omitempty"`
	EvidenceRefs       []string  `json:"evidence_refs"`
	RaisedBy           string    `json:"raised_by"`
	RaisedByKind       ActorKind `json:"raised_by_kind"`
	CreatedAt          int64     `json:"created_at"`
	Status             string    `json:"status"`
	DispositionVersion int64     `json:"disposition_version"`
	DecidedBy          string    `json:"decided_by,omitempty"`
	DecisionReason     string    `json:"decision_reason,omitempty"`
	DecidedAt          int64     `json:"decided_at,omitempty"`
	Redacted           bool      `json:"redacted,omitempty"`
}

// migrateObjectionV40 rebuilds cc_message so the storage CHECK accepts the
// objection.raise message type (SQLite cannot alter a CHECK constraint), then
// creates the disposition table. Foreign keys are disabled by Open for the
// migration transaction and verified by migrate() before commit.
func migrateObjectionV40(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_message")
	if err != nil {
		return err
	}
	if !present {
		// Historical partial fixtures can be stamped above the message schema
		// version without ever creating cc_message; there is nothing to widen.
		return nil
	}
	statements := []string{
		`DROP TABLE IF EXISTS cc_message_v40`,
		`CREATE TABLE cc_message_v40 (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  message_type TEXT NOT NULL CHECK(message_type IN ('message.send','request.help','request.tool','proposal.replan','observation','evidence.submit','approval.request','objection.raise')),
  actor_id TEXT NOT NULL,
  actor_kind TEXT NOT NULL CHECK(actor_kind IN ('human','mock_harness')),
  trace_id TEXT NOT NULL,
  causation_id TEXT NOT NULL DEFAULT '',
  protocol_version TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
)`,
		`INSERT INTO cc_message_v40(sequence,id,tenant_id,project_id,task_id,message_type,actor_id,actor_kind,trace_id,causation_id,protocol_version,text,payload,created_at)
 SELECT sequence,id,tenant_id,project_id,task_id,message_type,actor_id,actor_kind,trace_id,causation_id,protocol_version,text,payload,created_at FROM cc_message`,
		`DROP TABLE cc_message`,
		`ALTER TABLE cc_message_v40 RENAME TO cc_message`,
		`CREATE INDEX IF NOT EXISTS cc_message_scope ON cc_message(tenant_id,project_id,sequence)`,
		`CREATE INDEX IF NOT EXISTS cc_message_task ON cc_message(tenant_id,project_id,task_id,sequence)`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("widen message types v40: %w", err)
		}
	}
	for _, query := range strings.Split(objectionSchema, ";") {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

const (
	objectColumns   = `m.id,m.sequence,m.task_id,m.actor_id,m.actor_kind,m.created_at,CASE WHEN r.message_id IS NULL THEN 0 ELSE 1 END,CASE WHEN r.message_id IS NULL THEN m.payload ELSE '' END,COALESCE(d.status,''),COALESCE(d.version,0),COALESCE(d.decided_by,''),COALESCE(d.reason,''),COALESCE(d.decided_at,0)`
	objectionSource = ` FROM cc_message m LEFT JOIN cc_message_redaction r ON r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id LEFT JOIN cc_objection_disposition d ON d.tenant_id=m.tenant_id AND d.project_id=m.project_id AND d.message_id=m.id`
)

func scanObjection(row rowScanner) (Objection, error) {
	var (
		o           Objection
		payload     string
		redactedInt int
	)
	err := row.Scan(&o.MessageID, &o.MessageSequence, &o.TaskID, &o.RaisedBy, &o.RaisedByKind, &o.CreatedAt,
		&redactedInt, &payload, &o.Status, &o.DispositionVersion, &o.DecidedBy, &o.DecisionReason, &o.DecidedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Objection{}, ErrNotFound
	}
	if err != nil {
		return Objection{}, err
	}
	o.Redacted = redactedInt != 0
	o.EvidenceRefs = make([]string, 0)
	if o.Status == "" {
		o.Status = ObjectionPending
	}
	if !o.Redacted && payload != "" {
		var value objectionMessagePayload
		if err := decodeMessagePayload([]byte(payload), &value); err != nil {
			return Objection{}, fmt.Errorf("decode objection payload: %w", err)
		}
		o.DecisionKind, o.DecisionVersion, o.Reason = value.DecisionKind, value.DecisionVersion, value.Reason
		o.EvidenceRefs = value.EvidenceRefs
		if o.EvidenceRefs == nil {
			o.EvidenceRefs = make([]string, 0)
		}
	}
	return o, nil
}

// ListObjections pages task objections by their immutable message sequence.
func (s *Store) ListObjections(ctx context.Context, p Principal, project, task string, after int64, limit int) ([]Objection, error) {
	if !validID(project) || !validID(task) || after < 0 || limit < 1 || limit > MaxObjectionPage {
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
	rows, err := tx.QueryContext(ctx, `SELECT `+objectColumns+objectionSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.message_type=? AND m.sequence>? ORDER BY m.sequence LIMIT ?`,
		p.TenantID, project, task, MessageObjection, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Objection, 0)
	for rows.Next() {
		o, err := scanObjection(rows)
		if err != nil {
			return nil, err
		}
		o.ProjectID = project
		out = append(out, o)
	}
	return out, rows.Err()
}

// checkObjectionBinding verifies inside the send transaction that the bound
// decision exists at the claimed task version and that the per-task objection
// cap is not exceeded. It has no side effects.
func (s *Store) checkObjectionBinding(ctx context.Context, tx *sql.Tx, p Principal, project string, task Task, raw []byte) error {
	var value objectionMessagePayload
	if err := decodeMessagePayload(raw, &value); err != nil {
		return ErrInvalid
	}
	if value.TargetID != task.ID {
		return ErrInvalid
	}
	var query string
	switch value.DecisionKind {
	case ObjectionDecisionReviewReject:
		query = `SELECT EXISTS(SELECT 1 FROM cc_review_record WHERE tenant_id=? AND project_id=? AND task_id=? AND task_version=? AND approved=0)`
	case ObjectionDecisionRequestRevision:
		query = `SELECT EXISTS(SELECT 1 FROM cc_revision_record WHERE tenant_id=? AND project_id=? AND task_id=? AND task_version=?)`
	case ObjectionDecisionReassignment:
		query = `SELECT EXISTS(SELECT 1 FROM cc_event WHERE tenant_id=? AND project_id=? AND task_id=? AND type='task.reassigned' AND task_version=?)`
	case ObjectionDecisionCancelRequest:
		query = `SELECT EXISTS(SELECT 1 FROM cc_event WHERE tenant_id=? AND project_id=? AND task_id=? AND type='task.cancel_requested' AND task_version=?)`
	default:
		return ErrInvalid
	}
	bound, err := exists(ctx, tx, query, p.TenantID, project, task.ID, value.DecisionVersion)
	if err != nil {
		return err
	}
	if !bound {
		return ErrConflict
	}
	active, err := countValue(ctx, tx,
		`SELECT COUNT(*) FROM cc_message m WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.message_type=? AND NOT EXISTS(SELECT 1 FROM cc_message_redaction r WHERE r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id)`,
		p.TenantID, project, task.ID, MessageObjection)
	if err != nil {
		return err
	}
	if active >= MaxTaskObjections {
		return ErrConflict
	}
	return nil
}

// requireObjectionDispositionAccess lets workspace owners, reviewers and
// operators record a disposition; viewers and agents cannot.
func requireObjectionDispositionAccess(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return err
	}
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return err
	}
	if !roleAllows(role, writePermission) && !roleAllows(role, reviewPermission) {
		return ErrDenied
	}
	return requireProjectOpen(ctx, tx, p, project)
}

// DisposeObjection records one explicit human disposition (accepted or
// rejected, with reason) for a raised objection. Accepting changes nothing by
// itself: any resulting change still requires the existing platform commands.
func (s *Store) DisposeObjection(ctx context.Context, p Principal, key, project, task, messageID string, in ObjectionDispositionInput) (Objection, error) {
	if err := authorize(p, Human); err != nil {
		return Objection{}, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if !validID(project) || !validID(task) || !validID(messageID) || in.Version < 0 ||
		(in.Status != ObjectionAccepted && in.Status != ObjectionRejected) || !validText(in.Reason, 1000) {
		return Objection{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "objection.disposition", struct {
		Project   string
		Task      string
		MessageID string
		Input     ObjectionDispositionInput
	}{project, task, messageID, in}, func(tx *sql.Tx) error {
		return requireObjectionDispositionAccess(ctx, tx, p, project)
	}, func(tx *sql.Tx) (Objection, error) {
		obj, err := scanObjection(tx.QueryRowContext(ctx, `SELECT `+objectColumns+objectionSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.id=? AND m.message_type=?`,
			p.TenantID, project, task, messageID, MessageObjection))
		if err != nil {
			return Objection{}, err
		}
		if obj.DispositionVersion != in.Version || obj.DispositionVersion != 0 || obj.Status != ObjectionPending {
			return Objection{}, ErrConflict
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_objection_disposition(tenant_id,project_id,task_id,message_id,status,version,decided_by,reason,decided_at) VALUES(?,?,?,?,?,1,?,?,?)`,
			p.TenantID, project, task, messageID, in.Status, p.ActorID, in.Reason, now); err != nil {
			return Objection{}, err
		}
		updated, err := scanObjection(tx.QueryRowContext(ctx, `SELECT `+objectColumns+objectionSource+` WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.id=? AND m.message_type=?`,
			p.TenantID, project, task, messageID, MessageObjection))
		if err != nil {
			return Objection{}, err
		}
		updated.ProjectID = project
		if err := s.event(ctx, tx, p, project, task, "objection.dispositioned", "", 0); err != nil {
			return Objection{}, err
		}
		return updated, nil
	})
}

// pendingObjection is the bounded attention projection of one undecided
// objection. It never carries payload text.
type pendingObjection struct {
	MessageID string
	CreatedAt int64
}

func attentionObjectionIDs(ctx context.Context, tx *sql.Tx, p Principal, project string) (map[string][]pendingObjection, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.task_id,m.id,m.created_at FROM cc_message m LEFT JOIN cc_objection_disposition d ON d.tenant_id=m.tenant_id AND d.project_id=m.project_id AND d.message_id=m.id WHERE m.tenant_id=? AND m.project_id=? AND m.message_type=? AND d.message_id IS NULL AND NOT EXISTS(SELECT 1 FROM cc_message_redaction r WHERE r.tenant_id=m.tenant_id AND r.project_id=m.project_id AND r.message_id=m.id) ORDER BY m.sequence`,
		p.TenantID, project, MessageObjection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]pendingObjection)
	for rows.Next() {
		var taskID string
		var item pendingObjection
		if err := rows.Scan(&taskID, &item.MessageID, &item.CreatedAt); err != nil {
			return nil, err
		}
		out[taskID] = append(out[taskID], item)
	}
	return out, rows.Err()
}

// redactDependentObjectionReceipts scrubs stored disposition receipts when the
// source objection message is redacted. A receipt embeds the original
// objection reason and evidence refs, so without this scrub an idempotency
// replay would restore content the live read models already hide. The
// disposition's own status, decider, decision_reason and decided_at stay.
func redactDependentObjectionReceipts(ctx context.Context, tx *sql.Tx, p Principal, project, messageID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE cc_command SET response=json_set(response,'$.reason','','$.evidence_refs',json('[]'),'$.decision_kind','','$.decision_version',0,'$.redacted',json('true')) WHERE tenant_id=? AND json_extract(response,'$.message_id')=? AND json_extract(response,'$.project_id')=? AND json_extract(response,'$.task_id') IS NOT NULL AND json_extract(response,'$.disposition_version') IS NOT NULL`,
		p.TenantID, messageID, project)
	return err
}

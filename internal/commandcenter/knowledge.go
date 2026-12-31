// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ADR-0038 M4: a versioned, human-reviewed knowledge store. Agents may only
// submit redacted draft proposals bound to objective evidence refs; a human
// owner or reviewer publishes an immutable version. Published entries are
// plain read-only data: they are never injected into prompts and never change
// permissions, budgets, policies, roles, task state or verifier specs.
const (
	KnowledgeKindTaskSummary    = "task_summary"
	KnowledgeKindRolePlaybook   = "role_playbook"
	KnowledgeKindCodeConvention = "code_convention"

	KnowledgeStatusDraft      = "draft"
	KnowledgeStatusPublished  = "published"
	KnowledgeStatusRejected   = "rejected"
	KnowledgeStatusDeprecated = "deprecated"
	KnowledgeStatusRevoked    = "revoked"

	MaxKnowledgeTitleBytes   = 200
	MaxKnowledgeContentBytes = 8000
	MaxKnowledgeEvidenceRefs = 16
	MaxKnowledgeEntries      = 200
)

func validKnowledgeKind(kind string) bool {
	return kind == KnowledgeKindTaskSummary || kind == KnowledgeKindRolePlaybook || kind == KnowledgeKindCodeConvention
}

type NewKnowledgeDraft struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Title        string   `json:"title"`
	Content      string   `json:"content"`
	EvidenceRefs []string `json:"evidence_refs"`
}

type DecideKnowledgeEntryInput struct {
	Version int64  `json:"version"`
	Approve bool   `json:"approve"`
	Reason  string `json:"reason"`
}

type KnowledgeTransitionInput struct {
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

type KnowledgeEntry struct {
	WorkspaceID      string          `json:"workspace_id"`
	ID               string          `json:"id"`
	Kind             string          `json:"kind"`
	ProjectID        string          `json:"project_id"`
	Title            string          `json:"title"`
	Content          string          `json:"content"`
	Truncated        bool            `json:"truncated,omitempty"`
	EvidenceRefs     []string        `json:"evidence_refs"`
	Status           string          `json:"status"`
	Version          int64           `json:"version"`
	PublishedVersion int64           `json:"published_version,omitempty"`
	ProposedBy       string          `json:"proposed_by"`
	ProposedByKind   ActorKind       `json:"proposed_by_kind"`
	ProposedAt       int64           `json:"proposed_at"`
	DecidedBy        string          `json:"decided_by,omitempty"`
	DecisionReason   string          `json:"decision_reason,omitempty"`
	DecidedAt        int64           `json:"decided_at,omitempty"`
	UpdatedAt        int64           `json:"updated_at"`
	RedactedAt       int64           `json:"redacted_at,omitempty"`
	RedactedBy       string          `json:"redacted_by,omitempty"`
	RedactionReason  RedactionReason `json:"redaction_reason,omitempty"`
}

type KnowledgeEntryVersion struct {
	WorkspaceID     string          `json:"workspace_id"`
	EntryID         string          `json:"entry_id"`
	Version         int64           `json:"version"`
	Kind            string          `json:"kind"`
	Title           string          `json:"title"`
	Content         string          `json:"content"`
	EvidenceRefs    []string        `json:"evidence_refs"`
	PublishedBy     string          `json:"published_by"`
	PublishedAt     int64           `json:"published_at"`
	RevokedAt       int64           `json:"revoked_at,omitempty"`
	RevokeReason    string          `json:"revoke_reason,omitempty"`
	RedactedAt      int64           `json:"redacted_at,omitempty"`
	RedactedBy      string          `json:"redacted_by,omitempty"`
	RedactionReason RedactionReason `json:"redaction_reason,omitempty"`
}

const knowledgeSchema = `
CREATE TABLE IF NOT EXISTS cc_knowledge_entry (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('task_summary','role_playbook','code_convention')),
  project_id TEXT NOT NULL,
  title TEXT NOT NULL,
  content TEXT NOT NULL,
  content_truncated INTEGER NOT NULL DEFAULT 0 CHECK(content_truncated IN (0,1)),
  evidence_refs_json TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'draft' CHECK(status IN ('draft','published','rejected','deprecated','revoked')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  proposed_by TEXT NOT NULL,
  proposed_kind TEXT NOT NULL,
  proposed_at INTEGER NOT NULL,
  decided_by TEXT NOT NULL DEFAULT '',
  decision_reason TEXT NOT NULL DEFAULT '',
  decided_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, workspace_id, id),
  FOREIGN KEY (tenant_id, workspace_id) REFERENCES cc_workspace(tenant_id, id),
  FOREIGN KEY (tenant_id, project_id) REFERENCES cc_project(tenant_id, id)
);
CREATE INDEX IF NOT EXISTS cc_knowledge_entry_lookup ON cc_knowledge_entry(tenant_id, workspace_id, status, updated_at);
CREATE TABLE IF NOT EXISTS cc_knowledge_entry_version (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  entry_id TEXT NOT NULL,
  version INTEGER NOT NULL CHECK(version > 0),
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  content TEXT NOT NULL,
  evidence_refs_json TEXT NOT NULL DEFAULT '[]',
  published_by TEXT NOT NULL,
  published_at INTEGER NOT NULL,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  revoke_reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, workspace_id, entry_id, version),
  FOREIGN KEY (tenant_id, workspace_id, entry_id) REFERENCES cc_knowledge_entry(tenant_id, workspace_id, id)
);
`

func migrateKnowledgeV42(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_workspace")
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	for _, query := range strings.Split(knowledgeSchema, ";") {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

// Knowledge mutation receipts are historical snapshots. Revoking an entry
// must remove its sensitive fields from those snapshots without deleting the
// idempotency key, altering the fingerprint or rewriting historical metadata.
// Identify the response shape as well as the tenant, workspace and entry ID:
// unrelated command responses may reuse the same ID.
const knowledgeReceiptShapeSQL = ` WHERE json_valid(response)
 AND json_type(response,'$.proposed_by_kind')='text'
 AND json_extract(response,'$.kind') IN ('task_summary','role_playbook','code_convention')
 AND json_type(response,'$.title')='text'
 AND json_type(response,'$.content')='text'
 AND json_type(response,'$.evidence_refs')='array'`

const scrubKnowledgeReceiptSQL = `UPDATE cc_command SET response=json_set(response,'$.title','','$.content','','$.evidence_refs',json('[]'))` + knowledgeReceiptShapeSQL + `
 AND (json_extract(response,'$.title')<>'' OR json_extract(response,'$.content')<>'' OR json_array_length(response,'$.evidence_refs')<>0)`

func redactKnowledgeReceipts(ctx context.Context, tx *sql.Tx, tenant, workspace, id string) error {
	_, err := tx.ExecContext(ctx, scrubKnowledgeReceiptSQL+`
 AND tenant_id=? AND json_extract(response,'$.workspace_id')=? AND json_extract(response,'$.id')=?`, tenant, workspace, id)
	return err
}

// V43 is a data-only migration for entries already revoked under v42. The
// entry table is the authority; never scrub an active entry in another scope.
// Historical partial migration fixtures may not contain these tables.
func migrateKnowledgeReceiptsV43(tx *sql.Tx) error {
	for _, table := range []string{"cc_knowledge_entry", "cc_command"} {
		present, err := tableExists(tx, table)
		if err != nil {
			return err
		}
		if !present {
			return nil
		}
	}
	_, err := tx.Exec(scrubKnowledgeReceiptSQL + `
 AND EXISTS (SELECT 1 FROM cc_knowledge_entry e
 WHERE e.tenant_id=cc_command.tenant_id
 AND e.workspace_id=json_extract(cc_command.response,'$.workspace_id')
 AND e.id=json_extract(cc_command.response,'$.id')
 AND e.status='revoked')`)
	return err
}

const knowledgeColumns = `workspace_id,id,kind,project_id,title,content,content_truncated,evidence_refs_json,status,version,proposed_by,proposed_kind,proposed_at,decided_by,decision_reason,decided_at,updated_at`

func scanKnowledgeEntry(row rowScanner) (KnowledgeEntry, error) {
	var (
		entry     KnowledgeEntry
		truncated int
		refsJSON  string
		published sql.NullInt64
	)
	err := row.Scan(&entry.WorkspaceID, &entry.ID, &entry.Kind, &entry.ProjectID, &entry.Title, &entry.Content, &truncated,
		&refsJSON, &entry.Status, &entry.Version, &entry.ProposedBy, &entry.ProposedByKind, &entry.ProposedAt,
		&entry.DecidedBy, &entry.DecisionReason, &entry.DecidedAt, &entry.UpdatedAt, &entry.RedactedAt, &entry.RedactedBy, &entry.RedactionReason, &published)
	if errors.Is(err, sql.ErrNoRows) {
		return KnowledgeEntry{}, ErrNotFound
	}
	if err != nil {
		return KnowledgeEntry{}, err
	}
	entry.Truncated = truncated != 0
	if err := json.Unmarshal([]byte(refsJSON), &entry.EvidenceRefs); err != nil {
		return KnowledgeEntry{}, fmt.Errorf("decode knowledge evidence_refs: %w", err)
	}
	if entry.EvidenceRefs == nil {
		entry.EvidenceRefs = make([]string, 0)
	}
	if published.Valid {
		entry.PublishedVersion = published.Int64
	}
	return entry, nil
}

const knowledgeEntrySelect = `SELECT e.workspace_id,e.id,e.kind,e.project_id,e.title,e.content,e.content_truncated,e.evidence_refs_json,e.status,e.version,e.proposed_by,e.proposed_kind,e.proposed_at,e.decided_by,e.decision_reason,e.decided_at,e.updated_at,e.redacted_at,e.redacted_by,e.redaction_reason,(SELECT v.version FROM cc_knowledge_entry_version v WHERE v.tenant_id=e.tenant_id AND v.workspace_id=e.workspace_id AND v.entry_id=e.id ORDER BY v.version DESC LIMIT 1) FROM cc_knowledge_entry e`

func readKnowledgeEntryTx(ctx context.Context, tx *sql.Tx, tenantID, workspace, id string) (KnowledgeEntry, error) {
	return scanKnowledgeEntry(tx.QueryRowContext(ctx, knowledgeEntrySelect+` WHERE e.tenant_id=? AND e.workspace_id=? AND e.id=?`, tenantID, workspace, id))
}

// normalizeKnowledgeDraft validates and canonicalizes a draft proposal.
// Redaction happens before storage for both title and content.
func normalizeKnowledgeDraft(in NewKnowledgeDraft) (NewKnowledgeDraft, string, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.Kind = strings.TrimSpace(in.Kind)
	in.Title = strings.TrimSpace(redactExecutionOutput(strings.TrimSpace(in.Title)))
	in.Content = strings.TrimSpace(redactExecutionOutput(strings.TrimSpace(in.Content)))
	if !validID(in.ID) || !validKnowledgeKind(in.Kind) || !validText(in.Title, MaxKnowledgeTitleBytes) || !validText(in.Content, MaxKnowledgeContentBytes) {
		return NewKnowledgeDraft{}, "", ErrInvalid
	}
	refs, err := normalizeObjectionEvidence(in.EvidenceRefs)
	if err != nil {
		return NewKnowledgeDraft{}, "", ErrInvalid
	}
	in.EvidenceRefs = refs
	refsRaw, err := json.Marshal(refs)
	if err != nil {
		return NewKnowledgeDraft{}, "", err
	}
	return in, string(refsRaw), nil
}

// SubmitKnowledgeDraft stores a redacted, evidence-bound draft proposal in the
// project's workspace. Agents (registered mocks) and human operators may
// submit; neither can publish directly.
func (s *Store) SubmitKnowledgeDraft(ctx context.Context, p Principal, key, project string, in NewKnowledgeDraft) (KnowledgeEntry, error) {
	if p.Kind != Human && p.Kind != Mock {
		return KnowledgeEntry{}, ErrDenied
	}
	if !validID(project) {
		return KnowledgeEntry{}, ErrInvalid
	}
	draft, refsJSON, err := normalizeKnowledgeDraft(in)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	return mutate(ctx, s, p, key, "knowledge.draft_submit", struct {
		Project string
		Draft   NewKnowledgeDraft
	}{project, draft}, func(tx *sql.Tx) error {
		if p.Kind == Mock {
			if err := mockRegistered(ctx, tx, p, project); err != nil {
				return err
			}
		} else if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		if err := requireProjectOpen(ctx, tx, p, project); err != nil {
			return err
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (KnowledgeEntry, error) {
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_knowledge_entry WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, draft.ID)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		if present {
			return KnowledgeEntry{}, ErrConflict
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_knowledge_entry(tenant_id,workspace_id,id,kind,project_id,title,content,content_truncated,evidence_refs_json,status,version,proposed_by,proposed_kind,proposed_at,updated_at) VALUES(?,?,?,?,?,?,?,0,?,'draft',1,?,?,?,?)`,
			p.TenantID, workspace, draft.ID, draft.Kind, project, draft.Title, draft.Content, refsJSON, p.ActorID, p.Kind, now, now); err != nil {
			return KnowledgeEntry{}, err
		}
		entry, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, draft.ID)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		return entry, s.governanceEvent(ctx, tx, p, workspace, entry.ID, "knowledge_entry.draft_submitted", fmt.Sprintf("kind=%s project=%s", entry.Kind, entry.ProjectID))
	})
}

// DecideKnowledgeEntry publishes (approve) or rejects a draft. Only a human
// workspace owner or reviewer may decide. Publication stores an immutable
// read-only version snapshot; nothing is auto-injected anywhere.
func (s *Store) DecideKnowledgeEntry(ctx context.Context, p Principal, key, workspace, id string, in DecideKnowledgeEntryInput) (KnowledgeEntry, error) {
	if err := authorize(p, Human); err != nil {
		return KnowledgeEntry{}, err
	}
	workspace, id = strings.TrimSpace(workspace), strings.TrimSpace(id)
	in.Reason = strings.TrimSpace(in.Reason)
	if !validID(workspace) || !validID(id) || in.Version <= 0 || !validText(in.Reason, 1000) {
		return KnowledgeEntry{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "knowledge.decide", struct {
		Workspace, ID string
		Input         DecideKnowledgeEntryInput
	}{workspace, id, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, reviewPermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (KnowledgeEntry, error) {
		entry, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		if entry.RedactedAt != 0 || entry.Status != KnowledgeStatusDraft || entry.Version != in.Version {
			return KnowledgeEntry{}, ErrConflict
		}
		now := s.now().Unix()
		nextStatus, action := KnowledgeStatusRejected, "knowledge_entry.rejected"
		if in.Approve {
			nextStatus, action = KnowledgeStatusPublished, "knowledge_entry.published"
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_knowledge_entry_version(tenant_id,workspace_id,entry_id,version,kind,title,content,evidence_refs_json,published_by,published_at) SELECT tenant_id,workspace_id,id,?,kind,title,content,evidence_refs_json,?,? FROM cc_knowledge_entry WHERE tenant_id=? AND workspace_id=? AND id=?`,
				in.Version+1, p.ActorID, now, p.TenantID, workspace, id); err != nil {
				return KnowledgeEntry{}, err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE cc_knowledge_entry SET status=?,version=version+1,decided_by=?,decision_reason=?,decided_at=?,updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=? AND status='draft' AND version=?`,
			nextStatus, p.ActorID, in.Reason, now, now, p.TenantID, workspace, id, in.Version)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return KnowledgeEntry{}, ErrConflict
		}
		updated, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, updated.ID, action, fmt.Sprintf("kind=%s version=%d", updated.Kind, updated.Version))
	})
}

func (s *Store) transitionKnowledgeEntry(ctx context.Context, p Principal, key, workspace, id, status, action string, in KnowledgeTransitionInput) (KnowledgeEntry, error) {
	if err := authorize(p, Human); err != nil {
		return KnowledgeEntry{}, err
	}
	workspace, id = strings.TrimSpace(workspace), strings.TrimSpace(id)
	in.Reason = strings.TrimSpace(in.Reason)
	if !validID(workspace) || !validID(id) || in.Version <= 0 || !validText(in.Reason, 1000) {
		return KnowledgeEntry{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "knowledge."+status, struct {
		Workspace, ID string
		Input         KnowledgeTransitionInput
	}{workspace, id, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, reviewPermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (KnowledgeEntry, error) {
		entry, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		if entry.RedactedAt != 0 || entry.Version != in.Version {
			return KnowledgeEntry{}, ErrConflict
		}
		switch status {
		case KnowledgeStatusDeprecated:
			if entry.Status != KnowledgeStatusPublished {
				return KnowledgeEntry{}, ErrConflict
			}
		case KnowledgeStatusRevoked:
			if entry.Status != KnowledgeStatusPublished && entry.Status != KnowledgeStatusDeprecated {
				return KnowledgeEntry{}, ErrConflict
			}
		default:
			return KnowledgeEntry{}, ErrInvalid
		}
		now := s.now().Unix()
		var res sql.Result
		if status == KnowledgeStatusRevoked {
			// Redaction-revoked: clear title, content and evidence refs in both
			// the entry and every published version snapshot.
			res, err = tx.ExecContext(ctx, `UPDATE cc_knowledge_entry SET status=?,version=version+1,title='',content='',evidence_refs_json='[]',decided_by=?,decision_reason=?,decided_at=?,updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=? AND status=? AND version=?`,
				status, p.ActorID, in.Reason, now, now, p.TenantID, workspace, id, entry.Status, in.Version)
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE cc_knowledge_entry_version SET title='',content='',evidence_refs_json='[]',revoked_at=?,revoke_reason=? WHERE tenant_id=? AND workspace_id=? AND entry_id=?`,
					now, in.Reason, p.TenantID, workspace, id)
			}
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE cc_knowledge_entry SET status=?,version=version+1,decided_by=?,decision_reason=?,decided_at=?,updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=? AND status=? AND version=?`,
				status, p.ActorID, in.Reason, now, now, p.TenantID, workspace, id, entry.Status, in.Version)
		}
		if err != nil {
			return KnowledgeEntry{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return KnowledgeEntry{}, ErrConflict
		}
		if status == KnowledgeStatusRevoked {
			if err := redactKnowledgeReceipts(ctx, tx, p.TenantID, workspace, id); err != nil {
				return KnowledgeEntry{}, err
			}
		}
		updated, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return KnowledgeEntry{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, updated.ID, action, fmt.Sprintf("kind=%s version=%d", updated.Kind, updated.Version))
	})
}

// DeprecateKnowledgeEntry retires a published entry without erasing history.
func (s *Store) DeprecateKnowledgeEntry(ctx context.Context, p Principal, key, workspace, id string, in KnowledgeTransitionInput) (KnowledgeEntry, error) {
	return s.transitionKnowledgeEntry(ctx, p, key, workspace, id, KnowledgeStatusDeprecated, "knowledge_entry.deprecated", in)
}

// RevokeKnowledgeEntry redaction-revokes an entry and its version snapshots.
func (s *Store) RevokeKnowledgeEntry(ctx context.Context, p Principal, key, workspace, id string, in KnowledgeTransitionInput) (KnowledgeEntry, error) {
	return s.transitionKnowledgeEntry(ctx, p, key, workspace, id, KnowledgeStatusRevoked, "knowledge_entry.revoked", in)
}

// KnowledgeEntries lists workspace knowledge entries newest-first. It is a
// plain read model used by humans and read-only MCP tokens.
func (s *Store) KnowledgeEntries(ctx context.Context, p Principal, workspace string) ([]KnowledgeEntry, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	workspace = strings.TrimSpace(workspace)
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, knowledgeEntrySelect+` WHERE e.tenant_id=? AND e.workspace_id=? ORDER BY e.updated_at DESC, e.id ASC LIMIT ?`, p.TenantID, workspace, MaxKnowledgeEntries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]KnowledgeEntry, 0)
	for rows.Next() {
		entry, err := scanKnowledgeEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// KnowledgeEntryVersions returns the immutable published snapshots of one entry.
func (s *Store) KnowledgeEntryVersions(ctx context.Context, p Principal, workspace, id string) ([]KnowledgeEntryVersion, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(workspace) || !validID(id) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	if _, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id,entry_id,version,kind,title,content,evidence_refs_json,published_by,published_at,revoked_at,revoke_reason,redacted_at,redacted_by,redaction_reason FROM cc_knowledge_entry_version WHERE tenant_id=? AND workspace_id=? AND entry_id=? ORDER BY version`, p.TenantID, workspace, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]KnowledgeEntryVersion, 0)
	for rows.Next() {
		var (
			v        KnowledgeEntryVersion
			refsJSON string
		)
		if err := rows.Scan(&v.WorkspaceID, &v.EntryID, &v.Version, &v.Kind, &v.Title, &v.Content, &refsJSON, &v.PublishedBy, &v.PublishedAt, &v.RevokedAt, &v.RevokeReason, &v.RedactedAt, &v.RedactedBy, &v.RedactionReason); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(refsJSON), &v.EvidenceRefs); err != nil {
			return nil, fmt.Errorf("decode knowledge version evidence_refs: %w", err)
		}
		if v.EvidenceRefs == nil {
			v.EvidenceRefs = make([]string, 0)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

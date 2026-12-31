// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"fmt"
	"math"
)

// KnowledgePrivacyRedaction is deliberately separate from publication and
// revocation. The organization owner may clear confidential content even when
// a workspace is paused or terminal, without rewriting the business status or
// the original human decision. A bounded reason code cannot carry secrets.
type KnowledgePrivacyRedaction struct {
	Version int64           `json:"version"`
	Reason  RedactionReason `json:"reason"`
}

// V44 adds immutable privacy facts to both the live read model and published
// snapshots. Legacy revoked records are already cleared and keep their original
// revocation status; migration does not alter their historical decisions.
func migrateKnowledgePrivacyV44(tx *sql.Tx) error {
	for _, table := range []string{"cc_knowledge_entry", "cc_knowledge_entry_version"} {
		present, err := tableExists(tx, table)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		for _, column := range []struct{ name, definition string }{
			{"redacted_at", "INTEGER NOT NULL DEFAULT 0"},
			{"redacted_by", "TEXT NOT NULL DEFAULT ''"},
			{"redaction_reason", "TEXT NOT NULL DEFAULT ''"},
		} {
			exists, err := tableHasColumn(tx, table, column.name)
			if err != nil {
				return err
			}
			if !exists {
				if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// RedactKnowledgeEntry is a logical privacy operation, not a physical purge
// of backups or copies already delivered. It cannot approve or revoke a task,
// modify policies/budgets, or reopen a workspace. It does advance the entry's
// optimistic version so in-flight decisions cannot publish cleared content.
func (s *Store) RedactKnowledgeEntry(ctx context.Context, p Principal, key, workspace, id string, in KnowledgePrivacyRedaction) (KnowledgeEntry, error) {
	if err := authorize(p, Human); err != nil {
		return KnowledgeEntry{}, err
	}
	if !validID(workspace) || !validID(id) || in.Version <= 0 || (in.Reason != RedactPrivacy && in.Reason != RedactConfidential) {
		return KnowledgeEntry{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "knowledge.redact_privacy", struct {
		Workspace, ID string
		Input         KnowledgePrivacyRedaction
	}{workspace, id, in},
		func(tx *sql.Tx) error {
			if err := requireOwner(ctx, tx, p); err != nil {
				return err
			}
			// No lifecycle admission check: explicit owner privacy redaction is
			// allowed even in paused, archived or cancelled workspaces.
			return workspaceExists(ctx, tx, p, workspace)
		}, func(tx *sql.Tx) (KnowledgeEntry, error) {
			entry, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return KnowledgeEntry{}, err
			}
			if entry.Version != in.Version || entry.Version == math.MaxInt64 || entry.RedactedAt != 0 || entry.Status == KnowledgeStatusRevoked {
				return KnowledgeEntry{}, ErrConflict
			}
			now := s.now().Unix()
			result, err := tx.ExecContext(ctx, `UPDATE cc_knowledge_entry SET title='',content='',evidence_refs_json='[]',redacted_at=?,redacted_by=?,redaction_reason=?,updated_at=?,version=version+1 WHERE tenant_id=? AND workspace_id=? AND id=? AND version=? AND redacted_at=0`, now, p.ActorID, in.Reason, now, p.TenantID, workspace, id, in.Version)
			if err != nil {
				return KnowledgeEntry{}, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return KnowledgeEntry{}, ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `UPDATE cc_knowledge_entry_version SET title='',content='',evidence_refs_json='[]',redacted_at=?,redacted_by=?,redaction_reason=? WHERE tenant_id=? AND workspace_id=? AND entry_id=?`, now, p.ActorID, in.Reason, p.TenantID, workspace, id); err != nil {
				return KnowledgeEntry{}, err
			}
			// Even old status/decision receipts must now carry the privacy fact
			// so a consumer cannot mistake a cleared draft for live evidence.
			if _, err := tx.ExecContext(ctx, `UPDATE cc_command SET response=json_set(response,'$.title','','$.content','','$.evidence_refs',json('[]'),'$.redacted_at',?,'$.redacted_by',?,'$.redaction_reason',?)`+knowledgeReceiptShapeSQL+` AND tenant_id=? AND json_extract(response,'$.workspace_id')=? AND json_extract(response,'$.id')=?`, now, p.ActorID, in.Reason, p.TenantID, workspace, id); err != nil {
				return KnowledgeEntry{}, err
			}
			updated, err := readKnowledgeEntryTx(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return KnowledgeEntry{}, err
			}
			return updated, s.governanceEvent(ctx, tx, p, workspace, id, "knowledge_entry.privacy_redacted", fmt.Sprintf("version=%d reason=%s", updated.Version, in.Reason))
		})
}

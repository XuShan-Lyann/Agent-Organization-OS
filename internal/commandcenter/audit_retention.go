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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

const (
	auditRetentionBatch    = 1000
	auditRetentionInterval = 24 * time.Hour
	MaxMCPAuditArchiveRows = 1000
)

type ArchivedMCPCall struct {
	Sequence    int64  `json:"sequence"`
	TokenID     string `json:"token_id"`
	TokenHint   string `json:"token_hint"`
	WorkspaceID string `json:"workspace_id"`
	ActorID     string `json:"actor_id"`
	Tool        string `json:"tool"`
	ProjectID   string `json:"project_id,omitempty"`
	Outcome     string `json:"outcome"`
	ErrorCode   string `json:"error_code,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	ArchivedAt  int64  `json:"archived_at"`
}

type MCPCallArchiveFilter struct {
	After   int64 `json:"after,omitempty"`
	Through int64 `json:"through,omitempty"`
	Limit   int   `json:"limit,omitempty"`
}

type MCPCallArchivePage struct {
	WorkspaceID     string            `json:"workspace_id"`
	Calls           []ArchivedMCPCall `json:"calls"`
	After           int64             `json:"after"`
	ThroughSequence int64             `json:"through_sequence,omitempty"`
	NextAfter       int64             `json:"next_after,omitempty"`
	Truncated       bool              `json:"truncated"`
	Count           int64             `json:"count"`
	ExportDigest    string            `json:"export_digest,omitempty"`
}

type PurgeMCPCallArchiveInput struct {
	ThroughSequence int64  `json:"through_sequence"`
	ExpectedCount   int64  `json:"expected_count"`
	ExportDigest    string `json:"export_digest"`
}

type PurgeMCPCallArchiveResult struct {
	WorkspaceID     string `json:"workspace_id"`
	ThroughSequence int64  `json:"through_sequence"`
	PurgedCount     int64  `json:"purged_count"`
	ExportDigest    string `json:"export_digest"`
}

type auditRetentionResult struct {
	MCPCallsArchived   int64
	AccessTokensPruned int64
}

// maybePruneAudit keeps the hot audit tables bounded without putting a
// retention transaction on every MCP request. The first call after the
// interval performs the work; a failure clears the marker so the next call can
// retry instead of waiting another day.
func (s *Store) maybePruneAudit(ctx context.Context) {
	now := s.now()
	s.retentionMu.Lock()
	if !s.lastRetention.IsZero() && now.Sub(s.lastRetention) < auditRetentionInterval {
		s.retentionMu.Unlock()
		return
	}
	s.lastRetention = now
	s.retentionMu.Unlock()
	if _, err := s.pruneAudit(ctx, now); err != nil {
		s.retentionMu.Lock()
		if s.lastRetention.Equal(now) {
			s.lastRetention = time.Time{}
		}
		s.retentionMu.Unlock()
	}
}

// pruneAudit moves MCP calls older than the hot window into the cold archive
// in bounded batches, then removes expired or revoked token metadata that is
// older than its own window and no longer referenced by a hot audit row.
// Archived rows retain a token hint, so deleting token metadata does not make
// cold evidence unreadable.
func (s *Store) pruneAudit(ctx context.Context, now time.Time) (auditRetentionResult, error) {
	var result auditRetentionResult
	if now.IsZero() {
		now = s.now()
	}
	callCutoff := now.Add(-AuditMCPCallRetentionDays * 24 * time.Hour).Unix()
	tokenCutoff := now.Add(-AuditTokenRetentionDays * 24 * time.Hour).Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	for {
		archived, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cc_mcp_call_archive
			(sequence,tenant_id,token_id,token_hint,workspace_id,actor_id,tool,project_id,outcome,error_code,created_at,archived_at)
			SELECT c.sequence,c.tenant_id,c.token_id,COALESCE(t.hint,''),c.workspace_id,c.actor_id,c.tool,c.project_id,c.outcome,c.error_code,c.created_at,?
			FROM cc_mcp_call c
			LEFT JOIN cc_access_token t ON t.tenant_id=c.tenant_id AND t.id=c.token_id
			WHERE c.created_at < ?
			ORDER BY c.sequence
			LIMIT ?`, now.Unix(), callCutoff, auditRetentionBatch)
		if err != nil {
			return result, err
		}
		inserted, err := archived.RowsAffected()
		if err != nil {
			return result, err
		}
		result.MCPCallsArchived += inserted

		deleted, err := tx.ExecContext(ctx, `DELETE FROM cc_mcp_call
			WHERE sequence IN (
				SELECT sequence FROM cc_mcp_call
				WHERE created_at < ?
				ORDER BY sequence
				LIMIT ?
			)`, callCutoff, auditRetentionBatch)
		if err != nil {
			return result, err
		}
		removed, err := deleted.RowsAffected()
		if err != nil {
			return result, err
		}
		if removed == 0 {
			break
		}
	}

	pruned, err := tx.ExecContext(ctx, `DELETE FROM cc_access_token
		WHERE (revoked_at>0 OR expires_at<=?)
		AND created_at < ?
		AND NOT EXISTS (
			SELECT 1 FROM cc_mcp_call
			WHERE cc_mcp_call.tenant_id=cc_access_token.tenant_id
			AND cc_mcp_call.token_id=cc_access_token.id
		)`, now.Unix(), tokenCutoff)
	if err != nil {
		return result, err
	}
	if result.AccessTokensPruned, err = pruned.RowsAffected(); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

func archiveDigest(calls []ArchivedMCPCall) (string, error) {
	if len(calls) == 0 {
		return "", nil
	}
	h := sha256.New()
	for _, call := range calls {
		line, err := json.Marshal(call)
		if err != nil {
			return "", err
		}
		h.Write(line)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// MCPCallArchive exports cold audit rows in ascending sequence order for an
// external cold-storage offload. It is read-only and never deletes rows.
func (s *Store) MCPCallArchive(ctx context.Context, p Principal, workspace string, filter MCPCallArchiveFilter) (MCPCallArchivePage, error) {
	if err := authorize(p, Human); err != nil {
		return MCPCallArchivePage{}, err
	}
	if !validID(workspace) {
		return MCPCallArchivePage{}, ErrInvalid
	}
	if filter.Limit == 0 {
		filter.Limit = 500
	}
	if filter.Limit < 1 || filter.Limit > MaxMCPAuditArchiveRows || filter.After < 0 || filter.Through < 0 || (filter.Through > 0 && filter.Through < filter.After) {
		return MCPCallArchivePage{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MCPCallArchivePage{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspaceOwner(ctx, tx, p, workspace); err != nil {
		return MCPCallArchivePage{}, err
	}
	query := `SELECT sequence,token_id,token_hint,workspace_id,actor_id,tool,project_id,outcome,error_code,created_at,archived_at FROM cc_mcp_call_archive WHERE tenant_id=? AND workspace_id=?`
	args := []any{p.TenantID, workspace}
	if filter.After > 0 {
		query += ` AND sequence>?`
		args = append(args, filter.After)
	}
	if filter.Through > 0 {
		query += ` AND sequence<=?`
		args = append(args, filter.Through)
	}
	query += ` ORDER BY sequence ASC LIMIT ?`
	args = append(args, filter.Limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return MCPCallArchivePage{}, err
	}
	defer rows.Close()
	calls := make([]ArchivedMCPCall, 0)
	for rows.Next() {
		var call ArchivedMCPCall
		if err := rows.Scan(&call.Sequence, &call.TokenID, &call.TokenHint, &call.WorkspaceID, &call.ActorID, &call.Tool, &call.ProjectID, &call.Outcome, &call.ErrorCode, &call.CreatedAt, &call.ArchivedAt); err != nil {
			return MCPCallArchivePage{}, err
		}
		calls = append(calls, call)
	}
	if err := rows.Err(); err != nil {
		return MCPCallArchivePage{}, err
	}
	page := MCPCallArchivePage{
		WorkspaceID: workspace,
		After:       filter.After,
	}
	if len(calls) > filter.Limit {
		calls = calls[:filter.Limit]
		page.Truncated = true
		page.NextAfter = calls[len(calls)-1].Sequence
	}
	page.Calls = calls
	page.Count = int64(len(calls))
	if len(calls) > 0 {
		page.ThroughSequence = calls[len(calls)-1].Sequence
	}
	digest, err := archiveDigest(calls)
	if err != nil {
		return MCPCallArchivePage{}, err
	}
	page.ExportDigest = digest
	return page, nil
}

// PurgeMCPCallArchive removes archived rows up to ThroughSequence only after
// verifying that both row count and canonical SHA-256 export digest match the
// rows currently stored through that cursor.
func (s *Store) PurgeMCPCallArchive(ctx context.Context, p Principal, key, workspace string, in PurgeMCPCallArchiveInput) (PurgeMCPCallArchiveResult, error) {
	if err := authorize(p, Human); err != nil {
		return PurgeMCPCallArchiveResult{}, err
	}
	if !validID(workspace) || in.ThroughSequence <= 0 || in.ExpectedCount <= 0 || !validHash(in.ExportDigest) {
		return PurgeMCPCallArchiveResult{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "audit.archive.purge", struct {
		Workspace       string
		ThroughSequence int64
		ExpectedCount   int64
		ExportDigest    string
	}{workspace, in.ThroughSequence, in.ExpectedCount, in.ExportDigest}, func(tx *sql.Tx) error {
		return requireWorkspaceOwner(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (PurgeMCPCallArchiveResult, error) {
		rows, err := tx.QueryContext(ctx, `SELECT sequence,token_id,token_hint,workspace_id,actor_id,tool,project_id,outcome,error_code,created_at,archived_at
			FROM cc_mcp_call_archive WHERE tenant_id=? AND workspace_id=? AND sequence<=? ORDER BY sequence ASC`,
			p.TenantID, workspace, in.ThroughSequence)
		if err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		var calls []ArchivedMCPCall
		for rows.Next() {
			var call ArchivedMCPCall
			if err := rows.Scan(&call.Sequence, &call.TokenID, &call.TokenHint, &call.WorkspaceID, &call.ActorID, &call.Tool, &call.ProjectID, &call.Outcome, &call.ErrorCode, &call.CreatedAt, &call.ArchivedAt); err != nil {
				rows.Close()
				return PurgeMCPCallArchiveResult{}, err
			}
			calls = append(calls, call)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return PurgeMCPCallArchiveResult{}, err
		}
		if err := rows.Close(); err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		digest, err := archiveDigest(calls)
		if err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		if int64(len(calls)) != in.ExpectedCount || digest != in.ExportDigest {
			return PurgeMCPCallArchiveResult{}, ErrConflict
		}
		deleted, err := tx.ExecContext(ctx, `DELETE FROM cc_mcp_call_archive WHERE tenant_id=? AND workspace_id=? AND sequence<=?`,
			p.TenantID, workspace, in.ThroughSequence)
		if err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		affected, err := deleted.RowsAffected()
		if err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		if affected != in.ExpectedCount {
			return PurgeMCPCallArchiveResult{}, ErrConflict
		}
		if err := s.governanceEvent(ctx, tx, p, workspace, workspace, "audit.archive.purged", fmt.Sprintf("through=%d count=%d digest=%s", in.ThroughSequence, affected, digest)); err != nil {
			return PurgeMCPCallArchiveResult{}, err
		}
		return PurgeMCPCallArchiveResult{
			WorkspaceID:     workspace,
			ThroughSequence: in.ThroughSequence,
			PurgedCount:     affected,
			ExportDigest:    digest,
		}, nil
	})
}

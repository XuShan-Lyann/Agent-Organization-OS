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
	"errors"
)

// AttachArtifactContent stores bounded content for an existing artifact version.
// The harness must supply bytes whose SHA-256 equals the hash declared in its
// immutable result record. No file path, URL or external fetch is accepted.
func (s *Store) AttachArtifactContent(ctx context.Context, p Principal, key, project, task string, version int64, in ArtifactContentUpload) (ArtifactContentReceipt, error) {
	var zero ArtifactContentReceipt
	if err := authorize(p, Mock); err != nil {
		return zero, err
	}
	if !validID(project) || !validID(task) || version < 1 || version > MaxArtifactVersions || !validHash(in.Hash) || len(in.Content) > MaxArtifactContentBytes {
		return zero, ErrInvalid
	}
	sum := sha256.Sum256(in.Content)
	if hex.EncodeToString(sum[:]) != in.Hash {
		return zero, ErrConflict
	}
	payload := struct {
		Project, Task, Hash string
		Version, Size       int64
	}{project, task, in.Hash, version, int64(len(in.Content))}
	return mutate(ctx, s, p, key, "artifact.content.attach", payload, func(tx *sql.Tx) error {
		if err := mockRegistered(ctx, tx, p, project); err != nil {
			return err
		}
		var hash, submittedBy string
		err := tx.QueryRowContext(ctx, `SELECT hash,submitted_by FROM cc_artifact_version WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`, p.TenantID, project, task, version).Scan(&hash, &submittedBy)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if hash != in.Hash {
			return ErrConflict
		}
		if submittedBy != p.ActorID {
			return ErrDenied
		}
		return nil
	}, func(tx *sql.Tx) (ArtifactContentReceipt, error) {
		// These are new-work checks, so they run only after a receipt replay
		// has been ruled out. A replay of the original command is idempotent.
		reviewed, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_review_record WHERE tenant_id=? AND project_id=? AND task_id=? AND artifact_version=?)`, p.TenantID, project, task, version)
		if err != nil {
			return zero, err
		}
		if reviewed {
			return zero, ErrConflict
		}
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_artifact_content WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?)`, p.TenantID, project, task, version)
		if err != nil {
			return zero, err
		}
		if present {
			return zero, ErrConflict
		}
		t, err := readTask(ctx, tx, p, project, task)
		if err != nil {
			return zero, err
		}
		// Cancellation and rejection are terminal for delivery. Existing content
		// remains readable as audit evidence, but a terminal task cannot accept a
		// late upload under a fresh command.
		if t.State == Cancelled || t.State == Rejected || t.State == FailedTerminal {
			return zero, ErrLifecycle
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return zero, err
		}
		if err := evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionArtifactPublish, PolicyEvalContext{BudgetCents: t.Budget, SkipRate: true}); err != nil {
			return zero, err
		}
		created := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_artifact_content(tenant_id,project_id,task_id,version,hash,size,content_type,content,created_at) VALUES(?,?,?,?,?,?,?,?,?)`, p.TenantID, project, task, version, in.Hash, len(in.Content), "application/octet-stream", in.Content, created); err != nil {
			return zero, err
		}
		if err := s.event(ctx, tx, p, project, task, "artifact.content_attached", t.State, t.Version); err != nil {
			return zero, err
		}
		return ArtifactContentReceipt{Version: version, Hash: in.Hash, Size: int64(len(in.Content)), CreatedAt: created}, nil
	})
}

// ArtifactContent is a reviewer/owner read. It verifies the stored bytes
// against the immutable hash before returning them; corruption fails closed.
func (s *Store) ArtifactContent(ctx context.Context, p Principal, project, task string, version int64) (ArtifactContent, error) {
	var result ArtifactContent
	if err := authorize(p, Human); err != nil {
		return result, err
	}
	if !validID(project) || !validID(task) || version < 1 || version > MaxArtifactVersions {
		return result, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, reviewPermission); err != nil {
		return result, err
	}
	if _, err := readTask(ctx, tx, p, project, task); err != nil {
		return result, err
	}
	result = ArtifactContent{Verified: true}
	err = tx.QueryRowContext(ctx, `SELECT c.version,c.hash,c.size,c.content_type,c.content,c.created_at FROM cc_artifact_content c JOIN cc_artifact_version a ON a.tenant_id=c.tenant_id AND a.project_id=c.project_id AND a.task_id=c.task_id AND a.version=c.version WHERE c.tenant_id=? AND c.project_id=? AND c.task_id=? AND c.version=? AND a.hash=c.hash`, p.TenantID, project, task, version).Scan(&result.Version, &result.Hash, &result.Size, &result.ContentType, &result.Content, &result.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtifactContent{}, ErrNotFound
	}
	if err != nil {
		return ArtifactContent{}, err
	}
	if int64(len(result.Content)) != result.Size || result.ContentType != "application/octet-stream" {
		return ArtifactContent{}, ErrConflict
	}
	sum := sha256.Sum256(result.Content)
	if hex.EncodeToString(sum[:]) != result.Hash {
		return ArtifactContent{}, ErrConflict
	}
	return result, nil
}

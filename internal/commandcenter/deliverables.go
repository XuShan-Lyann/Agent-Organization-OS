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

func (s *Store) recordArtifact(ctx context.Context, tx *sql.Tx, p Principal, t Task, in Result) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cc_artifact_version(tenant_id,project_id,task_id,version,task_version,hash,evidence,usage,submitted_by,source,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, p.TenantID, t.ProjectID, t.ID, t.ArtifactVersion, t.Version+1, in.ArtifactHash, in.Evidence, in.Usage, p.ActorID, "mock_fixture", s.now().Unix())
	return err
}

func (s *Store) recordReview(ctx context.Context, tx *sql.Tx, p Principal, t Task, in Review) error {
	approved := 0
	if in.Approve {
		approved = 1
	}
	// Copy the artifact version/hash from the immutable record rather than
	// trusting the request to define which deliverable was reviewed.
	r, err := tx.ExecContext(ctx, `INSERT INTO cc_review_record(tenant_id,project_id,task_id,artifact_version,task_version,artifact_hash,reviewer_id,approved,reason,source,created_at)
SELECT tenant_id,project_id,task_id,version,?,hash,?,?,?,'human_review',? FROM cc_artifact_version
WHERE tenant_id=? AND project_id=? AND task_id=? AND version=? AND hash=?`, t.Version+1, p.ActorID, approved, in.Reason, s.now().Unix(), p.TenantID, t.ProjectID, t.ID, in.ArtifactVersion, in.ArtifactHash)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// RequestRevision opens a rejected mock record for another human-managed
// revision. It never launches an execution or retries external side effects.
// The cumulative task budget is not reset, and the previous review remains
// part of the immutable history.
func (s *Store) RequestRevision(ctx context.Context, p Principal, key, project, id string, in Revision) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validText(in.Reason, 1000) {
		return Task{}, ErrInvalid
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.revision_requested", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != Rejected || t.ArtifactVersion <= 0 || t.ArtifactVersion >= MaxArtifactVersions {
			return ErrConflict
		}
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_review_record WHERE tenant_id=? AND project_id=? AND task_id=? AND artifact_version=? AND artifact_hash=? AND approved=0)`, p.TenantID, t.ProjectID, t.ID, t.ArtifactVersion, t.ArtifactHash)
		if err != nil {
			return err
		}
		if !ok {
			return ErrConflict
		}
		if err := s.reserveRevision(ctx, tx, p, *t); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_revision_record(tenant_id,project_id,task_id,task_version,artifact_version,requested_by,reason,created_at) VALUES(?,?,?,?,?,?,?,?)`, p.TenantID, t.ProjectID, t.ID, t.Version+1, t.ArtifactVersion, p.ActorID, in.Reason, s.now().Unix()); err != nil {
			return err
		}
		t.State = Ready
		t.Claimant, t.LeaseID, t.LeaseExpires = "", "", 0
		t.ArtifactHash, t.Evidence, t.ReviewReason = "", "", ""
		return nil
	})
}

func (s *Store) TaskDeliverables(ctx context.Context, p Principal, project, id string) (Deliverables, error) {
	if err := authorize(p, Human); err != nil {
		return Deliverables{}, err
	}
	if !validID(project) || !validID(id) {
		return Deliverables{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Deliverables{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return Deliverables{}, err
	}
	if _, err := readTask(ctx, tx, p, project, id); err != nil {
		return Deliverables{}, err
	}
	r := Deliverables{
		Artifacts:     make([]ArtifactVersion, 0),
		Reviews:       make([]ReviewRecord, 0),
		Revisions:     make([]RevisionRecord, 0),
		Verifications: make([]VerificationRecord, 0),
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.version,a.task_version,a.hash,a.evidence,a.usage,a.submitted_by,a.source,a.created_at,CASE WHEN c.version IS NULL THEN 0 ELSE 1 END,COALESCE(c.size,0) FROM cc_artifact_version a LEFT JOIN cc_artifact_content c ON c.tenant_id=a.tenant_id AND c.project_id=a.project_id AND c.task_id=a.task_id AND c.version=a.version WHERE a.tenant_id=? AND a.project_id=? AND a.task_id=? ORDER BY a.version`, p.TenantID, project, id)
	if err != nil {
		return Deliverables{}, err
	}
	for rows.Next() {
		var a ArtifactVersion
		var stored int
		if err := rows.Scan(&a.Version, &a.TaskVersion, &a.Hash, &a.Evidence, &a.Usage, &a.SubmittedBy, &a.Source, &a.CreatedAt, &stored, &a.ContentSize); err != nil {
			rows.Close()
			return Deliverables{}, err
		}
		a.ContentStored = stored != 0
		r.Artifacts = append(r.Artifacts, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return Deliverables{}, err
	}
	reviews, err := s.taskReviews(ctx, tx, p, project, id)
	if err != nil {
		return Deliverables{}, err
	}
	r.Reviews = reviews
	rows, err = tx.QueryContext(ctx, `SELECT task_version,artifact_version,requested_by,reason,created_at FROM cc_revision_record WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY task_version`, p.TenantID, project, id)
	if err != nil {
		return Deliverables{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var revision RevisionRecord
		if err := rows.Scan(&revision.TaskVersion, &revision.ArtifactVersion, &revision.RequestedBy, &revision.Reason, &revision.CreatedAt); err != nil {
			return Deliverables{}, err
		}
		r.Revisions = append(r.Revisions, revision)
	}
	if err := rows.Err(); err != nil {
		return Deliverables{}, err
	}
	verifications, err := s.taskVerifications(ctx, tx, p, project, id)
	if err != nil {
		return Deliverables{}, err
	}
	r.Verifications = verifications
	return r, nil
}

func (s *Store) taskReviews(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) ([]ReviewRecord, error) {
	rows, err := tx.QueryContext(ctx, `SELECT artifact_version,task_version,artifact_hash,reviewer_id,approved,reason,source,created_at FROM cc_review_record WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY artifact_version`, p.TenantID, project, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reviews := make([]ReviewRecord, 0)
	for rows.Next() {
		var approval ReviewRecord
		if err := rows.Scan(&approval.ArtifactVersion, &approval.TaskVersion, &approval.ArtifactHash, &approval.ReviewerID, &approval.Approved, &approval.Reason, &approval.Source, &approval.CreatedAt); err != nil {
			return nil, err
		}
		reviews = append(reviews, approval)
	}
	return reviews, rows.Err()
}

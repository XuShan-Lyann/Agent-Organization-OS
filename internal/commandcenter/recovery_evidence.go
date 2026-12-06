// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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
//
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sort"
)

// Increment B (portable recovery evidence) is intentionally a read-only
// diagnostic. Per AGENTS.md §8 the user selected: (1) keep the existing
// budget/quota transition mechanism (no new state, no schema change), (2)
// persist only objective evidence references (artifact version/hash,
// verification and review identity, audit references) with no conversation
// context or file snapshots, and (3) keep the existing human single-writer
// take-control lease without automatic harness-to-harness execution
// inheritance. This file therefore produces non-authoritative diagnostics
// only; it never changes task state, leases, budget or prompts.

// RecoveryEvidenceSchema identifies the portable evidence report format.
const RecoveryEvidenceSchema = "openagent.recovery-evidence/v1"

// Recovery finding codes. All findings are read-only observations.
const (
	FindingRecoveryNoArtifactRef        = "recovery-no-artifact-reference"
	FindingRecoveryArtifactChanged      = "recovery-artifact-changed"
	FindingRecoveryUnverifiedArtifact   = "recovery-unverified-artifact"
	FindingRecoveryNoVerification       = "recovery-no-objective-verification"
	FindingRecoveryStaleReview          = "recovery-stale-review"
	FindingRecoveryClaimInObjective     = "recovery-agent-claim-in-objective-tier"
	FindingRecoveryContextSnapshot      = "recovery-context-snapshot-forbidden"
	FindingRecoveryFileSnapshot         = "recovery-file-snapshot-forbidden"
	FindingRecoveryLeaseInherited       = "recovery-control-lease-inherited"
	FindingRecoveryQuotaStateChanged    = "recovery-quota-state-changed"
	FindingRecoveryBudgetStateChanged   = "recovery-budget-state-changed"
	FindingRecoveryMissingAuditRef      = "recovery-missing-audit-reference"
	FindingRecoveryTaskVersionRegressed = "recovery-task-version-regressed"
	FindingRecoveryIdentityChanged      = "recovery-task-identity-changed"
)

// RecoveryVerificationRef records the exact objective verification identity a
// portable snapshot refers to. It contains references only, never verifier
// output or command text.
type RecoveryVerificationRef struct {
	VerificationID  string `json:"verification_id,omitempty"`
	ArtifactVersion int64  `json:"artifact_version"`
	ArtifactHash    string `json:"artifact_hash"`
	Passed          bool   `json:"passed"`
}

// RecoveryReviewRef records the exact human review identity a portable snapshot
// refers to. It contains references only, never review prose.
type RecoveryReviewRef struct {
	ReviewerID      string `json:"reviewer_id,omitempty"`
	ArtifactVersion int64  `json:"artifact_version"`
	ArtifactHash    string `json:"artifact_hash"`
	Approved        bool   `json:"approved"`
}

// RecoveryEvidencePoint is one portable, objective-reference-only view of a
// task. ContextText, FileSnapshot and AgentClaimInObjective are deliberately
// detection fields: they are never serialized (json:"-") and any non-zero
// value is reported as a forbidden payload. No conversation context, file
// bytes, agent self-report or lease token is part of the portable evidence.
type RecoveryEvidencePoint struct {
	SchemaVersion         string                   `json:"schema_version"`
	ProjectID             string                   `json:"project_id"`
	TaskID                string                   `json:"task_id"`
	SideEffects           bool                     `json:"side_effects"`
	Authority             string                   `json:"authority"`
	TaskState             State                    `json:"task_state"`
	TaskVersion           int64                    `json:"task_version"`
	ArtifactVersion       int64                    `json:"artifact_version"`
	ArtifactHash          string                   `json:"artifact_hash,omitempty"`
	Verified              bool                     `json:"verified"`
	Verification          *RecoveryVerificationRef `json:"verification,omitempty"`
	Review                *RecoveryReviewRef       `json:"review,omitempty"`
	ControlHeld           bool                     `json:"control_held"`
	ControlOwner          string                   `json:"control_owner,omitempty"`
	QuotaDeferred         bool                     `json:"quota_deferred"`
	AuditRefs             []string                 `json:"audit_refs"`
	ContextText           string                   `json:"-"`
	FileSnapshot          []byte                   `json:"-"`
	AgentClaimInObjective bool                     `json:"-"`
}

// RecoveryEvidenceInput holds the before/after points to compare.
type RecoveryEvidenceInput struct {
	Before RecoveryEvidencePoint `json:"before"`
	After  RecoveryEvidencePoint `json:"after"`
}

// Older saved comparison points may lack the additive identity metadata. If
// present, each field must agree with the authorized task and wire contract.
func recoveryPointMatchesTask(point RecoveryEvidencePoint, project, task string) bool {
	return (point.SchemaVersion == "" || point.SchemaVersion == RecoveryEvidenceSchema) &&
		(point.ProjectID == "" || point.ProjectID == project) && (point.TaskID == "" || point.TaskID == task) &&
		!point.SideEffects && (point.Authority == "" || point.Authority == DiagnosticAuthorityNonAuthoritative)
}

// RecoveryEvidenceReport is a read-only comparison. It is never authoritative:
// it cannot approve a task, change a lease, release budget or task state.
type RecoveryEvidenceReport struct {
	Schema         string            `json:"schema"`
	Passed         bool              `json:"passed"`
	Comparable     bool              `json:"comparable"`
	ObjectiveReady bool              `json:"objective_ready"`
	SideEffects    bool              `json:"side_effects"`
	Authority      string            `json:"authority"`
	Findings       []RecoveryFinding `json:"findings"`
}

// RecoveryFinding is one structured, read-only observation.
type RecoveryFinding struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// knownRecoveryState rejects any state outside the platform state machine.
// This keeps the read-only diagnostic aligned with AGENTS.md §2: no new state
// may be introduced by a recovery report.
func knownRecoveryState(state State) bool {
	return validTaskState(state)
}

// compactSortedStrings removes adjacent duplicates from a sorted slice.
func compactSortedStrings(values []string) []string {
	out := values[:0]
	for _, value := range values {
		if len(out) == 0 || out[len(out)-1] != value {
			out = append(out, value)
		}
	}
	return out
}

// DiagnoseRecoveryEvidence compares two portable evidence points without I/O.
// It accepts stable objective references and rejects context/file snapshots,
// agent claims promoted into objective evidence, changed artifact identity,
// stale review, missing verification, control-lease inheritance and budget
// state bypass. It never changes any input.
func DiagnoseRecoveryEvidence(in RecoveryEvidenceInput) RecoveryEvidenceReport {
	report := RecoveryEvidenceReport{
		Schema:    RecoveryEvidenceSchema,
		Authority: DiagnosticAuthorityNonAuthoritative,
		Findings:  make([]RecoveryFinding, 0),
	}
	add := func(code, message string) {
		report.Findings = append(report.Findings, RecoveryFinding{Code: code, Message: message})
	}

	before, after := in.Before, in.After
	sameIdentity := (before.ProjectID == "" || after.ProjectID == "" || before.ProjectID == after.ProjectID) &&
		(before.TaskID == "" || after.TaskID == "" || before.TaskID == after.TaskID)
	if !sameIdentity {
		add(FindingRecoveryIdentityChanged, "recovery points refer to different tasks")
	}

	if before.ContextText != "" || after.ContextText != "" {
		add(FindingRecoveryContextSnapshot, "conversation context must not be part of portable recovery evidence")
	}
	if len(before.FileSnapshot) > 0 || len(after.FileSnapshot) > 0 {
		add(FindingRecoveryFileSnapshot, "file snapshots must not be part of portable recovery evidence")
	}
	if before.AgentClaimInObjective || after.AgentClaimInObjective {
		add(FindingRecoveryClaimInObjective, "agent self-reports must not be promoted into objective evidence")
	}

	if after.ArtifactVersion == 0 || after.ArtifactHash == "" {
		add(FindingRecoveryNoArtifactRef, "after point has no artifact version/hash reference")
	} else if before.ArtifactVersion != after.ArtifactVersion || before.ArtifactHash != after.ArtifactHash {
		add(FindingRecoveryArtifactChanged, "artifact identity changed between before and after points")
	}
	if !after.Verified {
		add(FindingRecoveryUnverifiedArtifact, "after point artifact content is not verified")
	}
	verifiedForCurrent := after.Verification != nil && after.Verification.Passed &&
		after.Verification.ArtifactVersion == after.ArtifactVersion && after.Verification.ArtifactHash == after.ArtifactHash
	if !verifiedForCurrent {
		add(FindingRecoveryNoVerification, "after point has no passing verification bound to the current artifact")
	}
	reviewedForCurrent := after.Review != nil && after.Review.Approved &&
		after.Review.ArtifactVersion == after.ArtifactVersion && after.Review.ArtifactHash == after.ArtifactHash
	if !reviewedForCurrent {
		add(FindingRecoveryStaleReview, "after point review is stale or unbound to the current artifact")
	}

	if !knownRecoveryState(after.TaskState) {
		add(FindingRecoveryBudgetStateChanged, "task state is not a known platform state; no new state is permitted by this diagnostic")
	}
	if before.ControlHeld && after.ControlHeld && before.ControlOwner != after.ControlOwner {
		add(FindingRecoveryLeaseInherited, "control lease owner changed without an explicit human handoff")
	}
	if before.QuotaDeferred != after.QuotaDeferred {
		add(FindingRecoveryQuotaStateChanged, "quota deferral state changed during recovery comparison")
	}
	if before.TaskState != after.TaskState && len(after.AuditRefs) == 0 {
		add(FindingRecoveryMissingAuditRef, "task state changed without a persisted audit reference")
	}
	if after.TaskVersion < before.TaskVersion {
		add(FindingRecoveryTaskVersionRegressed, "task version regressed between before and after points")
	}

	report.ObjectiveReady = after.ArtifactVersion != 0 && after.ArtifactHash != "" && after.Verified &&
		verifiedForCurrent && reviewedForCurrent
	report.Comparable = sameIdentity && before.ArtifactVersion == after.ArtifactVersion && before.ArtifactHash == after.ArtifactHash
	report.Passed = len(report.Findings) == 0 && report.ObjectiveReady && report.Comparable
	return report
}

// TaskRecoveryEvidence builds a read-only portable evidence snapshot from a
// persisted task and its objective evidence. It requires Human read access,
// changes nothing, and never includes context, file bytes, agent self-reports
// or lease tokens. Audit references are limited to persisted event IDs.
func (s *Store) TaskRecoveryEvidence(ctx context.Context, p Principal, project, id string) (RecoveryEvidencePoint, error) {
	if err := authorize(p, Human); err != nil {
		return RecoveryEvidencePoint{}, err
	}
	if !validID(project) || !validID(id) {
		return RecoveryEvidencePoint{}, ErrInvalid
	}
	// Read the task and every objective reference in one database snapshot.
	// Compute control ownership from the internal row without returning the
	// lease token or depending on caller-specific token masking.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RecoveryEvidencePoint{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return RecoveryEvidencePoint{}, err
	}
	return buildTaskRecoveryEvidenceTx(ctx, tx, p, project, id)
}

func buildTaskRecoveryEvidenceTx(ctx context.Context, tx *sql.Tx, p Principal, project, id string) (RecoveryEvidencePoint, error) {
	task, err := readTask(ctx, tx, p, project, id)
	if err != nil {
		return RecoveryEvidencePoint{}, err
	}
	point := RecoveryEvidencePoint{
		SchemaVersion:   RecoveryEvidenceSchema,
		ProjectID:       project,
		TaskID:          id,
		Authority:       DiagnosticAuthorityNonAuthoritative,
		TaskState:       task.State,
		TaskVersion:     task.Version,
		ArtifactVersion: task.ArtifactVersion,
		ArtifactHash:    task.ArtifactHash,
		ControlHeld:     sessionControlHeld(task),
		QuotaDeferred:   task.QuotaDeferred,
		AuditRefs:       make([]string, 0),
	}
	if point.ControlHeld {
		point.ControlOwner = task.ControlOwner
	}
	// Audit references are event IDs only. Event payloads, agent claims and
	// output text are never included in portable recovery evidence.
	rows, err := tx.QueryContext(ctx, `SELECT id FROM cc_event WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY sequence DESC LIMIT ?`, p.TenantID, project, id, MaxTaskFactEntries)
	if err != nil {
		return RecoveryEvidencePoint{}, err
	}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			rows.Close()
			return RecoveryEvidencePoint{}, err
		}
		if ref != "" {
			point.AuditRefs = append(point.AuditRefs, ref)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return RecoveryEvidencePoint{}, err
	}
	if err := rows.Close(); err != nil {
		return RecoveryEvidencePoint{}, err
	}
	sort.Strings(point.AuditRefs)
	point.AuditRefs = compactSortedStrings(point.AuditRefs)
	if point.ArtifactVersion == 0 {
		point.ArtifactHash = ""
		return point, nil
	}
	if point.ArtifactHash == "" {
		return point, nil
	}
	var hash, contentType string
	var size int64
	var content []byte
	err = tx.QueryRowContext(ctx, `SELECT hash,size,content_type,content FROM cc_artifact_content WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`, p.TenantID, project, id, point.ArtifactVersion).Scan(&hash, &size, &contentType, &content)
	if err == nil {
		digest := sha256.Sum256(content)
		point.Verified = hash == point.ArtifactHash && hex.EncodeToString(digest[:]) == hash && int64(len(content)) == size && contentType == "application/octet-stream"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return RecoveryEvidencePoint{}, err
	}
	var verificationID string
	var passed bool
	err = tx.QueryRowContext(ctx, `SELECT id,passed FROM cc_verification_record WHERE tenant_id=? AND project_id=? AND task_id=? AND artifact_version=? AND artifact_hash=? ORDER BY sequence DESC LIMIT 1`, p.TenantID, project, id, point.ArtifactVersion, point.ArtifactHash).Scan(&verificationID, &passed)
	if err == nil {
		if passed {
			point.Verification = &RecoveryVerificationRef{VerificationID: verificationID, ArtifactVersion: point.ArtifactVersion, ArtifactHash: point.ArtifactHash, Passed: true}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return RecoveryEvidencePoint{}, err
	}
	var reviewerID string
	err = tx.QueryRowContext(ctx, `SELECT reviewer_id FROM cc_review_record WHERE tenant_id=? AND project_id=? AND task_id=? AND artifact_version=? AND artifact_hash=? AND approved=1`, p.TenantID, project, id, point.ArtifactVersion, point.ArtifactHash).Scan(&reviewerID)
	if err == nil {
		point.Review = &RecoveryReviewRef{ReviewerID: reviewerID, ArtifactVersion: point.ArtifactVersion, ArtifactHash: point.ArtifactHash, Approved: true}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return RecoveryEvidencePoint{}, err
	}
	return point, nil
}

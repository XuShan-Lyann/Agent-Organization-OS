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
)

// RecoveryVerificationRef records the exact objective verification identity a
// portable snapshot refers to. It contains references only, never verifier
// output or command text.
type RecoveryVerificationRef struct {
	ArtifactVersion int64  `json:"artifact_version"`
	ArtifactHash    string `json:"artifact_hash"`
	Passed          bool   `json:"passed"`
}

// RecoveryReviewRef records the exact human review identity a portable snapshot
// refers to. It contains references only, never review prose.
type RecoveryReviewRef struct {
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
	TaskState             State                    `json:"task_state"`
	TaskVersion           int64                    `json:"task_version"`
	ArtifactVersion       int64                    `json:"artifact_version,omitempty"`
	ArtifactHash          string                   `json:"artifact_hash,omitempty"`
	Verified              bool                     `json:"verified"`
	Verification          *RecoveryVerificationRef `json:"verification,omitempty"`
	Review                *RecoveryReviewRef       `json:"review,omitempty"`
	ControlHeld           bool                     `json:"control_held"`
	ControlOwner          string                   `json:"control_owner,omitempty"`
	QuotaDeferred         bool                     `json:"quota_deferred"`
	AuditRefs             []string                 `json:"audit_refs,omitempty"`
	ContextText           string                   `json:"-"`
	FileSnapshot          []byte                   `json:"-"`
	AgentClaimInObjective bool                     `json:"-"`
}

// RecoveryEvidenceInput holds the before/after points to compare.
type RecoveryEvidenceInput struct {
	Before RecoveryEvidencePoint `json:"before"`
	After  RecoveryEvidencePoint `json:"after"`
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
	switch state {
	case Blocked, Ready, Claimed, Running, AwaitingReview, Completed,
		Rejected, FailedRetryable, FailedTerminal, CancelRequested, Cancelled, Handoff:
		return true
	default:
		return false
	}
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
	if after.Verification == nil || !after.Verification.Passed ||
		after.Verification.ArtifactVersion != after.ArtifactVersion ||
		after.Verification.ArtifactHash != after.ArtifactHash {
		add(FindingRecoveryNoVerification, "after point has no passing verification bound to the current artifact")
	}
	if after.Review == nil || !after.Review.Approved ||
		after.Review.ArtifactVersion != after.ArtifactVersion ||
		after.Review.ArtifactHash != after.ArtifactHash {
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
		after.Verification != nil && after.Verification.Passed &&
		after.Review != nil && after.Review.Approved
	report.Comparable = before.ArtifactVersion == after.ArtifactVersion && before.ArtifactHash == after.ArtifactHash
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
	task, err := s.GetTask(ctx, p, project, id)
	if err != nil {
		return RecoveryEvidencePoint{}, err
	}
	facts, err := s.TaskFacts(ctx, p, project, id)
	if err != nil {
		return RecoveryEvidencePoint{}, err
	}
	point := RecoveryEvidencePoint{
		TaskState:       task.State,
		TaskVersion:     task.Version,
		ArtifactVersion: task.ArtifactVersion,
		ArtifactHash:    task.ArtifactHash,
		ControlHeld:     sessionControlHeld(task),
		QuotaDeferred:   task.QuotaDeferred,
		AuditRefs:       make([]string, 0, len(facts.HarnessEvents.Events)),
	}
	// Audit references are event IDs only. Event payloads, agent claims and
	// output text are never included in portable recovery evidence.
	for _, event := range facts.HarnessEvents.Events {
		if event.ID != "" {
			point.AuditRefs = append(point.AuditRefs, event.ID)
		}
	}
	sort.Strings(point.AuditRefs)
	point.AuditRefs = compactSortedStrings(point.AuditRefs)
	latest := facts.ObjectiveEvidence.VerifiedArtifacts
	if n := len(latest); n > 0 {
		last := latest[n-1]
		point.Verified = last.DigestMatches
		if point.ArtifactVersion == 0 {
			point.ArtifactVersion = last.ArtifactVersion
		}
		if point.ArtifactHash == "" {
			point.ArtifactHash = last.Hash
		}
	}
	for i := len(facts.ObjectiveEvidence.Verifications) - 1; i >= 0; i-- {
		ver := facts.ObjectiveEvidence.Verifications[i]
		if ver.ArtifactVersion == point.ArtifactVersion && ver.ArtifactHash == point.ArtifactHash && ver.Passed {
			point.Verification = &RecoveryVerificationRef{
				ArtifactVersion: ver.ArtifactVersion, ArtifactHash: ver.ArtifactHash, Passed: ver.Passed,
			}
			break
		}
	}
	for i := len(facts.ObjectiveEvidence.Reviews) - 1; i >= 0; i-- {
		rev := facts.ObjectiveEvidence.Reviews[i]
		if rev.ArtifactVersion == point.ArtifactVersion && rev.ArtifactHash == point.ArtifactHash && rev.Approved {
			point.Review = &RecoveryReviewRef{
				ArtifactVersion: rev.ArtifactVersion, ArtifactHash: rev.ArtifactHash, Approved: rev.Approved,
			}
			break
		}
	}
	return point, nil
}

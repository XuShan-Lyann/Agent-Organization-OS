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
	"encoding/json"
	"strings"
	"testing"
)

func recoverySnapshot(state State, version int64) RecoveryEvidencePoint {
	return RecoveryEvidencePoint{
		TaskState:       state,
		TaskVersion:     version,
		ArtifactVersion: 1,
		ArtifactHash:    "sha256:recovery-fixed",
		Verified:        true,
		Verification:    &RecoveryVerificationRef{ArtifactVersion: 1, ArtifactHash: "sha256:recovery-fixed", Passed: true},
		Review:          &RecoveryReviewRef{ArtifactVersion: 1, ArtifactHash: "sha256:recovery-fixed", Approved: true},
	}
}

func TestDiagnoseRecoveryEvidenceAcceptsStableObjectiveReferences(t *testing.T) {
	before := recoverySnapshot(Running, 3)
	after := recoverySnapshot(Running, 4)

	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: before, After: after})
	if !report.Passed || !report.Comparable || !report.ObjectiveReady {
		t.Fatalf("report = %+v, want Passed/Comparable/ObjectiveReady=true", report)
	}
	if report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("report side effects/authority = %v/%q", report.SideEffects, report.Authority)
	}
	if len(report.Findings) != 0 {
		t.Fatalf("findings = %+v, want none", report.Findings)
	}
}

func TestDiagnoseRecoveryEvidenceRejectsChangedOrUnverifiedArtifact(t *testing.T) {
	base := recoverySnapshot(Running, 3)

	changed := base
	changed.ArtifactHash = "sha256:recovery-changed"
	changed.Verification = &RecoveryVerificationRef{ArtifactVersion: 1, ArtifactHash: "sha256:recovery-changed", Passed: true}
	changed.Review = &RecoveryReviewRef{ArtifactVersion: 1, ArtifactHash: "sha256:recovery-changed", Approved: true}
	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: changed})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryArtifactChanged) {
		t.Fatalf("changed artifact report = %+v", report)
	}

	unverified := base
	unverified.Verified = false
	report = DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: unverified})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryUnverifiedArtifact) {
		t.Fatalf("unverified report = %+v", report)
	}
}

func TestDiagnoseRecoveryEvidenceRejectsStaleReviewAndMissingVerification(t *testing.T) {
	base := recoverySnapshot(Running, 3)

	stale := base
	stale.Review = &RecoveryReviewRef{ArtifactVersion: 0, ArtifactHash: "sha256:old", Approved: true}
	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: stale})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryStaleReview) {
		t.Fatalf("stale review report = %+v", report)
	}

	missing := base
	missing.Verification = nil
	report = DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: missing})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryNoVerification) {
		t.Fatalf("missing verification report = %+v", report)
	}
}

func TestDiagnoseRecoveryEvidenceRejectsContextFileSnapshotsAndAgentClaims(t *testing.T) {
	base := recoverySnapshot(Running, 3)
	poisoned := base
	poisoned.ContextText = "previous conversation turns"
	poisoned.FileSnapshot = []byte("file bytes")
	poisoned.AgentClaimInObjective = true

	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: poisoned})
	if report.Passed {
		t.Fatalf("poisoned report passed: %+v", report)
	}
	for _, code := range []string{FindingRecoveryContextSnapshot, FindingRecoveryFileSnapshot, FindingRecoveryClaimInObjective} {
		if !hasRecoveryFinding(report, code) {
			t.Fatalf("missing finding %q in %+v", code, report.Findings)
		}
	}

	// Portable serialization must not carry any forbidden payload fields.
	raw, err := json.Marshal(poisoned)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"context_text", "file_snapshot", "agent_claim_in_objective"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("serialized portable snapshot leaks %q: %s", forbidden, raw)
		}
	}
}

func TestDiagnoseRecoveryEvidenceEnforcesSingleWriterAndBudgetState(t *testing.T) {
	base := recoverySnapshot(Running, 3)
	base.ControlHeld = true
	base.ControlOwner = "human-1"

	inherited := base
	inherited.ControlOwner = "target-harness"
	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: inherited})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryLeaseInherited) {
		t.Fatalf("inherited control report = %+v", report)
	}

	quota := base
	quota.QuotaDeferred = true
	report = DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: quota})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryQuotaStateChanged) {
		t.Fatalf("quota state report = %+v", report)
	}

	regressed := base
	regressed.TaskVersion = 2
	report = DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: regressed})
	if report.Passed || !hasRecoveryFinding(report, FindingRecoveryTaskVersionRegressed) {
		t.Fatalf("regressed version report = %+v", report)
	}
}

func TestTaskRecoveryEvidenceIsReadOnlyAndObjectiveOnly(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	created := mustTask(t)(s.CreateTask(ctx, operator, "recovery-evidence-task", "demo", NewTask{
		ID:         "recovery-evidence-task",
		Title:      "Recovery evidence task",
		Objective:  "Read-only portable recovery evidence",
		Acceptance: "Objective references only",
		Budget:     10,
	}))
	running := start(t, s, created)

	viewer := secondHuman(t, s, "recovery-viewer", RoleViewer)
	if _, err := s.TaskRecoveryEvidence(ctx, mock, "demo", running.ID); err != ErrDenied {
		t.Fatalf("TaskRecoveryEvidence(mock) err = %v, want ErrDenied", err)
	}

	before, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", running.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence = %v", err)
	}
	beforeEvents, err := s.Events(ctx, viewer, "demo", 0, 100)
	beforeEvents = must(t, beforeEvents, err)

	if _, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", running.ID); err != nil {
		t.Fatalf("TaskRecoveryEvidence(second) = %v", err)
	}
	afterEvents, err := s.Events(ctx, viewer, "demo", 0, 100)
	afterEvents = must(t, afterEvents, err)
	if len(beforeEvents) != len(afterEvents) {
		t.Fatalf("TaskRecoveryEvidence mutated events: %d -> %d", len(beforeEvents), len(afterEvents))
	}
	taskAfter := mustTask(t)(s.GetTask(ctx, viewer, "demo", running.ID))
	if taskAfter.State != running.State || taskAfter.Version != running.Version {
		t.Fatalf("TaskRecoveryEvidence mutated task: %+v", taskAfter)
	}
	if before.TaskState != running.State || before.TaskVersion != running.Version {
		t.Fatalf("snapshot = %+v, want state/version %s/%d", before, running.State, running.Version)
	}
	if before.ContextText != "" || len(before.FileSnapshot) != 0 || before.AgentClaimInObjective {
		t.Fatalf("snapshot contains forbidden payload: %+v", before)
	}
	if len(before.AuditRefs) == 0 {
		t.Fatalf("snapshot audit refs = %+v, want persisted platform event IDs", before.AuditRefs)
	}
	for _, ref := range before.AuditRefs {
		if ref == "" || strings.Contains(ref, "context") {
			t.Fatalf("invalid audit ref %q", ref)
		}
	}
	raw, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("snapshot leaks %q: %s", forbidden, raw)
		}
	}
}

func TestDiagnoseRecoveryEvidenceRejectsUnknownTaskState(t *testing.T) {
	base := recoverySnapshot(Running, 3)
	unknown := base
	unknown.TaskState = State("budget_exhausted")
	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: unknown})
	if report.Passed {
		t.Fatalf("unknown-state report passed: %+v", report)
	}
	if !hasRecoveryFinding(report, FindingRecoveryBudgetStateChanged) {
		t.Fatalf("unknown state findings = %+v, want %s", report.Findings, FindingRecoveryBudgetStateChanged)
	}
}

func TestDiagnoseRecoveryEvidenceRequiresAuditReferenceOnInterruption(t *testing.T) {
	base := recoverySnapshot(Running, 3)
	base.AuditRefs = []string{"event-1"}
	after := base
	after.TaskState = Handoff
	after.ControlHeld = true
	after.ControlOwner = "human-1"
	after.AuditRefs = nil

	report := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: base, After: after})
	if report.Passed {
		t.Fatalf("missing-audit report passed: %+v", report)
	}
	if !hasRecoveryFinding(report, FindingRecoveryMissingAuditRef) {
		t.Fatalf("missing audit findings = %+v", report.Findings)
	}
}

func TestTaskRecoveryEvidenceAuditRefsAreSortedAndDeduplicated(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	created := mustTask(t)(s.CreateTask(ctx, operator, "recovery-audit-task", "demo", NewTask{
		ID: "recovery-audit-task", Title: "Recovery audit task",
		Objective: "Deterministic audit refs", Acceptance: "Stable order", Budget: 10,
	}))
	running := start(t, s, created)
	viewer := secondHuman(t, s, "recovery-audit-viewer", RoleViewer)

	first, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", running.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", running.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(first.AuditRefs, "|") != strings.Join(second.AuditRefs, "|") {
		t.Fatalf("audit refs not deterministic: %v vs %v", first.AuditRefs, second.AuditRefs)
	}
	for i := 1; i < len(first.AuditRefs); i++ {
		if first.AuditRefs[i] <= first.AuditRefs[i-1] {
			t.Fatalf("audit refs not sorted/deduped: %v", first.AuditRefs)
		}
	}
}

func hasRecoveryFinding(report RecoveryEvidenceReport, code string) bool {
	for _, f := range report.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

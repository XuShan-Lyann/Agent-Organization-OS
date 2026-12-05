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
	"os"
	"path/filepath"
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
	if report.Passed || report.ObjectiveReady || !hasRecoveryFinding(report, FindingRecoveryStaleReview) {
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
	if before.SchemaVersion != RecoveryEvidenceSchema || before.ProjectID != "demo" || before.TaskID != running.ID || before.SideEffects || before.Authority != DiagnosticAuthorityNonAuthoritative || before.ArtifactVersion != 0 || before.AuditRefs == nil {
		t.Fatalf("snapshot contract = %+v", before)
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
	// Both authorized readers observe the same control fact, while the
	// underlying session-control lease remains private to its owner.
	taken := mustTask(t)(s.TakeControl(ctx, operator, "recovery-contract-handoff", "demo", running.ID, HandoffRequest{Version: running.Version, Reason: "inspect fixture"}))
	ownerPoint := okVal[RecoveryEvidencePoint](t)(s.TaskRecoveryEvidence(ctx, operator, "demo", taken.ID))
	viewerPoint := okVal[RecoveryEvidencePoint](t)(s.TaskRecoveryEvidence(ctx, viewer, "demo", taken.ID))
	if !ownerPoint.ControlHeld || !viewerPoint.ControlHeld || ownerPoint.ControlOwner != operator.ActorID || viewerPoint.ControlOwner != operator.ActorID {
		t.Fatalf("inconsistent control facts: owner=%+v viewer=%+v", ownerPoint, viewerPoint)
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

func TestMockHarnessCrossHarnessRecoveryPreservesPortableObjectiveReferences(t *testing.T) {
	s := setup(t)
	localA, progA := registerNamedLocalAdapter(t, s, "rec-a")
	localB, progB := registerNamedLocalAdapter(t, s, "rec-b")

	bound := okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-rec", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID, localB.ID},
		ActiveAdapterID: localA.ID,
		Version:         0,
		Reason:          "cross-harness recovery test",
	}))

	created := mustTask(t)(s.CreateTask(ctx, operator, "cross-harness-rec", "demo", NewTask{
		ID:         "cross-harness-rec",
		Title:      "Cross-harness recovery task",
		Objective:  "Verify portable objective evidence across runtime switches",
		Acceptance: "Artifact hash, verification, and handoff lease remain consistent",
		Budget:     10,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       8,
			RequiredEvidenceTerms:  []string{"checks:green"},
		},
	}))

	runningA := start(t, s, created)
	execA, err := s.Execute(ctx, mock, "exec-rec-a", "demo", runningA.ID, executionRequest(runningA, localA, progA, "echo", "run-a"))
	execA = must(t, execA, err)
	if execA.State != ExecutionSucceeded {
		t.Fatalf("execA = %+v", execA)
	}
	payloadV1 := []byte("verified-v1-artifact-body")
	submittedV1 := submitCustomResult(t, s, "sub-rec-v1", runningA, payloadV1, "checks:green")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "att-rec-v1", "demo", submittedV1.ID, submittedV1.ArtifactVersion, ArtifactContentUpload{
		Hash:    submittedV1.ArtifactHash,
		Content: payloadV1,
	}))
	verV1, err := s.VerifyTask(ctx, operator, "ver-rec-v1", "demo", submittedV1.ID, VerifyTaskInput{
		Version:         submittedV1.Version,
		ArtifactVersion: submittedV1.ArtifactVersion,
		ArtifactHash:    submittedV1.ArtifactHash,
	})
	if err != nil || !verV1.Passed {
		t.Fatalf("VerifyTask v1 = %+v, err=%v", verV1, err)
	}
	reviewer := secondHuman(t, s, "rec-e2e-reviewer", RoleReviewer)
	approvedV1 := mustTask(t)(s.Review(ctx, reviewer, "app-rec-v1", "demo", submittedV1.ID, Review{
		Version:         submittedV1.Version,
		ArtifactVersion: submittedV1.ArtifactVersion,
		ArtifactHash:    submittedV1.ArtifactHash,
		Approve:         true,
		Reason:          "verified objective deliverable before harness switch",
	}))

	// Capture objective recovery point at a verified + reviewed checkpoint, switch runtime adapter,
	// and verify objective artifact/verification/review references remain intact without side effects.
	viewer := secondHuman(t, s, "rec-e2e-viewer", RoleViewer)
	beforeSwitch, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", approvedV1.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(beforeSwitch) = %v", err)
	}

	switched := okVal[AgentRuntimeBinding](t)(s.SwitchAgentRuntime(ctx, operator, "switch-rec-ok", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID,
		Version:   bound.Version,
		Reason:    "move agent identity to secondary adapter",
	}))
	if switched.ActiveAdapterID != localB.ID {
		t.Fatalf("switched = %+v", switched)
	}

	afterSwitch, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", approvedV1.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(afterSwitch) = %v", err)
	}
	stableReport := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: beforeSwitch, After: afterSwitch})
	if !stableReport.Passed || !stableReport.Comparable || !stableReport.ObjectiveReady {
		t.Fatalf("stable cross-harness report = %+v", stableReport)
	}
	if stableReport.SideEffects || stableReport.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("stable report side effects/authority = %v/%q", stableReport.SideEffects, stableReport.Authority)
	}

	// Simulate handoff lease blocking runtime switching during active rework, followed by v2 artifact drift.
	driftTask := mustTask(t)(s.CreateTask(ctx, operator, "cross-harness-drift", "demo", NewTask{
		ID:         "cross-harness-drift",
		Title:      "Cross-harness drift task",
		Objective:  "Detect artifact drift and stale review after cross-harness rework",
		Acceptance: "Artifact hash change invalidates prior review and verification",
		Budget:     10,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       4,
		},
	}))
	runningDriftA := start(t, s, driftTask)
	payloadDriftV1 := []byte("drift-v1-body")
	submittedDriftV1 := submitCustomResult(t, s, "sub-drift-v1", runningDriftA, payloadDriftV1, "checks:green")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "att-drift-v1", "demo", submittedDriftV1.ID, submittedDriftV1.ArtifactVersion, ArtifactContentUpload{
		Hash:    submittedDriftV1.ArtifactHash,
		Content: payloadDriftV1,
	}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "ver-drift-v1", "demo", submittedDriftV1.ID, VerifyTaskInput{
		Version:         submittedDriftV1.Version,
		ArtifactVersion: submittedDriftV1.ArtifactVersion,
		ArtifactHash:    submittedDriftV1.ArtifactHash,
	}))
	beforeDrift, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", submittedDriftV1.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(beforeDrift) = %v", err)
	}
	rejected := mustTask(t)(s.Review(ctx, reviewer, "rej-drift", "demo", submittedDriftV1.ID, Review{
		Version:         submittedDriftV1.Version,
		ArtifactVersion: submittedDriftV1.ArtifactVersion,
		ArtifactHash:    submittedDriftV1.ArtifactHash,
		Approve:         false,
		Reason:          "rework on secondary runtime",
	}))
	revised := mustTask(t)(s.RequestRevision(ctx, operator, "rev-drift", "demo", rejected.ID, Revision{
		Version: rejected.Version,
		Reason:  "continue rework on secondary runtime",
	}))
	claimedB, err := s.Claim(ctx, mock, "claim-b-"+revised.ID, "demo", revised.ID, Claim{Version: revised.Version, LeaseSeconds: 60})
	claimedB = must(t, claimedB, err)
	runningB, err := s.Start(ctx, mock, "start-b-"+revised.ID, "demo", revised.ID, LeaseCommand{Version: claimedB.Version, LeaseID: claimedB.LeaseID})
	runningB = must(t, runningB, err)

	handoff := mustTask(t)(s.TakeControl(ctx, operator, "handoff-rec", "demo", runningB.ID, HandoffRequest{
		Version: runningB.Version,
		Reason:  "inspect running task before runtime switch back",
	}))
	_, switchBlockedErr := s.SwitchAgentRuntime(ctx, operator, "switch-blocked-rec", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localA.ID,
		Version:   switched.Version,
		Reason:    "must fail while handoff is held",
	})
	requireError(t, switchBlockedErr, ErrDenied)

	releasedB := mustTask(t)(s.ReleaseControl(ctx, operator, "release-rec", "demo", handoff.ID, HandoffRelease{
		Version: handoff.Version,
		LeaseID: handoff.ControlLeaseID,
		Reason:  "handoff inspection completed",
	}))
	execB, err := s.Execute(ctx, mock, "exec-rec-b", "demo", releasedB.ID, executionRequest(releasedB, localB, progB, "echo", "run-b"))
	execB = must(t, execB, err)
	if execB.State != ExecutionSucceeded {
		t.Fatalf("execB = %+v", execB)
	}
	submittedV2 := submitCustomResult(t, s, "sub-rec-v2", releasedB, []byte("unverified-v2-artifact-body"), "checks:green")
	afterRework, err := s.TaskRecoveryEvidence(ctx, viewer, "demo", submittedV2.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(afterRework) = %v", err)
	}
	driftReport := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: beforeDrift, After: afterRework})
	if driftReport.Passed {
		t.Fatalf("driftReport unexpectedly passed: %+v", driftReport)
	}
	for _, code := range []string{FindingRecoveryArtifactChanged, FindingRecoveryUnverifiedArtifact, FindingRecoveryNoVerification, FindingRecoveryStaleReview} {
		if !hasRecoveryFinding(driftReport, code) {
			t.Fatalf("expected finding %q in %+v", code, driftReport.Findings)
		}
	}
}

func TestMockHarnessQuotaDeferralAndCancellationRecoveryBoundaries(t *testing.T) {
	s := setup(t)
	root := filepath.Join(t.TempDir(), "work")
	runtimeHome := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	quotaFixture := filepath.Join(root, "quota.json")
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), quotaFixture)

	cliQuotaA, progQuotaA := registerAndProbeLocalCLI(t, s, "quota-rec-a", root, runtimeHome, "sub-quota-rec", 2, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})
	localB, _ := registerNamedLocalAdapter(t, s, "quota-rec-b")

	bound := okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-quota-rec", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{cliQuotaA.ID, localB.ID},
		ActiveAdapterID: cliQuotaA.ID,
		Version:         0,
		Reason:          "quota deferral and cancellation recovery test",
	}))

	created := mustTask(t)(s.CreateTask(ctx, operator, "quota-rec-task", "demo", NewTask{
		ID:         "quota-rec-task",
		Title:      "Quota deferral recovery task",
		Objective:  "Verify quota deferral and unknown cancellation boundaries",
		Acceptance: "No auto state transition or context snapshot leakage",
		Budget:     10,
	}))

	running := start(t, s, created)
	execQuota, err := s.Execute(ctx, mock, "exec-quota-a", "demo", running.ID, ExecutionRequest{
		Version:   running.Version,
		LeaseID:   running.LeaseID,
		AdapterID: cliQuotaA.ID,
		Argv:      []string{progQuotaA, "emit-file", quotaFixture},
	})
	execQuota = must(t, execQuota, err)
	if execQuota.State != ExecutionQuotaExhausted {
		t.Fatalf("execQuota = %+v, want quota_exhausted", execQuota)
	}

	beforeDefer, err := s.TaskRecoveryEvidence(ctx, operator, "demo", running.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(beforeDefer) = %v", err)
	}

	deferred := mustTask(t)(s.DeferTaskOnQuota(ctx, mock, "defer-quota-rec", "demo", running.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		AdapterID:    cliQuotaA.ID,
		ErrorClass:   execQuota.ErrorClass,
	}))
	if deferred.State != Ready {
		t.Fatalf("deferred.State = %s, want ready", deferred.State)
	}

	afterDefer, err := s.TaskRecoveryEvidence(ctx, operator, "demo", deferred.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(afterDefer) = %v", err)
	}
	if !afterDefer.QuotaDeferred {
		t.Fatalf("expected QuotaDeferred=true after DeferTaskOnQuota: %+v", afterDefer)
	}
	quotaReport := DiagnoseRecoveryEvidence(RecoveryEvidenceInput{Before: beforeDefer, After: afterDefer})
	if quotaReport.Passed || !hasRecoveryFinding(quotaReport, FindingRecoveryQuotaStateChanged) {
		t.Fatalf("quotaReport = %+v, want %s", quotaReport, FindingRecoveryQuotaStateChanged)
	}

	// Switch runtime cleanly while task returned to Ready, re-claim, and test cancellation_unknown interruption.
	_ = okVal[AgentRuntimeBinding](t)(s.SwitchAgentRuntime(ctx, operator, "switch-quota-b", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID,
		Version:   bound.Version,
		Reason:    "failover after quota deferral",
	}))
	reclaimedClaim, err := s.Claim(ctx, mock, "claim-after-quota-"+deferred.ID, "demo", deferred.ID, Claim{Version: deferred.Version, LeaseSeconds: 60})
	reclaimedClaim = must(t, reclaimedClaim, err)
	reclaimed, err := s.Start(ctx, mock, "start-after-quota-"+deferred.ID, "demo", deferred.ID, LeaseCommand{Version: reclaimedClaim.Version, LeaseID: reclaimedClaim.LeaseID})
	reclaimed = must(t, reclaimed, err)
	cancelReq := mustTask(t)(s.RequestCancel(ctx, operator, "req-cancel-quota", "demo", reclaimed.ID, Versioned{
		Version: reclaimed.Version,
	}))
	cancelUnknown := mustTask(t)(s.AcknowledgeCancellation(ctx, mock, "ack-unknown-quota", "demo", cancelReq.ID, CancellationAck{
		LeaseCommand: LeaseCommand{Version: cancelReq.Version, LeaseID: cancelReq.LeaseID},
		Acknowledged: false,
		Reason:       "harness process exited before ack",
	}))
	if cancelUnknown.State != CancelRequested {
		t.Fatalf("cancelUnknown.State = %s, want cancel_requested", cancelUnknown.State)
	}

	afterCancel, err := s.TaskRecoveryEvidence(ctx, operator, "demo", cancelUnknown.ID)
	if err != nil {
		t.Fatalf("TaskRecoveryEvidence(afterCancel) = %v", err)
	}
	if afterCancel.TaskState != CancelRequested || len(afterCancel.AuditRefs) <= len(afterDefer.AuditRefs) {
		t.Fatalf("unexpected recovery point after cancellation_unknown: %+v", afterCancel)
	}
}

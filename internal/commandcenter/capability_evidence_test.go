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
	"strings"
	"testing"
)

func capabilityEvidenceFixture() (Task, ObjectiveEvidenceTier) {
	hash := strings.Repeat("a", 64)
	task := Task{ID: "synthetic-task", State: Completed, ArtifactVersion: 2, ArtifactHash: hash}
	return task, ObjectiveEvidenceTier{
		Trust: TrustObjectiveEvidence,
		VerifiedArtifacts: []VerifiedArtifactFact{{
			ArtifactVersion: 2, Hash: hash, Size: 10, ContentType: "application/octet-stream", DigestMatches: true, Trust: TrustObjectiveEvidence,
		}},
		Verifications: []VerificationRecord{{
			Sequence: 1, ArtifactVersion: 2, ArtifactHash: hash, VerifierActor: "reviewer", Passed: true,
			Checks: []VerificationCheckResult{{Name: "artifact_content", Passed: true}},
		}},
		Reviews: []ReviewRecord{{
			ArtifactVersion: 2, ArtifactHash: hash, ReviewerID: "reviewer", Approved: true, Source: "human_review",
		}},
	}
}

func TestCapabilityAcceptanceEvidenceRequiresCurrentObjectiveFacts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modify func(*Task, *ObjectiveEvidenceTier)
		want   bool
	}{
		{"current-content-check", func(*Task, *ObjectiveEvidenceTier) {}, true},
		{"current-adapter-check", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications[0].Checks[0].Name = "adapter_check" }, true},
		{"claims-only-check", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications[0].Checks[0].Name = "evidence_terms" }, false},
		{"empty-checks", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications[0].Checks = nil }, false},
		{"contradictory-checks", func(_ *Task, e *ObjectiveEvidenceTier) {
			e.Verifications[0].Checks = append(e.Verifications[0].Checks, VerificationCheckResult{Name: "evidence_terms", Passed: false})
		}, false},
		{"no-current-digest", func(_ *Task, e *ObjectiveEvidenceTier) { e.VerifiedArtifacts = nil }, false},
		{"mismatched-digest", func(_ *Task, e *ObjectiveEvidenceTier) { e.VerifiedArtifacts[0].DigestMatches = false }, false},
		{"old-content-same-hash", func(_ *Task, e *ObjectiveEvidenceTier) { e.VerifiedArtifacts[0].ArtifactVersion = 1 }, false},
		{"old-verification-same-hash", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications[0].ArtifactVersion = 1 }, false},
		{"different-verification-hash", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications[0].ArtifactHash = strings.Repeat("b", 64) }, false},
		{"missing-verification", func(_ *Task, e *ObjectiveEvidenceTier) { e.Verifications = nil }, false},
		{"latest-verification-failed", func(_ *Task, e *ObjectiveEvidenceTier) {
			later := e.Verifications[0]
			later.Sequence = 2
			later.Passed = false
			later.Checks = []VerificationCheckResult{{Name: "artifact_content", Passed: false}}
			// Reverse input order so the sequence, not slice position, matters.
			e.Verifications = append([]VerificationRecord{later}, e.Verifications...)
		}, false},
		{"missing-review", func(_ *Task, e *ObjectiveEvidenceTier) { e.Reviews = nil }, false},
		{"rejected-review", func(_ *Task, e *ObjectiveEvidenceTier) { e.Reviews[0].Approved = false }, false},
		{"old-review-same-hash", func(_ *Task, e *ObjectiveEvidenceTier) { e.Reviews[0].ArtifactVersion = 1 }, false},
		{"legacy-review", func(_ *Task, e *ObjectiveEvidenceTier) { e.Reviews[0].Source = "legacy_import" }, false},
		{"unknown-reviewer", func(_ *Task, e *ObjectiveEvidenceTier) { e.Reviews[0].ReviewerID = "" }, false},
		{"not-completed", func(task *Task, _ *ObjectiveEvidenceTier) { task.State = Cancelled }, false},
		{"no-current-artifact", func(task *Task, _ *ObjectiveEvidenceTier) { task.ArtifactHash = "" }, false},
		{"untrusted-content", func(_ *Task, e *ObjectiveEvidenceTier) { e.VerifiedArtifacts[0].Trust = TrustAgentClaim }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, evidence := capabilityEvidenceFixture()
			tc.modify(&task, &evidence)
			if got := capabilityObjectiveAccepted(task, evidence); got != tc.want {
				t.Fatalf("objective acceptance = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestCapabilityStatsDoesNotCreditClaimsOnlyVerification(t *testing.T) {
	s := setup(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "create-claims-only", "demo", NewTask{
		ID: "claims-only", Title: "Synthetic task", Objective: "Submit fixture", Acceptance: "Review fixture", Budget: 10,
		Verifier: &VerifierSpec{RequiredEvidenceTerms: []string{"tests-pass"}},
	}))
	content := []byte("synthetic artifact")
	submitted := submitCustomResult(t, s, "submit-claims-only", start(t, s, created), content, "tests-pass")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-claims-only", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{
		Hash: submitted.ArtifactHash, Content: content,
	}))
	verified := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-claims-only", "demo", submitted.ID, VerifyTaskInput{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash,
	}))
	if !verified.Passed {
		t.Fatal("fixture must pass its configured evidence-term verifier")
	}
	_ = mustTask(t)(s.Review(ctx, operator, "review-claims-only", "demo", submitted.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "synthetic approval",
	}))
	report, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.CompletedTasks != 1 || report.Summary.DigestVerifiedArtifacts != 1 || report.Summary.VerifierPassed != 1 {
		t.Fatalf("platform facts should still be counted: %+v", report.Summary)
	}
	if report.Summary.ObjectiveVerifiedRate == nil || *report.Summary.ObjectiveVerifiedRate != 0 || report.Summary.MissingObjectiveRecords != 1 || report.SideEffects {
		t.Fatalf("claim-only verifier must not establish objective acceptance: %+v", report.Summary)
	}
	found := false
	for _, agent := range report.Agents {
		if agent.AgentID == mock.ActorID {
			found = true
			if agent.DigestVerifiedArtifacts != 1 || agent.DigestMismatchedOrAbsent != 0 || agent.MissingObjectiveRecords != 1 {
				t.Fatalf("verified bytes and insufficient acceptance evidence are distinct: %+v", agent)
			}
		}
	}
	if !found {
		t.Fatal("submitted artifact's actor missing from statistics")
	}
}

func TestCapabilityStatsReadDoesNotMutateTaskBudgetOrEvents(t *testing.T) {
	s := setup(t)
	task := start(t, s, create(t, s, "stats-readonly"))
	taskBefore := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	viewer := secondHuman(t, s, "stats-readonly-viewer", RoleViewer)
	beforeEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	eventsBefore := must(t, beforeEvents, err)
	beforeBudget, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetBefore := must(t, beforeBudget, err)
	report, err := s.ProjectCapabilityStats(ctx, viewer, "demo")
	if err != nil || report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("read-only report = %+v, error %v", report, err)
	}
	taskAfter := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	var leaseAfter string
	if err := s.db.QueryRowContext(ctx, `SELECT lease_id FROM cc_task WHERE tenant_id=? AND project_id=? AND id=?`,
		operator.TenantID, "demo", task.ID).Scan(&leaseAfter); err != nil {
		t.Fatal(err)
	}
	afterEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	eventsAfter := must(t, afterEvents, err)
	afterBudget, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetAfter := must(t, afterBudget, err)
	if taskAfter.State != taskBefore.State || taskAfter.Version != taskBefore.Version || leaseAfter != task.LeaseID || taskAfter.Usage != taskBefore.Usage || len(eventsAfter) != len(eventsBefore) || budgetBefore != budgetAfter {
		t.Fatal("statistics changed task, lease, budget or events")
	}
}

func TestCapabilityStatsReportsProvenanceAndUnattributedLegacyCompletion(t *testing.T) {
	s := setup(t)
	submitted := submitCustomResult(t, s, "submit-legacy-source", start(t, s, create(t, s, "legacy-source")), []byte("synthetic fixture"), "fixture")
	_ = mustTask(t)(s.Review(ctx, operator, "review-legacy-source", "demo", submitted.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "synthetic approval",
	}))
	// Project reports distinguish the ledger's source from attribution.
	fixtureReport, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil || fixtureReport.StatisticsVersion != CapabilityStatisticsVersion || fixtureReport.Summary.MockFixtureArtifactVersions != 1 || fixtureReport.Summary.UnattributedTerminalTasks != 0 {
		t.Fatalf("fixture attribution/provenance report = %+v, %v", fixtureReport.Summary, err)
	}
	// Mirror the legacy-import source and blank submitter from the migration in
	// this temporary database; an old claimant no longer proves authorship.
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_artifact_version SET source='legacy_import',submitted_by='' WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`,
		operator.TenantID, "demo", submitted.ID, submitted.ArtifactVersion); err != nil {
		t.Fatal(err)
	}
	legacyReport, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if legacyReport.Summary.CompletedTasks != 1 || legacyReport.Summary.MockFixtureArtifactVersions != 0 || legacyReport.Summary.LegacyImportedArtifactVersions != 1 || legacyReport.Summary.UnattributedTerminalTasks != 1 {
		t.Fatalf("legacy project summary = %+v", legacyReport.Summary)
	}
	for _, agent := range legacyReport.Agents {
		if agent.CompletedTasks != 0 || agent.SampleTasks != 0 {
			t.Fatal("legacy completion was assigned to an agent without recorded authorship")
		}
	}
}

func TestCapabilityStatsRejectsDigestForDifferentArtifactHash(t *testing.T) {
	s := setup(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "create-artifact-binding", "demo", NewTask{
		ID: "artifact-binding", Title: "Synthetic task", Objective: "Submit fixture", Acceptance: "Content check", Budget: 10,
		Verifier: &VerifierSpec{RequireArtifactContent: true},
	}))
	content := []byte("original synthetic artifact")
	submitted := submitCustomResult(t, s, "submit-artifact-binding", start(t, s, created), content, "fixture")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-artifact-binding", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{Hash: submitted.ArtifactHash, Content: content}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "verify-artifact-binding", "demo", submitted.ID, VerifyTaskInput{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash,
	}))
	_ = mustTask(t)(s.Review(ctx, operator, "review-artifact-binding", "demo", submitted.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "synthetic approval",
	}))
	// Simulate a mismatched stored content row in the temporary test database.
	// Its own bytes and digest agree, but not with the immutable result's hash.
	different := []byte("different synthetic artifact")
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_artifact_content SET hash=?,size=?,content=? WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`,
		contentHash(different), len(different), different, operator.TenantID, "demo", submitted.ID, submitted.ArtifactVersion); err != nil {
		t.Fatal(err)
	}
	report, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.DigestVerifiedArtifacts != 0 || report.Summary.MissingObjectiveRecords != 1 || report.Summary.ObjectiveVerifiedRate == nil || *report.Summary.ObjectiveVerifiedRate != 0 {
		t.Fatalf("unbound digest must not receive capability credit: %+v", report.Summary)
	}
}

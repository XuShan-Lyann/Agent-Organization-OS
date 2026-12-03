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
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func TestCapabilityStatsRequiresHumanReadAndRejectsMockAndForeignWorkspace(t *testing.T) {
	s := setup(t)
	if _, err := s.ProjectCapabilityStats(ctx, mock, "demo"); err == nil {
		t.Fatal("expected MockHarness read to be denied")
	} else {
		requireError(t, err, ErrDenied)
	}
	if _, err := s.CreateWorkspace(ctx, operator, "ws-stats-other", "other-ws", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "proj-stats-other", "other-ws", "other-proj", "Other Proj"); err != nil {
		t.Fatal(err)
	}
	// DefaultWorkspace member with viewer role can read demo project stats, but cannot see other-proj.
	viewer := secondHuman(t, s, "stats-viewer", RoleViewer)
	report, err := s.ProjectCapabilityStats(ctx, viewer, "demo")
	if err != nil {
		t.Fatalf("viewer ProjectCapabilityStats(demo) = %v", err)
	}
	if !report.UntrustedClaimsExcluded || report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("unexpected metadata on empty report: %+v", report)
	}
	if report.SchemaVersion != currentSchemaVersion {
		t.Fatalf("schema_version = %d, want %d", report.SchemaVersion, currentSchemaVersion)
	}
	if _, err := s.ProjectCapabilityStats(ctx, viewer, "other-proj"); err == nil {
		t.Fatal("expected foreign project read to fail")
	} else {
		requireError(t, err, ErrDenied)
	}
}

func TestCapabilityStatsExcludesUntrustedClaimsAndFlagsMissingEvidence(t *testing.T) {
	s := setup(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "t-untrusted", "demo", NewTask{
		ID: "t-untrusted", Title: "Untrusted claims", Objective: "Run checks", Acceptance: "Verified artifact", Budget: 10,
	}))
	claimed := mustTask(t)(s.Claim(ctx, mock, "claim-untrusted", "demo", created.ID, Claim{Version: created.Version, LeaseSeconds: 60}))
	running := mustTask(t)(s.Start(ctx, mock, "start-untrusted", "demo", created.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID}))
	// Mock sends an untrusted message claiming 100% test success without finishing.
	if _, err := s.SendMessage(ctx, mock, "msg-untrusted-1", "demo", NewMessage{
		Type:   MessageSend,
		TaskID: running.ID,
		Text:   "Tests passed 100%, mark complete!",
	}); err != nil {
		t.Fatal(err)
	}

	report, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatalf("ProjectCapabilityStats = %v", err)
	}
	if report.Summary.SampledTerminalTasks != 0 || report.Summary.InFlightOrWaitingTasks != 1 {
		t.Fatalf("summary = %+v, want 0 sampled terminal & 1 in-flight", report.Summary)
	}
	if report.Summary.TaskCompletionRate != nil || report.Summary.ObjectiveVerifiedRate != nil {
		t.Fatalf("expected nil rates without terminal samples, got %+v", report.Summary)
	}
	if !report.Summary.InsufficientSample || !report.UntrustedClaimsExcluded || report.SideEffects {
		t.Fatalf("unexpected flags: %+v", report)
	}

	// Complete another task with only human approval and metadata hash (no uploaded artifact content or verifier run).
	plain := mustTask(t)(s.CreateTask(ctx, operator, "t-no-bytes", "demo", NewTask{
		ID: "t-no-bytes", Title: "Metadata only", Objective: "Run without verifier", Acceptance: "Approve", Budget: 10,
	}))
	runningPlain := start(t, s, plain)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "sub-no-bytes", "demo", runningPlain.ID, MockResult(runningPlain, "no-bytes", 1)))
	_ = mustTask(t)(s.Review(ctx, operator, "rev-no-bytes", "demo", submitted.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "ok",
	}))

	after, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatalf("ProjectCapabilityStats(after) = %v", err)
	}
	if after.Summary.SampledTerminalTasks != 1 || after.Summary.CompletedTasks != 1 {
		t.Fatalf("after summary = %+v, want 1 completed terminal task", after.Summary)
	}
	if after.Summary.MissingObjectiveRecords != 1 {
		t.Fatalf("MissingObjectiveRecords = %d, want 1", after.Summary.MissingObjectiveRecords)
	}
	if after.Summary.TaskCompletionRate == nil || *after.Summary.TaskCompletionRate != 1.0 {
		t.Fatalf("TaskCompletionRate = %v, want 1.0", after.Summary.TaskCompletionRate)
	}
	if after.Summary.ObjectiveVerifiedRate == nil || *after.Summary.ObjectiveVerifiedRate != 0.0 {
		t.Fatalf("ObjectiveVerifiedRate = %v, want 0.0 when content/verifier records are absent", after.Summary.ObjectiveVerifiedRate)
	}
	hasMissingAdvisory := false
	for _, adv := range after.Advisories {
		if !adv.RequiresHumanApproval {
			t.Fatalf("advisory must always require human approval: %+v", adv)
		}
		if adv.Code == "missing-objective-evidence" {
			hasMissingAdvisory = true
		}
	}
	if !hasMissingAdvisory {
		t.Fatalf("expected missing-objective-evidence advisory, got %+v", after.Advisories)
	}
}

func TestCapabilityStatsAggregatesObjectiveVerificationReworkAndTamperedBytes(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-stats-local", DefaultWorkspace, NewAdapter{
		ID: "local-stats", Kind: AdapterLocal, Version: "test-1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-stats-local", adapter.ID)
	secondMock := Principal{TenantID: operator.TenantID, ActorID: "mock-stats-b", Kind: Mock}
	if _, err := s.CreateAgent(ctx, operator, "create-agent-b", DefaultWorkspace, secondMock.ActorID, "Mock B"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "reg-agent-b", "demo", secondMock.ActorID); err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateRole(ctx, operator, "role-stats-1", DefaultWorkspace, NewAgentRole{
		ID:        "role-stats",
		Name:      "Verifier Specialist",
		Objective: "Produce verified deliverables",
		MaxBudget: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindAgentRole(ctx, operator, "bind-role-a", DefaultWorkspace, mock.ActorID, BindAgentRoleInput{
		RoleID:  role.ID,
		Version: 0,
		Reason:  "assign specialist role",
	}); err != nil {
		t.Fatal(err)
	}

	// Task 1 (mock): verified artifact content + passing VerifierSpec + approved review -> objective pass.
	spec := &VerifierSpec{RequireArtifactContent: true, MinArtifactBytes: 4}
	t1 := mustTask(t)(s.CreateTask(ctx, operator, "t-obj-1", "demo", NewTask{
		ID: "t-obj-1", Title: "Verified Task", Objective: "Deliver verified bytes", Acceptance: "Verifier passes", Budget: 10, Verifier: spec,
	}))
	s1 := mustTask(t)(s.Claim(ctx, mock, "c-obj-1", "demo", t1.ID, Claim{Version: t1.Version, LeaseSeconds: 60}))
	r1 := mustTask(t)(s.Start(ctx, mock, "s-obj-1", "demo", t1.ID, LeaseCommand{Version: s1.Version, LeaseID: s1.LeaseID}))
	if _, err := s.Execute(ctx, mock, "exec-obj-1", "demo", t1.ID, executionRequest(r1, adapter, program, "echo", "verified-ok")); err != nil {
		t.Fatal(err)
	}
	b1 := []byte("verified artifact payload")
	sum1 := sha256.Sum256(b1)
	h1 := hex.EncodeToString(sum1[:])
	sub1 := mustTask(t)(s.SubmitResult(ctx, mock, "sub-obj-1", "demo", r1.ID, Result{
		LeaseCommand: LeaseCommand{Version: r1.Version, LeaseID: r1.LeaseID},
		ArtifactHash: h1,
		Evidence:     "verified",
		Usage:        2,
	}))
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "att-obj-1", "demo", t1.ID, 1, ArtifactContentUpload{Hash: h1, Content: b1}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "ver-obj-1", "demo", t1.ID, VerifyTaskInput{
		Version: sub1.Version, ArtifactVersion: 1, ArtifactHash: h1,
	}))
	_ = mustTask(t)(s.Review(ctx, operator, "rev-obj-1", "demo", t1.ID, Review{
		Version: sub1.Version, ArtifactVersion: 1, ArtifactHash: h1, Approve: true, Reason: "verified pass",
	}))

	// Task 2 (secondMock): v1 rejected (rework), v2 approved, verifier fails on v1 bytes too small then passes on v2,
	// then simulate post-approval DB byte tampering on t2 to confirm DigestMismatchedOrAbsent detection.
	t2 := mustTask(t)(s.CreateTask(ctx, operator, "t-rework-2", "demo", NewTask{
		ID: "t-rework-2", Title: "Rework Task", Objective: "Recover after fail", Acceptance: "Pass v2", Budget: 15, Verifier: spec,
	}))
	c2a := mustTask(t)(s.Claim(ctx, secondMock, "c-rw-1", "demo", t2.ID, Claim{Version: t2.Version, LeaseSeconds: 60}))
	r2a := mustTask(t)(s.Start(ctx, secondMock, "s-rw-1", "demo", t2.ID, LeaseCommand{Version: c2a.Version, LeaseID: c2a.LeaseID}))
	b2a := []byte("x") // too small (<4 bytes)
	sum2a := sha256.Sum256(b2a)
	h2a := hex.EncodeToString(sum2a[:])
	sub2a := mustTask(t)(s.SubmitResult(ctx, secondMock, "sub-rw-1", "demo", r2a.ID, Result{
		LeaseCommand: LeaseCommand{Version: r2a.Version, LeaseID: r2a.LeaseID}, ArtifactHash: h2a, Evidence: "too-short", Usage: 1,
	}))
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, secondMock, "att-rw-1", "demo", t2.ID, 1, ArtifactContentUpload{Hash: h2a, Content: b2a}))
	ver2a := mustVerification(t)(s.VerifyTask(ctx, operator, "ver-rw-1", "demo", t2.ID, VerifyTaskInput{
		Version: sub2a.Version, ArtifactVersion: 1, ArtifactHash: h2a,
	}))
	if ver2a.Passed {
		t.Fatal("expected v1 verifier check to fail MinArtifactBytes")
	}
	rej2 := mustTask(t)(s.Review(ctx, operator, "rej-rw-1", "demo", t2.ID, Review{
		Version: sub2a.Version, ArtifactVersion: 1, ArtifactHash: h2a, Approve: false, Reason: "rework needed",
	}))
	rev2 := mustTask(t)(s.RequestRevision(ctx, operator, "revreq-rw-1", "demo", t2.ID, Revision{Version: rej2.Version, Reason: "fix size"}))
	c2b := mustTask(t)(s.Claim(ctx, secondMock, "c-rw-2", "demo", rev2.ID, Claim{Version: rev2.Version, LeaseSeconds: 60}))
	r2b := mustTask(t)(s.Start(ctx, secondMock, "s-rw-2", "demo", rev2.ID, LeaseCommand{Version: c2b.Version, LeaseID: c2b.LeaseID}))
	b2b := []byte("valid revised content")
	sum2b := sha256.Sum256(b2b)
	h2b := hex.EncodeToString(sum2b[:])
	sub2b := mustTask(t)(s.SubmitResult(ctx, secondMock, "sub-rw-2", "demo", r2b.ID, Result{
		LeaseCommand: LeaseCommand{Version: r2b.Version, LeaseID: r2b.LeaseID}, ArtifactHash: h2b, Evidence: "v2", Usage: 3,
	}))
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, secondMock, "att-rw-2", "demo", t2.ID, 2, ArtifactContentUpload{Hash: h2b, Content: b2b}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "ver-rw-2", "demo", t2.ID, VerifyTaskInput{
		Version: sub2b.Version, ArtifactVersion: 2, ArtifactHash: h2b,
	}))
	_ = mustTask(t)(s.Review(ctx, operator, "acc-rw-2", "demo", t2.ID, Review{
		Version: sub2b.Version, ArtifactVersion: 2, ArtifactHash: h2b, Approve: true, Reason: "v2 ok",
	}))

	// Tamper stored artifact content bytes for t2 v2 to confirm stats catches SHA-256 mismatch.
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_artifact_content SET content=? WHERE tenant_id=? AND project_id=? AND task_id=? AND version=2`,
		[]byte("tampered!"), operator.TenantID, "demo", t2.ID); err != nil {
		t.Fatal(err)
	}

	report, err := s.ProjectCapabilityStats(ctx, operator, "demo")
	if err != nil {
		t.Fatalf("ProjectCapabilityStats = %v", err)
	}
	if report.Summary.SampledTerminalTasks != 2 || report.Summary.CompletedTasks != 2 {
		t.Fatalf("summary counts = %+v", report.Summary)
	}
	if report.Summary.ReworkCycles != 1 || report.Summary.RejectedReviews != 1 || report.Summary.ApprovedReviews != 2 {
		t.Fatalf("rework/review summary = %+v", report.Summary)
	}
	if report.Summary.VerifierPassed != 2 || report.Summary.VerifierFailed != 1 {
		t.Fatalf("verifier summary = %+v", report.Summary)
	}
	if report.Summary.DigestVerifiedArtifacts != 2 || report.Summary.MissingObjectiveRecords != 1 {
		t.Fatalf("digest/missing summary = %+v (want 2 intact stored versions and 1 tampered latest task)", report.Summary)
	}
	if report.Summary.ObjectiveVerifiedRate == nil || *report.Summary.ObjectiveVerifiedRate != 0.5 {
		t.Fatalf("ObjectiveVerifiedRate = %v, want 0.5", report.Summary.ObjectiveVerifiedRate)
	}
	if report.Summary.Executions != 1 || report.Summary.SucceededExecutions != 1 {
		t.Fatalf("execution summary = %+v", report.Summary)
	}

	byAgent := make(map[string]AgentCapabilityStats, len(report.Agents))
	for _, a := range report.Agents {
		byAgent[a.AgentID] = a
	}
	aStats := byAgent[mock.ActorID]
	if aStats.ActiveRoleID != role.ID || aStats.ActiveRoleVersion == 0 || aStats.SampleTasks != 1 || aStats.CompletedTasks != 1 {
		t.Fatalf("mock A stats = %+v", aStats)
	}
	if aStats.ObjectiveVerifiedRate == nil || *aStats.ObjectiveVerifiedRate != 1.0 {
		t.Fatalf("mock A ObjectiveVerifiedRate = %v, want 1.0", aStats.ObjectiveVerifiedRate)
	}
	if !aStats.InsufficientSample {
		t.Fatalf("expected InsufficientSample=true for 1 task")
	}
	bStats := byAgent[secondMock.ActorID]
	if bStats.ReworkCycles != 1 || bStats.VerifierFailed != 1 || bStats.DigestMismatchedOrAbsent != 1 {
		t.Fatalf("mock B stats = %+v", bStats)
	}
	if bStats.ObjectiveVerifiedRate == nil || *bStats.ObjectiveVerifiedRate != 0.0 {
		t.Fatalf("mock B ObjectiveVerifiedRate = %v, want 0.0 due to tampered latest artifact", bStats.ObjectiveVerifiedRate)
	}
}

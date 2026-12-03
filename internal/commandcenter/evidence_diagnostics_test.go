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
	"testing"
)

func TestStrictExitCodeRejectsBooleansStringsFloatsAndNull(t *testing.T) {
	cases := []struct {
		raw       string
		wantValid bool
		wantOK    bool
		wantType  string
	}{
		{raw: `0`, wantValid: true, wantOK: true, wantType: "integer"},
		{raw: `1`, wantValid: true, wantOK: false, wantType: "integer"},
		{raw: `false`, wantValid: false, wantOK: false, wantType: "boolean"},
		{raw: `true`, wantValid: false, wantOK: false, wantType: "boolean"},
		{raw: `"0"`, wantValid: false, wantOK: false, wantType: "string"},
		{raw: `0.0`, wantValid: false, wantOK: false, wantType: "number"},
		{raw: `null`, wantValid: false, wantOK: false, wantType: "null"},
	}
	for _, tc := range cases {
		var code StrictExitCode
		if err := json.Unmarshal([]byte(tc.raw), &code); err != nil {
			t.Fatalf("Unmarshal(%s) = %v", tc.raw, err)
		}
		if code.Valid != tc.wantValid || code.Succeeded() != tc.wantOK || code.RawType != tc.wantType {
			t.Fatalf("Unmarshal(%s) = %+v, want valid=%v ok=%v type=%q", tc.raw, code, tc.wantValid, tc.wantOK, tc.wantType)
		}
	}
}

func TestDiagnoseEvidenceBundleValidatesSourceProtocolFlagsAndCoverage(t *testing.T) {
	expected := SourceIdentity{
		ArtifactVersion: 2,
		ArtifactHash:    "sha256:abc123",
		CommitSHA:       "0123456789abcdef0123456789abcdef01234567",
		PullRequestURL:  "https://example.invalid/org/repo/pull/42",
	}
	items := []AcceptanceCheckItem{
		{ID: "ac-auth", Description: "Revocation blocks execution"},
		{ID: "ac-dag", Description: "Cycle rejected before write"},
	}

	valid := DiagnoseEvidenceBundle(EvidenceDiagnosticInput{
		ExpectedSource:  expected,
		AcceptanceItems: items,
		WorkerReport: &WorkerEvidenceReport{
			Source: expected,
			Commands: []CommandEvidence{
				{Command: "go test ./internal/commandcenter -run TestRevocation", ExitCode: StrictExitCodeInt(0)},
			},
			TestCases: []TestCaseEvidence{
				{Name: "TestRevocation", CommandIndex: 0, Passed: true},
				{Name: "TestCycleRejected", CommandIndex: 0, Passed: true},
			},
			AcceptanceMapping: map[string][]string{
				"ac-auth": {"TestRevocation"},
				"ac-dag":  {"TestCycleRejected"},
			},
		},
		ReviewReport: &ReviewEvidenceReport{
			Protocol:        ReviewEvidenceProtocol,
			Source:          expected,
			ReviewGoals:     true,
			DiffReviewed:    true,
			TestsRerun:      true,
			CoverageChecked: true,
			AcceptanceMapping: map[string][]string{
				"ac-auth": {"TestRevocation"},
				"ac-dag":  {"TestCycleRejected"},
			},
		},
	})
	if !valid.Passed || !valid.ClaimsConsistent || valid.ObjectiveReady || valid.SideEffects || valid.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("valid bundle report = %+v", valid)
	}
	if len(valid.CoveredAcceptance) != 2 || len(valid.UncoveredAcceptance) != 0 {
		t.Fatalf("coverage = covered:%v uncovered:%v", valid.CoveredAcceptance, valid.UncoveredAcceptance)
	}

	// Untrusted JSON payload trying to sneak exit_code: false as 0 + wrong source + missing review flags.
	var sneakyWorker WorkerEvidenceReport
	rawWorker := `{
		"source": {"artifact_version": 1, "artifact_hash": "sha256:wrong", "commit_sha": "deadbeef", "pull_request_url": "https://example.invalid/other"},
		"commands": [{"command": "go test", "exit_code": false}],
		"test_cases": [{"name": "TestRevocation", "command_index": 0, "passed": true}],
		"acceptance_mapping": {"ac-auth": ["TestRevocation"], "ac-unknown": ["TestRevocation"]}
	}`
	if err := json.Unmarshal([]byte(rawWorker), &sneakyWorker); err != nil {
		t.Fatalf("unmarshal worker: %v", err)
	}
	bad := DiagnoseEvidenceBundle(EvidenceDiagnosticInput{
		ExpectedSource:  expected,
		AcceptanceItems: items,
		WorkerReport:    &sneakyWorker,
		ReviewReport: &ReviewEvidenceReport{
			Protocol:        "wrong.protocol/v0",
			Source:          SourceIdentity{ArtifactVersion: 9, ArtifactHash: "sha256:stale"},
			ReviewGoals:     true,
			DiffReviewed:    false,
			TestsRerun:      false,
			CoverageChecked: false,
			AcceptanceMapping: map[string][]string{
				"ac-auth": {"TestRevocation"},
			},
		},
	})
	if bad.Passed || bad.ClaimsConsistent || bad.ObjectiveReady || bad.SideEffects {
		t.Fatalf("bad bundle unexpectedly passed: %+v", bad)
	}
	codes := make(map[string]bool, len(bad.Findings))
	for _, f := range bad.Findings {
		codes[f.Code] = true
	}
	for _, want := range []string{
		FindingSourceIdentityMismatch,
		FindingInvalidExitCode,
		FindingUnknownAcceptanceMapping,
		FindingMappedTestCommandFailed,
		FindingUncoveredAcceptanceItem,
		FindingInvalidReviewProtocol,
		FindingReviewSourceMismatch,
		FindingMissingReviewFlag,
		FindingReviewMappedTestMissing,
		FindingReviewUncoveredAcceptance,
	} {
		if !codes[want] {
			t.Fatalf("missing expected finding %q in %+v", want, bad.Findings)
		}
	}
}

func TestDiagnoseTaskEvidenceIsReadOnlyAndRequiresObjectiveVerification(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store

	created := mustTask(t)(s.CreateTask(ctx, operator, "create-diag-task", "demo", NewTask{
		ID:         "diag-task",
		Title:      "Evidence diagnostics task",
		Objective:  "Verify read-only evidence mapping without altering governance",
		Acceptance: "Verified artifact and acceptance tests",
		Budget:     20,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			RequiredEvidenceTerms:  []string{"unit-tests"},
		},
	}))
	running := start(t, s, created)

	payload1 := []byte("artifact revision one")
	hash1 := contentHash(payload1)
	submitted1 := mustTask(t)(s.SubmitResult(ctx, mock, "submit-diag-1", "demo", running.ID, Result{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		ArtifactHash: hash1,
		Evidence:     "unit-tests",
		Usage:        1,
	}))

	workerClaim := &WorkerEvidenceReport{
		Source: SourceIdentity{ArtifactVersion: 1, ArtifactHash: hash1},
		Commands: []CommandEvidence{
			{Command: "go test ./internal/commandcenter", ExitCode: StrictExitCodeInt(0)},
		},
		TestCases: []TestCaseEvidence{
			{Name: "TestUnit", CommandIndex: 0, Passed: true},
		},
		AcceptanceMapping: map[string][]string{
			"ac-1": {"TestUnit"},
		},
	}
	items := []AcceptanceCheckItem{{ID: "ac-1", Description: "Unit test verified"}}

	// Mock cannot read TaskFacts or run DiagnoseTaskEvidence (Human-only read).
	if _, err := s.DiagnoseTaskEvidence(ctx, mock, "demo", submitted1.ID, TaskEvidenceDiagnosticRequest{
		AcceptanceItems: items,
		WorkerReport:    workerClaim,
	}); err != ErrDenied {
		t.Fatalf("DiagnoseTaskEvidence(mock) err = %v, want ErrDenied", err)
	}

	viewer := secondHuman(t, s, "diag-viewer", RoleViewer)
	eventsBefore, err := s.Events(ctx, viewer, "demo", 0, 100)
	eventsBefore = must(t, eventsBefore, err)

	// Even though workerClaim is internally consistent, objective artifact content + verification are missing!
	beforeVerify, err := s.DiagnoseTaskEvidence(ctx, viewer, "demo", submitted1.ID, TaskEvidenceDiagnosticRequest{
		AcceptanceItems: items,
		WorkerReport:    workerClaim,
	})
	if err != nil {
		t.Fatalf("DiagnoseTaskEvidence(beforeVerify) = %v", err)
	}
	if !beforeVerify.ClaimsConsistent || beforeVerify.ObjectiveReady || beforeVerify.Passed || beforeVerify.SideEffects {
		t.Fatalf("beforeVerify = %+v, want ClaimsConsistent=true ObjectiveReady=false Passed=false SideEffects=false", beforeVerify)
	}
	if beforeVerify.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("Authority = %q", beforeVerify.Authority)
	}

	// Confirm read-only: zero new events and task stays awaiting_review.
	eventsAfter, err := s.Events(ctx, viewer, "demo", 0, 100)
	eventsAfter = must(t, eventsAfter, err)
	if len(eventsAfter) != len(eventsBefore) {
		t.Fatalf("DiagnoseTaskEvidence mutated events: before=%d after=%d", len(eventsBefore), len(eventsAfter))
	}
	taskAfter := mustTask(t)(s.GetTask(ctx, viewer, "demo", submitted1.ID))
	if taskAfter.State != AwaitingReview || taskAfter.Version != submitted1.Version {
		t.Fatalf("DiagnoseTaskEvidence mutated task: %+v", taskAfter)
	}

	// Upload artifact content and run platform verifier, then verify DiagnoseTaskEvidence reports ObjectiveReady=true
	// while still never completing the task.
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-diag-1", "demo", submitted1.ID, 1, ArtifactContentUpload{
		Hash:    hash1,
		Content: payload1,
	}))
	verRec := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-diag-1", "demo", submitted1.ID, VerifyTaskInput{
		Version:         submitted1.Version,
		ArtifactVersion: 1,
		ArtifactHash:    hash1,
	}))
	if !verRec.Passed {
		t.Fatalf("VerifyTask failed: %+v", verRec)
	}

	afterVerify, err := s.DiagnoseTaskEvidence(ctx, viewer, "demo", submitted1.ID, TaskEvidenceDiagnosticRequest{
		AcceptanceItems: items,
		WorkerReport:    workerClaim,
	})
	if err != nil {
		t.Fatalf("DiagnoseTaskEvidence(afterVerify) = %v", err)
	}
	if !afterVerify.Passed || !afterVerify.ClaimsConsistent || !afterVerify.ObjectiveReady || afterVerify.SideEffects {
		t.Fatalf("afterVerify = %+v, want Passed=true ClaimsConsistent=true ObjectiveReady=true", afterVerify)
	}
	taskStillAwaiting := mustTask(t)(s.GetTask(ctx, viewer, "demo", submitted1.ID))
	if taskStillAwaiting.State != AwaitingReview {
		t.Fatalf("DiagnoseTaskEvidence must not advance state: got %s", taskStillAwaiting.State)
	}

	// Reject v1, request revision, submit v2 + verify v2 -> DiagnoseTaskEvidence surfaces stale v1 review binding.
	rejected := mustTask(t)(s.Review(ctx, operator, "review-reject-diag-1", "demo", submitted1.ID, Review{
		Version:         submitted1.Version,
		ArtifactVersion: 1,
		ArtifactHash:    hash1,
		Approve:         false,
		Reason:          "needs revision",
	}))
	revised := mustTask(t)(s.RequestRevision(ctx, operator, "revise-diag-1", "demo", submitted1.ID, Revision{
		Version: rejected.Version,
		Reason:  "submit v2",
	}))
	claimed2 := mustTask(t)(s.Claim(ctx, mock, "claim-diag-2", "demo", revised.ID, Claim{Version: revised.Version, LeaseSeconds: 60}))
	running2 := mustTask(t)(s.Start(ctx, mock, "start-diag-2", "demo", revised.ID, LeaseCommand{Version: claimed2.Version, LeaseID: claimed2.LeaseID}))
	payload2 := []byte("artifact revision two")
	hash2 := contentHash(payload2)
	submitted2 := mustTask(t)(s.SubmitResult(ctx, mock, "submit-diag-2", "demo", running2.ID, Result{
		LeaseCommand: LeaseCommand{Version: running2.Version, LeaseID: running2.LeaseID},
		ArtifactHash: hash2,
		Evidence:     "unit-tests",
		Usage:        1,
	}))
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-diag-2", "demo", submitted2.ID, 2, ArtifactContentUpload{
		Hash:    hash2,
		Content: payload2,
	}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "verify-diag-2", "demo", submitted2.ID, VerifyTaskInput{
		Version:         submitted2.Version,
		ArtifactVersion: 2,
		ArtifactHash:    hash2,
	}))

	workerClaimV2 := &WorkerEvidenceReport{
		Source: SourceIdentity{ArtifactVersion: 2, ArtifactHash: hash2},
		Commands: []CommandEvidence{
			{Command: "go test ./internal/commandcenter", ExitCode: StrictExitCodeInt(0)},
		},
		TestCases: []TestCaseEvidence{
			{Name: "TestUnit", CommandIndex: 0, Passed: true},
		},
		AcceptanceMapping: map[string][]string{
			"ac-1": {"TestUnit"},
		},
	}
	v2Diag, err := s.DiagnoseTaskEvidence(ctx, viewer, "demo", submitted2.ID, TaskEvidenceDiagnosticRequest{
		AcceptanceItems: items,
		WorkerReport:    workerClaimV2,
	})
	if err != nil {
		t.Fatalf("DiagnoseTaskEvidence(v2) = %v", err)
	}
	if !v2Diag.ObjectiveReady || v2Diag.Passed {
		t.Fatalf("v2Diag = %+v, want ObjectiveReady=true and Passed=false due to stale v1 review finding", v2Diag)
	}
	if len(v2Diag.StaleReviewVersions) != 1 || v2Diag.StaleReviewVersions[0] != 1 {
		t.Fatalf("StaleReviewVersions = %v, want [1]", v2Diag.StaleReviewVersions)
	}
}

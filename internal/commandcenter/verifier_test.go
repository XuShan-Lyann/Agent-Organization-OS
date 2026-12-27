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
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustVerification(t *testing.T) func(VerificationRecord, error) VerificationRecord {
	return func(value VerificationRecord, err error) VerificationRecord {
		t.Helper()
		return must(t, value, err)
	}
}

func claimAndStart(t *testing.T, s *Store, keyPrefix string, task Task) Task {
	t.Helper()
	claimed := mustTask(t)(s.Claim(ctx, mock, "claim-"+keyPrefix, "demo", task.ID, Claim{task.Version, 60}))
	return mustTask(t)(s.Start(ctx, mock, "start-"+keyPrefix, "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID}))
}

func submitCustomResult(t *testing.T, s *Store, key string, task Task, content []byte, evidence string) Task {
	t.Helper()
	return mustTask(t)(s.SubmitResult(ctx, mock, key, "demo", task.ID, Result{
		LeaseCommand: LeaseCommand{Version: task.Version, LeaseID: task.LeaseID},
		ArtifactHash: contentHash(content),
		Evidence:     evidence,
		Usage:        1,
	}))
}

func TestVerifierGateBlocksApprovalUntilRulesAndContentPass(t *testing.T) {
	s := setup(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "create-verified", "demo", NewTask{
		ID:         "verified-task",
		Title:      "Verified task",
		Objective:  "Produce verifiable bytes",
		Acceptance: "Artifact content + evidence terms",
		Budget:     10,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       16,
			RequiredEvidenceTerms:  []string{"unit-tests", "coverage"},
		},
	}))
	if created.Verifier == nil || !created.Verifier.RequireArtifactContent || created.Verifier.MinArtifactBytes != 16 {
		t.Fatalf("created.Verifier = %+v", created.Verifier)
	}
	fetched := mustTask(t)(s.GetTask(ctx, operator, "demo", created.ID))
	if fetched.Verifier == nil || len(fetched.Verifier.RequiredEvidenceTerms) != 2 {
		t.Fatalf("fetched.Verifier = %+v", fetched.Verifier)
	}
	page, err := s.TaskGraphPage(ctx, operator, "demo", "", 10)
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].Verifier == nil {
		t.Fatalf("graph tasks=%+v err=%v", page.Tasks, err)
	}

	running := start(t, s, created)
	shortContent := []byte("too short")
	firstSubmit := submitCustomResult(t, s, "submit-1", running, shortContent, "only partial note")

	_, err = s.Review(ctx, operator, "approve-unverified", "demo", created.ID, Review{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
		Approve:         true,
		Reason:          "should be blocked",
	})
	requireError(t, err, ErrVerification)

	viewer := secondHuman(t, s, "verifier-viewer", RoleViewer)
	_, err = s.VerifyTask(ctx, viewer, "verify-viewer", "demo", created.ID, VerifyTaskInput{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
	})
	requireError(t, err, ErrDenied)

	_, err = s.VerifyTask(ctx, mock, "verify-mock", "demo", created.ID, VerifyTaskInput{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
	})
	requireError(t, err, ErrDenied)

	reviewer := secondHuman(t, s, "verifier-reviewer", RoleReviewer)
	failedRec := mustVerification(t)(s.VerifyTask(ctx, reviewer, "verify-fail-1", "demo", created.ID, VerifyTaskInput{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
	}))
	if failedRec.Passed || failedRec.Sequence != 1 || len(failedRec.Checks) != 2 {
		t.Fatalf("failedRec = %+v", failedRec)
	}

	_, err = s.Review(ctx, operator, "approve-after-fail", "demo", created.ID, Review{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
		Approve:         true,
		Reason:          "still blocked",
	})
	requireError(t, err, ErrVerification)

	rejected := mustTask(t)(s.Review(ctx, reviewer, "reject-1", "demo", created.ID, Review{
		Version:         firstSubmit.Version,
		ArtifactVersion: firstSubmit.ArtifactVersion,
		ArtifactHash:    firstSubmit.ArtifactHash,
		Approve:         false,
		Reason:          "upload complete artifact and evidence",
	}))
	reopened := mustTask(t)(s.RequestRevision(ctx, operator, "revise-1", "demo", created.ID, Revision{
		Version: rejected.Version,
		Reason:  "retry with full artifact",
	}))
	reclaimed := claimAndStart(t, s, "rev2-"+created.ID, reopened)

	goodContent := []byte("verified artifact payload >= 16 bytes")
	secondSubmit := submitCustomResult(t, s, "submit-2", reclaimed, goodContent, "unit-tests passed\ncoverage=94%")

	_, err = s.Review(ctx, reviewer, "approve-before-content", "demo", created.ID, Review{
		Version:         secondSubmit.Version,
		ArtifactVersion: secondSubmit.ArtifactVersion,
		ArtifactHash:    secondSubmit.ArtifactHash,
		Approve:         true,
		Reason:          "content not uploaded yet",
	})
	requireError(t, err, ErrVerification)

	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-v2", "demo", created.ID, secondSubmit.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(goodContent),
		Content: goodContent,
	}))

	verifyInput := VerifyTaskInput{
		Version:         secondSubmit.Version,
		ArtifactVersion: secondSubmit.ArtifactVersion,
		ArtifactHash:    secondSubmit.ArtifactHash,
	}
	passedRec := mustVerification(t)(s.VerifyTask(ctx, reviewer, "verify-pass-2", "demo", created.ID, verifyInput))
	if !passedRec.Passed || passedRec.Sequence != 2 || len(passedRec.Checks) != 2 {
		t.Fatalf("passedRec = %+v", passedRec)
	}
	replayed := mustVerification(t)(s.VerifyTask(ctx, reviewer, "verify-pass-2", "demo", created.ID, verifyInput))
	if replayed.ID != passedRec.ID || !replayed.Passed {
		t.Fatalf("replayed = %+v, want %+v", replayed, passedRec)
	}
	_, err = s.VerifyTask(ctx, reviewer, "verify-pass-2", "demo", created.ID, VerifyTaskInput{
		Version:         secondSubmit.Version,
		ArtifactVersion: 1,
		ArtifactHash:    secondSubmit.ArtifactHash,
	})
	requireError(t, err, ErrConflict)

	completed := mustTask(t)(s.Review(ctx, reviewer, "approve-verified", "demo", created.ID, Review{
		Version:         secondSubmit.Version,
		ArtifactVersion: secondSubmit.ArtifactVersion,
		ArtifactHash:    secondSubmit.ArtifactHash,
		Approve:         true,
		Reason:          "verified and approved",
	}))
	if completed.State != Completed {
		t.Fatalf("state = %s, want completed", completed.State)
	}

	history := mustDeliverables(t)(s.TaskDeliverables(ctx, operator, "demo", created.ID))
	if len(history.Verifications) != 2 || history.Verifications[0].Passed || !history.Verifications[1].Passed {
		t.Fatalf("history.Verifications = %+v", history.Verifications)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "task.verification_failed") || !hasEventType(events, "task.verified") {
		t.Fatalf("expected verification events in %+v", events)
	}
}

func TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash(t *testing.T) {
	s := setup(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "create-rev-stale", "demo", NewTask{
		ID:         "rev-stale-task",
		Title:      "Revision invalidates verification",
		Objective:  "Verify per artifact version",
		Acceptance: "Each artifact version verified",
		Budget:     10,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			RequiredEvidenceTerms:  []string{"check:ok"},
		},
	}))
	payload := []byte("identical-payload-across-revisions")
	running := start(t, s, created)
	v1 := submitCustomResult(t, s, "submit-v1", running, payload, "check:ok")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-v1", "demo", created.ID, v1.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(payload),
		Content: payload,
	}))
	ver1 := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-v1", "demo", created.ID, VerifyTaskInput{
		Version:         v1.Version,
		ArtifactVersion: v1.ArtifactVersion,
		ArtifactHash:    v1.ArtifactHash,
	}))
	if !ver1.Passed {
		t.Fatalf("ver1 = %+v", ver1)
	}

	rejected := mustTask(t)(s.Review(ctx, operator, "reject-v1", "demo", created.ID, Review{
		Version:         v1.Version,
		ArtifactVersion: v1.ArtifactVersion,
		ArtifactHash:    v1.ArtifactHash,
		Approve:         false,
		Reason:          "human asked for second revision",
	}))
	reopened := mustTask(t)(s.RequestRevision(ctx, operator, "request-v2", "demo", created.ID, Revision{
		Version: rejected.Version,
		Reason:  "re-submit",
	}))
	reclaimed := claimAndStart(t, s, "rev2-"+created.ID, reopened)
	v2 := submitCustomResult(t, s, "submit-v2", reclaimed, payload, "check:ok")
	if v2.ArtifactVersion != 2 || v2.ArtifactHash != v1.ArtifactHash {
		t.Fatalf("v2 = %+v, v1 = %+v", v2, v1)
	}

	_, err := s.Review(ctx, operator, "approve-stale-v1", "demo", created.ID, Review{
		Version:         v2.Version,
		ArtifactVersion: v2.ArtifactVersion,
		ArtifactHash:    v2.ArtifactHash,
		Approve:         true,
		Reason:          "v1 verification must not carry over to v2",
	})
	requireError(t, err, ErrVerification)

	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-v2", "demo", created.ID, v2.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(payload),
		Content: payload,
	}))
	ver2 := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-v2", "demo", created.ID, VerifyTaskInput{
		Version:         v2.Version,
		ArtifactVersion: v2.ArtifactVersion,
		ArtifactHash:    v2.ArtifactHash,
	}))
	if !ver2.Passed || ver2.ArtifactVersion != 2 {
		t.Fatalf("ver2 = %+v", ver2)
	}
	completed := mustTask(t)(s.Review(ctx, operator, "approve-v2", "demo", created.ID, Review{
		Version:         v2.Version,
		ArtifactVersion: v2.ArtifactVersion,
		ArtifactHash:    v2.ArtifactHash,
		Approve:         true,
		Reason:          "v2 freshly verified",
	}))
	if completed.State != Completed {
		t.Fatalf("state = %s, want completed", completed.State)
	}
}

func TestVerifierAdapterCheckRunsDeclaredProgramAndRedactsOutput(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-verifier", DefaultWorkspace, NewAdapter{
		ID:           "local-verifier",
		Kind:         AdapterLocal,
		Version:      "test-1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-verifier", adapter.ID)

	_, err = s.CreateTask(ctx, operator, "bad-empty-spec", "demo", NewTask{
		ID: "bad-empty", Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 2,
		Verifier: &VerifierSpec{},
	})
	requireError(t, err, ErrInvalid)

	_, err = s.CreateTask(ctx, operator, "bad-missing-adapter", "demo", NewTask{
		ID: "bad-adapter", Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 2,
		Verifier: &VerifierSpec{AdapterCheck: &VerifierAdapterCheck{AdapterID: "missing", Argv: []string{program, "echo", "ok"}}},
	})
	requireError(t, err, ErrNotFound)

	_, err = s.CreateTask(ctx, operator, "bad-unlisted-program", "demo", NewTask{
		ID: "bad-prog", Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 2,
		Verifier: &VerifierSpec{AdapterCheck: &VerifierAdapterCheck{AdapterID: adapter.ID, Argv: []string{filepath.Join(root, "other"), "echo"}}},
	})
	requireError(t, err, ErrDenied)

	failTask := mustTask(t)(s.CreateTask(ctx, operator, "create-adapter-fail", "demo", NewTask{
		ID: "adapter-fail", Title: "Adapter fail", Objective: "Run failing check", Acceptance: "Exit 0", Budget: 5,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:        adapter.ID,
				Argv:             []string{program, "fail", "3"},
				ExpectedExitCode: 0,
			},
		},
	}))
	failSubmitted := submitCustomResult(t, s, "submit-fail", start(t, s, failTask), []byte("fail"), "done")
	failRec := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-adapter-fail", "demo", failTask.ID, VerifyTaskInput{
		Version:         failSubmitted.Version,
		ArtifactVersion: failSubmitted.ArtifactVersion,
		ArtifactHash:    failSubmitted.ArtifactHash,
	}))
	if failRec.Passed || failRec.ExitCode != 3 || failRec.AdapterID != adapter.ID {
		t.Fatalf("failRec = %+v", failRec)
	}
	_, err = s.Review(ctx, operator, "approve-adapter-fail", "demo", failTask.ID, Review{
		Version: failSubmitted.Version, ArtifactVersion: failSubmitted.ArtifactVersion, ArtifactHash: failSubmitted.ArtifactHash, Approve: true, Reason: "no",
	})
	requireError(t, err, ErrVerification)

	missTermTask := mustTask(t)(s.CreateTask(ctx, operator, "create-adapter-miss-term", "demo", NewTask{
		ID: "adapter-miss-term", Title: "Adapter term mismatch", Objective: "Check output terms", Acceptance: "Contains token", Budget: 5,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:           adapter.ID,
				Argv:                []string{program, "echo", "only-partial"},
				ExpectedExitCode:    0,
				RequiredOutputTerms: []string{"required-sentinel"},
			},
		},
	}))
	missSubmitted := submitCustomResult(t, s, "submit-miss", start(t, s, missTermTask), []byte("miss"), "done")
	missRec := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-adapter-miss", "demo", missTermTask.ID, VerifyTaskInput{
		Version:         missSubmitted.Version,
		ArtifactVersion: missSubmitted.ArtifactVersion,
		ArtifactHash:    missSubmitted.ArtifactHash,
	}))
	if missRec.Passed || missRec.ExitCode != 0 {
		t.Fatalf("missRec = %+v", missRec)
	}

	okTask := mustTask(t)(s.CreateTask(ctx, operator, "create-adapter-ok", "demo", NewTask{
		ID: "adapter-ok", Title: "Adapter pass", Objective: "Run passing check", Acceptance: "Exit 0", Budget: 5,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:           adapter.ID,
				Argv:                []string{program, "echo", "verifier-ok", "ccpat_abcdefghijklmnop"},
				ExpectedExitCode:    0,
				RequiredOutputTerms: []string{"verifier-ok"},
			},
		},
	}))
	okSubmitted := submitCustomResult(t, s, "submit-ok", start(t, s, okTask), []byte("ok"), "done")
	okRec := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-adapter-ok", "demo", okTask.ID, VerifyTaskInput{
		Version:         okSubmitted.Version,
		ArtifactVersion: okSubmitted.ArtifactVersion,
		ArtifactHash:    okSubmitted.ArtifactHash,
	}))
	if !okRec.Passed || okRec.ExitCode != 0 || okRec.AdapterID != adapter.ID {
		t.Fatalf("okRec = %+v", okRec)
	}
	if !strings.Contains(okRec.Output, "verifier-ok") || strings.Contains(okRec.Output, "ccpat_abcdefghijklmnop") {
		t.Fatalf("adapter verifier output was not properly redacted: %q", okRec.Output)
	}
	completed := mustTask(t)(s.Review(ctx, operator, "approve-adapter-ok", "demo", okTask.ID, Review{
		Version: okSubmitted.Version, ArtifactVersion: okSubmitted.ArtifactVersion, ArtifactHash: okSubmitted.ArtifactHash, Approve: true, Reason: "adapter verified",
	}))
	if completed.State != Completed {
		t.Fatalf("state = %s, want completed", completed.State)
	}
}

func TestVerifierHTTPAndSchemaMigrationFromVersion21(t *testing.T) {
	path := filepath.Join(t.TempDir(), "verifier-migration.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	payload := []byte("verified over HTTP")
	created := mustTask(t)(s.CreateTask(ctx, operator, "create-http-verified", "demo", NewTask{
		ID: "http-verified", Title: "HTTP verified", Objective: "HTTP verify flow", Acceptance: "Pass verifier", Budget: 5,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			RequiredEvidenceTerms:  []string{"checks:green"},
		},
	}))
	running := start(t, s, created)
	submitted := submitCustomResult(t, s, "submit-http", running, payload, "checks:green")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-http", "demo", created.ID, submitted.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(payload),
		Content: payload,
	}))

	// Downgrade to simulated v21 database to exercise v21 -> v22 migration.
	for _, stmt := range []string{`DROP TABLE cc_verification_record`, `DROP TABLE cc_task_verifier`, `PRAGMA user_version = 21`} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	fkRows, err := reopened.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		t.Fatal("unexpected foreign_key_check violation after v21->v22 migration")
	}

	// Simulate creating a verifier-gated task post-migration and exercising HTTP routes.
	postTask := mustTask(t)(reopened.CreateTask(ctx, operator, "create-post-mig", "demo", NewTask{
		ID: "post-mig", Title: "Post migration", Objective: "Verify via HTTP", Acceptance: "Pass", Budget: 5,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			RequiredEvidenceTerms:  []string{"checks:green"},
		},
	}))
	postSubmitted := submitCustomResult(t, reopened, "submit-post", start(t, reopened, postTask), payload, "checks:green")
	_ = mustReceipt(t)(reopened.AttachArtifactContent(ctx, mock, "attach-post", "demo", postTask.ID, postSubmitted.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(payload),
		Content: payload,
	}))

	reviewer := secondHuman(t, reopened, "http-ver-reviewer", RoleReviewer)
	handler := NewHTTPHandler(reopened, func(r *http.Request) (Principal, error) {
		return reviewer, nil
	})

	reviewBody, _ := json.Marshal(Review{
		Version:         postSubmitted.Version,
		ArtifactVersion: postSubmitted.ArtifactVersion,
		ArtifactHash:    postSubmitted.ArtifactHash,
		Approve:         true,
		Reason:          "before verification",
	})
	blockedReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+postTask.ID+"/review", bytes.NewReader(reviewBody))
	blockedReq.Header.Set("Content-Type", "application/json")
	blockedReq.Header.Set("Idempotency-Key", "http-review-blocked")
	blockedRec := httptest.NewRecorder()
	handler.ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusConflict || !strings.Contains(blockedRec.Body.String(), `"verification_failed"`) {
		t.Fatalf("blocked status=%d body=%s", blockedRec.Code, blockedRec.Body.String())
	}

	verifyBody, _ := json.Marshal(VerifyTaskInput{
		Version:         postSubmitted.Version,
		ArtifactVersion: postSubmitted.ArtifactVersion,
		ArtifactHash:    postSubmitted.ArtifactHash,
	})
	verifyReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+postTask.ID+"/verify", bytes.NewReader(verifyBody))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.Header.Set("Idempotency-Key", "http-verify")
	verifyRec := httptest.NewRecorder()
	handler.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", verifyRec.Code, verifyRec.Body.String())
	}
	var gotRecord VerificationRecord
	if err := json.Unmarshal(verifyRec.Body.Bytes(), &gotRecord); err != nil {
		t.Fatal(err)
	}
	if !gotRecord.Passed || gotRecord.TaskVersion != postSubmitted.Version {
		t.Fatalf("gotRecord = %+v", gotRecord)
	}

	okReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+postTask.ID+"/review", bytes.NewReader(reviewBody))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("Idempotency-Key", "http-review-ok")
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", okRec.Code, okRec.Body.String())
	}

	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	if !allowed[http.MethodPost+" "+"/v1/projects/{project}/tasks/{task}/verify"] {
		t.Fatal("verify route is not host-allowlisted")
	}
}

func TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy(t *testing.T) {
	s := setup(t)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }

	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "ver-pol-adp", DefaultWorkspace, NewAdapter{
		ID:           "local-ver-pol",
		Kind:         AdapterLocal,
		Version:      "test-1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "ver-pol-health", adapter.ID)

	spec := &VerifierSpec{
		AdapterCheck: &VerifierAdapterCheck{
			AdapterID:           adapter.ID,
			Argv:                []string{program, "echo", "policy-check-ok"},
			ExpectedExitCode:    0,
			RequiredOutputTerms: []string{"policy-check-ok"},
		},
	}
	lowTask := mustTask(t)(s.CreateTask(ctx, operator, "ver-pol-low", "demo", NewTask{
		ID: "ver-pol-low", Title: "Low budget", Objective: "Check", Acceptance: "Exit 0", Budget: 5, Verifier: spec,
	}))
	lowSubmitted := submitCustomResult(t, s, "ver-pol-low-sub", start(t, s, lowTask), []byte("ok"), "done")

	highTask := mustTask(t)(s.CreateTask(ctx, operator, "ver-pol-high", "demo", NewTask{
		ID: "ver-pol-high", Title: "High budget", Objective: "Check", Acceptance: "Exit 0", Budget: 50, Verifier: spec,
	}))
	highSubmitted := submitCustomResult(t, s, "ver-pol-high-sub", start(t, s, highTask), []byte("ok"), "done")

	// Restrict execution.start to local adapters, budget <= 10, max 1/min.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-ver-exec-1", NewTenantPolicy{
		ID:                  "pol-ver-exec",
		WorkspaceID:         DefaultWorkspace,
		Action:              PolicyActionExecutionStart,
		Effect:              PolicyEffectAllow,
		MaxBudgetCents:      10,
		MaxRatePerMinute:    1,
		AllowedAdapterKinds: []AdapterKind{AdapterLocal},
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy: %v", err)
	}

	// Over-budget task verification must be denied without consuming rate quota.
	_, err = s.VerifyTask(ctx, operator, "verify-high-blocked", "demo", highTask.ID, VerifyTaskInput{
		Version:         highSubmitted.Version,
		ArtifactVersion: highSubmitted.ArtifactVersion,
		ArtifactHash:    highSubmitted.ArtifactHash,
	})
	requireError(t, err, ErrDenied)

	// In-policy verification runs and consumes 1 rate slot in cc_shared_rate_quota.
	rec1 := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-low-1", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	}))
	if !rec1.Passed {
		t.Fatalf("expected low-budget verification pass, got %+v", rec1)
	}

	// Exact idempotent replay returns stored verification without failing rate limit.
	replay := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-low-1", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	}))
	if replay.ID != rec1.ID {
		t.Fatalf("replay ID=%q want=%q", replay.ID, rec1.ID)
	}

	// Fresh verification within same minute window hits persisted rate limit.
	_, err = s.VerifyTask(ctx, operator, "verify-low-rate-limited", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	})
	requireError(t, err, ErrDenied)

	// Next window admits if kind matches, and blocks when AllowedAdapterKinds excludes local.
	now = now.Add(61 * time.Second)
	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-ver-exec-ssh", NewTenantPolicy{
		ID:                  "pol-ver-exec",
		WorkspaceID:         DefaultWorkspace,
		Action:              PolicyActionExecutionStart,
		Effect:              PolicyEffectAllow,
		MaxBudgetCents:      10,
		MaxRatePerMinute:    1,
		AllowedAdapterKinds: []AdapterKind{AdapterSSH},
		Version:             1,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy ssh-only: %v", err)
	}
	_, err = s.VerifyTask(ctx, operator, "verify-low-kind-blocked", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	})
	requireError(t, err, ErrDenied)

	// Explicit deny blocks fresh AdapterCheck while preserving prior idempotent replays.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-ver-exec-deny", NewTenantPolicy{
		ID:          "pol-ver-exec",
		WorkspaceID: DefaultWorkspace,
		Action:      PolicyActionExecutionStart,
		Effect:      PolicyEffectDeny,
		Version:     2,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy deny: %v", err)
	}
	_, err = s.VerifyTask(ctx, operator, "verify-low-denied", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	})
	requireError(t, err, ErrDenied)
	replayAfterDeny := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-low-1", "demo", lowTask.ID, VerifyTaskInput{
		Version:         lowSubmitted.Version,
		ArtifactVersion: lowSubmitted.ArtifactVersion,
		ArtifactHash:    lowSubmitted.ArtifactHash,
	}))
	if replayAfterDeny.ID != rec1.ID {
		t.Fatalf("replayAfterDeny ID=%q want=%q", replayAfterDeny.ID, rec1.ID)
	}
}

const verifierSleepAppendSource = `package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		os.Exit(2)
	}
	f, err := os.OpenFile(os.Args[1], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(3)
	}
	if _, err := fmt.Fprintln(f, "run"); err != nil {
		_ = f.Close()
		fmt.Println("write:", err)
		os.Exit(4)
	}
	if err := f.Close(); err != nil {
		fmt.Println("close:", err)
		os.Exit(5)
	}
	ms, _ := strconv.Atoi(os.Args[2])
	time.Sleep(time.Duration(ms) * time.Millisecond)
	fmt.Println("verifier-ok")
}
`

func buildVerifierSleepAppendProgram(t *testing.T, destDir string) string {
	t.Helper()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(src, []byte(verifierSleepAppendSource), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(destDir, "verify-sleep-append"+executableSuffix())
	cmd := exec.Command("go", "build", "-o", out, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if combined, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("verifier helper build unavailable: %v: %s", err, combined)
	}
	return out
}

func waitForAdapterActive(t *testing.T, s *Store, adapterID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, bp := range s.Backpressure() {
			if bp.AdapterID == adapterID && bp.Active > 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("adapter %s did not become active in time", adapterID)
}

func TestVerifierConcurrentSameKeyExecutesAdapterOnce(t *testing.T) {
	t.Run("five HTTP concurrent rounds coalesce and charge once", func(t *testing.T) {
		s := setup(t)
		now := time.Unix(1_700_001_000, 0)
		s.now = func() time.Time { return now }

		root := t.TempDir()
		program := buildVerifierSleepAppendProgram(t, root)
		caps := localCapabilities()
		caps.MaxConcurrency = 2
		adapter, adpErr := s.RegisterAdapter(ctx, operator, "ver-once-adp", DefaultWorkspace, NewAdapter{
			ID:             "ver-once-adp",
			Kind:           AdapterLocal,
			Version:        "test-1",
			Capabilities:   caps,
			SubscriptionID: "ver-once-sub",
			Local:          &LocalAdapterConfig{Root: root, Programs: []string{program}},
		})
		adapter = must(t, adapter, adpErr)
		adapter = checkHealth(t, s, "ver-once-health", adapter.ID)

		if _, err := s.SetSubscriptionQuota(ctx, operator, "ver-once-quota", DefaultWorkspace, "ver-once-sub", NewSubscriptionQuota{
			MaxConcurrency: 2, MaxCallsPerDay: 5, MaxCallsPerTask: 5, Version: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpsertTenantPolicy(ctx, operator, "ver-once-policy", NewTenantPolicy{
			ID:                  "ver-once-policy",
			WorkspaceID:         DefaultWorkspace,
			Action:              PolicyActionExecutionStart,
			Effect:              PolicyEffectAllow,
			MaxBudgetCents:      100,
			MaxRatePerMinute:    1,
			AllowedAdapterKinds: []AdapterKind{AdapterLocal},
		}); err != nil {
			t.Fatal(err)
		}

		handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
		markerDir := t.TempDir()

		for round := 0; round < 5; round++ {
			now = now.Add(61 * time.Second)
			taskID := fmt.Sprintf("ver-once-%d", round)
			adapter = checkHealth(t, s, "ver-once-health-"+taskID, adapter.ID)
			marker := filepath.Join(markerDir, fmt.Sprintf("calls-%d.log", round))
			task := mustTask(t)(s.CreateTask(ctx, operator, "create-"+taskID, "demo", NewTask{
				ID: taskID, Title: taskID, Objective: "Check once", Acceptance: "Single run", Budget: 10,
				Verifier: &VerifierSpec{
					AdapterCheck: &VerifierAdapterCheck{
						AdapterID:           adapter.ID,
						Argv:                []string{program, marker, "150"},
						ExpectedExitCode:    0,
						RequiredOutputTerms: []string{"verifier-ok"},
					},
				},
			}))
			submitted := submitCustomResult(t, s, "submit-"+taskID, start(t, s, task), []byte("ok"), "done")
			body, err := json.Marshal(VerifyTaskInput{
				Version:         submitted.Version,
				ArtifactVersion: submitted.ArtifactVersion,
				ArtifactHash:    submitted.ArtifactHash,
			})
			if err != nil {
				t.Fatal(err)
			}

			type resp struct {
				code int
				body string
				rec  VerificationRecord
			}
			resCh := make(chan resp, 2)
			gate := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-gate
					req := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+taskID+"/verify", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Idempotency-Key", "verify-once-key-"+taskID)
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, req)
					var vr VerificationRecord
					_ = json.Unmarshal(rec.Body.Bytes(), &vr)
					resCh <- resp{code: rec.Code, body: rec.Body.String(), rec: vr}
				}()
			}
			close(gate)
			wg.Wait()
			close(resCh)

			var results []resp
			for r := range resCh {
				results = append(results, r)
			}
			if len(results) != 2 || results[0].code != http.StatusOK || results[1].code != http.StatusOK {
				t.Fatalf("round %d statuses=%v", round, results)
			}
			if results[0].rec.ID == "" || results[0].rec.ID != results[1].rec.ID || !results[0].rec.Passed || !results[1].rec.Passed || results[0].rec.Sequence != int64(round+1) || results[1].rec.Sequence != int64(round+1) {
				t.Fatalf("round %d mismatched records: %+v vs %+v", round, results[0].rec, results[1].rec)
			}
			calls, err := os.ReadFile(marker)
			if err != nil || string(calls) != "run\n" {
				t.Fatalf("round %d calls=%q err=%v, want single run", round, string(calls), err)
			}
			deliv := mustDeliverables(t)(s.TaskDeliverables(ctx, operator, "demo", taskID))
			if len(deliv.Verifications) != 1 {
				t.Fatalf("round %d verification records=%d, want 1", round, len(deliv.Verifications))
			}
			quotas, err := s.SubscriptionQuotas(ctx, operator, DefaultWorkspace)
			if err != nil || len(quotas) != 1 || quotas[0].CallsToday != int64(round+1) {
				t.Fatalf("round %d quotas=%+v err=%v, want CallsToday=%d", round, quotas, err, round+1)
			}
		}
	})

	t.Run("inflight conflicting payload rejects immediately", func(t *testing.T) {
		s := setup(t)
		root := t.TempDir()
		program := buildVerifierSleepAppendProgram(t, root)
		caps := localCapabilities()
		caps.MaxConcurrency = 2
		adapter, adpErr := s.RegisterAdapter(ctx, operator, "ver-conf-adp", DefaultWorkspace, NewAdapter{
			ID: "ver-conf-adp", Kind: AdapterLocal, Version: "test-1", Capabilities: caps,
			Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
		})
		adapter = must(t, adapter, adpErr)
		adapter = checkHealth(t, s, "ver-conf-health", adapter.ID)

		marker := filepath.Join(t.TempDir(), "conflict.log")
		task := mustTask(t)(s.CreateTask(ctx, operator, "ver-conf-task", "demo", NewTask{
			ID: "ver-conf-task", Title: "Conflict", Objective: "Check", Acceptance: "Single", Budget: 5,
			Verifier: &VerifierSpec{
				AdapterCheck: &VerifierAdapterCheck{
					AdapterID:        adapter.ID,
					Argv:             []string{program, marker, "400"},
					ExpectedExitCode: 0,
				},
			},
		}))
		submitted := submitCustomResult(t, s, "ver-conf-sub", start(t, s, task), []byte("ok"), "done")

		firstErr := make(chan error, 1)
		go func() {
			rec, err := s.VerifyTask(ctx, operator, "inflight-conflict-key", "demo", task.ID, VerifyTaskInput{
				Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash,
			})
			if err == nil && !rec.Passed {
				err = fmt.Errorf("expected passed record, got %+v", rec)
			}
			firstErr <- err
		}()
		waitForAdapterActive(t, s, adapter.ID)

		startConflict := time.Now()
		_, err := s.VerifyTask(ctx, operator, "inflight-conflict-key", "demo", task.ID, VerifyTaskInput{
			Version: submitted.Version, ArtifactVersion: 2, ArtifactHash: submitted.ArtifactHash,
		})
		requireError(t, err, ErrConflict)
		if time.Since(startConflict) > 300*time.Millisecond {
			t.Fatalf("conflicting same-key request waited instead of failing immediately: %v", time.Since(startConflict))
		}
		if err := <-firstErr; err != nil {
			t.Fatalf("first verify failed: %v", err)
		}
		calls, err := os.ReadFile(marker)
		if err != nil || string(calls) != "run\n" {
			t.Fatalf("calls=%q err=%v, want single run", string(calls), err)
		}
	})

	t.Run("aborted and crashed reservations never re-execute on same key", func(t *testing.T) {
		// 1. Aborted via DisableAdapter with a concurrent waiter.
		s := setup(t)
		root := t.TempDir()
		program := buildVerifierSleepAppendProgram(t, root)
		caps := localCapabilities()
		caps.MaxConcurrency = 2
		adapter, adpErr := s.RegisterAdapter(ctx, operator, "ver-abort-adp", DefaultWorkspace, NewAdapter{
			ID: "ver-abort-adp", Kind: AdapterLocal, Version: "test-1", Capabilities: caps,
			Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
		})
		adapter = must(t, adapter, adpErr)
		adapter = checkHealth(t, s, "ver-abort-health", adapter.ID)

		abortMarker := filepath.Join(t.TempDir(), "abort.log")
		abortTask := mustTask(t)(s.CreateTask(ctx, operator, "ver-abort-task", "demo", NewTask{
			ID: "ver-abort-task", Title: "Abort", Objective: "Check", Acceptance: "No replay", Budget: 5,
			Verifier: &VerifierSpec{
				AdapterCheck: &VerifierAdapterCheck{
					AdapterID:        adapter.ID,
					Argv:             []string{program, abortMarker, "600"},
					ExpectedExitCode: 0,
				},
			},
		}))
		abortSub := submitCustomResult(t, s, "ver-abort-sub", start(t, s, abortTask), []byte("ok"), "done")
		abortInput := VerifyTaskInput{
			Version: abortSub.Version, ArtifactVersion: abortSub.ArtifactVersion, ArtifactHash: abortSub.ArtifactHash,
		}

		errCh1 := make(chan error, 1)
		errCh2 := make(chan error, 1)
		go func() {
			_, err := s.VerifyTask(ctx, operator, "aborted-verify-key", "demo", abortTask.ID, abortInput)
			errCh1 <- err
		}()
		waitForAdapterActive(t, s, adapter.ID)
		// Wait until the helper binary has written its marker before disabling.
		markerDeadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(markerDeadline) {
			if data, readErr := os.ReadFile(abortMarker); readErr == nil && len(data) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		go func() {
			_, err := s.VerifyTask(ctx, operator, "aborted-verify-key", "demo", abortTask.ID, abortInput)
			errCh2 <- err
		}()
		time.Sleep(50 * time.Millisecond)
		if _, err := s.DisableAdapter(ctx, operator, "ver-abort-disable", DefaultWorkspace, adapter.ID); err != nil {
			t.Fatal(err)
		}
		requireError(t, <-errCh1, ErrConflict)
		requireError(t, <-errCh2, ErrConflict)
		_, err := s.VerifyTask(ctx, operator, "aborted-verify-key", "demo", abortTask.ID, abortInput)
		requireError(t, err, ErrConflict)
		calls, err := os.ReadFile(abortMarker)
		if err != nil || string(calls) != "run\n" {
			t.Fatalf("abort marker=%q err=%v, want single run", string(calls), err)
		}

		// 2. Simulated crash right after Phase 1 committed pending reservation.
		dbPath := filepath.Join(t.TempDir(), "verify-crash.db")
		cs, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		if _, err := cs.CreateOrganization(ctx, operator, "crash-org", "Crash Org"); err != nil {
			t.Fatal(err)
		}
		if _, err := cs.CreateProject(ctx, operator, "crash-proj", "demo", "Demo"); err != nil {
			t.Fatal(err)
		}
		if _, err := cs.CreateAgent(ctx, operator, "crash-agent", DefaultWorkspace, mock.ActorID, "Mock"); err != nil {
			t.Fatal(err)
		}
		if err := cs.RegisterMock(ctx, operator, "crash-mock", "demo", mock.ActorID); err != nil {
			t.Fatal(err)
		}
		crashRoot := t.TempDir()
		crashProg := buildVerifierSleepAppendProgram(t, crashRoot)
		crashAdp, crashAdpErr := cs.RegisterAdapter(ctx, operator, "crash-adp", DefaultWorkspace, NewAdapter{
			ID: "crash-adp", Kind: AdapterLocal, Version: "test-1", Capabilities: localCapabilities(),
			Local: &LocalAdapterConfig{Root: crashRoot, Programs: []string{crashProg}},
		})
		crashAdp = must(t, crashAdp, crashAdpErr)
		crashAdp = checkHealth(t, cs, "crash-health", crashAdp.ID)
		crashMarker := filepath.Join(t.TempDir(), "crash.log")
		crashTask := mustTask(t)(cs.CreateTask(ctx, operator, "crash-task", "demo", NewTask{
			ID: "crash-task", Title: "Crash", Objective: "Check", Acceptance: "No auto replay", Budget: 5,
			Verifier: &VerifierSpec{
				AdapterCheck: &VerifierAdapterCheck{
					AdapterID:        crashAdp.ID,
					Argv:             []string{crashProg, crashMarker, "50"},
					ExpectedExitCode: 0,
				},
			},
		}))
		crashSub := submitCustomResult(t, cs, "crash-sub", start(t, cs, crashTask), []byte("ok"), "done")
		crashInput := VerifyTaskInput{
			Version: crashSub.Version, ArtifactVersion: crashSub.ArtifactVersion, ArtifactHash: crashSub.ArtifactHash,
		}
		fp, err := commandFingerprint("task.verify", struct {
			Project string
			Task    string
			Input   VerifyTaskInput
		}{"demo", crashTask.ID, crashInput})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cs.db.ExecContext(ctx, `INSERT INTO cc_command(tenant_id, actor_id, actor_kind, idempotency_key, fingerprint, response) VALUES(?,?,?,?,?,?)`,
			operator.TenantID, operator.ActorID, operator.Kind, "crashed-verify-key", fp, `{"pending_verification_id":"orphan-verif"}`); err != nil {
			t.Fatal(err)
		}
		if err := cs.Close(); err != nil {
			t.Fatal(err)
		}

		reopened, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		_, err = reopened.VerifyTask(ctx, operator, "crashed-verify-key", "demo", crashTask.ID, crashInput)
		requireError(t, err, ErrConflict)
		if _, statErr := os.Stat(crashMarker); !os.IsNotExist(statErr) {
			t.Fatalf("crashed pending key executed external program: statErr=%v", statErr)
		}

		// Operator re-verifies with a fresh key and completes the task.
		fresh := mustVerification(t)(reopened.VerifyTask(ctx, operator, "fresh-verify-key", "demo", crashTask.ID, crashInput))
		if !fresh.Passed {
			t.Fatalf("fresh verification failed: %+v", fresh)
		}
		crashCalls, err := os.ReadFile(crashMarker)
		if err != nil || string(crashCalls) != "run\n" {
			t.Fatalf("crashMarker=%q err=%v, want single run", string(crashCalls), err)
		}
		done := mustTask(t)(reopened.Review(ctx, operator, "crash-approve", "demo", crashTask.ID, Review{
			Version: crashSub.Version, ArtifactVersion: crashSub.ArtifactVersion, ArtifactHash: crashSub.ArtifactHash, Approve: true, Reason: "fresh verified",
		}))
		if done.State != Completed {
			t.Fatalf("state=%s, want completed", done.State)
		}
	})
}

func TestVerifierFencesRunningAndUnconfirmedTaskExecutions(t *testing.T) {
	f := newLocalFixture(t)
	s := f.store
	caps := localCapabilities()
	caps.MaxConcurrency = 2
	verAdp, err := s.RegisterAdapter(ctx, operator, "fence-ver-adp", DefaultWorkspace, NewAdapter{
		ID: "fence-ver-adp", Kind: AdapterLocal, Version: "test-1", Capabilities: caps,
		Local: &LocalAdapterConfig{Root: f.root, Programs: []string{f.program}},
	})
	verAdp = must(t, verAdp, err)
	verAdp = checkHealth(t, s, "fence-ver-health", verAdp.ID)
	marker := filepath.Join(t.TempDir(), "fence-verify.log")
	taskA := mustTask(t)(s.CreateTask(ctx, operator, "fence-create-a", "demo", NewTask{
		ID: "fence-a", Title: "Task A", Objective: "Fence verify", Acceptance: "Idle before verify", Budget: 10,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:        verAdp.ID,
				Argv:             []string{f.program, "append", marker},
				ExpectedExitCode: 0,
			},
		},
	}))
	taskB := create(t, s, "fence-b", taskA.ID)
	runningA := start(t, s, taskA)

	req, _, _, err := normalizeExecutionRequest(executionRequest(runningA, f.adapter, f.program, "echo", "synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	started, err := s.beginExecution(ctx, mock, "fence-exec-start", "fixture-fp", "demo", taskA.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	defer started.release()

	// SubmitResult must stay blocked while execution is running.
	_, err = s.SubmitResult(ctx, mock, "fence-submit-blocked", "demo", taskA.ID, Result{
		LeaseCommand: LeaseCommand{Version: runningA.Version, LeaseID: runningA.LeaseID},
		ArtifactHash: contentHash([]byte("early")),
		Evidence:     "early",
		Usage:        1,
	})
	requireError(t, err, ErrBusy)
	if gotB := mustTask(t)(s.GetTask(ctx, operator, "demo", taskB.ID)); gotB.State != Blocked {
		t.Fatalf("task B state=%s, want blocked", gotB.State)
	}

	// Simulate a legacy/pre-fix awaiting_review row while execution is still running.
	legacyHash := contentHash([]byte("legacy-artifact"))
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_task SET state=?, lease_id='', lease_expires=0, artifact_hash=?, evidence='legacy', artifact_version=1, version=version+1 WHERE tenant_id=? AND project_id=? AND id=?`,
		AwaitingReview, legacyHash, operator.TenantID, "demo", taskA.ID); err != nil {
		t.Fatal(err)
	}
	awaiting := mustTask(t)(s.GetTask(ctx, operator, "demo", taskA.ID))
	if _, err := s.db.ExecContext(ctx, `INSERT INTO cc_artifact_version(tenant_id,project_id,task_id,version,task_version,hash,evidence,usage,submitted_by,source,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		operator.TenantID, "demo", taskA.ID, 1, awaiting.Version+1, legacyHash, "legacy", 0, mock.ActorID, "mock_fixture", s.now().Unix()); err != nil {
		t.Fatal(err)
	}

	verifyInput := VerifyTaskInput{
		Version: awaiting.Version, ArtifactVersion: awaiting.ArtifactVersion, ArtifactHash: awaiting.ArtifactHash,
	}
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	checkBlocked := func(key string) {
		t.Helper()
		body, _ := json.Marshal(verifyInput)
		httpReq := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+taskA.ID+"/verify", bytes.NewReader(body))
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Idempotency-Key", key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httpReq)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"execution_busy"`) {
			t.Fatalf("%s: status=%d body=%s, want 409 execution_busy", key, rec.Code, rec.Body.String())
		}
		if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
			t.Fatalf("%s: verifier ran while fenced: statErr=%v", key, statErr)
		}
		var cmdCount, verCount int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND idempotency_key=?`, operator.TenantID, key).Scan(&cmdCount); err != nil || cmdCount != 0 {
			t.Fatalf("%s: blocked verify wrote cc_command rows=%d err=%v", key, cmdCount, err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_verification_record WHERE tenant_id=? AND project_id=? AND task_id=?`, operator.TenantID, "demo", taskA.ID).Scan(&verCount); err != nil || verCount != 0 {
			t.Fatalf("%s: blocked verify wrote verification rows=%d err=%v", key, verCount, err)
		}
	}

	checkBlocked("fence-verify-running")
	for _, approve := range []bool{true, false} {
		_, err := s.Review(ctx, operator, fmt.Sprintf("fence-review-%t", approve), "demo", taskA.ID, Review{
			Version: awaiting.Version, ArtifactVersion: awaiting.ArtifactVersion, ArtifactHash: awaiting.ArtifactHash, Approve: approve, Reason: "must fence",
		})
		requireError(t, err, ErrBusy)
	}

	// Cancelled with termination_confirmed=0 and lock still held remains fenced.
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=?, termination_confirmed=0 WHERE tenant_id=? AND id=?`,
		ExecutionCancelled, operator.TenantID, started.Execution.ID); err != nil {
		t.Fatal(err)
	}
	checkBlocked("fence-verify-unconfirmed-held")

	// Release OS lock to prove process exit, leaving .lock file and termination_confirmed=0.
	started.lifetime.close()
	lockPath := s.localLifetimeLockPath(started.Execution.ID)
	viewer := secondHuman(t, s, "fence-viewer", RoleViewer)
	_, err = s.VerifyTask(ctx, viewer, "fence-verify-viewer-denied", "demo", taskA.ID, verifyInput)
	requireError(t, err, ErrDenied)
	if _, statErr := os.Stat(lockPath); statErr != nil {
		t.Fatalf("denied viewer removed lifetime lock: %v", statErr)
	}
	requireError(t, taskExecutionIdleForRecovery(t, s, taskA.ID), ErrBusy)

	// Authorized VerifyTask reconciles termination_confirmed=1, removes lock, runs verifier once, and unlocks approval.
	rec := mustVerification(t)(s.VerifyTask(ctx, operator, "fence-verify-after-exit", "demo", taskA.ID, verifyInput))
	if !rec.Passed {
		t.Fatalf("expected pass after exit, got %+v", rec)
	}
	if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("lock file still present after reconciled verify: %v", statErr)
	}
	if err := taskExecutionIdleForRecovery(t, s, taskA.ID); err != nil {
		t.Fatalf("expected idle after reconciled verify, got %v", err)
	}
	calls, err := os.ReadFile(marker)
	if err != nil || string(calls) != "run\n" {
		t.Fatalf("marker=%q err=%v, want single run", string(calls), err)
	}
	completed := mustTask(t)(s.Review(ctx, operator, "fence-approve-final", "demo", taskA.ID, Review{
		Version: awaiting.Version, ArtifactVersion: awaiting.ArtifactVersion, ArtifactHash: awaiting.ArtifactHash, Approve: true, Reason: "confirmed idle",
	}))
	if completed.State != Completed {
		t.Fatalf("task A state=%s, want completed", completed.State)
	}
	if gotB := mustTask(t)(s.GetTask(ctx, operator, "demo", taskB.ID)); gotB.State != Ready {
		t.Fatalf("task B state=%s, want ready", gotB.State)
	}
}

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
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiagnosticsAndCapabilityHTTPRoutesAndHostAllowlist(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "diag-viewer", RoleViewer)
	reviewer := secondHuman(t, s, "diag-reviewer", RoleReviewer)
	outsider := Principal{TenantID: "other-tenant", ActorID: "outsider-1", Kind: Human}

	created := mustTask(t)(s.CreateTask(ctx, operator, "diag-http-create", "demo", NewTask{
		ID:         "diag-http-task",
		Title:      "Diagnostics HTTP contract task",
		Objective:  "Verify read-only diagnostic HTTP endpoints",
		Acceptance: "Zero side effects across A/B/C/D routes",
		Budget:     10,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       4,
			RequiredEvidenceTerms:  []string{"checks:green"},
		},
	}))
	running := start(t, s, created)
	payload := []byte("verified-diagnostic-artifact")
	submitted := submitCustomResult(t, s, "diag-http-submit", running, payload, "checks:green")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "diag-http-attach", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{
		Hash:    submitted.ArtifactHash,
		Content: payload,
	}))
	ver, err := s.VerifyTask(ctx, operator, "diag-http-verify", "demo", submitted.ID, VerifyTaskInput{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
	})
	if err != nil || !ver.Passed {
		t.Fatalf("VerifyTask = %+v, err=%v", ver, err)
	}
	completed := mustTask(t)(s.Review(ctx, reviewer, "diag-http-review", "demo", submitted.ID, Review{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
		Approve:         true,
		Reason:          "approved baseline for diagnostics HTTP tests",
	}))

	beforeEvents, err := s.Events(ctx, viewer, "demo", 0, 200)
	beforeEvents = must(t, beforeEvents, err)

	// Verify HostRoutes allowlist contains all five diagnostic/capability routes.
	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	expectedRoutes := []string{
		http.MethodGet + " /v1/projects/{project}/capability-stats",
		http.MethodGet + " /v1/projects/{project}/tasks/{task}/recovery-evidence",
		http.MethodPost + " /v1/projects/{project}/tasks/{task}/recovery-evidence/compare",
		http.MethodPost + " /v1/projects/{project}/tasks/{task}/diagnostics/evidence",
		http.MethodPost + " /v1/projects/{project}/diagnostics/conflicts",
	}
	for _, route := range expectedRoutes {
		if !allowed[route] {
			t.Fatalf("HostRoutes missing %q", route)
		}
	}

	serveAs := func(p Principal, method, target string, body any) *httptest.ResponseRecorder {
		var reader *bytes.Reader
		if body == nil {
			reader = bytes.NewReader(nil)
		} else {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal %s body: %v", target, err)
			}
			reader = bytes.NewReader(raw)
		}
		h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
			return p, nil
		})
		req := httptest.NewRequest(method, target, reader)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Increment D: capability-stats (GET).
	capRec := serveAs(viewer, http.MethodGet, "/v1/projects/demo/capability-stats", nil)
	if capRec.Code != http.StatusOK {
		t.Fatalf("capability-stats status=%d body=%s", capRec.Code, capRec.Body.String())
	}
	var capReport ProjectCapabilityReport
	if err := json.Unmarshal(capRec.Body.Bytes(), &capReport); err != nil {
		t.Fatalf("decode capability-stats: %v", err)
	}
	if capReport.SideEffects || capReport.Authority != DiagnosticAuthorityNonAuthoritative || !capReport.UntrustedClaimsExcluded || capReport.StatisticsVersion != CapabilityStatisticsVersion {
		t.Fatalf("unexpected capability report: %+v", capReport)
	}

	// 2. Increment B: GET recovery-evidence + POST recovery-evidence/compare.
	recEvRes := serveAs(viewer, http.MethodGet, "/v1/projects/demo/tasks/"+completed.ID+"/recovery-evidence", nil)
	if recEvRes.Code != http.StatusOK {
		t.Fatalf("recovery-evidence status=%d body=%s", recEvRes.Code, recEvRes.Body.String())
	}
	for _, forbidden := range []string{"context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id"} {
		if strings.Contains(recEvRes.Body.String(), forbidden) {
			t.Fatalf("recovery-evidence leaked forbidden field %q: %s", forbidden, recEvRes.Body.String())
		}
	}
	var livePoint RecoveryEvidencePoint
	if err := json.Unmarshal(recEvRes.Body.Bytes(), &livePoint); err != nil {
		t.Fatalf("decode recovery-evidence: %v", err)
	}
	if livePoint.TaskState != Completed || !livePoint.Verified || livePoint.ArtifactHash != completed.ArtifactHash {
		t.Fatalf("unexpected recovery-evidence point: %+v", livePoint)
	}

	compareLiveRes := serveAs(viewer, http.MethodPost, "/v1/projects/demo/tasks/"+completed.ID+"/recovery-evidence/compare", RecoveryCompareRequest{
		Before: livePoint,
	})
	if compareLiveRes.Code != http.StatusOK {
		t.Fatalf("recovery compare live status=%d body=%s", compareLiveRes.Code, compareLiveRes.Body.String())
	}
	var compareLive RecoveryEvidenceReport
	if err := json.Unmarshal(compareLiveRes.Body.Bytes(), &compareLive); err != nil {
		t.Fatalf("decode compareLive: %v", err)
	}
	if !compareLive.Passed || compareLive.SideEffects || compareLive.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("unexpected compareLive report: %+v", compareLive)
	}

	drifted := livePoint
	drifted.ArtifactHash = "sha256:drifted-artifact"
	compareDriftRes := serveAs(viewer, http.MethodPost, "/v1/projects/demo/tasks/"+completed.ID+"/recovery-evidence/compare", RecoveryCompareRequest{
		Before: livePoint,
		After:  &drifted,
	})
	if compareDriftRes.Code != http.StatusOK {
		t.Fatalf("recovery compare drift status=%d body=%s", compareDriftRes.Code, compareDriftRes.Body.String())
	}
	var compareDrift RecoveryEvidenceReport
	if err := json.Unmarshal(compareDriftRes.Body.Bytes(), &compareDrift); err != nil {
		t.Fatalf("decode compareDrift: %v", err)
	}
	if compareDrift.Passed || !hasRecoveryFinding(compareDrift, FindingRecoveryArtifactChanged) {
		t.Fatalf("unexpected compareDrift report: %+v", compareDrift)
	}

	// 3. Increment A: POST diagnostics/evidence.
	src := SourceIdentity{ArtifactVersion: completed.ArtifactVersion, ArtifactHash: completed.ArtifactHash}
	evDiagRes := serveAs(viewer, http.MethodPost, "/v1/projects/demo/tasks/"+completed.ID+"/diagnostics/evidence", TaskEvidenceDiagnosticRequest{
		ExpectedSource:  src,
		AcceptanceItems: []AcceptanceCheckItem{{ID: "acc-1", Description: "Checks pass"}},
		WorkerReport: &WorkerEvidenceReport{
			Source: src,
			Commands: []CommandEvidence{
				{Command: "go test ./...", ExitCode: StrictExitCode{Valid: true, Value: 0, RawType: "integer"}},
			},
			TestCases: []TestCaseEvidence{
				{Name: "TestDiag", CommandIndex: 0, Passed: true},
			},
			AcceptanceMapping: map[string][]string{"acc-1": {"TestDiag"}},
		},
	})
	if evDiagRes.Code != http.StatusOK {
		t.Fatalf("diagnostics/evidence status=%d body=%s", evDiagRes.Code, evDiagRes.Body.String())
	}
	var evReport EvidenceDiagnosticReport
	if err := json.Unmarshal(evDiagRes.Body.Bytes(), &evReport); err != nil {
		t.Fatalf("decode evReport: %v", err)
	}
	if evReport.SideEffects || evReport.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("unexpected evReport: %+v", evReport)
	}

	// 4. Increment C: POST diagnostics/conflicts.
	confRes := serveAs(viewer, http.MethodPost, "/v1/projects/demo/diagnostics/conflicts", ProjectConflictDiagnosticRequest{
		Snapshots: []TaskWorkspaceSnapshot{
			{
				TaskID: completed.ID,
				RepoIdentity: CanonicalRepoIdentity{
					Verified:     true,
					Namespace:    "local",
					CommonDir:    "/repos/demo/.git",
					CanonicalKey: "local:/repos/demo/.git",
				},
				BaseCommit:    strings.Repeat("b", 40),
				HeadCommit:    strings.Repeat("a", 40),
				DeclaredPaths: []string{"internal/commandcenter/http.go"},
				PorcelainV1:   []byte{},
			},
		},
	})
	if confRes.Code != http.StatusOK {
		t.Fatalf("diagnostics/conflicts status=%d body=%s", confRes.Code, confRes.Body.String())
	}
	var confReport ConflictDiagnosticReport
	if err := json.Unmarshal(confRes.Body.Bytes(), &confReport); err != nil {
		t.Fatalf("decode confReport: %v", err)
	}
	if confReport.SideEffects || confReport.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("unexpected confReport: %+v", confReport)
	}

	// Auth & fail-closed boundaries across all five routes.
	if got := serveAs(mock, http.MethodGet, "/v1/projects/demo/capability-stats", nil).Code; got != http.StatusForbidden {
		t.Fatalf("mock capability-stats status=%d, want 403", got)
	}
	if got := serveAs(mock, http.MethodGet, "/v1/projects/demo/tasks/"+completed.ID+"/recovery-evidence", nil).Code; got != http.StatusForbidden {
		t.Fatalf("mock recovery-evidence status=%d, want 403", got)
	}
	if got := serveAs(outsider, http.MethodGet, "/v1/projects/demo/capability-stats", nil).Code; got == http.StatusOK {
		t.Fatalf("outsider capability-stats unexpectedly succeeded")
	}
	if got := serveAs(viewer, http.MethodPost, "/v1/projects/demo/tasks/"+completed.ID+"/recovery-evidence/compare", map[string]any{}).Code; got != http.StatusBadRequest {
		t.Fatalf("empty recovery compare status=%d, want 400", got)
	}
	if got := serveAs(viewer, http.MethodPost, "/v1/projects/demo/diagnostics/conflicts", map[string]any{"unknown_field": true}).Code; got != http.StatusBadRequest {
		t.Fatalf("unknown field conflicts status=%d, want 400", got)
	}
	if got := serveAs(viewer, http.MethodGet, "/v1/projects/demo/tasks/missing-task/recovery-evidence", nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing task recovery-evidence status=%d, want 404", got)
	}

	// Verify zero database mutations occurred.
	afterEvents, err := s.Events(ctx, viewer, "demo", 0, 200)
	afterEvents = must(t, afterEvents, err)
	if len(beforeEvents) != len(afterEvents) {
		t.Fatalf("diagnostic endpoints mutated events: %d -> %d", len(beforeEvents), len(afterEvents))
	}
	taskAfter := mustTask(t)(s.GetTask(ctx, viewer, "demo", completed.ID))
	if taskAfter.State != completed.State || taskAfter.Version != completed.Version || taskAfter.Usage != completed.Usage {
		t.Fatalf("diagnostic endpoints mutated task: %+v -> %+v", completed, taskAfter)
	}
}

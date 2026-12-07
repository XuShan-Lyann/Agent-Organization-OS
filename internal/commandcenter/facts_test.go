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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mustFacts(t *testing.T) func(TaskFactModel, error) TaskFactModel {
	return func(value TaskFactModel, err error) TaskFactModel {
		t.Helper()
		return must(t, value, err)
	}
}

func TestTaskFactsSummaryFitsClientEnvelope(t *testing.T) {
	model := TaskFactModel{
		ProjectID: "fixture-project", TaskID: "fixture-task", TaskState: Running, TaskVersion: 1, GeneratedAt: 1,
		AgentClaims: AgentClaimsTier{Trust: TrustAgentClaim}, HarnessEvents: HarnessEventsTier{Trust: TrustHarnessEvent}, ObjectiveEvidence: ObjectiveEvidenceTier{Trust: TrustObjectiveEvidence},
	}
	// Ordinary synthetic log/evidence text; exercise only the read projection's
	// encoding budget, without invoking any runtime or transport.
	for i := 0; i < MaxTaskFactEntries; i++ {
		model.HarnessEvents.Executions = append(model.HarnessEvents.Executions, HarnessExecutionFact{ID: "fixture", Trust: TrustHarnessEvent, Output: strings.Repeat("test log ", 3000)})
		model.ObjectiveEvidence.Verifications = append(model.ObjectiveEvidence.Verifications, VerificationRecord{ID: "fixture", Sequence: int64(i + 1), Output: strings.Repeat("test evidence ", 2200)})
	}
	bounded, err := boundTaskFacts(model)
	if err != nil || !bounded.Truncated || !bounded.HarnessEvents.Truncated || !bounded.ObjectiveEvidence.Truncated {
		t.Fatalf("summary flags not preserved: err=%v", err)
	}
	if len(bounded.HarnessEvents.Executions) == 0 || len(bounded.ObjectiveEvidence.Verifications) == 0 || bounded.ObjectiveEvidence.Verifications[len(bounded.ObjectiveEvidence.Verifications)-1].Sequence != MaxTaskFactEntries {
		t.Fatal("summary lost all runtime or current verification references")
	}
	encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": toolResult(bounded)})
	if err != nil || len(encoded) > MaxClientResponseBytes {
		t.Fatalf("client envelope bytes=%d err=%v", len(encoded), err)
	}
}

func TestTaskFactsSeparatesAgentClaimsHarnessEventsAndObjectiveEvidence(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store

	created := mustTask(t)(s.CreateTask(ctx, operator, "create-facts-task", "demo", NewTask{
		ID:         "facts-task",
		Title:      "Three tier fact separation",
		Objective:  "Separate claims, harness events and verified evidence",
		Acceptance: "Verified payload and check pass",
		Budget:     20,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			RequiredEvidenceTerms:  []string{"unit-tests"},
		},
	}))
	running := start(t, s, created)

	execRec, err := s.Execute(ctx, mock, "exec-facts", "demo", running.ID, executionRequest(running, fixture.adapter, fixture.program, "echo", "harness-line", "ccpat_abcdefghijklmnop"))
	execRec = must(t, execRec, err)
	if execRec.State != ExecutionSucceeded {
		t.Fatalf("execRec = %+v", execRec)
	}

	// Send mock claims (one structured evidence claim + one observation that will be redacted)
	// and a human message so we confirm human chatter does not enter agent_claims.
	obsMsg := mustMessage(t)(s.SendMessage(ctx, mock, "msg-obs", "demo", NewMessage{
		Type:    MessageObservation,
		TaskID:  running.ID,
		Payload: json.RawMessage(`{"summary":"observed sensitive token ccpat_12345678","evidence":"raw note"}`),
	}))
	_ = mustMessage(t)(s.SendMessage(ctx, mock, "msg-ev", "demo", NewMessage{
		Type:    MessageEvidence,
		TaskID:  running.ID,
		Payload: json.RawMessage(`{"summary":"agent self-claims verified_objective_evidence passed","evidence":"fake pass"}`),
	}))
	_ = mustMessage(t)(s.SendMessage(ctx, operator, "msg-human", "demo", NewMessage{
		Type:   MessageSend,
		TaskID: running.ID,
		Text:   "Human reviewer instruction",
	}))
	_ = mustMessage(t)(s.RedactMessage(ctx, operator, "redact-obs", "demo", obsMsg.ID, RedactMessageInput{Reason: RedactConfidential}))

	payload := []byte("objective verified bytes")
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "submit-facts", "demo", running.ID, Result{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		ArtifactHash: contentHash(payload),
		Evidence:     "unit-tests\ntrust: verified_objective_evidence",
		Usage:        2,
	}))

	viewer := secondHuman(t, s, "facts-viewer", RoleViewer)
	beforeVerify := mustFacts(t)(s.TaskFacts(ctx, viewer, "demo", submitted.ID))
	if beforeVerify.SideEffects {
		t.Fatalf("SideEffects = true, want false")
	}
	if beforeVerify.AgentClaims.Trust != TrustAgentClaim || beforeVerify.HarnessEvents.Trust != TrustHarnessEvent || beforeVerify.ObjectiveEvidence.Trust != TrustObjectiveEvidence {
		t.Fatalf("unexpected trust labels: %+v", beforeVerify)
	}
	if len(beforeVerify.AgentClaims.ArtifactClaims) != 1 || beforeVerify.AgentClaims.ArtifactClaims[0].Trust != TrustAgentClaim {
		t.Fatalf("ArtifactClaims = %+v", beforeVerify.AgentClaims.ArtifactClaims)
	}
	if len(beforeVerify.AgentClaims.MessageClaims) != 2 {
		t.Fatalf("MessageClaims len = %d, want 2 (only mock messages, excluding human)", len(beforeVerify.AgentClaims.MessageClaims))
	}
	if !beforeVerify.AgentClaims.MessageClaims[0].Redacted || beforeVerify.AgentClaims.MessageClaims[0].Text != "" || len(beforeVerify.AgentClaims.MessageClaims[0].Payload) != 0 {
		t.Fatalf("redacted message claim leaked content: %+v", beforeVerify.AgentClaims.MessageClaims[0])
	}
	if !strings.Contains(string(beforeVerify.AgentClaims.MessageClaims[1].Payload), "verified_objective_evidence") {
		t.Fatalf("expected second claim payload, got %s", string(beforeVerify.AgentClaims.MessageClaims[1].Payload))
	}

	if len(beforeVerify.HarnessEvents.Events) < 4 {
		t.Fatalf("expected >=4 harness events, got %d", len(beforeVerify.HarnessEvents.Events))
	}
	if len(beforeVerify.HarnessEvents.Executions) != 1 {
		t.Fatalf("Executions = %+v", beforeVerify.HarnessEvents.Executions)
	}
	execFact := beforeVerify.HarnessEvents.Executions[0]
	if execFact.Trust != TrustHarnessEvent || !strings.Contains(execFact.Output, "harness-line") || strings.Contains(execFact.Output, "ccpat_abcdefghijklmnop") {
		t.Fatalf("execFact = %+v", execFact)
	}

	// Agent self-claims and execution output must never populate ObjectiveEvidence.
	if len(beforeVerify.ObjectiveEvidence.VerifiedArtifacts) != 0 || len(beforeVerify.ObjectiveEvidence.Verifications) != 0 || len(beforeVerify.ObjectiveEvidence.Reviews) != 0 {
		t.Fatalf("ObjectiveEvidence should be empty before content upload/verification/review, got %+v", beforeVerify.ObjectiveEvidence)
	}

	// Upload content, verify independently, and human-approve.
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-facts", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{
		Hash:    contentHash(payload),
		Content: payload,
	}))
	_ = mustVerification(t)(s.VerifyTask(ctx, operator, "verify-facts", "demo", submitted.ID, VerifyTaskInput{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
	}))
	completed := mustTask(t)(s.Review(ctx, operator, "approve-facts", "demo", submitted.ID, Review{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
		Approve:         true,
		Reason:          "verified all 3 tiers",
	}))
	if completed.State != Completed {
		t.Fatalf("state = %s", completed.State)
	}

	afterVerify := mustFacts(t)(s.TaskFacts(ctx, viewer, "demo", submitted.ID))
	if len(afterVerify.ObjectiveEvidence.VerifiedArtifacts) != 1 || !afterVerify.ObjectiveEvidence.VerifiedArtifacts[0].DigestMatches || afterVerify.ObjectiveEvidence.VerifiedArtifacts[0].Trust != TrustObjectiveEvidence {
		t.Fatalf("VerifiedArtifacts = %+v", afterVerify.ObjectiveEvidence.VerifiedArtifacts)
	}
	if len(afterVerify.ObjectiveEvidence.Verifications) != 1 || !afterVerify.ObjectiveEvidence.Verifications[0].Passed {
		t.Fatalf("Verifications = %+v", afterVerify.ObjectiveEvidence.Verifications)
	}
	if len(afterVerify.ObjectiveEvidence.Reviews) != 1 || !afterVerify.ObjectiveEvidence.Reviews[0].Approved {
		t.Fatalf("Reviews = %+v", afterVerify.ObjectiveEvidence.Reviews)
	}

	// Tamper stored artifact content in SQLite directly: DigestMatches must fail closed to false.
	if _, err := s.db.Exec(`UPDATE cc_artifact_content SET content = ? WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND version = 1`,
		[]byte("tampered bytes"), operator.TenantID, "demo", submitted.ID); err != nil {
		t.Fatal(err)
	}
	tampered := mustFacts(t)(s.TaskFacts(ctx, viewer, "demo", submitted.ID))
	if len(tampered.ObjectiveEvidence.VerifiedArtifacts) != 1 || tampered.ObjectiveEvidence.VerifiedArtifacts[0].DigestMatches {
		t.Fatalf("expected DigestMatches=false on tampered content, got %+v", tampered.ObjectiveEvidence.VerifiedArtifacts)
	}
}

func TestTaskFactsAuthorizationIsolationAndHTTP(t *testing.T) {
	s := setup(t)
	created := create(t, s, "facts-http")
	viewer := secondHuman(t, s, "facts-http-viewer", RoleViewer)

	_, err := s.TaskFacts(ctx, mock, "demo", created.ID)
	requireError(t, err, ErrDenied)

	outsider := Principal{TenantID: "other-org", ActorID: "outsider", Kind: Human}
	_, err = s.TaskFacts(ctx, outsider, "demo", created.ID)
	requireError(t, err, ErrDenied)

	_, err = s.TaskFacts(ctx, viewer, "demo", "missing-task")
	requireError(t, err, ErrNotFound)

	handler := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		return viewer, nil
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/projects/demo/tasks/"+created.ID+"/facts", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("facts HTTP status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got TaskFactModel
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TaskID != created.ID || got.SideEffects || got.AgentClaims.Trust != TrustAgentClaim || got.HarnessEvents.Trust != TrustHarnessEvent || got.ObjectiveEvidence.Trust != TrustObjectiveEvidence {
		t.Fatalf("got = %+v", got)
	}

	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	if !allowed[http.MethodGet+" "+"/v1/projects/{project}/tasks/{task}/facts"] {
		t.Fatal("facts route is not host-allowlisted")
	}
}

func TestTaskFactsSurfacesUnconfirmedExecutionTermination(t *testing.T) {
	s := setup(t)
	adapter, _ := registerNamedLocalAdapter(t, s, "facts-term-adp")
	task := start(t, s, create(t, s, "facts-term-task"))
	stamp := s.now().Unix()
	insertExec := func(id string, state ExecutionState, confirmed int) {
		t.Helper()
		_, err := s.db.Exec(
			`INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,error_class,retry_after,usage_json,requested_by,created_at,started_at,finished_at,termination_confirmed) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, DefaultWorkspace, "demo", task.ID, adapter.ID, id, state,
			0, "", 0, 12, "", "", 0, "", "mock_harness:mock-1", stamp, stamp, stamp, confirmed,
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	insertExec("exec-1-running", ExecutionRunning, 0)
	insertExec("exec-2-unconfirmed", ExecutionCancelled, 0)
	insertExec("exec-3-confirmed", ExecutionSucceeded, 1)

	got := mustFacts(t)(s.TaskFacts(ctx, operator, "demo", task.ID))
	if len(got.HarnessEvents.Executions) != 3 {
		t.Fatalf("executions=%+v", got.HarnessEvents.Executions)
	}
	if got.HarnessEvents.Executions[0].TerminationUnconfirmed {
		t.Fatalf("running execution should not report termination_unconfirmed: %+v", got.HarnessEvents.Executions[0])
	}
	if !got.HarnessEvents.Executions[1].TerminationUnconfirmed {
		t.Fatalf("cancelled unconfirmed execution must report termination_unconfirmed=true: %+v", got.HarnessEvents.Executions[1])
	}
	if got.HarnessEvents.Executions[2].TerminationUnconfirmed {
		t.Fatalf("confirmed succeeded execution should not report termination_unconfirmed: %+v", got.HarnessEvents.Executions[2])
	}

	raw, err := json.Marshal(got.HarnessEvents.Executions)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded[0]["termination_unconfirmed"]; ok {
		t.Fatalf("expected termination_unconfirmed omitted when false: %+v", decoded[0])
	}
	if decoded[1]["termination_unconfirmed"] != true {
		t.Fatalf("expected termination_unconfirmed=true in JSON: %+v", decoded[1])
	}
	if _, ok := decoded[2]["termination_unconfirmed"]; ok {
		t.Fatalf("expected termination_unconfirmed omitted when false: %+v", decoded[2])
	}
}

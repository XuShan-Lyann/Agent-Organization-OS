// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func objectionPayload(t *testing.T, taskID, kind string, version int64, reason string, refs ...string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"decision_kind": kind, "target_id": taskID, "decision_version": version,
		"reason": reason, "evidence_refs": refs,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rejectedTaskForObjection(t *testing.T, s *Store, id string) (Task, Task) {
	t.Helper()
	running := start(t, s, create(t, s, id))
	awaiting := okVal[Task](t)(s.SubmitResult(ctx, mock, "obj-res-"+id, "demo", running.ID, MockResult(running, "expected text", 2)))
	rejected, err := s.Review(ctx, operator, "obj-rej-"+id, "demo", awaiting.ID, Review{awaiting.Version, awaiting.ArtifactVersion, awaiting.ArtifactHash, false, "not accepted"})
	return awaiting, must(t, rejected, err)
}

func TestObjectionBindsDecisionWithoutSideEffectsAndCap(t *testing.T) {
	s := setup(t)
	_, rejected := rejectedTaskForObjection(t, s, "obj-task")

	// Review reject: binds the task version produced by the review decision.
	before := okVal[Task](t)(s.GetTask(ctx, operator, "demo", rejected.ID))
	raised := okVal[Message](t)(s.SendMessage(ctx, mock, "obj-raise-1", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "evidence contradicts the rejection", "review:3:hash"),
	}))
	after := okVal[Task](t)(s.GetTask(ctx, operator, "demo", rejected.ID))
	if before.State != after.State || before.Version != after.Version || before.Budget != after.Budget ||
		before.Usage != after.Usage || before.Claimant != after.Claimant || before.ArtifactHash != after.ArtifactHash || before.ReviewReason != after.ReviewReason {
		t.Fatalf("objection mutated the task: before=%+v after=%+v", before, after)
	}
	if after.State != Rejected {
		t.Fatalf("objection reverted the human decision: %s", after.State)
	}
	list := okVal[[]Objection](t)(s.ListObjections(ctx, operator, "demo", rejected.ID, 0, 50))
	if len(list) != 1 || list[0].MessageID != raised.ID || list[0].Status != ObjectionPending || list[0].DispositionVersion != 0 ||
		list[0].DecisionKind != ObjectionDecisionReviewReject || list[0].DecisionVersion != rejected.Version || len(list[0].EvidenceRefs) != 1 {
		t.Fatalf("unexpected objections: %+v", list)
	}

	// Invalid bindings are rejected and add no message rows.
	beforeRows := len(okVal[[]Message](t)(s.Messages(ctx, operator, "demo", 0, 500, rejected.ID)))
	for name, in := range map[string]NewMessage{
		"wrong decision version":  {Type: MessageObjection, TaskID: rejected.ID, Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version+7, "stale", "ref")},
		"missing evidence":        {Type: MessageObjection, TaskID: rejected.ID, Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "no evidence")},
		"target mismatch":         {Type: MessageObjection, TaskID: rejected.ID, Payload: objectionPayload(t, "other-task", ObjectionDecisionReviewReject, rejected.Version, "wrong target", "ref")},
		"unknown kind":            {Type: MessageObjection, TaskID: rejected.ID, Payload: objectionPayload(t, rejected.ID, "approval", rejected.Version, "unknown kind", "ref")},
		"missing task":            {Type: MessageObjection, Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "no task", "ref")},
		"unknown decision":        {Type: MessageObjection, TaskID: rejected.ID, Payload: objectionPayload(t, rejected.ID, ObjectionDecisionCancelRequest, rejected.Version, "not a cancel", "ref")},
		"text instead of payload": {Type: MessageObjection, TaskID: rejected.ID, Text: "objection", Payload: json.RawMessage(`{}`)},
	} {
		_, err := s.SendMessage(ctx, mock, "obj-bad-"+name, "demo", in)
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
	if rows := len(okVal[[]Message](t)(s.Messages(ctx, operator, "demo", 0, 500, rejected.ID))); rows != beforeRows {
		t.Fatalf("invalid objections wrote %d message rows", rows-beforeRows)
	}

	// Request revision binds the version produced by the revision decision.
	readied := okVal[Task](t)(s.RequestRevision(ctx, operator, "obj-rev", "demo", rejected.ID, Revision{rejected.Version, "revise once"}))
	okVal[Message](t)(s.SendMessage(ctx, mock, "obj-raise-2", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionRequestRevision, readied.Version, "revision scope too broad", "revision:1"),
	}))
	// Reassignment binds the version produced by the reassignment.
	reassigned := okVal[Task](t)(s.ReassignTask(ctx, operator, "obj-reassign", "demo", rejected.ID, ReassignRequest{readied.Version, mock.ActorID, "hand to mock"}))
	okVal[Message](t)(s.SendMessage(ctx, mock, "obj-raise-3", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReassignment, reassigned.Version, "reassigning to the same agent", "reassign:1"),
	}))
	// Cancel request binds the version produced by the cancel request.
	claimed := okVal[Task](t)(s.Claim(ctx, mock, "obj-claim", "demo", rejected.ID, Claim{reassigned.Version, 60}))
	cancelRequested := okVal[Task](t)(s.RequestCancel(ctx, operator, "obj-cancel-req", "demo", rejected.ID, Versioned{claimed.Version}))
	okVal[Message](t)(s.SendMessage(ctx, mock, "obj-raise-4", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionCancelRequest, cancelRequested.Version, "cancellation was not justified", "cancel:1"),
	}))

	// Per-task cap: 4 raised, one more allowed, the sixth is rejected.
	okVal[Message](t)(s.SendMessage(ctx, mock, "obj-raise-5", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionCancelRequest, cancelRequested.Version, "second objection against the same decision", "cancel:2"),
	}))
	_, err := s.SendMessage(ctx, mock, "obj-raise-6", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionCancelRequest, cancelRequested.Version, "over cap", "cancel:3"),
	})
	requireError(t, err, ErrConflict)
	list = okVal[[]Objection](t)(s.ListObjections(ctx, operator, "demo", rejected.ID, 0, 50))
	if len(list) != MaxTaskObjections {
		t.Fatalf("objections=%d, want %d", len(list), MaxTaskObjections)
	}
	// Disposition never changes the task either.
	disposed := okVal[Objection](t)(s.DisposeObjection(ctx, operator, "obj-disp-1", "demo", rejected.ID, list[0].MessageID, ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "accepted for review"}))
	if disposed.Status != ObjectionAccepted || disposed.DispositionVersion != 1 || disposed.DecidedBy != operator.ActorID {
		t.Fatalf("disposed=%+v", disposed)
	}
	final := okVal[Task](t)(s.GetTask(ctx, operator, "demo", rejected.ID))
	if final.State != cancelRequested.State || final.Version != cancelRequested.Version || final.Budget != cancelRequested.Budget || final.Usage != cancelRequested.Usage {
		t.Fatalf("accepted disposition changed the task: before=%+v after=%+v", cancelRequested, final)
	}
}

func TestObjectionDispositionRequiresHumanAndIsFinal(t *testing.T) {
	s := setup(t)
	_, rejected := rejectedTaskForObjection(t, s, "disp-task")
	reviewer := Principal{TenantID: "org-a", ActorID: "reviewer", Kind: Human}
	viewer := Principal{TenantID: "org-a", ActorID: "viewer", Kind: Human}
	okVal[WorkspaceMember](t)(s.SetWorkspaceRole(ctx, operator, "disp-role-reviewer", DefaultWorkspace, reviewer.ActorID, RoleReviewer))
	okVal[WorkspaceMember](t)(s.SetWorkspaceRole(ctx, operator, "disp-role-viewer", DefaultWorkspace, viewer.ActorID, RoleViewer))

	first := okVal[Message](t)(s.SendMessage(ctx, mock, "disp-raise-1", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "verifier output was ignored", "artifact:1"),
	}))
	second := okVal[Message](t)(s.SendMessage(ctx, mock, "disp-raise-2", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "second objection", "artifact:1"),
	}))

	// Agents and read-only viewers cannot record a disposition.
	_, err := s.DisposeObjection(ctx, mock, "disp-mock", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "self accept"})
	requireError(t, err, ErrDenied)
	_, err = s.DisposeObjection(ctx, viewer, "disp-viewer", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "viewer"})
	requireError(t, err, ErrDenied)
	// Validation and version fencing.
	_, err = s.DisposeObjection(ctx, reviewer, "disp-bad-status", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: "ignored", Reason: "bad status"})
	requireError(t, err, ErrInvalid)
	_, err = s.DisposeObjection(ctx, reviewer, "disp-no-reason", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionRejected, Reason: "  "})
	requireError(t, err, ErrInvalid)
	_, err = s.DisposeObjection(ctx, reviewer, "disp-stale", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 1, Status: ObjectionRejected, Reason: "wrong version"})
	requireError(t, err, ErrConflict)
	_, err = s.DisposeObjection(ctx, reviewer, "disp-not-objection", "demo", rejected.ID, "no-such-message", ObjectionDispositionInput{Version: 0, Status: ObjectionRejected, Reason: "missing"})
	requireError(t, err, ErrNotFound)

	accepted := okVal[Objection](t)(s.DisposeObjection(ctx, reviewer, "disp-reviewer-accept", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "evidence confirmed"}))
	if accepted.Status != ObjectionAccepted || accepted.DecisionReason != "evidence confirmed" || accepted.DecidedBy != reviewer.ActorID || accepted.DecidedAt == 0 {
		t.Fatalf("accepted=%+v", accepted)
	}
	// Replay of the same idempotency key returns the same disposition.
	replayed := okVal[Objection](t)(s.DisposeObjection(ctx, reviewer, "disp-reviewer-accept", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "evidence confirmed"}))
	if replayed.Status != accepted.Status || replayed.DecidedAt != accepted.DecidedAt || replayed.DecisionReason != accepted.DecisionReason {
		t.Fatalf("replay=%+v want %+v", replayed, accepted)
	}
	// A second disposition, even under a new key, is a final-state conflict.
	_, err = s.DisposeObjection(ctx, operator, "disp-again", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 1, Status: ObjectionRejected, Reason: "change mind"})
	requireError(t, err, ErrConflict)
	_, err = s.DisposeObjection(ctx, operator, "disp-again-zero", "demo", rejected.ID, first.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionRejected, Reason: "change mind"})
	requireError(t, err, ErrConflict)
	// The original rejection remains in force.
	task := okVal[Task](t)(s.GetTask(ctx, operator, "demo", rejected.ID))
	if task.State != Rejected {
		t.Fatalf("accepted objection changed task state: %s", task.State)
	}
	// Second objection is still pending and listed with its own status.
	list := okVal[[]Objection](t)(s.ListObjections(ctx, operator, "demo", rejected.ID, 0, 50))
	if len(list) != 2 || list[0].Status != ObjectionAccepted || list[1].Status != ObjectionPending || list[1].MessageID != second.ID {
		t.Fatalf("objections=%+v", list)
	}
	// Paged listing honours the message sequence cursor.
	page := okVal[[]Objection](t)(s.ListObjections(ctx, operator, "demo", rejected.ID, first.Sequence, 50))
	if len(page) != 1 || page[0].MessageID != second.ID {
		t.Fatalf("paged objections=%+v", page)
	}
}

func TestObjectionAttentionAlertAndRedaction(t *testing.T) {
	s := setup(t)
	_, rejected := rejectedTaskForObjection(t, s, "att-task")
	first := okVal[Message](t)(s.SendMessage(ctx, mock, "att-raise-1", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "first objection", "artifact:1"),
	}))
	second := okVal[Message](t)(s.SendMessage(ctx, mock, "att-raise-2", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "second objection", "artifact:2"),
	}))
	find := func(att Attention) *AttentionItem {
		for i := range att.Items {
			if att.Items[i].Kind == AttentionAlert && att.Items[i].Reason == ReasonObjectionRaised {
				return &att.Items[i]
			}
		}
		return nil
	}
	att := okVal[Attention](t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item := find(att)
	if item == nil || item.MessageID != second.ID || item.ObjectionCount != 2 || item.TaskID != rejected.ID || len(item.Actions) != 0 || att.SideEffects {
		t.Fatalf("objection attention item=%+v", item)
	}
	// Disposing one objection keeps the alert for the remaining pending one.
	okVal[Objection](t)(s.DisposeObjection(ctx, operator, "att-disp-1", "demo", rejected.ID, second.ID, ObjectionDispositionInput{Version: 0, Status: ObjectionRejected, Reason: "not accepted"}))
	item = find(okVal[Attention](t)(s.Attention(ctx, operator, "demo", AttentionRequest{})))
	if item == nil || item.MessageID != first.ID || item.ObjectionCount != 1 {
		t.Fatalf("remaining objection attention item=%+v", item)
	}
	// Redacting the last pending objection removes it from attention and hides its payload.
	redacted := okVal[Message](t)(s.RedactMessage(ctx, operator, "att-redact", "demo", first.ID, RedactMessageInput{Reason: RedactPrivacy}))
	if redacted.Text != "" || len(redacted.Payload) != 0 {
		t.Fatalf("redacted message leaked body: %+v", redacted)
	}
	if item = find(okVal[Attention](t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))); item != nil {
		t.Fatalf("redacted objection still alerts: %+v", item)
	}
	list := okVal[[]Objection](t)(s.ListObjections(ctx, operator, "demo", rejected.ID, 0, 50))
	if len(list) != 2 || !list[0].Redacted || list[0].Reason != "" || len(list[0].EvidenceRefs) != 0 {
		t.Fatalf("redacted objection exposed content: %+v", list)
	}
}

func TestObjectionRedactionScrubsDispositionReceipt(t *testing.T) {
	s := setup(t)
	_, rejected := rejectedTaskForObjection(t, s, "receipt-task")
	raised := okVal[Message](t)(s.SendMessage(ctx, mock, "receipt-raise", "demo", NewMessage{
		Type: MessageObjection, TaskID: rejected.ID,
		Payload: objectionPayload(t, rejected.ID, ObjectionDecisionReviewReject, rejected.Version, "confidential objection reason", "artifact:secret-ref"),
	}))
	input := ObjectionDispositionInput{Version: 0, Status: ObjectionAccepted, Reason: "evidence confirmed"}
	first := okVal[Objection](t)(s.DisposeObjection(ctx, operator, "receipt-disp", "demo", rejected.ID, raised.ID, input))
	if first.Reason != "confidential objection reason" || len(first.EvidenceRefs) != 1 || first.DecisionKind != ObjectionDecisionReviewReject {
		t.Fatalf("disposition = %+v", first)
	}
	// Redacting the source message must also scrub the stored disposition
	// receipt; replaying the same idempotency key may not restore the payload.
	okVal[Message](t)(s.RedactMessage(ctx, operator, "receipt-redact", "demo", raised.ID, RedactMessageInput{Reason: RedactPrivacy}))
	replayed := okVal[Objection](t)(s.DisposeObjection(ctx, operator, "receipt-disp", "demo", rejected.ID, raised.ID, input))
	if replayed.Reason != "" || len(replayed.EvidenceRefs) != 0 || replayed.DecisionKind != "" || replayed.DecisionVersion != 0 || !replayed.Redacted {
		t.Fatalf("replayed receipt leaked redacted content: %+v", replayed)
	}
	if replayed.Status != ObjectionAccepted || replayed.DecisionReason != "evidence confirmed" || replayed.DecidedBy != "operator" || replayed.DecidedAt != first.DecidedAt {
		t.Fatalf("replayed receipt lost its disposition facts: %+v", replayed)
	}
}

func TestObjectionHTTPHostAndMCPReadSurface(t *testing.T) {
	expected := map[string]bool{
		"/v1/projects/{project}/tasks/{task}/objections":                         false,
		"/v1/projects/{project}/tasks/{task}/objections/{objection}/disposition": false,
	}
	for _, route := range HostRoutes() {
		if _, ok := expected[route.Path]; ok {
			expected[route.Path] = true
		}
	}
	for route, present := range expected {
		if !present {
			t.Fatalf("HostRoutes missing %q", route)
		}
	}

	s := setup(t)
	_, rejected := rejectedTaskForObjection(t, s, "http-task")
	h := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return mock, nil })
	body := fmt.Sprintf(`{"message_id":"obj-msg-1","message_type":"objection.raise","task_id":%q,"payload":{"decision_kind":"review_reject","target_id":%q,"decision_version":%d,"reason":"http objection","evidence_refs":["artifact:1"]}}`,
		rejected.ID, rejected.ID, rejected.Version)
	res := request(h, http.MethodPost, "/v1/projects/demo/messages", "", "http-obj-key", body)
	if res.Code != http.StatusOK {
		t.Fatalf("raise objection status=%d body=%s", res.Code, res.Body.String())
	}
	human := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	res = request(human, http.MethodGet, "/v1/projects/demo/tasks/"+rejected.ID+"/objections", "", "", "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"message_id":"obj-msg-1"`) || !strings.Contains(res.Body.String(), `"status":"pending"`) {
		t.Fatalf("list objections status=%d body=%s", res.Code, res.Body.String())
	}
	// A mock principal cannot record the disposition.
	res = request(h, http.MethodPost, "/v1/projects/demo/tasks/"+rejected.ID+"/objections/obj-msg-1/disposition", "", "http-disp-mock", `{"version":0,"status":"accepted","reason":"self"}`)
	if res.Code != http.StatusForbidden {
		t.Fatalf("mock disposition status=%d body=%s", res.Code, res.Body.String())
	}
	res = request(human, http.MethodPost, "/v1/projects/demo/tasks/"+rejected.ID+"/objections/obj-msg-1/disposition", "", "http-disp-human", `{"version":0,"status":"accepted","reason":"confirmed by owner"}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"status":"accepted"`) {
		t.Fatalf("disposition status=%d body=%s", res.Code, res.Body.String())
	}
	res = request(human, http.MethodPost, "/v1/projects/demo/tasks/"+rejected.ID+"/objections/obj-msg-1/disposition", "", "http-disp-again", `{"version":0,"status":"rejected","reason":"too late"}`)
	if res.Code != http.StatusConflict {
		t.Fatalf("second disposition status=%d body=%s", res.Code, res.Body.String())
	}

	// MCP read tool lists the same objections under a read-only token.
	created := createToken(t, s, operator, "obj-mcp", NewAccessToken{Name: "obj", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7})
	server := httptest.NewServer(NewMCPHandler(s))
	defer server.Close()
	data := mcpToolData(t, mcpToolCall(t, server.URL, created.Secret, "objections.list", map[string]any{"project": "demo", "task": rejected.ID}))
	items, _ := data["objections"].([]any)
	if data["side_effects"] != false || len(items) != 1 {
		t.Fatalf("objections.list=%+v", data)
	}
	first, _ := items[0].(map[string]any)
	if first["status"] != "accepted" || first["decision_kind"] != "review_reject" {
		t.Fatalf("objections.list item=%+v", first)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, created.Secret, "objections.list", map[string]any{"project": "demo", "task": rejected.ID, "extra": true})); code != "validation" {
		t.Fatalf("objections.list extra field code=%q", code)
	}
}

func TestMigrationV40WidensMessageTypesAndPreservesMessages(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mig40.db"
	s := okVal[*Store](t)(Open(path))
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mig40-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	task := create(t, s, "mig40-task")
	running := start(t, s, task)
	awaiting := okVal[Task](t)(s.SubmitResult(ctx, mock, "mig40-res", "demo", running.ID, MockResult(running, "expected text", 2)))
	rejected := okVal[Task](t)(s.Review(ctx, operator, "mig40-rej", "demo", awaiting.ID, Review{awaiting.Version, awaiting.ArtifactVersion, awaiting.ArtifactHash, false, "not accepted"}))
	kept := okVal[Message](t)(s.SendMessage(ctx, operator, "mig40-msg", "demo", NewMessage{Type: MessageSend, TaskID: task.ID, Text: "kept across v40"}))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Rebuild cc_message with the pre-v40 CHECK and stamp version 39 the way a
	// database written by the previous release looks.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`PRAGMA foreign_keys = OFF`,
		`DROP TABLE cc_objection_disposition`,
		`DROP INDEX IF EXISTS cc_message_scope`,
		`DROP INDEX IF EXISTS cc_message_task`,
		`CREATE TABLE cc_message_v39 (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL, tenant_id TEXT NOT NULL, project_id TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  message_type TEXT NOT NULL CHECK(message_type IN ('message.send','request.help','request.tool','proposal.replan','observation','evidence.submit','approval.request')),
  actor_id TEXT NOT NULL, actor_kind TEXT NOT NULL CHECK(actor_kind IN ('human','mock_harness')),
  trace_id TEXT NOT NULL, causation_id TEXT NOT NULL DEFAULT '', protocol_version TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '', payload TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
  UNIQUE(tenant_id,project_id,id), FOREIGN KEY(tenant_id,project_id) REFERENCES cc_project(tenant_id,id)
)`,
		`INSERT INTO cc_message_v39(sequence,id,tenant_id,project_id,task_id,message_type,actor_id,actor_kind,trace_id,causation_id,protocol_version,text,payload,created_at)
 SELECT sequence,id,tenant_id,project_id,task_id,message_type,actor_id,actor_kind,trace_id,causation_id,protocol_version,text,payload,created_at FROM cc_message`,
		`DROP TABLE cc_message`,
		`ALTER TABLE cc_message_v39 RENAME TO cc_message`,
		`CREATE INDEX cc_message_scope ON cc_message(tenant_id,project_id,sequence)`,
		`CREATE INDEX cc_message_task ON cc_message(tenant_id,project_id,task_id,sequence)`,
		`PRAGMA user_version = 39`,
	} {
		if _, err := raw.Exec(statement); err != nil {
			raw.Close()
			t.Fatalf("downgrade v39: %v", err)
		}
	}
	raw.Close()

	reopened := okVal[*Store](t)(Open(path))
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version=%d err=%v want 40", version, err)
	}
	messages := okVal[[]Message](t)(reopened.Messages(ctx, operator, "demo", 0, 50, task.ID))
	if len(messages) != 1 || messages[0].ID != kept.ID || messages[0].Text != "kept across v40" {
		t.Fatalf("messages after migration=%+v", messages)
	}
	raised := okVal[Message](t)(reopened.SendMessage(ctx, mock, "mig40-raise", "demo", NewMessage{
		Type: MessageObjection, TaskID: task.ID,
		Payload: objectionPayload(t, task.ID, ObjectionDecisionReviewReject, rejected.Version, "post-migration objection", "ref"),
	}))
	if raised.Type != MessageObjection {
		t.Fatalf("post-migration objection=%+v", raised)
	}
	var count int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM cc_objection_disposition`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("disposition table count=%d err=%v", count, err)
	}
}

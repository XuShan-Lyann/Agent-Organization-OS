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
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustRetention(t *testing.T) func(MessageRetentionPolicy, error) MessageRetentionPolicy {
	t.Helper()
	return func(value MessageRetentionPolicy, err error) MessageRetentionPolicy { return must(t, value, err) }
}

func mustCandidates(t *testing.T) func(RetentionCandidates, error) RetentionCandidates {
	t.Helper()
	return func(value RetentionCandidates, err error) RetentionCandidates { return must(t, value, err) }
}

func TestMessageRedactionPreservesAuditAndSanitizesReplay(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "redaction-viewer", RoleViewer)
	editor := secondHuman(t, s, "redaction-editor", RoleOperator)
	task := create(t, s, "redaction-task")
	input := NewMessage{MessageID: "note", Type: MessageSend, TaskID: task.ID, Text: "synthetic private content"}
	original := mustMessage(t)(s.SendMessage(ctx, editor, "send", "demo", input))
	structured := NewMessage{Type: MessageHelp, TaskID: task.ID, CausationID: original.ID, Payload: json.RawMessage(`{"question":"synthetic confidential question"}`)}
	second := mustMessage(t)(s.SendMessage(ctx, editor, "structured", "demo", structured))
	beforeTask := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	beforeEvents := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	for _, p := range []Principal{viewer, editor, mock, {TenantID: "foreign", ActorID: operator.ActorID, Kind: Human}} {
		_, err := s.RedactMessage(ctx, p, "denied", "demo", original.ID, RedactMessageInput{Reason: RedactPrivacy})
		requireError(t, err, ErrDenied)
	}
	redacted := mustMessage(t)(s.RedactMessage(ctx, operator, "redact-note", "demo", original.ID, RedactMessageInput{Reason: RedactPrivacy}))
	if redacted.ID != original.ID || redacted.Sequence != original.Sequence || redacted.Actor != original.Actor || redacted.TaskID != original.TaskID || redacted.TraceID != original.TraceID || redacted.CreatedAt != original.CreatedAt || redacted.Text != "" || len(redacted.Payload) != 0 || redacted.RedactedBy != operator.ActorID || redacted.RedactedAt <= 0 || redacted.RedactionReason != RedactPrivacy {
		t.Fatal(redacted)
	}
	redactedStructured := mustMessage(t)(s.RedactMessage(ctx, operator, "redact-structured", "demo", second.ID, RedactMessageInput{Reason: RedactConfidential}))
	if redactedStructured.CausationID != original.ID || redactedStructured.Type != second.Type || len(redactedStructured.Payload) != 0 {
		t.Fatal(redactedStructured)
	}
	for _, p := range []Principal{operator, viewer, mock} {
		page := mustMessagePage(t)(s.Messages(ctx, p, "demo", 0, 10, task.ID))
		if len(page) != 2 || page[0].RedactedAt == 0 || page[1].RedactedAt == 0 || page[0].Text != "" || len(page[1].Payload) != 0 {
			t.Fatal(page)
		}
	}
	for _, replay := range []Message{mustMessage(t)(s.SendMessage(ctx, editor, "send", "demo", input)), mustMessage(t)(s.SendMessage(ctx, editor, "structured", "demo", structured))} {
		if replay.Text != "" || len(replay.Payload) != 0 || replay.RedactedAt == 0 {
			t.Fatal(replay)
		}
	}
	var remaining int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_message WHERE tenant_id=? AND project_id=? AND (text<>'' OR payload<>'')`, operator.TenantID, "demo").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("body remains: %d %v", remaining, err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND (response LIKE '%synthetic private content%' OR response LIKE '%synthetic confidential question%')`, operator.TenantID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("receipt contains body: %d %v", remaining, err)
	}
	if got := mustMessage(t)(s.RedactMessage(ctx, operator, "redact-note", "demo", original.ID, RedactMessageInput{Reason: RedactPrivacy})); got.RedactedAt != redacted.RedactedAt {
		t.Fatal(got)
	}
	if got := mustMessage(t)(s.RedactMessage(ctx, operator, "redact-again", "demo", original.ID, RedactMessageInput{Reason: RedactPrivacy})); got.RedactedAt != redacted.RedactedAt {
		t.Fatal(got)
	}
	_, err := s.RedactMessage(ctx, operator, "change-reason", "demo", original.ID, RedactMessageInput{Reason: RedactConfidential})
	requireError(t, err, ErrConflict)
	_, err = s.RedactMessage(ctx, operator, "missing", "demo", "missing", RedactMessageInput{Reason: RedactPrivacy})
	requireError(t, err, ErrNotFound)
	afterEvents := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if len(afterEvents) != len(beforeEvents)+2 || afterEvents[len(afterEvents)-1].Type != "message.redacted" {
		t.Fatal(afterEvents)
	}
	if after := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID)); after != beforeTask {
		t.Fatal(after)
	}
	if state := mustReadState(t)(s.GetMessageReadState(ctx, viewer, "demo", "")); state.UnreadCount != 2 || state.LatestSequence != second.Sequence {
		t.Fatal(state)
	}
	if page := mustNotificationPage(t)(s.NotificationSummary(ctx, viewer, DefaultWorkspace, "", 10)); len(page.Items) != 1 || page.Items[0].NotificationCount != 0 || page.Items[0].UnreadCount != 2 {
		t.Fatal(page)
	}
	// A historical message remains a valid causation reference, not a command.
	mustMessage(t)(s.SendMessage(ctx, operator, "followup", "demo", NewMessage{Type: MessageSend, Text: "Follow-up", CausationID: original.ID}))
}

func TestMessageRetentionReviewAndBoundaries(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "retention-viewer", RoleViewer)
	fixed := time.Now().UTC()
	s.now = func() time.Time { return fixed.Add(-48 * time.Hour) }
	old := mustMessage(t)(s.SendMessage(ctx, operator, "old", "demo", NewMessage{Type: MessageSend, Text: "Old"}))
	old2 := mustMessage(t)(s.SendMessage(ctx, operator, "old2", "demo", NewMessage{Type: MessageSend, Text: "Old second"}))
	s.now = func() time.Time { return fixed }
	recent := mustMessage(t)(s.SendMessage(ctx, operator, "recent", "demo", NewMessage{Type: MessageSend, Text: "Recent"}))
	initial := mustRetention(t)(s.GetMessageRetention(ctx, operator, "demo"))
	if initial.RetentionDays != 0 || initial.Version != 0 || initial.UpdatedBy != "" {
		t.Fatal(initial)
	}
	if page := mustCandidates(t)(s.ListRetentionCandidates(ctx, operator, "demo", 0, 10)); len(page.Items) != 0 || page.Cutoff != 0 {
		t.Fatal(page)
	}
	_, err := s.RedactMessage(ctx, operator, "disabled-retention", "demo", old.ID, RedactMessageInput{Reason: RedactRetention})
	requireError(t, err, ErrConflict)
	_, err = s.UpdateMessageRetention(ctx, viewer, "viewer-policy", "demo", SetMessageRetentionPolicy{RetentionDays: 1})
	requireError(t, err, ErrDenied)
	_, err = s.ListRetentionCandidates(ctx, viewer, "demo", 0, 10)
	requireError(t, err, ErrDenied)
	policy := mustRetention(t)(s.UpdateMessageRetention(ctx, operator, "set-policy", "demo", SetMessageRetentionPolicy{RetentionDays: 1}))
	if policy.Version != 1 || policy.UpdatedBy != operator.ActorID {
		t.Fatal(policy)
	}
	_, err = s.UpdateMessageRetention(ctx, operator, "stale", "demo", SetMessageRetentionPolicy{RetentionDays: 2})
	requireError(t, err, ErrConflict)
	_, err = s.UpdateMessageRetention(ctx, operator, "invalid", "demo", SetMessageRetentionPolicy{RetentionDays: MaxRetentionDays + 1, Version: 1})
	requireError(t, err, ErrInvalid)
	page := mustCandidates(t)(s.ListRetentionCandidates(ctx, operator, "demo", 0, 1))
	if page.Policy != policy || page.Cutoff != fixed.Unix()-86400 || len(page.Items) != 1 || page.Items[0].MessageID != old.ID || page.NextAfter != old.Sequence {
		t.Fatal(page)
	}
	next := mustCandidates(t)(s.ListRetentionCandidates(ctx, operator, "demo", page.NextAfter, 1))
	if len(next.Items) != 1 || next.Items[0].MessageID != old2.ID || next.NextAfter != 0 {
		t.Fatal(next)
	}
	encoded, err := json.Marshal(page)
	if err != nil || strings.Contains(string(encoded), "Old") {
		t.Fatalf("candidate leaked body: %s", encoded)
	}
	if messages := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, "")); len(messages) != 3 || messages[0].Text != "Old" {
		t.Fatal("policy automatically altered records")
	}
	_, err = s.RedactMessage(ctx, operator, "too-recent", "demo", recent.ID, RedactMessageInput{Reason: RedactRetention})
	requireError(t, err, ErrConflict)
	mustMessage(t)(s.RedactMessage(ctx, operator, "old-redact", "demo", old.ID, RedactMessageInput{Reason: RedactRetention}))
	if page := mustCandidates(t)(s.ListRetentionCandidates(ctx, operator, "demo", 0, 100)); len(page.Items) != 1 || page.Items[0].MessageID != old2.ID {
		t.Fatal(page)
	}
	mustRetention(t)(s.UpdateMessageRetention(ctx, operator, "disabled", "demo", SetMessageRetentionPolicy{RetentionDays: 0, Version: 1}))
	_, err = s.RedactMessage(ctx, operator, "stale-candidate", "demo", old2.ID, RedactMessageInput{Reason: RedactRetention})
	requireError(t, err, ErrConflict)
	if page := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, "")); page[1].Text != "Old second" || page[2].Text != "Recent" {
		t.Fatal(page)
	}
}

func TestMessageRedactionTransactionAndScopeIsolation(t *testing.T) {
	s := setup(t)
	otherTenant := Principal{TenantID: "org-b", ActorID: operator.ActorID, Kind: Human}
	if _, err := s.CreateOrganization(ctx, otherTenant, "org", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, otherTenant, "project", "demo", "Other project"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project-other", "other", "Other"); err != nil {
		t.Fatal(err)
	}
	input := NewMessage{MessageID: "shared-id", Type: MessageSend, Text: "Synthetic body"}
	mustMessage(t)(s.SendMessage(ctx, operator, "same-key", "demo", input))
	mustMessage(t)(s.SendMessage(ctx, otherTenant, "same-key", "demo", input))
	mustMessage(t)(s.SendMessage(ctx, operator, "other-key", "other", input))
	// A simulated storage error must roll back the entire redaction transaction.
	if _, err := s.db.Exec(`CREATE TRIGGER fixture_receipt_error BEFORE UPDATE OF response ON cc_command BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedactMessage(ctx, operator, "redact", "demo", input.MessageID, RedactMessageInput{Reason: RedactPrivacy}); err == nil {
		t.Fatal("redaction unexpectedly committed")
	}
	if page := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, "")); len(page) != 1 || page[0].Text != input.Text || page[0].RedactedAt != 0 {
		t.Fatal(page)
	}
	var auditCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_message_redaction`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatalf("partial audit: %d %v", auditCount, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER fixture_receipt_error`); err != nil {
		t.Fatal(err)
	}
	mustMessage(t)(s.RedactMessage(ctx, operator, "redact", "demo", input.MessageID, RedactMessageInput{Reason: RedactPrivacy}))
	for _, replay := range []Message{mustMessage(t)(s.SendMessage(ctx, otherTenant, "same-key", "demo", input)), mustMessage(t)(s.SendMessage(ctx, operator, "other-key", "other", input))} {
		if replay.Text != input.Text || replay.RedactedAt != 0 {
			t.Fatal("redaction escaped project/tenant scope", replay)
		}
	}
}

func TestMessageRedactionMCPReadContract(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	input := NewMessage{Type: MessageSend, Text: "Synthetic confidential note"}
	message := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", input))
	mustMessage(t)(s.RedactMessage(ctx, operator, "redact", "demo", message.ID, RedactMessageInput{Reason: RedactPrivacy}))
	result := mcpToolCall(t, server.URL, secret, "messages.list", map[string]any{"project": "demo"})
	data := mcpToolData(t, result)["messages"].([]any)
	if len(data) != 1 {
		t.Fatal(data)
	}
	record, ok := data[0].(map[string]any)
	if !ok || record["message_id"] != message.ID || record["redaction_reason"] != string(RedactPrivacy) || record["text"] != nil || record["payload"] != nil {
		t.Fatal(data)
	}
	encoded, err := json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), input.Text) {
		t.Fatal("MCP response contains redacted body")
	}
}

func TestMessageGovernanceMigrationPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v11.db")
	s, err := Open(path)
	s = must(t, s, err)
	if _, err := s.CreateOrganization(ctx, operator, "org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	input := NewMessage{Type: MessageSend, Text: "Existing message"}
	message := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", input))
	// Reproduce the prior schema in a disposable database only.
	for _, query := range []string{`DROP TABLE cc_message_retention`, `DROP TABLE cc_message_redaction`, `PRAGMA user_version=11`} {
		if _, err := s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	if got := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", input)); got.Text != input.Text {
		t.Fatal(got)
	}
	policy := mustRetention(t)(s.UpdateMessageRetention(ctx, operator, "retention", "demo", SetMessageRetentionPolicy{RetentionDays: 30}))
	redacted := mustMessage(t)(s.RedactMessage(ctx, operator, "redact", "demo", message.ID, RedactMessageInput{Reason: RedactPrivacy}))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	defer s.Close()
	if got := mustRetention(t)(s.GetMessageRetention(ctx, operator, "demo")); got != policy {
		t.Fatal(got)
	}
	if got := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", input)); got.RedactedAt != redacted.RedactedAt || got.Text != "" {
		t.Fatal(got)
	}
}

func TestMessageGovernanceHTTP(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "governance-viewer", RoleViewer)
	message := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", NewMessage{Type: MessageSend, Text: "Synthetic note"}))
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		if r.Header.Get("Authorization") == "owner" {
			return operator, nil
		}
		return viewer, nil
	})
	policyPath := "/v1/projects/demo/message-retention"
	redactPath := "/v1/projects/demo/messages/" + message.ID + "/redact"
	for _, test := range []struct {
		method, path, identity, key, body string
		code                              int
	}{
		{"GET", policyPath, "owner", "", "", 200},
		{"GET", policyPath, "viewer", "", "", 403},
		{"GET", policyPath + "/candidates?after=1&after=2", "owner", "", "", 400},
		{"POST", policyPath, "owner", "policy", `{"version":0}`, 400},
		{"POST", policyPath, "owner", "policy", `{"retention_days":30,"version":0}`, 200},
		{"POST", redactPath, "viewer", "redact", `{"reason":"privacy"}`, 403},
		{"POST", redactPath, "owner", "redact", `{"reason":"invalid"}`, 400},
		{"POST", redactPath, "owner", "redact", `{"reason":"privacy"}`, 200},
	} {
		w := request(h, test.method, test.path, test.identity, test.key, test.body)
		if w.Code != test.code {
			t.Fatalf("%s %s status=%d want=%d body=%s", test.method, test.path, w.Code, test.code, w.Body.String())
		}
	}
}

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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mustMessage(t *testing.T) func(Message, error) Message {
	t.Helper()
	return func(value Message, err error) Message { return must(t, value, err) }
}

func mustMessagePage(t *testing.T) func([]Message, error) []Message {
	t.Helper()
	return func(value []Message, err error) []Message { return must(t, value, err) }
}

func TestMessagesAreAppendOnlyAndDoNotMutateTasks(t *testing.T) {
	s := setup(t)
	task := create(t, s, "message-task")
	before := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))

	first := mustMessage(t)(s.SendMessage(ctx, operator, "message-first", "demo", NewMessage{
		Type: MessageSend, Text: "Please review the current fixture.",
	}))
	if first.ID == "" || first.TraceID == "" || first.Sequence <= 0 || first.ProtocolVersion != ProtocolVersion || first.Actor != (MessageActor{Human, operator.ActorID}) || first.Payload != nil {
		t.Fatal(first)
	}
	after := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	if after != before {
		t.Fatalf("natural-language message changed task: before=%+v after=%+v", before, after)
	}

	second := mustMessage(t)(s.SendMessage(ctx, operator, "message-second", "demo", NewMessage{
		Type: MessageObservation, TaskID: task.ID, CausationID: first.ID,
		Payload: json.RawMessage(`{"summary":"The fixture is readable","evidence":"manual check"}`),
	}))
	if second.Sequence <= first.Sequence || second.CausationID != first.ID || second.TaskID != task.ID || len(second.Payload) == 0 {
		t.Fatal(second)
	}

	messages := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, ""))
	if len(messages) != 2 || messages[0].ID != first.ID || messages[1].ID != second.ID {
		t.Fatal(messages)
	}
	scoped := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, task.ID))
	if len(scoped) != 1 || scoped[0].ID != second.ID {
		t.Fatal(scoped)
	}
	page := mustMessagePage(t)(s.Messages(ctx, operator, "demo", first.Sequence, 10, ""))
	if len(page) != 1 || page[0].ID != second.ID {
		t.Fatal(page)
	}

	replayed := mustMessage(t)(s.SendMessage(ctx, operator, "message-first", "demo", NewMessage{
		Type: MessageSend, Text: "Please review the current fixture.",
	}))
	if replayed.Sequence != first.Sequence || replayed.ID != first.ID || replayed.TraceID != first.TraceID {
		t.Fatalf("replay returned a different message: first=%+v replay=%+v", first, replayed)
	}
	if messages := mustMessagePage(t)(s.Messages(ctx, operator, "demo", 0, 10, "")); len(messages) != 2 {
		t.Fatalf("replay appended a message: %+v", messages)
	}
	_, err := s.SendMessage(ctx, operator, "message-first", "demo", NewMessage{Type: MessageSend, Text: "Different payload."})
	requireError(t, err, ErrConflict)
	_, err = s.SendMessage(ctx, operator, "duplicate-id", "demo", NewMessage{MessageID: first.ID, Type: MessageSend, Text: "Duplicate id."})
	requireError(t, err, ErrConflict)

	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if len(events) != 5 || events[len(events)-1].Type != "message.sent" || events[len(events)-2].Type != "message.sent" {
		t.Fatal(events)
	}
}

func TestStructuredMessagePayloadValidation(t *testing.T) {
	s := setup(t)
	hash := strings.Repeat("a", 64)
	tests := []struct {
		name  string
		input NewMessage
		valid bool
	}{
		{"natural language", NewMessage{Type: MessageSend, Text: "hello"}, true},
		{"natural language payload confusion", NewMessage{Type: MessageSend, Text: "hello", Payload: json.RawMessage(`{"summary":"x"}`)}, false},
		{"natural language empty", NewMessage{Type: MessageSend, Text: "  "}, false},
		{"help", NewMessage{Type: MessageHelp, Payload: json.RawMessage(`{"question":"Need a decision","blocking":true}`)}, true},
		{"help unknown field", NewMessage{Type: MessageHelp, Payload: json.RawMessage(`{"question":"Need a decision","extra":true}`)}, false},
		{"help null", NewMessage{Type: MessageHelp, Payload: json.RawMessage(`null`)}, false},
		{"tool", NewMessage{Type: MessageTool, Payload: json.RawMessage(`{"tool":"runner","reason":"Run tests"}`)}, true},
		{"tool invalid name", NewMessage{Type: MessageTool, Payload: json.RawMessage(`{"tool":"bad name","reason":"Run tests"}`)}, false},
		{"replan", NewMessage{Type: MessageReplan, Payload: json.RawMessage(`{"summary":"Split work","changes":["one","two"]}`)}, true},
		{"replan empty changes", NewMessage{Type: MessageReplan, Payload: json.RawMessage(`{"summary":"Split work","changes":[]}`)}, false},
		{"observation", NewMessage{Type: MessageObservation, Payload: json.RawMessage(`{"summary":"Saw exit code 1","evidence":"log tail"}`)}, true},
		{"observation text confusion", NewMessage{Type: MessageObservation, Text: "also text", Payload: json.RawMessage(`{"summary":"Saw exit code 1"}`)}, false},
		{"evidence", NewMessage{Type: MessageEvidence, Payload: json.RawMessage(`{"summary":"Artifact ready","artifact_hash":"` + hash + `","evidence":"checksum"}`)}, true},
		{"evidence bad hash", NewMessage{Type: MessageEvidence, Payload: json.RawMessage(`{"summary":"Artifact ready","artifact_hash":"abc"}`)}, false},
		{"approval", NewMessage{Type: MessageApproval, Payload: json.RawMessage(`{"summary":"Ship it","action":"release","risk":"high"}`)}, true},
		{"approval bad risk", NewMessage{Type: MessageApproval, Payload: json.RawMessage(`{"summary":"Ship it","action":"release","risk":"critical"}`)}, false},
		{"unknown type", NewMessage{Type: MessageType("task.complete"), Text: "not allowed"}, false},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			message, err := s.SendMessage(ctx, operator, fmt.Sprintf("structured-%d", index), "demo", test.input)
			if !test.valid {
				requireError(t, err, ErrInvalid)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if message.Type != test.input.Type || (test.input.Type != MessageSend && !json.Valid(message.Payload)) {
				t.Fatal(message)
			}
		})
	}
}

func TestMessageAuthorizationAndScope(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "message-viewer", RoleViewer)
	reviewer := secondHuman(t, s, "message-reviewer", RoleReviewer)
	task := create(t, s, "scoped")

	if _, err := s.SendMessage(ctx, viewer, "viewer-send", "demo", NewMessage{Type: MessageSend, Text: "hello"}); err != ErrDenied {
		t.Fatalf("viewer send error = %v, want denied", err)
	}
	if _, err := s.SendMessage(ctx, reviewer, "reviewer-send", "demo", NewMessage{Type: MessageSend, Text: "hello"}); err != ErrDenied {
		t.Fatalf("reviewer send error = %v, want denied", err)
	}
	human := mustMessage(t)(s.SendMessage(ctx, operator, "human-send", "demo", NewMessage{Type: MessageSend, Text: "hello"}))
	read, err := s.Messages(ctx, viewer, "demo", 0, 10, "")
	if err != nil || len(read) != 1 || read[0].ID != human.ID {
		t.Fatalf("viewer read=%+v err=%v", read, err)
	}
	mockMessage := mustMessage(t)(s.SendMessage(ctx, mock, "mock-send", "demo", NewMessage{Type: MessageObservation, TaskID: task.ID, Payload: json.RawMessage(`{"summary":"mock observation"}`)}))
	mockRead, err := s.Messages(ctx, mock, "demo", 0, 10, task.ID)
	if err != nil || len(mockRead) != 1 || mockRead[0].ID != mockMessage.ID {
		t.Fatalf("mock read=%+v err=%v", mockRead, err)
	}
	_, err = s.SendMessage(ctx, Principal{TenantID: operator.TenantID, ActorID: "ghost", Kind: Mock}, "ghost", "demo", NewMessage{Type: MessageSend, Text: "hello"})
	requireError(t, err, ErrDenied)
	_, err = s.SendMessage(ctx, Principal{TenantID: "org-b", ActorID: "foreign", Kind: Human}, "foreign", "demo", NewMessage{Type: MessageSend, Text: "hello"})
	requireError(t, err, ErrDenied)
	_, err = s.SendMessage(ctx, operator, "missing-task", "demo", NewMessage{Type: MessageSend, TaskID: "missing", Text: "hello"})
	requireError(t, err, ErrNotFound)
	_, err = s.Messages(ctx, operator, "demo", 0, 10, "missing")
	requireError(t, err, ErrNotFound)
	_, err = s.SendMessage(ctx, operator, "bad-causation", "demo", NewMessage{Type: MessageSend, Text: "hello", CausationID: "does-not-exist"})
	requireError(t, err, ErrInvalid)
	if _, err := s.DisableAgent(ctx, operator, "disable-mock", DefaultWorkspace, mock.ActorID); err != nil {
		t.Fatal(err)
	}
	_, err = s.SendMessage(ctx, mock, "disabled-mock", "demo", NewMessage{Type: MessageSend, Text: "hello"})
	requireError(t, err, ErrDenied)
}

func TestMessageHTTPContract(t *testing.T) {
	s := setup(t)
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		switch r.Header.Get("Authorization") {
		case "test-human":
			return operator, nil
		case "test-mock":
			return mock, nil
		default:
			return Principal{}, ErrDenied
		}
	})
	assert := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d want %d, body=%s", w.Code, code, w.Body.String())
		}
	}
	assert(request(h, "POST", "/v1/projects/demo/messages", "test-human", "http-message", `{"message_type":"message.send","text":"hello from HTTP"}`), 200)
	assert(request(h, "POST", "/v1/projects/demo/messages", "test-human", "http-structured", `{"message_type":"request.help","payload":{"question":"Need a decision"}}`), 200)
	assert(request(h, "POST", "/v1/projects/demo/messages", "test-human", "http-invalid", `{"message_type":"message.send","text":""}`), 400)
	assert(request(h, "POST", "/v1/projects/demo/messages", "test-human", "http-unknown", `{"message_type":"message.send","text":"hello","extra":true}`), 400)
	assert(request(h, "GET", "/v1/projects/demo/messages", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/messages?task=missing", "test-human", "", ""), 404)
	assert(request(h, "GET", "/v1/projects/demo/messages?task=a&task=b", "test-human", "", ""), 400)
	w := request(h, "GET", "/v1/projects/demo/messages", "test-human", "", "")
	var messages []Message
	if err := json.Unmarshal(w.Body.Bytes(), &messages); err != nil || len(messages) != 2 {
		t.Fatalf("messages=%+v err=%v", messages, err)
	}
}

func TestTaskCollaborationRoundLimitBlocksInfiniteRequests(t *testing.T) {
	s := setup(t)
	// Invalid MaxRounds values fail validation.
	for _, bad := range []int{-1, MaxTaskMessageRounds + 1} {
		in := taskInput(fmt.Sprintf("bad-rounds-%d", bad))
		in.MaxRounds = bad
		_, err := s.CreateTask(ctx, operator, fmt.Sprintf("bad-rounds-%d", bad), "demo", in)
		requireError(t, err, ErrInvalid)
	}

	// Default MaxRounds populates to DefaultTaskMessageRounds.
	defTask := create(t, s, "default-rounds")
	if defTask.MaxRounds != DefaultTaskMessageRounds {
		t.Fatalf("default MaxRounds = %d, want %d", defTask.MaxRounds, DefaultTaskMessageRounds)
	}

	// Task with explicit MaxRounds=2 enforces hard cap on SendMessage.
	in := taskInput("capped-rounds")
	in.MaxRounds = 2
	capped := mustTask(t)(s.CreateTask(ctx, operator, "create-capped", "demo", in))
	if capped.MaxRounds != 2 {
		t.Fatalf("capped MaxRounds = %d, want 2", capped.MaxRounds)
	}
	m1 := mustMessage(t)(s.SendMessage(ctx, mock, "r1", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "round 1",
	}))
	_ = mustMessage(t)(s.SendMessage(ctx, operator, "r2", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageObservation, Payload: json.RawMessage(`{"summary":"round 2"}`),
	}))

	// 3rd message is blocked for both mock and human without mutating message count.
	_, err := s.SendMessage(ctx, mock, "r3-mock", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "round 3 blocked",
	})
	requireError(t, err, ErrConflict)
	_, err = s.SendMessage(ctx, operator, "r3-human", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "round 3 human blocked",
	})
	requireError(t, err, ErrConflict)

	// Idempotent replay of an earlier message key still succeeds even at the cap.
	replayed := mustMessage(t)(s.SendMessage(ctx, mock, "r1", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "round 1",
	}))
	if replayed.ID != m1.ID {
		t.Fatalf("replayed = %+v want %+v", replayed, m1)
	}

	// Redacting one message frees a slot under the collaboration cap.
	if _, err := s.RedactMessage(ctx, operator, "redact-r1", "demo", m1.ID, RedactMessageInput{Reason: RedactPrivacy}); err != nil {
		t.Fatal(err)
	}
	_ = mustMessage(t)(s.SendMessage(ctx, mock, "r3-after-redact", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "slot freed",
	}))
	_, err = s.SendMessage(ctx, mock, "r4-blocked", "demo", NewMessage{
		TaskID: capped.ID, Type: MessageSend, Text: "blocked again",
	})
	requireError(t, err, ErrConflict)

	// HTTP contract: create task with max_rounds and reject overflow with 409 conflict.
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		switch r.Header.Get("Authorization") {
		case "test-human":
			return operator, nil
		case "test-mock":
			return mock, nil
		default:
			return Principal{}, ErrDenied
		}
	})
	w := request(h, http.MethodPost, "/v1/projects/demo/tasks", "test-human", "http-max-rounds",
		`{"id":"http-capped","title":"Capped","objective":"Obj","acceptance":"Acc","budget":5,"max_rounds":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create max_rounds status=%d body=%s", w.Code, w.Body.String())
	}
	w = request(h, http.MethodPost, "/v1/projects/demo/messages", "test-mock", "http-r1",
		`{"task_id":"http-capped","message_type":"message.send","text":"one"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("msg 1 status=%d body=%s", w.Code, w.Body.String())
	}
	w = request(h, http.MethodPost, "/v1/projects/demo/messages", "test-mock", "http-r2",
		`{"task_id":"http-capped","message_type":"message.send","text":"two"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("msg 2 status=%d want 409 body=%s", w.Code, w.Body.String())
	}
}

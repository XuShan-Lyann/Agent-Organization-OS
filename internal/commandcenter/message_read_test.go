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
	"path/filepath"
	"testing"
)

func TestMessageReadStateIsolationAndReplay(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "read-viewer", RoleViewer)
	task := create(t, s, "read-scope")
	first := mustMessage(t)(s.SendMessage(ctx, operator, "read-first", "demo", NewMessage{Type: MessageSend, TaskID: task.ID, Text: "First"}))
	second := mustMessage(t)(s.SendMessage(ctx, operator, "read-second", "demo", NewMessage{Type: MessageSend, Text: "Second"}))
	third := mustMessage(t)(s.SendMessage(ctx, operator, "read-third", "demo", NewMessage{Type: MessageSend, TaskID: task.ID, Text: "Third"}))
	get := func(p Principal, taskID string) MessageReadState {
		return mustReadState(t)(s.GetMessageReadState(ctx, p, "demo", taskID))
	}
	mark := func(p Principal, key, taskID string, version, cursor int64) MessageReadState {
		return mustReadState(t)(s.MarkMessagesRead(ctx, p, key, "demo", MarkMessagesRead{TaskID: taskID, Version: version, Cursor: cursor}))
	}
	initial := get(viewer, "")
	if initial.Cursor != 0 || initial.Version != 0 || initial.UnreadCount != 3 || initial.LatestSequence != third.Sequence || initial.UpdatedAt != 0 {
		t.Fatal(initial)
	}
	var stored int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_message_read_state`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("GET wrote state: count=%d err=%v", stored, err)
	}
	before := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	scoped := mark(viewer, "read-scope", task.ID, 0, first.Sequence)
	if scoped.UnreadCount != 1 || scoped.Cursor != first.Sequence || scoped.Version != 1 || scoped.TaskID != task.ID || scoped.UpdatedAt <= 0 {
		t.Fatal(scoped)
	}
	if get(viewer, "") != initial || get(operator, task.ID).UnreadCount != 2 {
		t.Fatal("task acknowledgement affected another scope or actor")
	}
	_, err := s.MarkMessagesRead(ctx, viewer, "wrong-task-cursor", "demo", MarkMessagesRead{TaskID: task.ID, Version: 1, Cursor: second.Sequence})
	requireError(t, err, ErrInvalid)
	ack := mark(viewer, "read-project", "", 0, second.Sequence)
	if ack.UnreadCount != 1 || ack.Version != 1 || ack.Cursor != second.Sequence || get(viewer, task.ID) != scoped {
		t.Fatal(ack)
	}
	_, err = s.MarkMessagesRead(ctx, viewer, "stale-read", "demo", MarkMessagesRead{Version: 0, Cursor: third.Sequence})
	requireError(t, err, ErrConflict)
	_, err = s.MarkMessagesRead(ctx, viewer, "regress-read", "demo", MarkMessagesRead{Version: 1, Cursor: first.Sequence})
	requireError(t, err, ErrConflict)
	_, err = s.MarkMessagesRead(ctx, viewer, "future-read", "demo", MarkMessagesRead{Version: 1, Cursor: third.Sequence + 1})
	requireError(t, err, ErrInvalid)
	complete := mark(viewer, "read-all", "", 1, third.Sequence)
	if complete.UnreadCount != 0 || complete.Version != 2 || get(operator, "") != initial {
		t.Fatal(complete)
	}
	if replay := mark(viewer, "read-project", "", 0, second.Sequence); replay != ack || get(viewer, "") != complete {
		t.Fatalf("replay=%+v current=%+v", replay, get(viewer, ""))
	}
	if got := mark(viewer, "read-noop", "", 2, third.Sequence); got != complete {
		t.Fatal(got)
	}
	if after := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID)); after != before {
		t.Fatal("acknowledgement changed task")
	}
	if after := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100)); len(after) != len(events) {
		t.Fatal("acknowledgement emitted a project event")
	}
	_, err = s.GetMessageReadState(ctx, mock, "demo", "")
	requireError(t, err, ErrDenied)
	_, err = s.GetMessageReadState(ctx, operator, "demo", "missing")
	requireError(t, err, ErrNotFound)
	_, err = s.GetMessageReadState(ctx, Principal{TenantID: "org-b", ActorID: viewer.ActorID, Kind: Human}, "demo", "")
	requireError(t, err, ErrDenied)
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleNone)
	_, err = s.MarkMessagesRead(ctx, viewer, "read-project", "demo", MarkMessagesRead{Version: 0, Cursor: second.Sequence})
	requireError(t, err, ErrDenied)
}

func mustReadState(t *testing.T) func(MessageReadState, error) MessageReadState {
	t.Helper()
	return func(value MessageReadState, err error) MessageReadState { return must(t, value, err) }
}

func TestMessageReadStateConcurrentAndProjectBoundaries(t *testing.T) {
	s := setup(t)
	first := mustMessage(t)(s.SendMessage(ctx, operator, "first", "demo", NewMessage{Type: MessageSend, Text: "First"}))
	if _, err := s.CreateProject(ctx, operator, "other-project", "other", "Other"); err != nil {
		t.Fatal(err)
	}
	foreign := mustMessage(t)(s.SendMessage(ctx, operator, "foreign", "other", NewMessage{Type: MessageSend, Text: "Other"}))
	last := mustMessage(t)(s.SendMessage(ctx, operator, "last", "demo", NewMessage{Type: MessageSend, Text: "Last"}))
	_, err := s.MarkMessagesRead(ctx, operator, "foreign-cursor", "demo", MarkMessagesRead{Cursor: foreign.Sequence})
	requireError(t, err, ErrInvalid)

	results := make(chan error, 2)
	for index, cursor := range []int64{first.Sequence, last.Sequence} {
		go func(key string, cursor int64) {
			_, err := s.MarkMessagesRead(ctx, operator, key, "demo", MarkMessagesRead{Cursor: cursor})
			results <- err
		}(fmt.Sprintf("concurrent-read-%d", index), cursor)
	}
	succeeded := 0
	for range 2 {
		if err := <-results; err == nil {
			succeeded++
		} else {
			requireError(t, err, ErrConflict)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful acknowledgements = %d, want 1", succeeded)
	}
	state := mustReadState(t)(s.GetMessageReadState(ctx, operator, "demo", ""))
	if state.Version != 1 || (state.Cursor != first.Sequence && state.Cursor != last.Sequence) {
		t.Fatal(state)
	}
	other := mustReadState(t)(s.GetMessageReadState(ctx, operator, "other", ""))
	if other.Cursor != 0 || other.UnreadCount != 1 || other.LatestSequence != foreign.Sequence {
		t.Fatal(other)
	}
	newMessage := mustMessage(t)(s.SendMessage(ctx, operator, "new-message", "demo", NewMessage{Type: MessageSend, Text: "New"}))
	newState := mustReadState(t)(s.GetMessageReadState(ctx, operator, "demo", ""))
	if newState.Cursor != state.Cursor || newState.Version != state.Version || newState.UnreadCount != state.UnreadCount+1 || newState.LatestSequence != newMessage.Sequence {
		t.Fatal(newState)
	}
}

func TestMessageReadStateMigrationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v9.db")
	s, err := Open(path)
	s = must(t, s, err)
	if _, err := s.CreateOrganization(ctx, operator, "read-org", "Test"); err != nil {
		t.Fatal(err)
	}
	// Use the same project fixture as the rest of the package.
	if _, err := s.CreateProject(ctx, operator, "read-project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	message := mustMessage(t)(s.SendMessage(ctx, operator, "historic", "demo", NewMessage{Type: MessageSend, Text: "Existing message"}))
	// Simulate a version-9 database in this disposable test directory.
	if _, err := s.db.Exec(`DROP TABLE cc_message_retention`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE cc_message_redaction`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE cc_notification_preference`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE cc_message_read_state`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 9`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	state := mustReadState(t)(s.GetMessageReadState(ctx, operator, "demo", ""))
	if state.Cursor != 0 || state.UnreadCount != 1 || state.LatestSequence != message.Sequence {
		t.Fatal(state)
	}
	saved := mustReadState(t)(s.MarkMessagesRead(ctx, operator, "read-historical", "demo", MarkMessagesRead{Cursor: message.Sequence}))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	defer s.Close()
	if got := mustReadState(t)(s.GetMessageReadState(ctx, operator, "demo", "")); got != saved {
		t.Fatal(got)
	}
}

func TestMessageReadStateHTTP(t *testing.T) {
	s := setup(t)
	message := mustMessage(t)(s.SendMessage(ctx, operator, "read-http-message", "demo", NewMessage{Type: MessageSend, Text: "Hello"}))
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		if r.Header.Get("Authorization") == "test-human" {
			return operator, nil
		}
		return mock, nil
	})
	path := "/v1/projects/demo/messages/read-state"
	w := request(h, "GET", path, "test-human", "", "")
	var state MessageReadState
	if err := json.Unmarshal(w.Body.Bytes(), &state); w.Code != 200 || err != nil || state.UnreadCount != 1 {
		t.Fatalf("status=%d response=%s", w.Code, w.Body.String())
	}
	for _, body := range []string{fmt.Sprintf(`{"cursor":%d}`, message.Sequence), fmt.Sprintf(`{"cursor":%d,"version":null}`, message.Sequence)} {
		if w := request(h, "POST", path, "test-human", "read-incomplete", body); w.Code != 400 {
			t.Fatalf("accepted missing/null version: status=%d body=%s", w.Code, w.Body.String())
		}
	}
	w = request(h, "POST", path, "test-human", "read-http", fmt.Sprintf(`{"cursor":%d,"version":0}`, message.Sequence))
	if err := json.Unmarshal(w.Body.Bytes(), &state); w.Code != 200 || err != nil || state.Cursor != message.Sequence || state.UnreadCount != 0 {
		t.Fatalf("status=%d response=%s", w.Code, w.Body.String())
	}
	if w := request(h, "GET", path+"?task=a&task=b", "test-human", "", ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := request(h, "GET", path, "test-mock", "", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
}

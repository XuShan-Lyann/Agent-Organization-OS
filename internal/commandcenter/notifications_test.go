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
	"testing"
)

func mustNotificationPage(t *testing.T) func(WorkspaceNotifications, error) WorkspaceNotifications {
	t.Helper()
	return func(value WorkspaceNotifications, err error) WorkspaceNotifications { return must(t, value, err) }
}

func mustPreference(t *testing.T) func(NotificationPreference, error) NotificationPreference {
	t.Helper()
	return func(value NotificationPreference, err error) NotificationPreference { return must(t, value, err) }
}

func TestNotificationCountsPreferencesAndIsolation(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "notify-viewer", RoleViewer)
	editor := secondHuman(t, s, "notify-editor", RoleOperator)
	task := create(t, s, "notify-task")
	mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", NewMessage{Type: MessageSend, Text: "First note"}))
	observation := mustMessage(t)(s.SendMessage(ctx, editor, "observation", "demo", NewMessage{Type: MessageObservation, TaskID: task.ID, Payload: json.RawMessage(`{"summary":"Observation"}`)}))
	help := mustMessage(t)(s.SendMessage(ctx, editor, "help", "demo", NewMessage{Type: MessageHelp, TaskID: task.ID, Payload: json.RawMessage(`{"question":"Help with notes"}`)}))
	mustMessage(t)(s.SendMessage(ctx, operator, "proposal", "demo", NewMessage{Type: MessageReplan, Payload: json.RawMessage(`{"summary":"Change report format","changes":["Use a table"]}`)}))
	get := func(p Principal) ProjectNotification {
		page := mustNotificationPage(t)(s.NotificationSummary(ctx, p, DefaultWorkspace, "", 10))
		if len(page.Items) != 1 || page.Items[0].ProjectID != "demo" || page.NextAfter != "" {
			t.Fatal(page)
		}
		return page.Items[0]
	}
	check := func(p Principal, mode NotificationMode, version, unread, attention int64) {
		t.Helper()
		got := get(p)
		if got.Mode != mode || got.Version != version || got.UnreadCount != unread || got.NotificationCount != attention {
			t.Fatal(got)
		}
	}
	check(viewer, NotifyAll, 0, 4, 4)
	check(operator, NotifyAll, 0, 4, 2)
	check(editor, NotifyAll, 0, 4, 2)
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_notification_preference`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("GET inserted preferences: %d %v", rows, err)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	before := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	requests := SetNotificationPreference{Mode: NotifyRequests, Version: 0}
	first := mustPreference(t)(s.UpdateNotificationPreference(ctx, viewer, "notify-requests", "demo", requests))
	if first.Version != 1 || first.UpdatedAt <= 0 {
		t.Fatal(first)
	}
	check(viewer, NotifyRequests, 1, 4, 2)
	check(operator, NotifyAll, 0, 4, 2)
	// Read progress for a task does not implicitly affect workspace badges.
	mustReadState(t)(s.MarkMessagesRead(ctx, viewer, "task-ack", "demo", MarkMessagesRead{TaskID: task.ID, Cursor: help.Sequence}))
	check(viewer, NotifyRequests, 1, 4, 2)
	mustReadState(t)(s.MarkMessagesRead(ctx, viewer, "project-ack", "demo", MarkMessagesRead{Cursor: observation.Sequence}))
	check(viewer, NotifyRequests, 1, 2, 2)
	muted := mustPreference(t)(s.UpdateNotificationPreference(ctx, viewer, "notify-muted", "demo", SetNotificationPreference{Mode: NotifyMuted, Version: 1}))
	check(viewer, NotifyMuted, 2, 2, 0)
	if replay := mustPreference(t)(s.UpdateNotificationPreference(ctx, viewer, "notify-requests", "demo", requests)); replay != first {
		t.Fatal(replay)
	}
	if got := mustPreference(t)(s.GetNotificationPreference(ctx, viewer, "demo")); got != muted {
		t.Fatal(got)
	}
	_, err := s.UpdateNotificationPreference(ctx, viewer, "stale", "demo", requests)
	requireError(t, err, ErrConflict)
	_, err = s.UpdateNotificationPreference(ctx, viewer, "bad-mode", "demo", SetNotificationPreference{Mode: "other", Version: 2})
	requireError(t, err, ErrInvalid)
	_, err = s.UpdateNotificationPreference(ctx, viewer, "notify-requests", "demo", SetNotificationPreference{Mode: NotifyAll, Version: 2})
	requireError(t, err, ErrConflict)
	if after := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID)); after != before {
		t.Fatal(after)
	}
	if after := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100)); len(after) != len(events) {
		t.Fatal("preferences emitted project events")
	}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleNone)
	_, err = s.NotificationSummary(ctx, viewer, DefaultWorkspace, "", 10)
	requireError(t, err, ErrDenied)
	_, err = s.UpdateNotificationPreference(ctx, viewer, "notify-requests", "demo", requests)
	requireError(t, err, ErrDenied)
}

func TestNotificationWorkspacePaginationBoundaries(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "notify-viewer", RoleViewer)
	for _, id := range []string{"alpha", "omega"} {
		if _, err := s.CreateProject(ctx, operator, "create-"+id, id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateWorkspace(ctx, operator, "private-workspace", "private", "Private"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "hidden-project", "private", "hidden", "Hidden"); err != nil {
		t.Fatal(err)
	}
	page := mustNotificationPage(t)(s.NotificationSummary(ctx, viewer, DefaultWorkspace, "", 2))
	if len(page.Items) != 2 || page.Items[0].ProjectID != "alpha" || page.Items[1].ProjectID != "demo" || page.Items[0].UnreadCount != 0 || page.Items[0].NotificationCount != 0 || page.NextAfter != "demo" {
		t.Fatal(page)
	}
	next := mustNotificationPage(t)(s.NotificationSummary(ctx, viewer, DefaultWorkspace, page.NextAfter, 2))
	if len(next.Items) != 1 || next.Items[0].ProjectID != "omega" || next.NextAfter != "" {
		t.Fatal(next)
	}
	_, err := s.NotificationSummary(ctx, viewer, "private", "", 10)
	requireError(t, err, ErrDenied)
	_, err = s.GetNotificationPreference(ctx, viewer, "hidden")
	requireError(t, err, ErrDenied)
	_, err = s.NotificationSummary(ctx, mock, DefaultWorkspace, "", 10)
	requireError(t, err, ErrDenied)
	_, err = s.NotificationSummary(ctx, viewer, DefaultWorkspace, "", 101)
	requireError(t, err, ErrInvalid)
	_, err = s.NotificationSummary(ctx, viewer, DefaultWorkspace, "bad cursor", 10)
	requireError(t, err, ErrInvalid)
	_, err = s.NotificationSummary(ctx, Principal{TenantID: "foreign", ActorID: viewer.ActorID, Kind: Human}, DefaultWorkspace, "", 10)
	requireError(t, err, ErrDenied)
}

func TestNotificationMigrationPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v10.db")
	s, err := Open(path)
	s = must(t, s, err)
	if _, err := s.CreateOrganization(ctx, operator, "org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	message := mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", NewMessage{Type: MessageSend, Text: "Note"}))
	read := mustReadState(t)(s.MarkMessagesRead(ctx, operator, "ack", "demo", MarkMessagesRead{Cursor: message.Sequence}))
	// Simulate the previous schema in this disposable test database.
	if _, err := s.db.Exec(`DROP TABLE cc_message_retention`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE cc_message_redaction`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE cc_notification_preference`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version=10`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	if got := mustReadState(t)(s.GetMessageReadState(ctx, operator, "demo", "")); got != read {
		t.Fatal(got)
	}
	page := mustNotificationPage(t)(s.NotificationSummary(ctx, operator, DefaultWorkspace, "", 10))
	if len(page.Items) != 1 || page.Items[0].UnreadCount != 0 || page.Items[0].Mode != NotifyAll {
		t.Fatal(page)
	}
	pref := mustPreference(t)(s.UpdateNotificationPreference(ctx, operator, "mute", "demo", SetNotificationPreference{Mode: NotifyMuted}))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	defer s.Close()
	if got := mustPreference(t)(s.GetNotificationPreference(ctx, operator, "demo")); got != pref {
		t.Fatal(got)
	}
}

func TestNotificationHTTP(t *testing.T) {
	s := setup(t)
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		if r.Header.Get("Authorization") == "human" {
			return operator, nil
		}
		return mock, nil
	})
	path := "/v1/projects/demo/notification-preference"
	summary := "/v1/workspaces/default/notifications"
	for _, test := range []struct {
		method, path, identity, key, body string
		status                            int
	}{
		{"GET", summary, "human", "", "", 200},
		{"GET", summary + "?after=a&after=b", "human", "", "", 400},
		{"GET", summary + "?limit=101", "human", "", "", 400},
		{"GET", summary, "mock", "", "", 403},
		{"GET", path, "human", "", "", 200},
		{"POST", path, "human", "prefs", `{"mode":"muted"}`, 400},
		{"POST", path, "human", "prefs", `{"mode":"muted","version":null}`, 400},
		{"POST", path, "human", "prefs", `{"mode":"muted","version":0,"actor_id":"someone"}`, 400},
		{"POST", path, "human", "prefs", `{"mode":"muted","version":0}`, 200},
		{"POST", path, "human", "stale", `{"mode":"all","version":0}`, 409},
	} {
		w := request(h, test.method, test.path, test.identity, test.key, test.body)
		if w.Code != test.status {
			t.Fatalf("%s %s: status=%d want=%d body=%s", test.method, test.path, w.Code, test.status, w.Body.String())
		}
	}
}

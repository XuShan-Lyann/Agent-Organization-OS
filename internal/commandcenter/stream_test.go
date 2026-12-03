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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func streamAuthenticate(r *http.Request) (Principal, error) {
	switch r.Header.Get("Authorization") {
	case "test-human":
		return operator, nil
	case "test-mock":
		return mock, nil
	case "test-viewer":
		return Principal{TenantID: "org-a", ActorID: "viewer", Kind: Human}, nil
	default:
		return Principal{}, ErrDenied
	}
}

func streamURL(server *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + path
}

func dialStream(t *testing.T, server *httptest.Server, path, principal string, header http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	if header == nil {
		header = http.Header{}
	}
	if principal != "" {
		header.Set("Authorization", principal)
	}
	return websocket.DefaultDialer.Dial(streamURL(server, path), header)
}

func readStream(t *testing.T, conn *websocket.Conn) streamMessage {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var message streamMessage
	if err := conn.ReadJSON(&message); err != nil {
		t.Fatalf("read stream message: %v", err)
	}
	return message
}

func expectStreamClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			var closeErr *websocket.CloseError
			if errors.As(err, &closeErr) && closeErr.Code == code {
				return
			}
			t.Fatalf("stream closed with %v, want close code %d", err, code)
		}
	}
}

func TestEventStreamRejectsUnauthorizedAndInvalidScopes(t *testing.T) {
	s := setup(t)
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	cases := []struct {
		name      string
		path      string
		principal string
		status    int
	}{
		{"unauthenticated", "/v1/projects/demo/stream", "", http.StatusUnauthorized},
		{"mock principal", "/v1/projects/demo/stream", "test-mock", http.StatusForbidden},
		{"missing project", "/v1/projects/missing/stream", "test-human", http.StatusNotFound},
		{"negative cursor", "/v1/projects/demo/stream?after=-1", "test-human", http.StatusBadRequest},
		{"duplicate cursor", "/v1/projects/demo/stream?after=0&after=1", "test-human", http.StatusBadRequest},
		{"invalid task id", "/v1/projects/demo/stream?task=bad%20id", "test-human", http.StatusBadRequest},
		{"missing task", "/v1/projects/demo/stream?task=missing", "test-human", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, resp, err := dialStream(t, server, tc.path, tc.principal, nil)
			if conn != nil {
				conn.Close()
			}
			if err == nil {
				t.Fatal("stream unexpectedly upgraded")
			}
			if resp == nil || resp.StatusCode != tc.status {
				t.Fatalf("status = %v, want %d", resp, tc.status)
			}
			_ = resp.Body.Close()
		})
	}
}

func TestEventStreamOriginCheck(t *testing.T) {
	s := setup(t)
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()

	cross := http.Header{"Origin": []string{"https://evil.example"}}
	conn, resp, err := dialStream(t, server, "/v1/projects/demo/stream", "test-human", cross)
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("cross-origin stream unexpectedly upgraded")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %v, want 403", resp)
	}
	_ = resp.Body.Close()

	same := http.Header{"Origin": []string{server.URL}}
	conn, resp, err = dialStream(t, server, "/v1/projects/demo/stream", "test-human", same)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("same-origin stream rejected: %v", err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" {
		t.Fatalf("ready = %+v", ready)
	}
}

func TestEventStreamReplaysAfterCursorAndFiltersTask(t *testing.T) {
	s := setup(t)
	one := create(t, s, "one")
	existing, err := s.Events(ctx, operator, "demo", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	cursor := existing[len(existing)-1].Sequence
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, resp, err := dialStream(t, server, "/v1/projects/demo/stream?after="+strconv.FormatInt(cursor, 10)+"&task=one", "test-human", nil)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatal(err)
	}
	defer conn.Close()
	ready := readStream(t, conn)
	if ready.Type != "ready" || ready.Cursor != cursor || ready.ProtocolVersion != ProtocolVersion {
		t.Fatalf("ready = %+v", ready)
	}
	// An event for another task is appended first and must not be delivered.
	create(t, s, "two")
	start(t, s, one)
	first := readStream(t, conn)
	if first.Type != "event" || first.ProtocolVersion != ProtocolVersion || first.Event == nil || first.Cursor != first.Event.Sequence || first.Event.TaskID != "one" || first.Event.Type != "task.claimed" {
		t.Fatalf("first delivered = %+v", first)
	}
	second := readStream(t, conn)
	if second.Event == nil || second.Event.TaskID != "one" || second.Event.Type != "task.started" || second.Event.Sequence <= first.Event.Sequence {
		t.Fatalf("second delivered = %+v", second)
	}
}

func TestEventStreamResumesFromLastDeliveredCursor(t *testing.T) {
	s := setup(t)
	create(t, s, "one")
	existing, err := s.Events(ctx, operator, "demo", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	latest := existing[len(existing)-1].Sequence
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after="+strconv.FormatInt(latest, 10), "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := readStream(t, conn)
	if ready.Type != "ready" || ready.Cursor != latest {
		t.Fatal(ready)
	}
	create(t, s, "two")
	delivered := readStream(t, conn)
	if delivered.Event == nil || delivered.Event.TaskID != "two" {
		t.Fatalf("delivered = %+v", delivered)
	}
	cursor := delivered.Event.Sequence
	conn.Close()

	create(t, s, "three")
	conn, _, err = dialStream(t, server, "/v1/projects/demo/stream?after="+strconv.FormatInt(cursor, 10), "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready = readStream(t, conn); ready.Cursor != cursor {
		t.Fatalf("ready = %+v", ready)
	}
	resumed := readStream(t, conn)
	if resumed.Event == nil || resumed.Event.TaskID != "three" || resumed.Event.Type != "task.created" {
		t.Fatalf("resumed = %+v", resumed)
	}
}

func TestEventStreamClosesWhenReadPermissionIsRevoked(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "viewer", RoleViewer)
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after=0", "test-viewer", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" {
		t.Fatal(ready)
	}
	if _, err := s.SetWorkspaceRole(ctx, operator, "revoke-viewer", DefaultWorkspace, viewer.ActorID, RoleNone); err != nil {
		t.Fatal(err)
	}
	expectStreamClose(t, conn, websocket.ClosePolicyViolation)
}

func TestEventStreamPerActorLimitIsReleased(t *testing.T) {
	s := setup(t)
	leases := make([]*eventStreamLease, 0, maxEventStreamsPerActor)
	for i := 0; i < maxEventStreamsPerActor; i++ {
		lease, err := s.eventStreams.acquire(operator, "demo")
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
	}
	if _, err := s.eventStreams.acquire(operator, "another-project"); !errors.Is(err, ErrStreamLimit) {
		t.Fatalf("error = %v, want ErrStreamLimit", err)
	}
	// Another actor is unaffected by this actor's limit.
	other, err := s.eventStreams.acquire(Principal{TenantID: "org-a", ActorID: "other", Kind: Human}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	other.release()
	for _, lease := range leases {
		lease.release()
		lease.release() // release must be idempotent
	}
	lease, err := s.eventStreams.acquire(operator, "demo")
	if err != nil {
		t.Fatalf("limit was not released: %v", err)
	}
	lease.release()
	if s.eventStreams.total != 0 || len(s.eventStreams.projects) != 0 || len(s.eventStreams.actors) != 0 || len(s.eventStreams.tenants) != 0 {
		t.Fatal("stream accounting leaked")
	}
}

func TestEventStreamLayeredLimitsAndHTTPAdmission(t *testing.T) {
	s := setup(t)
	leases := make([]*eventStreamLease, 0, maxEventStreamsTotal)
	defer func() {
		for _, lease := range leases {
			lease.release()
		}
	}()
	fill := func(tenant, project string, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			p := Principal{TenantID: tenant, ActorID: fmt.Sprintf("observer-%s-%d", project, i), Kind: Human}
			lease, err := s.eventStreams.acquire(p, project)
			if err != nil {
				t.Fatal(err)
			}
			leases = append(leases, lease)
		}
	}
	fill(operator.TenantID, "demo", maxEventStreamsPerProject)
	if _, err := s.eventStreams.acquire(operator, "demo"); !errors.Is(err, ErrStreamLimit) {
		t.Fatal(err)
	}
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, resp, err := dialStream(t, server, "/v1/projects/demo/stream", "test-human", nil)
	if conn != nil {
		conn.Close()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("admission status=%v err=%v", resp, err)
	}
	resp.Body.Close()
	fill(operator.TenantID, "other", maxEventStreamsPerTenant-maxEventStreamsPerProject)
	if _, err := s.eventStreams.acquire(operator, "third"); !errors.Is(err, ErrStreamLimit) {
		t.Fatal(err)
	}
	fill("org-b", "demo", maxEventStreamsPerProject)
	fill("org-b", "other", maxEventStreamsTotal-maxEventStreamsPerTenant-maxEventStreamsPerProject)
	if _, err := s.eventStreams.acquire(Principal{TenantID: "org-c", ActorID: "human", Kind: Human}, "demo"); !errors.Is(err, ErrStreamLimit) {
		t.Fatal(err)
	}
	leases[0].release()
	lease, err := s.eventStreams.acquire(operator, "demo")
	if err != nil {
		t.Fatalf("released capacity not reusable: %v", err)
	}
	lease.release()
}

func TestEventStreamWakeupIsCoalescedAndTenantScoped(t *testing.T) {
	s := setup(t)
	first, err := s.eventStreams.acquire(operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer first.release()
	second, err := s.eventStreams.acquire(Principal{TenantID: operator.TenantID, ActorID: "second", Kind: Human}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer second.release()
	otherProject, err := s.eventStreams.acquire(operator, "other")
	if err != nil {
		t.Fatal(err)
	}
	defer otherProject.release()
	otherTenant, err := s.eventStreams.acquire(Principal{TenantID: "org-b", ActorID: operator.ActorID, Kind: Human}, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer otherTenant.release()
	before := first.wake()
	if second.wake() != before {
		t.Fatal("project observers do not share a generation")
	}
	otherP, otherT := otherProject.wake(), otherTenant.wake()
	for i := 0; i < 2; i++ {
		mustMessage(t)(s.SendMessage(ctx, operator, fmt.Sprintf("wake-%d", i), "demo", NewMessage{Type: MessageSend, Text: "Synthetic note"}))
	}
	select {
	case <-before:
	default:
		t.Fatal("project was not woken")
	}
	for _, c := range []<-chan struct{}{first.wake(), otherP, otherT} {
		select {
		case <-c:
			t.Fatal("new generation or another scope was woken unexpectedly")
		default:
		}
	}
	if first.wake() != second.wake() || first.wake() == before {
		t.Fatal("generation did not advance")
	}
}

func TestEventStreamAdvisoryWakeCannotPublishRolledBackEvent(t *testing.T) {
	s := setup(t)
	lease, err := s.eventStreams.acquire(operator, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	wake := lease.wake()
	before := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := s.event(ctx, tx, operator, "demo", "", "fixture.recorded", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("missing advisory wake")
	}
	after := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if len(after) != len(before) {
		t.Fatal("rolled-back event became visible")
	}
}

func TestEventStreamFallbackReadsOtherStoreCommits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	first, err := Open(path)
	first = must(t, first, err)
	defer first.Close()
	if _, err := first.CreateOrganization(ctx, operator, "org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	second, err := Open(path)
	second = must(t, second, err)
	defer second.Close()
	before := mustEvents(t)(first.Events(ctx, operator, "demo", 0, 100))
	after := before[len(before)-1].Sequence
	server := httptest.NewServer(NewHTTPHandler(first, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after="+strconv.FormatInt(after, 10), "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" || ready.Cursor != after {
		t.Fatal(ready)
	}
	mustMessage(t)(second.SendMessage(ctx, operator, "other-store-note", "demo", NewMessage{Type: MessageSend, Text: "Synthetic note"}))
	if delivered := readStream(t, conn); delivered.Type != "event" || delivered.Event == nil || delivered.Event.Type != "message.sent" || delivered.Cursor <= after {
		t.Fatal(delivered)
	}
}

func TestEventStreamBoundedCatchupKeepsAllEvents(t *testing.T) {
	s := setup(t)
	before := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	cursor := before[len(before)-1].Sequence
	count := eventStreamPageSize*eventStreamPagesPerBurst + 5
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < count; i++ {
		if err := s.event(ctx, tx, operator, "demo", "", "fixture.recorded", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after="+strconv.FormatInt(cursor, 10), "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" || ready.Cursor != cursor {
		t.Fatal(ready)
	}
	for i := 0; i < count; i++ {
		message := readStream(t, conn)
		if message.Type != "event" || message.Event == nil || message.Cursor != cursor+1 || message.Event.Type != "fixture.recorded" {
			t.Fatalf("gap or unexpected frame at %d: %+v", i, message)
		}
		cursor = message.Cursor
	}
}

func TestEventStreamRejectsApplicationFrames(t *testing.T) {
	s := setup(t)
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after=0", "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" {
		t.Fatal(ready)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte("unexpected human client frame")); err != nil {
		t.Fatal(err)
	}
	expectStreamClose(t, conn, websocket.ClosePolicyViolation)
}

func TestEventStreamEndsWhenStoreCloses(t *testing.T) {
	s := setup(t)
	server := httptest.NewServer(NewHTTPHandler(s, streamAuthenticate))
	defer server.Close()
	conn, _, err := dialStream(t, server, "/v1/projects/demo/stream?after=0", "test-human", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" {
		t.Fatal(ready)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	expectStreamClose(t, conn, websocket.CloseGoingAway)
}

func TestEventStreamHostRouteUsesOrganizationQuery(t *testing.T) {
	s := setup(t)
	verify := func(r *http.Request) (SessionIdentity, error) {
		if r.Header.Get("Authorization") != "" {
			return SessionIdentity{}, ErrDenied
		}
		cookie, err := r.Cookie("test-verified-session")
		if err != nil || cookie.Value != "ok" {
			return SessionIdentity{}, ErrDenied
		}
		return SessionIdentity{Provider: "test", Subject: "stream-host"}, nil
	}
	actor, _, err := sessionActor(SessionIdentity{Provider: "test", Subject: "stream-host"})
	if err != nil {
		t.Fatal(err)
	}
	grant(t, s, DefaultWorkspace, actor, RoleViewer)
	handler, err := NewHostHTTPHandler(s, verify, "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	header := http.Header{}
	header.Set("Origin", server.URL)
	header.Set("Cookie", "test-verified-session=ok")
	conn, resp, err := dialStream(t, server, HostPrefix+"/v1/projects/demo/stream?organization=org-a&after=0", "", header)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatal(err)
	}
	defer conn.Close()
	if ready := readStream(t, conn); ready.Type != "ready" {
		t.Fatal(ready)
	}
}

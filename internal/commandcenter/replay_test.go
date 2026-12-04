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

func mustReplay(t *testing.T) func(Replay, error) Replay {
	t.Helper()
	return func(value Replay, err error) Replay { return must(t, value, err) }
}

func TestReplayReconstructsStateAtCursor(t *testing.T) {
	s := setup(t)
	first := create(t, s, "first")
	create(t, s, "second", first.ID)
	early := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{}))
	if early.Through != early.Latest || early.Latest == 0 {
		t.Fatalf("early = %+v", early)
	}
	if len(early.States) != 2 || early.States[0].TaskID != "first" || early.States[0].State != Ready ||
		early.States[1].TaskID != "second" || early.States[1].State != Blocked {
		t.Fatalf("early states = %+v", early.States)
	}

	running := start(t, s, first)
	result := MockResult(running, "expected text", 2)
	review := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", first.ID, result))
	completed := mustTask(t)(s.Review(ctx, operator, "human-review", "demo", first.ID, Review{review.Version, review.ArtifactVersion, review.ArtifactHash, true, "checked fixture"}))

	// Replaying the old cursor must still show the pre-execution world even
	// though cc_task has moved on.
	past := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Through: early.Through}))
	if past.Through != early.Through || past.Latest <= early.Through {
		t.Fatalf("past = %+v", past)
	}
	if len(past.States) != 2 || past.States[0].State != Ready || past.States[0].TaskVersion != first.Version ||
		past.States[1].State != Blocked {
		t.Fatalf("past states = %+v", past.States)
	}
	for _, frame := range past.Frames {
		if frame.Sequence > early.Through {
			t.Fatalf("frame past cursor: %+v", frame)
		}
	}

	now := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{}))
	if len(now.States) != 2 || now.States[0].State != Completed || now.States[0].TaskVersion != completed.Version ||
		now.States[1].State != Ready {
		t.Fatalf("current states = %+v", now.States)
	}

	// A task created after the cursor must be absent from the snapshot.
	create(t, s, "late")
	again := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Through: early.Through}))
	for _, state := range again.States {
		if state.TaskID == "late" {
			t.Fatalf("future task leaked into replay: %+v", state)
		}
	}
}

// replayRowCounts snapshots every table so the zero-side-effect assertion also
// covers tables added later. Table names come from sqlite_master, never from a
// caller, so interpolating them into COUNT(*) is safe.
func replayRowCounts(t *testing.T, s *Store) map[string]int {
	t.Helper()
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	counts := make(map[string]int, len(names))
	for _, name := range names {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+name+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[name] = n
	}
	return counts
}

func TestReplayHasNoSideEffects(t *testing.T) {
	s := setup(t)
	first := create(t, s, "first")
	create(t, s, "second", first.ID)
	running := start(t, s, first)
	result := MockResult(running, "expected text", 2)
	review := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", first.ID, result))
	mustTask(t)(s.Review(ctx, operator, "review", "demo", first.ID, Review{review.Version, review.ArtifactVersion, review.ArtifactHash, true, "checked"}))
	mustMessage(t)(s.SendMessage(ctx, operator, "note", "demo", NewMessage{Type: MessageSend, TaskID: first.ID, Text: "remember this"}))

	beforeCounts := replayRowCounts(t, s)
	graph, err := s.TaskGraph(ctx, operator, "demo")
	beforeGraph := must(t, graph, err)
	if len(beforeCounts) == 0 || len(beforeGraph.Tasks) != 2 {
		t.Fatalf("counts=%d tasks=%d", len(beforeCounts), len(beforeGraph.Tasks))
	}
	for _, in := range []ReplayRequest{
		{},
		{Through: 1},
		{Task: first.ID},
		{Task: first.ID, Limit: 1},
		{Task: first.ID, MessageThrough: 1},
		{After: 1, Limit: 2},
	} {
		if out := mustReplay(t)(s.Replay(ctx, operator, "demo", in)); out.SideEffects {
			t.Fatalf("replay reported side effects for %+v", in)
		}
	}
	afterCounts := replayRowCounts(t, s)
	for name, n := range beforeCounts {
		if afterCounts[name] != n {
			t.Fatalf("table %s rows %d -> %d", name, n, afterCounts[name])
		}
	}
	graph, err = s.TaskGraph(ctx, operator, "demo")
	afterGraph := must(t, graph, err)
	if len(afterGraph.Tasks) != len(beforeGraph.Tasks) {
		t.Fatalf("task count changed: %+v", afterGraph)
	}
	for i := range beforeGraph.Tasks {
		if afterGraph.Tasks[i] != beforeGraph.Tasks[i] {
			t.Fatalf("task changed: %+v -> %+v", beforeGraph.Tasks[i], afterGraph.Tasks[i])
		}
	}
}

func TestReplaySessionTranscriptHonoursRedaction(t *testing.T) {
	s := setup(t)
	task := create(t, s, "session")
	first := mustMessage(t)(s.SendMessage(ctx, operator, "m1", "demo", NewMessage{Type: MessageSend, TaskID: task.ID, Text: "secret payload"}))
	second := mustMessage(t)(s.SendMessage(ctx, operator, "m2", "demo", NewMessage{
		Type: MessageObservation, TaskID: task.ID,
		Payload: json.RawMessage(`{"summary":"ok","evidence":"manual"}`),
	}))

	session := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID}))
	if session.TaskID != task.ID || len(session.Messages) != 2 || session.Messages[0].ID != first.ID || session.MessageThrough != second.Sequence {
		t.Fatalf("session = %+v", session)
	}
	if len(session.States) != 1 || session.States[0].TaskID != task.ID {
		t.Fatalf("states = %+v", session.States)
	}
	for _, frame := range session.Frames {
		if frame.TaskID != task.ID {
			t.Fatalf("unscoped frame %+v", frame)
		}
	}

	mustMessage(t)(s.RedactMessage(ctx, operator, "redact", "demo", first.ID, RedactMessageInput{Reason: RedactPrivacy}))
	redacted := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID}))
	if redacted.Messages[0].Text != "" || len(redacted.Messages[0].Payload) != 0 || redacted.Messages[0].RedactedAt == 0 {
		t.Fatalf("replay resurrected redacted content: %+v", redacted.Messages[0])
	}

	// The message log keeps its own cursor; it is never folded into event order.
	cut := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID, MessageThrough: first.Sequence}))
	if len(cut.Messages) != 1 || cut.Messages[0].ID != first.ID || cut.MessageThrough != first.Sequence {
		t.Fatalf("cut = %+v", cut)
	}
	page := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID, Limit: 1}))
	if !page.MessagesTruncated || page.NextMessageAfter != first.Sequence || len(page.Messages) != 1 {
		t.Fatalf("page = %+v", page)
	}
	next := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID, Limit: 1, MessageAfter: page.NextMessageAfter}))
	if len(next.Messages) != 1 || next.Messages[0].ID != second.ID || next.MessagesTruncated {
		t.Fatalf("next = %+v", next)
	}
}

func TestReplayPaginationAndCursorClamping(t *testing.T) {
	s := setup(t)
	create(t, s, "one")
	create(t, s, "two")
	all := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{}))
	// setup itself emits project.created and mock.registered before the tasks.
	if len(all.Frames) != 4 || all.Truncated || all.NextAfter != 0 {
		t.Fatalf("all = %+v", all)
	}
	page := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Limit: 1}))
	if len(page.Frames) != 1 || !page.Truncated || page.NextAfter != all.Frames[0].Sequence {
		t.Fatalf("page = %+v", page)
	}
	// A truncated frame page must not shrink the state snapshot.
	if len(page.States) != 2 {
		t.Fatalf("states = %+v", page.States)
	}
	next := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Limit: 1, After: page.NextAfter}))
	if len(next.Frames) != 1 || next.Frames[0].ID != all.Frames[1].ID || !next.Truncated {
		t.Fatalf("next = %+v", next)
	}
	// Walking the cursor must reproduce the whole log exactly once, in order.
	walked := make([]string, 0, len(all.Frames))
	after := int64(0)
	for i := 0; i < 10; i++ {
		step := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Limit: 1, After: after}))
		for _, frame := range step.Frames {
			walked = append(walked, frame.ID)
		}
		if !step.Truncated {
			break
		}
		after = step.NextAfter
	}
	if len(walked) != len(all.Frames) {
		t.Fatalf("walked %d frames, want %d", len(walked), len(all.Frames))
	}
	for i := range walked {
		if walked[i] != all.Frames[i].ID {
			t.Fatalf("walk mismatch at %d: %s vs %s", i, walked[i], all.Frames[i].ID)
		}
	}
	clamped := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Through: all.Latest + 1000}))
	if clamped.Through != all.Latest || len(clamped.Frames) != len(all.Frames) {
		t.Fatalf("clamped = %+v", clamped)
	}
	empty := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{After: all.Latest}))
	if len(empty.Frames) != 0 || empty.Truncated {
		t.Fatalf("empty = %+v", empty)
	}
}

func TestReplayValidationAndAuthorization(t *testing.T) {
	s := setup(t)
	task := create(t, s, "guarded")
	_, err := s.Replay(ctx, mock, "demo", ReplayRequest{})
	requireError(t, err, ErrDenied)
	outsider := Principal{TenantID: "org-a", ActorID: "outsider", Kind: Human}
	_, err = s.Replay(ctx, outsider, "demo", ReplayRequest{})
	requireError(t, err, ErrDenied)
	for _, in := range []ReplayRequest{
		{After: -1},
		{Through: -1},
		{MessageAfter: -1},
		{MessageThrough: -1},
		{Limit: -1},
		{Limit: MaxReplayFrames + 1},
		{Task: "bad id"},
	} {
		_, err := s.Replay(ctx, operator, "demo", in)
		requireError(t, err, ErrInvalid)
	}
	_, err = s.Replay(ctx, operator, "demo", ReplayRequest{Task: "missing"})
	requireError(t, err, ErrNotFound)
	_, err = s.Replay(ctx, operator, "bad project", ReplayRequest{})
	requireError(t, err, ErrInvalid)
	if out := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{Task: task.ID})); out.TaskID != task.ID {
		t.Fatalf("out = %+v", out)
	}
}

func TestReplayHTTPContract(t *testing.T) {
	s := setup(t)
	task := create(t, s, "http-replay")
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
	assert(request(h, "GET", "/v1/projects/demo/replay", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/replay?task="+task.ID, "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/replay?task=missing", "test-human", "", ""), 404)
	assert(request(h, "GET", "/v1/projects/demo/replay?task=a&task=b", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?through=1&through=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?limit=2&limit=3", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?message_through=1&message_through=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?through=abc", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?message_after=abc", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay?limit=9999", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/replay", "test-mock", "", ""), 403)

	w := request(h, "GET", "/v1/projects/demo/replay", "test-human", "", "")
	var out Replay
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.SideEffects || out.ProtocolVersion != ProtocolVersion || out.ProjectID != "demo" || len(out.Frames) == 0 {
		t.Fatalf("replay = %+v", out)
	}
	if !strings.Contains(w.Body.String(), `"side_effects":false`) {
		t.Fatalf("side_effects must be explicit: %s", w.Body.String())
	}
}

func TestReplayStatesAndTaskGraphAreBoundedAndPaginated(t *testing.T) {
	s := setup(t)
	first := create(t, s, "t1")
	second := create(t, s, "t2", first.ID)
	third := create(t, s, "t3", second.ID)

	// Paginate TaskGraphPage cleanly across two pages.
	page1, err := s.TaskGraphPage(ctx, operator, "demo", "", 2)
	page1 = must(t, page1, err)
	if !page1.Truncated || len(page1.Tasks) != 2 || page1.NextAfter != second.ID || len(page1.Dependencies) != 1 {
		t.Fatalf("page1=%+v", page1)
	}
	page2, err := s.TaskGraphPage(ctx, operator, "demo", page1.NextAfter, 2)
	page2 = must(t, page2, err)
	if page2.Truncated || len(page2.Tasks) != 1 || page2.Tasks[0].ID != third.ID || len(page2.Dependencies) != 1 {
		t.Fatalf("page2=%+v", page2)
	}

	// Replay supports state_after cursor and bounded replayStates truncation.
	step1 := mustReplay(t)(s.Replay(ctx, operator, "demo", ReplayRequest{StateAfter: first.ID}))
	if len(step1.States) != 2 || step1.States[0].TaskID != second.ID || step1.States[1].TaskID != third.ID {
		t.Fatalf("state_after=%+v", step1.States)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	limited, truncated, err := replayStates(ctx, tx, operator, "demo", "", step1.Through, "", 2)
	if err != nil || !truncated || len(limited) != 2 || limited[0].TaskID != first.ID || limited[1].TaskID != second.ID {
		t.Fatalf("limited=%+v truncated=%v err=%v", limited, truncated, err)
	}
}

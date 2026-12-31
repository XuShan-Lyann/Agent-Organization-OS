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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mustAttention(t *testing.T) func(Attention, error) Attention {
	t.Helper()
	return func(out Attention, err error) Attention {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
}

func attentionItem(t *testing.T, out Attention, id string) AttentionItem {
	t.Helper()
	for _, item := range out.Items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("missing attention item %q in %+v", id, out.Items)
	return AttentionItem{}
}

func hasAttentionItem(out Attention, id string) bool {
	for _, item := range out.Items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func equalActions(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// The mobile surface exists to answer "what needs a human": an approval is
// present exactly while the task is waiting for one, and it disappears the
// moment the human decides.
func TestAttentionApprovalLifecycle(t *testing.T) {
	s := setup(t)
	task := create(t, s, "approval")
	running := start(t, s, task)
	result := MockResult(running, "awaiting fixture", 1)
	review := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, result))

	out := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	if out.SideEffects || out.Truncated || out.ProtocolVersion != ProtocolVersion || out.ProjectID != "demo" {
		t.Fatalf("attention=%+v", out)
	}
	if out.Counts != (AttentionCounts{Approval: 1, Total: 1}) {
		t.Fatalf("counts=%+v", out.Counts)
	}
	item := attentionItem(t, out, "approval:"+task.ID)
	if item.Kind != AttentionApproval || item.Reason != ReasonAwaitingReview || item.State != AwaitingReview ||
		item.Version != review.Version || item.Title != task.Title || !equalActions(item.Actions, ActionReview) {
		t.Fatalf("item=%+v", item)
	}
	if item.UpdatedAt <= 0 {
		t.Fatalf("item has no event time: %+v", item)
	}

	// Requesting a revision keeps the task in the feed, now as a parked
	// rejection the human still owns.
	rejected := mustTask(t)(s.Review(ctx, operator, "reject", "demo", task.ID, Review{review.Version, review.ArtifactVersion, review.ArtifactHash, false, "not yet"}))
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item = attentionItem(t, out, "approval:"+task.ID)
	if item.State != Rejected || item.Reason != ReasonRejected || !equalActions(item.Actions, ActionRevision, ActionCancel) {
		t.Fatalf("rejected item=%+v", item)
	}

	// Completion removes it: a finished task cannot still need a human.
	claimed := mustTask(t)(s.RequestRevision(ctx, operator, "revision", "demo", task.ID, Revision{rejected.Version, "retry"}))
	claimed = mustTask(t)(s.Claim(ctx, mock, "claim", "demo", task.ID, Claim{claimed.Version, 60}))
	claimed = mustTask(t)(s.Start(ctx, mock, "start", "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID}))
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "result-2", "demo", task.ID, MockResult(claimed, "second fixture", 1)))
	mustTask(t)(s.Review(ctx, operator, "approve", "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, true, "accepted"}))
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	if out.Counts.Total != 0 || len(out.Items) != 0 || hasAttentionItem(out, "approval:"+task.ID) {
		t.Fatalf("completed task still surfaced: %+v", out)
	}
}

// Takeover is offered while an agent holds the work, and the permitted verb
// flips with the state: take control, then release it, and finally recover an
// expired lease.
func TestAttentionTakeoverAndExpiredLease(t *testing.T) {
	s := setup(t)
	task := create(t, s, "takeover")
	running := start(t, s, task)

	out := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item := attentionItem(t, out, "takeover:"+task.ID)
	if item.Kind != AttentionTakeover || item.Reason != ReasonAgentRunning || item.Claimant != mock.ActorID ||
		!equalActions(item.Actions, ActionTakeControl) || item.LeaseExpires != running.LeaseExpires {
		t.Fatalf("running item=%+v", item)
	}

	taken := mustTask(t)(s.TakeControl(ctx, operator, "take", "demo", task.ID, HandoffRequest{Version: running.Version, Reason: "mobile inspection"}))
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item = attentionItem(t, out, "takeover:"+task.ID)
	if item.State != Handoff || item.Reason != ReasonControlHeld || !equalActions(item.Actions, ActionReleaseControl) {
		t.Fatalf("handoff item=%+v", item)
	}

	released := mustTask(t)(s.ReleaseControl(ctx, operator, "release", "demo", task.ID, HandoffRelease{Version: taken.Version, LeaseID: taken.ControlLeaseID, Reason: "done"}))
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item = attentionItem(t, out, "takeover:"+task.ID)
	if item.State != Running || item.Reason != ReasonAgentRunning || !equalActions(item.Actions, ActionTakeControl) {
		t.Fatalf("released item=%+v", item)
	}

	original := s.now
	s.now = func() time.Time { return original().Add(10 * time.Minute) }
	defer func() { s.now = original }()
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	item = attentionItem(t, out, "takeover:"+task.ID)
	if item.Reason != ReasonLeaseExpired || !equalActions(item.Actions, ActionRecover) || item.Version != released.Version {
		t.Fatalf("expired item=%+v", item)
	}
}

// Alerts are derived from recorded outcomes only, and a later successful run
// clears the earlier failure because the failure is no longer the latest word.
func TestAttentionAlertsFollowLatestExecution(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	failed, err := s.Execute(ctx, mock, "exec-fail", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "fail", "7"))
	if err != nil {
		t.Fatal(err)
	}
	if failed.State != ExecutionFailed {
		t.Fatalf("execution=%+v", failed)
	}
	out := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	alertID := "alert:" + fixture.task.ID + ":" + failed.ID + ":" + string(ExecutionFailed)
	alert := attentionItem(t, out, alertID)
	if alert.Kind != AttentionAlert || alert.Reason != ReasonExecutionFailed || alert.ExecutionID != failed.ID ||
		len(alert.Actions) != 0 || alert.UpdatedAt != failed.CreatedAt {
		t.Fatalf("alert=%+v", alert)
	}
	if out.Counts.Alert != 1 {
		t.Fatalf("counts=%+v", out.Counts)
	}

	if _, err := s.Execute(ctx, mock, "exec-ok", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "recovered")); err != nil {
		t.Fatal(err)
	}
	out = mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	if hasAttentionItem(out, alertID) || out.Counts.Alert != 0 {
		t.Fatalf("stale alert survived a successful retry: %+v", out)
	}
}

// One task can carry two independent alerts, and an exhausted budget is
// reported from the stored usage rather than from a failed execution.
func TestAttentionBudgetAlertAndDistinctIDs(t *testing.T) {
	s := setup(t)
	input := taskInput("spent")
	input.Budget = 2
	task := mustTask(t)(s.CreateTask(ctx, operator, "create-spent", "demo", input))
	running := start(t, s, task)
	result := MockResult(running, "all budget used", 2)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, result))
	if submitted.Usage != submitted.Budget {
		t.Fatalf("usage did not reach the budget: %+v", submitted)
	}

	out := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	if out.Counts != (AttentionCounts{Approval: 1, Alert: 1, Total: 2}) {
		t.Fatalf("counts=%+v", out.Counts)
	}
	budget := attentionItem(t, out, "alert:"+task.ID+":"+ReasonBudgetExhausted)
	if budget.Reason != ReasonBudgetExhausted || budget.TaskUsage != 2 || budget.TaskBudget != 2 || len(budget.Actions) != 0 {
		t.Fatalf("budget alert=%+v", budget)
	}
	approval := attentionItem(t, out, "approval:"+task.ID)
	if approval.ID == budget.ID {
		t.Fatalf("two facts collapsed into one id: %+v", out.Items)
	}
	// Approval sorts before an informational alert.
	if out.Items[0].Kind != AttentionApproval {
		t.Fatalf("order=%+v", out.Items)
	}
}

func TestAttentionLimitTruncatesButCountsStayWhole(t *testing.T) {
	s := setup(t)
	// Pin the clock so all three tasks share one timestamp; ordering then
	// falls through to the deterministic task-id tiebreaker instead of the
	// second in which each fixture was created.
	fixed := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return fixed }
	for _, id := range []string{"t-a", "t-b", "t-c"} {
		task := create(t, s, id)
		running := start(t, s, task)
		mustTask(t)(s.SubmitResult(ctx, mock, "result-"+id, "demo", task.ID, MockResult(running, "fixture", 1)))
	}
	out := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{Limit: 2}))
	if len(out.Items) != 2 || !out.Truncated || out.Counts != (AttentionCounts{Approval: 3, Total: 3}) {
		t.Fatalf("attention=%+v", out)
	}
	if out.Items[0].TaskID != "t-a" || out.Items[1].TaskID != "t-b" {
		t.Fatalf("limit did not keep the stable prefix: %+v", out.Items)
	}

	// An empty project returns a well-formed empty feed, not null.
	empty := setup(t)
	out = mustAttention(t)(empty.Attention(ctx, operator, "demo", AttentionRequest{}))
	if out.Items == nil || len(out.Items) != 0 || out.Counts.Total != 0 || out.SideEffects {
		t.Fatalf("empty attention=%+v", out)
	}
}

func TestAttentionValidationAndAuthorization(t *testing.T) {
	s := setup(t)
	create(t, s, "guarded")
	_, err := s.Attention(ctx, mock, "demo", AttentionRequest{})
	requireError(t, err, ErrDenied)
	outsider := Principal{TenantID: "org-a", ActorID: "outsider", Kind: Human}
	_, err = s.Attention(ctx, outsider, "demo", AttentionRequest{})
	requireError(t, err, ErrDenied)
	_, err = s.Attention(ctx, operator, "bad project", AttentionRequest{})
	requireError(t, err, ErrInvalid)
	_, err = s.Attention(ctx, operator, "missing", AttentionRequest{})
	requireError(t, err, ErrNotFound)
	_, err = s.Attention(ctx, operator, "demo", AttentionRequest{Limit: -1})
	requireError(t, err, ErrInvalid)
	_, err = s.Attention(ctx, operator, "demo", AttentionRequest{Limit: MaxAttentionItems + 1})
	requireError(t, err, ErrInvalid)

	// Two reads must not move a single row: the feed is a projection, not a
	// job queue and not a read receipt.
	before := replayRowCounts(t, s)
	mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	after := replayRowCounts(t, s)
	for name, n := range before {
		if after[name] != n {
			t.Fatalf("table %s rows %d -> %d", name, n, after[name])
		}
	}
}

func TestAttentionHTTPContract(t *testing.T) {
	s := setup(t)
	task := create(t, s, "http-attention")
	running := start(t, s, task)
	mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, MockResult(running, "fixture", 1)))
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
	assert(request(h, "GET", "/v1/projects/demo/attention", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=1", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=1&limit=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=abc", "test-human", "", ""), 400)
	// limit=0 keeps the shared "zero means default page" convention; a negative
	// or oversized value is rejected instead of silently clamped.
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=0", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=-1", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/attention?limit=9999", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/attention", "test-mock", "", ""), 403)
	assert(request(h, "GET", "/v1/projects/missing/attention", "test-human", "", ""), 404)

	body := request(h, "GET", "/v1/projects/demo/attention", "test-human", "", "")
	var out Attention
	if err := json.Unmarshal(body.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].TaskID != task.ID || out.SideEffects || out.Counts.Approval != 1 {
		t.Fatalf("attention=%+v", out)
	}
	if !strings.Contains(body.Body.String(), `"side_effects":false`) || !strings.Contains(body.Body.String(), `"actions":["review"]`) {
		t.Fatalf("attention body=%s", body.Body.String())
	}
}

// A phone, a workstation and an external agent must see one projection and one
// permission model. MCP and A2A are compared field by field against the Store
// result the host route returns, so a client cannot drift into a second
// interpretation of "needs a human".
func TestAttentionTransportSurfacesAgree(t *testing.T) {
	s := setup(t)
	task := create(t, s, "transport")
	running := start(t, s, task)
	mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, MockResult(running, "awaiting fixture", 1)))
	want := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{Limit: 50}))

	readToken := createToken(t, s, operator, "attention-read", NewAccessToken{
		Name: "attention", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	mcpServer := httptest.NewServer(NewMCPHandler(s))
	defer mcpServer.Close()
	called := mcpRPC(t, mcpServer.URL, readToken.Secret, "tools/call", map[string]any{
		"name":      "attention.get",
		"arguments": map[string]any{"project": "demo", "limit": 50},
	})
	content, _ := called["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("mcp content=%+v", called)
	}
	block, _ := content[0].(map[string]any)
	encoded, _ := json.Marshal(block["text"])
	var asText string
	if err := json.Unmarshal(encoded, &asText); err != nil {
		t.Fatalf("mcp text=%s: %v", encoded, err)
	}
	var viaMCP Attention
	if err := json.Unmarshal([]byte(asText), &viaMCP); err != nil {
		t.Fatalf("mcp attention=%s: %v", asText, err)
	}
	if viaMCP.ProjectID != want.ProjectID || viaMCP.Counts != want.Counts || len(viaMCP.Items) != len(want.Items) || viaMCP.Truncated != want.Truncated || viaMCP.SideEffects {
		t.Fatalf("mcp=%+v want=%+v", viaMCP, want)
	}
	if viaMCP.Items[0].ID != want.Items[0].ID || !equalActions(viaMCP.Items[0].Actions, want.Items[0].Actions...) {
		t.Fatalf("mcp item=%+v want=%+v", viaMCP.Items[0], want.Items[0])
	}

	// The A2A route must refuse a caller whose token lives in another workspace
	// and must reject unknown selectors instead of silently ignoring them.
	a2a := httptest.NewServer(NewA2AHandler(s))
	defer a2a.Close()
	response, data := a2aGet(t, a2a.URL+"/v1/a2a/projects/demo/attention?limit=50", readToken.Secret)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("a2a status=%d body=%s", response.StatusCode, data)
	}
	var composite CompositeAttention
	if err := json.Unmarshal(data, &composite); err != nil {
		t.Fatal(err)
	}
	if composite.Protocol != A2AProtocolVersion || composite.SideEffects || composite.WorkspaceID != readToken.Token.WorkspaceID {
		t.Fatalf("a2a=%+v", composite)
	}
	if composite.Counts != want.Counts || len(composite.Items) != len(want.Items) || composite.Items[0].State != want.Items[0].State {
		t.Fatalf("a2a feed=%+v want=%+v", composite.Attention, want)
	}
	response, data = a2aGet(t, a2a.URL+"/v1/a2a/projects/demo/attention?task=x", readToken.Secret)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "validation") {
		t.Fatalf("a2a selector status=%d body=%s", response.StatusCode, data)
	}
	response, data = a2aGet(t, a2a.URL+"/v1/a2a/projects/demo/attention", "")
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a2a anonymous status=%d body=%s", response.StatusCode, data)
	}
}

func a2aGet(t *testing.T, url, secret string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, data
}

func TestAttentionReflectsRoleBudgetAndCancellationBoundaries(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "viewer", RoleViewer)
	writer := secondHuman(t, s, "writer", RoleOperator)
	reviewer := secondHuman(t, s, "reviewer", RoleReviewer)
	feed := func(p Principal) Attention { return mustAttention(t)(s.Attention(ctx, p, "demo", AttentionRequest{})) }
	check := func(p Principal, id string, want ...string) {
		t.Helper()
		item := attentionItem(t, feed(p), "approval:"+id)
		if item.Actions == nil || !equalActions(item.Actions, want...) {
			t.Fatalf("%s %s got %v want %v", p.ActorID, id, item.Actions, want)
		}
	}
	r := start(t, s, create(t, s, "result"))
	sub := mustTask(t)(s.SubmitResult(ctx, mock, "submit", "demo", r.ID, MockResult(r, "fixture", 4)))
	check(viewer, r.ID)
	check(writer, r.ID)
	check(reviewer, r.ID, ActionReview)
	rej := mustTask(t)(s.Review(ctx, reviewer, "reject", "demo", r.ID, Review{sub.Version, sub.ArtifactVersion, sub.ArtifactHash, false, "revise"}))
	check(reviewer, r.ID)
	check(writer, r.ID, ActionRevision, ActionCancel)
	setLimit(t, s, 9)
	check(writer, r.ID, ActionCancel)
	alertID := "alert:" + r.ID + ":budget_exhausted"
	if !hasAttentionItem(feed(operator), alertID) {
		t.Fatal("missing workspace shortfall")
	}
	_, err := s.RequestRevision(ctx, writer, "cannot-afford", "demo", r.ID, Revision{rej.Version, "change"})
	requireError(t, err, ErrQuota)
	okVal[WorkspaceBudget](t)(s.SetWorkspaceBudget(ctx, operator, "limit-10", DefaultWorkspace, BudgetLimit{Version: budgetSnapshot(t, s).Version, Limit: 10}))
	if hasAttentionItem(feed(operator), alertID) {
		t.Fatal("stale workspace shortfall")
	}
	check(writer, r.ID, ActionRevision, ActionCancel)
	okVal[WorkspaceBudget](t)(s.SetWorkspaceBudget(ctx, operator, "limit-100", DefaultWorkspace, BudgetLimit{Version: budgetSnapshot(t, s).Version, Limit: 100}))
	failed := exhaustedFailure(t, s, "failed")
	check(operator, failed.ID, ActionCancel)
	check(viewer, failed.ID)
	extra := mustTask(t)(s.IncreaseTaskBudget(ctx, operator, "extra", "demo", failed.ID, TaskBudgetIncrease{failed.Version, 2}))
	check(operator, extra.ID, ActionRetry, ActionReassign, ActionCancel)
	running := start(t, s, create(t, s, "stop"))
	mustTask(t)(s.RequestCancel(ctx, operator, "request", "demo", running.ID, Versioned{running.Version}))
	check(operator, running.ID, ActionCancel)
	check(viewer, running.ID)
}

func TestAttentionHasNoActionsOnArchivedRejection(t *testing.T) {
	s := setup(t)
	r := start(t, s, create(t, s, "result"))
	sub := mustTask(t)(s.SubmitResult(ctx, mock, "submit", "demo", r.ID, MockResult(r, "fixture", 1)))
	mustTask(t)(s.Review(ctx, operator, "reject", "demo", r.ID, Review{sub.Version, sub.ArtifactVersion, sub.ArtifactHash, false, "revise"}))
	okVal[Project](t)(s.ArchiveProject(ctx, operator, "archive", "demo", LifecycleCommand{Version: 1}))
	feed := mustAttention(t)(s.Attention(ctx, operator, "demo", AttentionRequest{}))
	if item := attentionItem(t, feed, "approval:"+r.ID); len(item.Actions) != 0 {
		t.Fatal(item)
	}
}

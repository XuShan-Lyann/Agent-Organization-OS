// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func exhaustedFailure(t *testing.T, s *Store, id string) Task {
	t.Helper()
	in := taskInput(id)
	in.Idempotent, in.MaxAttempts = true, 2
	r := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", in)))
	return mustTask(t)(s.FailTask(ctx, mock, "fail-"+id, "demo", id, FailureReport{
		LeaseCommand: LeaseCommand{r.Version, r.LeaseID}, Reason: "fixture", Usage: r.Budget, Retryable: true,
	}))
}

func TestExhaustedBudgetBlocksRetryReassignAndAutoRecovery(t *testing.T) {
	s := setup(t)
	f := exhaustedFailure(t, s, "failed")
	_, err := s.RetryTask(ctx, operator, "retry", "demo", f.ID, Versioned{f.Version})
	requireError(t, err, ErrQuota)
	_, err = s.ReassignTask(ctx, operator, "assign", "demo", f.ID, ReassignRequest{f.Version, mock.ActorID, "retry"})
	requireError(t, err, ErrQuota)
	ar, err := s.ReconcileAutoRecoveryOnce(ctx)
	if err != nil || ar.RetriedTasks != 0 || mustTask(t)(s.GetTask(ctx, operator, "demo", f.ID)) != f {
		t.Fatalf("unexpected automatic retry: %+v %v", ar, err)
	}
}

func TestExhaustedBudgetBlocksLegacyClaimStartAndExecution(t *testing.T) {
	s := setup(t)
	adapter, program := registerNamedLocalAdapter(t, s, "test-exhausted")
	ready := create(t, s, "ready")
	claimed := mustTask(t)(s.Claim(ctx, mock, "claim-old", "demo", "claimed", Claim{create(t, s, "claimed").Version, 60}))
	r := start(t, s, create(t, s, "running"))
	// Simulate rows admitted before the budget fences, with matching ledger balances.
	if _, err := s.db.Exec("UPDATE cc_task SET usage=budget; UPDATE cc_task_allocation SET spent_units=reserved_units,reserved_units=0; UPDATE cc_workspace_budget SET spent_units=reserved_units,reserved_units=0"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Claim(ctx, mock, "claim-new", "demo", ready.ID, Claim{ready.Version, 60})
	requireError(t, err, ErrQuota)
	_, err = s.Start(ctx, mock, "start-old", "demo", claimed.ID, LeaseCommand{claimed.Version, claimed.LeaseID})
	requireError(t, err, ErrQuota)
	_, err = s.Execute(ctx, mock, "no-start", "demo", r.ID, executionRequest(r, adapter, program, "echo", "synthetic"))
	requireError(t, err, ErrQuota)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM cc_execution").Scan(&n); err != nil || n != 0 {
		t.Fatalf("executions=%d err=%v", n, err)
	}
}

func TestRejectedExplicitCancelResolvesConditionalDependents(t *testing.T) {
	s := setup(t)
	r := start(t, s, create(t, s, "root"))
	child := create(t, s, "child", r.ID)
	in := taskInput("cleanup")
	in.DependencyGates = []DependencyGate{{DependsOn: r.ID, Condition: DependencyOnCancelled}}
	cleanup := mustTask(t)(s.CreateTask(ctx, operator, "cleanup-task", "demo", in))
	sub := mustTask(t)(s.SubmitResult(ctx, mock, "sub", "demo", r.ID, MockResult(r, "fixture", r.Budget)))
	rejected := mustTask(t)(s.Review(ctx, operator, "reject", "demo", r.ID, Review{sub.Version, sub.ArtifactVersion, sub.ArtifactHash, false, "revise"}))
	_, err := s.Cancel(ctx, mock, "mock-cancel", "demo", r.ID, Versioned{rejected.Version})
	requireError(t, err, ErrDenied)
	cancel := func() (Task, error) {
		return s.Cancel(ctx, operator, "human-cancel", "demo", r.ID, Versioned{rejected.Version})
	}
	cancelled := mustTask(t)(cancel())
	if cancelled.State != Cancelled || cancelled.ArtifactHash != rejected.ArtifactHash || cancelled.Usage != r.Budget || mustTask(t)(cancel()) != cancelled {
		t.Fatal(cancelled)
	}
	if mustTask(t)(s.GetTask(ctx, operator, "demo", child.ID)).State != Cancelled || mustTask(t)(s.GetTask(ctx, operator, "demo", cleanup.ID)).State != Ready {
		t.Fatal("wrong dependency branches")
	}
	if b := budgetSnapshot(t, s); b.Spent != r.Budget || b.Reserved != cleanup.Budget {
		t.Fatal(b)
	}
}

func TestIncreaseTaskBudgetHTTPAndHost(t *testing.T) {
	s := setup(t)
	create(t, s, "item")
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		if r.Header.Get("Authorization") == "mock" {
			return mock, nil
		}
		return operator, nil
	})
	call := func(actor, key, body string, want int) {
		t.Helper()
		w := request(h, "POST", "/v1/projects/demo/tasks/item/increase-budget", actor, key, body)
		if w.Code != want {
			t.Fatalf("status %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	body := `{"version":1,"delta":3}`
	call("mock", "test", body, 403)
	call("human", "", body, 400)
	call("human", "bad", `{"version":1,"delta":-1}`, 400)
	call("human", "bad", `{"version":1,"delta":0}`, 400)
	call("human", "bad", `{"version":1,"delta":9223372036854775807}`, 400)
	call("human", "increase", body, 200)
	call("human", "increase", body, 200)
	call("human", "stale", body, 409)
	call("human", "increase", `{"version":1,"delta":4}`, 409)
	if got := mustTask(t)(s.GetTask(ctx, operator, "demo", "item")); got.Budget != 13 || got.Version != 2 || got.State != Ready || budgetSnapshot(t, s).Reserved != 13 {
		t.Fatal(got)
	}
	for _, route := range HostRoutes() {
		if route.Path == "/v1/projects/{project}/tasks/{task}/increase-budget" && slices.Equal(route.Methods, []string{"POST"}) {
			return
		}
	}
	t.Fatal("missing host route")
}

func TestIncreaseTaskBudgetRequiresOwnerAndPolicyAndResumesOnce(t *testing.T) {
	s := setup(t)
	setLimit(t, s, 14)
	f := exhaustedFailure(t, s, "retry")
	increase := func(p Principal, delta int64) (Task, error) {
		return s.IncreaseTaskBudget(ctx, p, "extra", "demo", f.ID, TaskBudgetIncrease{f.Version, delta})
	}
	before := budgetSnapshot(t, s)
	for _, p := range []Principal{mock, secondHuman(t, s, "other", RoleOperator), secondHuman(t, s, "reviewer", RoleReviewer)} {
		_, err := increase(p, 2)
		requireError(t, err, ErrDenied)
	}
	_, err := increase(operator, 5)
	requireError(t, err, ErrQuota)
	_, err = s.UpsertTenantPolicy(ctx, operator, "limit-tasks", NewTenantPolicy{ID: "cap", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate, Effect: PolicyEffectAllow, MaxBudgetCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	_, err = increase(operator, 3)
	requireError(t, err, ErrDenied)
	if budgetSnapshot(t, s) != before || mustTask(t)(s.GetTask(ctx, operator, "demo", f.ID)) != f {
		t.Fatal("failed increase changed task or funds")
	}
	extra := mustTask(t)(increase(operator, 2))
	expected := f
	expected.Version++
	expected.Budget += 2
	if extra != expected {
		t.Fatalf("unexpected task change: %+v", extra)
	}
	ar, err := s.ReconcileAutoRecoveryOnce(ctx)
	if err != nil || ar.RetriedTasks != 1 {
		t.Fatalf("retry: %+v %v", ar, err)
	}
	ready := mustTask(t)(s.GetTask(ctx, operator, "demo", f.ID))
	if ready.State != Ready || ready.Usage != 10 || ready.Budget != 12 || mustTask(t)(increase(operator, 2)) != expected {
		t.Fatal(ready)
	}
	b := budgetSnapshot(t, s)
	if b.Spent != 10 || b.Reserved != 2 || b.Version != before.Version+1 {
		t.Fatal(b)
	}
	events := okVal[[]BudgetEvent](t)(s.BudgetEvents(ctx, operator, DefaultWorkspace, 0, 50))
	if e := events[len(events)-1]; e.Type != "task_budget_increased" || e.DeltaReserved != 2 || e.DeltaSpent != 0 || e.TaskID != f.ID {
		t.Fatal(e)
	}
	if !hasEventType(mustEvents(t)(s.Events(ctx, operator, "demo", 0, 50)), "task.budget_increased") {
		t.Fatal("missing event")
	}
}

func TestIncreaseTaskBudgetSettlementAndRevision(t *testing.T) {
	for _, outcome := range []string{"approve", "revision", "partial", "cancel", "cancel-project", "archive"} {
		t.Run(outcome, func(t *testing.T) {
			s := setup(t)
			setLimit(t, s, 13)
			r := start(t, s, create(t, s, "settle"))
			used := r.Budget
			if outcome == "partial" {
				used = 6
			}
			sub := mustTask(t)(s.SubmitResult(ctx, mock, "submit", "demo", r.ID, MockResult(r, "fixture", used)))
			review := func(task Task, approve bool) Task {
				return mustTask(t)(s.Review(ctx, operator, "review", "demo", task.ID, Review{task.Version, task.ArtifactVersion, task.ArtifactHash, approve, "reviewed"}))
			}
			if outcome != "approve" {
				sub = review(sub, false)
			}
			top := mustTask(t)(s.IncreaseTaskBudget(ctx, operator, "extra", "demo", r.ID, TaskBudgetIncrease{sub.Version, 3}))
			if top.ArtifactHash != sub.ArtifactHash || top.State != sub.State || budgetSnapshot(t, s).Reserved != 3 {
				t.Fatal(top)
			}
			var reserved int64
			switch outcome {
			case "approve":
				done := review(top, true)
				_, err := s.IncreaseTaskBudget(ctx, operator, "finished", "demo", r.ID, TaskBudgetIncrease{done.Version, 1})
				requireError(t, err, ErrConflict)
			case "partial", "revision":
				next := mustTask(t)(s.RequestRevision(ctx, operator, "rev", "demo", r.ID, Revision{top.Version, "revise"}))
				if next.State != Ready || next.Usage != used || next.Budget != 13 {
					t.Fatal(next)
				}
				reserved = 13 - used
			case "cancel":
				mustTask(t)(s.Cancel(ctx, operator, "cancel", "demo", r.ID, Versioned{top.Version}))
			case "cancel-project":
				okVal[Project](t)(s.CancelProject(ctx, operator, "cancel", "demo", LifecycleCommand{Version: 1}))
			case "archive":
				okVal[Project](t)(s.ArchiveProject(ctx, operator, "archive", "demo", LifecycleCommand{Version: 1}))
			}
			if b := budgetSnapshot(t, s); b.Reserved != reserved || b.Spent != used || b.Available != 13-used-reserved {
				t.Fatal(b)
			}
		})
	}
}

func TestExhaustedHandoffRequiresOwnerAndCannotFundClaim(t *testing.T) {
	s := setup(t)
	other := secondHuman(t, s, "other", RoleOperator)
	task := exhaustedFailure(t, s, "handoff")
	okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "target-agent", DefaultWorkspace, "target", "Target agent"))
	if err := s.RegisterMock(ctx, operator, "register-target", "demo", "target"); err != nil {
		t.Fatal(err)
	}
	adapter, _ := registerNamedLocalAdapter(t, s, "target-adapter")
	okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-target", DefaultWorkspace, "target", BindAgentRuntimeInput{ActiveAdapterID: adapter.ID, AllowedAdapters: []string{adapter.ID}}))
	in := HarnessHandoffInput{Version: task.Version, TargetActor: "target", TargetAdapterID: adapter.ID, Reason: "transfer"}
	_, err := s.HandoffExecution(ctx, other, "handoff-denied", "demo", task.ID, in)
	requireError(t, err, ErrDenied)
	record := okVal[HarnessHandoffRecord](t)(s.HandoffExecution(ctx, operator, "handoff-ok", "demo", task.ID, in))
	target := Principal{Kind: Mock, TenantID: operator.TenantID, ActorID: "target"}
	_, err = s.Claim(ctx, target, "claim-again", "demo", task.ID, Claim{record.Task.Version, 60})
	requireError(t, err, ErrTaskBudgetExhausted)
	if b := budgetSnapshot(t, s); b.Spent != task.Budget || b.Reserved != 0 {
		t.Fatal(b)
	}
}

func TestExhaustedBudgetFencesVerifierProgramButAllowsRuleChecks(t *testing.T) {
	s := setup(t)
	adapter, program := registerNamedLocalAdapter(t, s, "budget-verifier")
	marker := filepath.Join(filepath.Dir(program), "ran.txt")
	for _, id := range []string{"program", "rule"} {
		in := taskInput(id)
		in.Budget = 1
		in.Verifier = &VerifierSpec{RequireArtifactContent: true}
		if id == "program" {
			in.Verifier.AdapterCheck = &VerifierAdapterCheck{AdapterID: adapter.ID, Argv: []string{program, "append", marker}}
		}
		r := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", in)))
		content := []byte("checked")
		sub := submitCustomResult(t, s, "sub-"+id, r, content, "synthetic")
		mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach-"+id, "demo", id, sub.ArtifactVersion, ArtifactContentUpload{Hash: sub.ArtifactHash, Content: content}))
		verify := func(task Task) (VerificationRecord, error) {
			return s.VerifyTask(ctx, operator, "verify-"+id, "demo", id, VerifyTaskInput{Version: task.Version, ArtifactVersion: task.ArtifactVersion, ArtifactHash: task.ArtifactHash})
		}
		if id == "program" {
			_, err := verify(sub)
			requireError(t, err, ErrTaskBudgetExhausted)
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("started an unfunded verifier")
			}
			sub = mustTask(t)(s.IncreaseTaskBudget(ctx, operator, "grant", "demo", id, TaskBudgetIncrease{sub.Version, 1}))
		}
		rec := mustVerification(t)(verify(sub))
		if !rec.Passed {
			t.Fatal("verification blocked after admission")
		}
		done := mustTask(t)(s.Review(ctx, operator, "review-"+id, "demo", id, Review{sub.Version, sub.ArtifactVersion, sub.ArtifactHash, true, "approved"}))
		if done.State != Completed || mustVerification(t)(verify(sub)).ID != rec.ID {
			t.Fatal("stale replay")
		}
	}
	if b := budgetSnapshot(t, s); b.Reserved != 0 || b.Spent != 2 {
		t.Fatal(b)
	}
}

func TestIncreaseTaskBudgetConcurrentVersionAndReceipt(t *testing.T) {
	s := setup(t)
	r := start(t, s, create(t, s, "concurrent"))
	type response struct {
		task Task
		err  error
		key  string
	}
	gate := make(chan struct{})
	results := make(chan response, 4)
	for _, key := range []string{"a", "b", "a", "b"} {
		go func() {
			<-gate
			task, err := s.IncreaseTaskBudget(ctx, operator, key, "demo", r.ID, TaskBudgetIncrease{r.Version, 1})
			results <- response{task, err, key}
		}()
	}
	close(gate)
	var winner string
	var successes int
	for range 4 {
		result := <-results
		if result.err != nil {
			requireError(t, result.err, ErrConflict)
			continue
		}
		if winner != "" && winner != result.key {
			t.Fatal("two keys both changed the same version")
		}
		winner = result.key
		successes++
		if result.task.LeaseID != "" || result.task.Budget != 11 || result.task.Version != r.Version+1 || result.task.State != Running {
			t.Fatal("invalid response or leaked lease")
		}
	}
	if successes != 2 || budgetSnapshot(t, s).Reserved != 11 {
		t.Fatalf("successful calls %d", successes)
	}
	// A budget change must leave the current lease intact and settle normally.
	r.Version++
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "settle", "demo", r.ID, MockResult(r, "fixture", 11)))
	if b := budgetSnapshot(t, s); b.Reserved != 0 || b.Spent != 11 || submitted.Usage != 11 {
		t.Fatal(b)
	}
}

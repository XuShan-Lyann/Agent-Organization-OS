// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import "testing"

func TestArchiveReleasesOnlyUnspentReservationsAndPreservesTasks(t *testing.T) {
	s := setup(t)
	setLimit(t, s, 30)
	peer := okVal[Project](t)(s.CreateProject(ctx, operator, "peer", "other", "Other"))
	mustTask(t)(s.CreateTask(ctx, operator, "other-task", peer.ID, taskInput("same")))
	input := taskInput("same")
	input.Idempotent = true
	input.MaxAttempts = 2
	run := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create", "demo", input)))
	blocked := create(t, s, "child", run.ID)
	archive := func() (Project, error) {
		return s.ArchiveProject(ctx, operator, "archive", "demo", LifecycleCommand{Version: 1})
	}
	initial := budgetSnapshot(t, s)
	_, err := archive()
	requireError(t, err, ErrLifecycle)
	if budgetSnapshot(t, s) != initial {
		t.Fatal("failed archive released funds")
	}
	failed := mustTask(t)(s.FailTask(ctx, mock, "fail", "demo", run.ID, FailureReport{LeaseCommand: LeaseCommand{run.Version, run.LeaseID}, Reason: "fixture", Retryable: true, Usage: 4}))
	ready := mustTask(t)(s.RetryTask(ctx, operator, "retry", "demo", run.ID, Versioned{failed.Version}))
	before := budgetSnapshot(t, s)
	archived := okVal[Project](t)(archive())
	if archived.State != LifecycleArchived || okVal[Project](t)(archive()) != archived {
		t.Fatal("archive receipt mismatch")
	}
	after := budgetSnapshot(t, s)
	if before.Reserved != 26 || after.Reserved != 10 || after.Spent != 4 || after.Available != 16 || after.Version != before.Version+2 {
		t.Fatalf("before=%+v after=%+v", before, after)
	}
	for _, item := range []Task{ready, blocked} {
		got := mustTask(t)(s.GetTask(ctx, operator, "demo", item.ID))
		if got != item {
			t.Fatalf("changed archived task %s", item.ID)
		}
	}
	events := okVal[[]BudgetEvent](t)(s.BudgetEvents(ctx, operator, DefaultWorkspace, 0, 50))
	for _, e := range events[len(events)-2:] {
		if e.ProjectID != "demo" || e.Type != "released" || e.DeltaSpent != 0 || e.DeltaReserved >= 0 {
			t.Fatal(e)
		}
	}
	mustTask(t)(s.CreateTask(ctx, operator, "after-archive", peer.ID, taskInput("now-fits")))
}

func TestMigrationV39ReleasesLegacyArchiveReservationsOnce(t *testing.T) {
	s := setup(t)
	var path string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	a := create(t, s, "root")
	b := create(t, s, "blocked", a.ID)
	peer := okVal[Project](t)(s.CreateProject(ctx, operator, "peer", "other", "Other"))
	mustTask(t)(s.CreateTask(ctx, operator, "other-task", peer.ID, taskInput(a.ID)))
	before := budgetSnapshot(t, s)
	if _, err := s.db.Exec("UPDATE cc_project SET state='archived' WHERE id='demo'; PRAGMA user_version=38"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		reopened := okVal[*Store](t)(Open(path))
		budget := budgetSnapshot(t, reopened)
		if budget.Reserved != 10 || budget.Version != before.Version+2 || budget.Spent != before.Spent {
			t.Errorf("reopen %d budget=%+v", i, budget)
		}
		if mustTask(t)(reopened.GetTask(ctx, operator, "demo", b.ID)) != b {
			t.Error("migration modified history")
		}
		if err := reopened.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

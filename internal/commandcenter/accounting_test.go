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
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func budgetSnapshot(t *testing.T, s *Store) WorkspaceBudget {
	t.Helper()
	b, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	return must(t, b, err)
}

func setLimit(t *testing.T, s *Store, limit int64) WorkspaceBudget {
	t.Helper()
	b := budgetSnapshot(t, s)
	updated, err := s.SetWorkspaceBudget(ctx, operator, "set-limit", DefaultWorkspace, BudgetLimit{Version: b.Version, Limit: limit})
	return must(t, updated, err)
}

func TestWorkspaceBudgetReservationAndRelease(t *testing.T) {
	s := setup(t)
	setLimit(t, s, 15)
	first := create(t, s, "first")
	b := budgetSnapshot(t, s)
	if b.Reserved != 10 || b.Spent != 0 || b.Available != 5 {
		t.Fatal(b)
	}
	_, err := s.CreateTask(ctx, operator, "create-second", "demo", taskInput("second"))
	requireError(t, err, ErrQuota)
	_, err = s.GetTask(ctx, operator, "demo", "second")
	requireError(t, err, ErrNotFound)
	_, err = s.SetWorkspaceBudget(ctx, operator, "shrink", DefaultWorkspace, BudgetLimit{Version: b.Version, Limit: 9})
	requireError(t, err, ErrQuota)
	if budgetSnapshot(t, s) != b {
		t.Fatal("failed commands changed the budget")
	}
	duplicate, err := s.CreateTask(ctx, operator, "create-first", "demo", taskInput("first"))
	duplicate = must(t, duplicate, err)
	if duplicate != first || budgetSnapshot(t, s) != b {
		t.Fatal("duplicate task reserved budget again")
	}
	cancelled, err := s.Cancel(ctx, operator, "cancel-first", "demo", first.ID, Versioned{Version: first.Version})
	cancelled = must(t, cancelled, err)
	if cancelled.State != Cancelled || budgetSnapshot(t, s).Available != 15 {
		t.Fatal(cancelled)
	}
	second, err := s.CreateTask(ctx, operator, "create-second", "demo", taskInput("second"))
	second = must(t, second, err)
	if second.State != Ready || budgetSnapshot(t, s).Reserved != 10 {
		t.Fatal(second)
	}
	events, err := s.BudgetEvents(ctx, operator, DefaultWorkspace, 0, 100)
	events = must(t, events, err)
	if len(events) != 5 || events[2].DeltaReserved != 10 || events[3].DeltaReserved != -10 {
		t.Fatal(events)
	}
}

func TestConcurrentAdmissionCannotOversubscribeWorkspace(t *testing.T) {
	s := setup(t)
	setLimit(t, s, 10)
	results := make(chan error, 2)
	for _, id := range []string{"first", "second"} {
		go func(id string) {
			_, err := s.CreateTask(ctx, operator, "admit-"+id, "demo", taskInput(id))
			results <- err
		}(id)
	}
	wins := 0
	for range 2 {
		err := <-results
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrQuota) {
			t.Fatal(err)
		}
	}
	b := budgetSnapshot(t, s)
	if wins != 1 || b.Reserved != 10 || b.Available != 0 {
		t.Fatalf("wins=%d budget=%+v", wins, b)
	}
}

func TestBudgetSettlementAndCancellationDoNotRefundSpentUnits(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	running := start(t, s, task)
	in := MockResult(running, "fixture", 4)
	submitted, err := s.SubmitResult(ctx, mock, "settle", "demo", task.ID, in)
	submitted = must(t, submitted, err)
	b := budgetSnapshot(t, s)
	if b.Reserved != 0 || b.Spent != 4 || b.Available != b.Limit-4 {
		t.Fatal(b)
	}
	_, err = s.SubmitResult(ctx, mock, "settle", "demo", task.ID, in)
	if err != nil || budgetSnapshot(t, s) != b {
		t.Fatal("duplicate result changed accounting", err)
	}
	_, err = s.Cancel(ctx, operator, "cancel", "demo", task.ID, Versioned{Version: submitted.Version})
	if err != nil || budgetSnapshot(t, s) != b {
		t.Fatal("after-submission cancellation changed spending", err)
	}
}

func TestBudgetManagementRequiresOwner(t *testing.T) {
	s := setup(t)
	viewer := Principal{TenantID: operator.TenantID, ActorID: "viewer", Kind: Human}
	outsider := Principal{TenantID: operator.TenantID, ActorID: "outsider", Kind: Human}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleViewer)
	b, err := s.WorkspaceBudget(ctx, viewer, DefaultWorkspace)
	b = must(t, b, err)
	_, err = s.SetWorkspaceBudget(ctx, viewer, "modify", DefaultWorkspace, BudgetLimit{Version: b.Version, Limit: 1})
	requireError(t, err, ErrDenied)
	_, err = s.BudgetEvents(ctx, outsider, DefaultWorkspace, 0, 20)
	requireError(t, err, ErrDenied)
}

func TestAccountingMigrationPreservesBoundLiabilitiesAndLegacyMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite", path)
	db = must(t, db, err)
	queries := strings.Split(schema+governanceSchema, ";")
	for _, q := range queries {
		if strings.TrimSpace(q) != "" {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	hash := strings.Repeat("a", 64)
	for _, q := range []string{
		`INSERT INTO cc_organization VALUES('org-a','Org','operator',1)`,
		`INSERT INTO cc_org_member VALUES('org-a','operator')`,
		`INSERT INTO cc_workspace(tenant_id,id,name,created_at) VALUES('org-a','default','Default',1)`,
		`INSERT INTO cc_project(tenant_id,id,name,created_at) VALUES('org-a','demo','Demo',1)`,
		`INSERT INTO cc_project_workspace VALUES('org-a','demo','default')`,
		`INSERT INTO cc_task(tenant_id,project_id,id,title,objective,acceptance,state,version,budget) VALUES('org-a','demo','ready','T','O','A','ready',1,2000000)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO cc_task(tenant_id,project_id,id,title,objective,acceptance,state,version,budget,usage,artifact_hash,evidence,review_reason) VALUES('org-a','demo','done','T','O','A','completed',5,10,4,?,'old evidence','old review')`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 2"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	s = must(t, s, err)
	defer s.Close()
	b := budgetSnapshot(t, s)
	if b.Limit != 2000004 || b.Spent != 4 || b.Reserved != 2000000 || b.Available != 0 {
		t.Fatal(b)
	}
	task, err := s.GetTask(ctx, operator, "demo", "done")
	task = must(t, task, err)
	if task.ArtifactVersion != 1 || task.Usage != 4 {
		t.Fatal(task)
	}
	history, err := s.TaskDeliverables(ctx, operator, "demo", "done")
	history = must(t, history, err)
	if len(history.Artifacts) != 1 || len(history.Reviews) != 1 || history.Artifacts[0].Source != "legacy_import" || history.Reviews[0].Source != "legacy_import" || history.Reviews[0].ReviewerID != "" || !history.Reviews[0].Approved {
		t.Fatal(history)
	}
}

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
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

// Backfill only bound projects. Existing liabilities are retained even when
// they exceed the default quota. SQLite integer overflow aborts the migration.
// Historical author/time data not present in v2 is explicitly left unknown.
func backfillAccounting(tx *sql.Tx) error {
	if _, err := tx.Exec(`WITH totals AS (
SELECT w.tenant_id,w.id AS workspace_id,
 COALESCE(SUM(CASE WHEN t.state IN ('blocked','ready','claimed','running') THEN t.budget-t.usage ELSE 0 END),0) AS reserved,
 COALESCE(SUM(t.usage),0) AS spent,
 COALESCE(SUM(CASE WHEN t.state IN ('blocked','ready','claimed','running') THEN t.budget ELSE t.usage END),0) AS obligation
FROM cc_workspace w LEFT JOIN cc_project_workspace p ON p.tenant_id=w.tenant_id AND p.workspace_id=w.id
LEFT JOIN cc_task t ON t.tenant_id=p.tenant_id AND t.project_id=p.project_id GROUP BY w.tenant_id,w.id)
INSERT INTO cc_workspace_budget(tenant_id,workspace_id,limit_units,reserved_units,spent_units,version)
SELECT tenant_id,workspace_id,MAX(?,obligation),reserved,spent,1 FROM totals`, DefaultWorkspaceBudget); err != nil {
		return err
	}
	queries := []string{
		`INSERT INTO cc_task_allocation(tenant_id,project_id,task_id,workspace_id,reserved_units,spent_units)
SELECT t.tenant_id,t.project_id,t.id,p.workspace_id,CASE WHEN t.state IN ('blocked','ready','claimed','running') THEN t.budget-t.usage ELSE 0 END,t.usage
FROM cc_task t JOIN cc_project_workspace p ON p.tenant_id=t.tenant_id AND p.project_id=t.project_id`,
		`INSERT INTO cc_budget_event(tenant_id,workspace_id,project_id,task_id,actor,type,delta_reserved,delta_spent,limit_after,reserved_after,spent_after,budget_version,created_at)
SELECT tenant_id,workspace_id,'','','system:legacy','migration',reserved_units,spent_units,limit_units,reserved_units,spent_units,version,0 FROM cc_workspace_budget`,
		`INSERT INTO cc_artifact_version(tenant_id,project_id,task_id,version,task_version,hash,evidence,usage,submitted_by,source,created_at)
SELECT tenant_id,project_id,id,1,version,artifact_hash,evidence,usage,'','legacy_import',0 FROM cc_task WHERE artifact_hash<>''`,
		`UPDATE cc_task SET artifact_version=1 WHERE artifact_hash<>''`,
		`INSERT INTO cc_review_record(tenant_id,project_id,task_id,artifact_version,task_version,artifact_hash,reviewer_id,approved,reason,source,created_at)
SELECT tenant_id,project_id,id,1,version,artifact_hash,'',CASE WHEN state='completed' THEN 1 ELSE 0 END,review_reason,'legacy_import',0
FROM cc_task WHERE artifact_hash<>'' AND state IN ('completed','rejected')`,
	}
	for _, query := range queries {
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

func readBudget(ctx context.Context, tx *sql.Tx, tenant, workspace string) (WorkspaceBudget, error) {
	var b WorkspaceBudget
	err := tx.QueryRowContext(ctx, `SELECT workspace_id,limit_units,reserved_units,spent_units,version FROM cc_workspace_budget WHERE tenant_id=? AND workspace_id=?`, tenant, workspace).Scan(&b.WorkspaceID, &b.Limit, &b.Reserved, &b.Spent, &b.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceBudget{}, ErrNotFound
	}
	if err == nil {
		b.Available = b.Limit - b.Spent - b.Reserved
	}
	return b, err
}

func (s *Store) budgetEvent(ctx context.Context, tx *sql.Tx, p Principal, b WorkspaceBudget, project, task, kind string, dr, ds int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cc_budget_event(tenant_id,workspace_id,project_id,task_id,actor,type,delta_reserved,delta_spent,limit_after,reserved_after,spent_after,budget_version,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.TenantID, b.WorkspaceID, project, task, string(p.Kind)+":"+p.ActorID, kind, dr, ds, b.Limit, b.Reserved, b.Spent, b.Version, s.now().Unix())
	return err
}

func (s *Store) initWorkspaceBudget(ctx context.Context, tx *sql.Tx, p Principal, workspace string) error {
	b := WorkspaceBudget{WorkspaceID: workspace, Limit: DefaultWorkspaceBudget, Available: DefaultWorkspaceBudget, Version: 1}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cc_workspace_budget(tenant_id,workspace_id,limit_units,reserved_units,spent_units,version) VALUES(?,?,?,?,?,?)`, p.TenantID, workspace, b.Limit, 0, 0, b.Version); err != nil {
		return err
	}
	return s.budgetEvent(ctx, tx, p, b, "", "", "initialized", 0, 0)
}

func persistBudget(ctx context.Context, tx *sql.Tx, tenant string, b *WorkspaceBudget, previousVersion int64) error {
	if previousVersion == math.MaxInt64 {
		return ErrConflict
	}
	b.Version = previousVersion + 1
	b.Available = b.Limit - b.Spent - b.Reserved
	r, err := tx.ExecContext(ctx, `UPDATE cc_workspace_budget SET limit_units=?,reserved_units=?,spent_units=?,version=? WHERE tenant_id=? AND workspace_id=? AND version=?`, b.Limit, b.Reserved, b.Spent, b.Version, tenant, b.WorkspaceID, previousVersion)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// changeBudget applies only nonnegative spending and bounded reservation
// deltas. Calculations use subtraction before addition to avoid int overflow.
func (s *Store) changeBudget(ctx context.Context, tx *sql.Tx, p Principal, workspace, project, task, kind string, dr, ds int64) error {
	b, err := readBudget(ctx, tx, p.TenantID, workspace)
	if err != nil {
		return err
	}
	if dr >= 0 {
		if dr > b.Available {
			return ErrQuota
		}
	} else if dr == math.MinInt64 || -dr > b.Reserved {
		return ErrConflict
	}
	b.Reserved += dr
	if ds < 0 || ds > b.Limit-b.Spent-b.Reserved {
		return ErrQuota
	}
	b.Spent += ds
	previous := b.Version
	if err := persistBudget(ctx, tx, p.TenantID, &b, previous); err != nil {
		return err
	}
	return s.budgetEvent(ctx, tx, p, b, project, task, kind, dr, ds)
}

type allocation struct {
	Workspace string
	Reserved  int64
	Spent     int64
}

func readAllocation(ctx context.Context, tx *sql.Tx, p Principal, t Task) (allocation, error) {
	var a allocation
	err := tx.QueryRowContext(ctx, `SELECT workspace_id,reserved_units,spent_units FROM cc_task_allocation WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, t.ProjectID, t.ID).Scan(&a.Workspace, &a.Reserved, &a.Spent)
	if errors.Is(err, sql.ErrNoRows) {
		return allocation{}, ErrConflict
	}
	if err != nil {
		return allocation{}, err
	}
	if a.Spent != t.Usage || a.Reserved > t.Budget-t.Usage {
		return allocation{}, ErrConflict
	}
	return a, nil
}

func (s *Store) reserveNewTask(ctx context.Context, tx *sql.Tx, p Principal, t Task) error {
	workspace, err := projectWorkspace(ctx, tx, p, t.ProjectID)
	if err != nil {
		return err
	}
	if err := s.changeBudget(ctx, tx, p, workspace, t.ProjectID, t.ID, "reserved", t.Budget, 0); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cc_task_allocation(tenant_id,project_id,task_id,workspace_id,reserved_units,spent_units) VALUES(?,?,?,?,?,?)`, p.TenantID, t.ProjectID, t.ID, workspace, t.Budget, 0)
	return err
}

func updateAllocation(ctx context.Context, tx *sql.Tx, p Principal, t Task, a allocation, reserved, spent int64) error {
	r, err := tx.ExecContext(ctx, `UPDATE cc_task_allocation SET reserved_units=?,spent_units=? WHERE tenant_id=? AND project_id=? AND task_id=? AND reserved_units=? AND spent_units=?`, reserved, spent, p.TenantID, t.ProjectID, t.ID, a.Reserved, a.Spent)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) settleTaskBudget(ctx context.Context, tx *sql.Tx, p Principal, t Task, usage int64) error {
	return s.settleReservedAllocation(ctx, tx, p, t, usage, true)
}

func (s *Store) consumeReservedBudget(ctx context.Context, tx *sql.Tx, p Principal, t Task, usage int64) error {
	if usage == 0 {
		return nil
	}
	return s.settleReservedAllocation(ctx, tx, p, t, usage, false)
}

func (s *Store) settleReservedAllocation(ctx context.Context, tx *sql.Tx, p Principal, t Task, usage int64, releaseRemaining bool) error {
	a, err := readAllocation(ctx, tx, p, t)
	if err != nil {
		return err
	}
	if a.Reserved != t.Budget-t.Usage {
		return ErrConflict
	}
	if usage < 0 || usage > a.Reserved {
		return ErrDenied
	}
	deltaReserved := -usage
	nextReserved := a.Reserved - usage
	if releaseRemaining {
		deltaReserved = -a.Reserved
		nextReserved = 0
	}
	if err := s.changeBudget(ctx, tx, p, a.Workspace, t.ProjectID, t.ID, "settled", deltaReserved, usage); err != nil {
		return err
	}
	return updateAllocation(ctx, tx, p, t, a, nextReserved, a.Spent+usage)
}

func (s *Store) releaseTaskBudget(ctx context.Context, tx *sql.Tx, p Principal, t Task) error {
	a, err := readAllocation(ctx, tx, p, t)
	if err != nil {
		return err
	}
	if a.Reserved == 0 {
		return nil
	}
	if err := s.changeBudget(ctx, tx, p, a.Workspace, t.ProjectID, t.ID, "released", -a.Reserved, 0); err != nil {
		return err
	}
	return updateAllocation(ctx, tx, p, t, a, 0, a.Spent)
}

func (s *Store) reserveRevision(ctx context.Context, tx *sql.Tx, p Principal, t Task) error {
	a, err := readAllocation(ctx, tx, p, t)
	if err != nil {
		return err
	}
	if t.budgetExhausted() {
		return ErrTaskBudgetExhausted
	}
	remaining := t.Budget - t.Usage
	if remaining == a.Reserved {
		return nil
	}
	if err := s.changeBudget(ctx, tx, p, a.Workspace, t.ProjectID, t.ID, "revision_reserved", remaining-a.Reserved, 0); err != nil {
		return err
	}
	return updateAllocation(ctx, tx, p, t, a, remaining, a.Spent)
}

func (s *Store) WorkspaceBudget(ctx context.Context, p Principal, workspace string) (WorkspaceBudget, error) {
	if err := authorize(p, Human); err != nil {
		return WorkspaceBudget{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkspaceBudget{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return WorkspaceBudget{}, err
	}
	return readBudget(ctx, tx, p.TenantID, workspace)
}

func (s *Store) SetWorkspaceBudget(ctx context.Context, p Principal, key, workspace string, in BudgetLimit) (WorkspaceBudget, error) {
	if err := authorize(p, Human); err != nil {
		return WorkspaceBudget{}, err
	}
	if !validID(workspace) || in.Limit < 0 || in.Version <= 0 {
		return WorkspaceBudget{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "budget.limit.set", struct {
		Workspace string
		Limit     BudgetLimit
	}{workspace, in}, func(tx *sql.Tx) error {
		if err := requireOwner(ctx, tx, p); err != nil {
			return err
		}
		return workspaceExists(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (WorkspaceBudget, error) {
		b, err := readBudget(ctx, tx, p.TenantID, workspace)
		if err != nil {
			return WorkspaceBudget{}, err
		}
		if b.Version != in.Version {
			return WorkspaceBudget{}, ErrConflict
		}
		if in.Limit < b.Spent || b.Reserved > in.Limit-b.Spent {
			return WorkspaceBudget{}, ErrQuota
		}
		b.Limit = in.Limit
		if err := persistBudget(ctx, tx, p.TenantID, &b, in.Version); err != nil {
			return WorkspaceBudget{}, err
		}
		return b, s.budgetEvent(ctx, tx, p, b, "", "", "limit_set", 0, 0)
	})
}

func (s *Store) BudgetEvents(ctx context.Context, p Principal, workspace string, after int64, limit int) ([]BudgetEvent, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if after < 0 || limit < 1 || limit > 500 {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,workspace_id,project_id,task_id,actor,type,delta_reserved,delta_spent,limit_after,reserved_after,spent_after,budget_version,created_at FROM cc_budget_event WHERE tenant_id=? AND workspace_id=? AND sequence>? ORDER BY sequence LIMIT ?`, p.TenantID, workspace, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]BudgetEvent, 0)
	for rows.Next() {
		var e BudgetEvent
		if err := rows.Scan(&e.Sequence, &e.WorkspaceID, &e.ProjectID, &e.TaskID, &e.Actor, &e.Type, &e.DeltaReserved, &e.DeltaSpent, &e.LimitAfter, &e.ReservedAfter, &e.SpentAfter, &e.BudgetVersion, &e.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

// Closed projects cannot start or cancel work. Keep the tasks, historical
// spending and review records intact and release only outstanding reservations.
func (s *Store) releaseProjectReservations(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	rows, err := tx.QueryContext(ctx, `SELECT task_id FROM cc_task_allocation
 WHERE tenant_id=? AND project_id=? AND reserved_units>0 ORDER BY task_id`, p.TenantID, project)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		task, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return err
		}
		if err := s.releaseTaskBudget(ctx, tx, p, task); err != nil {
			return err
		}
	}
	return nil
}

// V39 is a data-only migration. The schema stamp, allocation updates, workspace
// balances and per-task release events are committed together.
func migrateArchivedBudgetV39(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT tenant_id,id FROM cc_project WHERE state=? ORDER BY tenant_id,id`, LifecycleArchived)
	if err != nil {
		return err
	}
	type entry struct{ tenant, project string }
	var projects []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.tenant, &e.project); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, e)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s := Store{now: time.Now}
	for _, e := range projects {
		if err := s.releaseProjectReservations(context.Background(), tx, platformPrincipal(e.tenant), e.project); err != nil {
			return err
		}
	}
	return nil
}

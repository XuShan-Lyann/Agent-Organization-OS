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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func utcDayWindow(t time.Time) (string, int64) {
	u := t.UTC()
	dayStart := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return u.Format("2006-01-02"), dayStart.Unix()
}

func scanSubscriptionQuota(row rowScanner) (SubscriptionQuota, error) {
	var q SubscriptionQuota
	err := row.Scan(
		&q.WorkspaceID, &q.SubscriptionID, &q.MaxConcurrency,
		&q.MaxCallsPerDay, &q.MaxRoundsPerTask, &q.MaxDurationMSPerDay, &q.MaxTasksPerDay,
		&q.MaxCallsPerTask, &q.MaxDurationMSPerTask,
		&q.WindowDay, &q.CallsToday, &q.DurationMSToday, &q.TasksToday,
		&q.Version, &q.UpdatedBy, &q.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SubscriptionQuota{}, ErrNotFound
	}
	return q, err
}

const subscriptionQuotaColumns = `workspace_id, subscription_id, max_concurrency, max_calls_per_day, max_rounds_per_task, max_duration_ms_per_day, max_tasks_per_day, max_calls_per_task, max_duration_ms_per_task, window_day, calls_today, duration_ms_today, tasks_today, version, updated_by, updated_at`

func readSubscriptionQuota(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, subscriptionID string) (SubscriptionQuota, bool, error) {
	q, err := scanSubscriptionQuota(tx.QueryRowContext(ctx,
		`SELECT `+subscriptionQuotaColumns+` FROM cc_subscription_quota WHERE tenant_id=? AND workspace_id=? AND subscription_id=?`,
		tenantID, workspaceID, subscriptionID,
	))
	if errors.Is(err, ErrNotFound) {
		return SubscriptionQuota{}, false, nil
	}
	if err != nil {
		return SubscriptionQuota{}, false, err
	}
	return q, true, nil
}

// SetSubscriptionQuota defines or updates concurrency and daily observable
// consumption limits for one shared CLI subscription or account login.
func (s *Store) SetSubscriptionQuota(ctx context.Context, p Principal, key, workspace, subscriptionID string, in NewSubscriptionQuota) (SubscriptionQuota, error) {
	if err := authorize(p, Human); err != nil {
		return SubscriptionQuota{}, err
	}
	if !validID(workspace) || !validID(subscriptionID) || in.MaxConcurrency < 1 || in.MaxConcurrency > 8 ||
		in.MaxCallsPerDay < 0 || in.MaxRoundsPerTask < 0 || in.MaxDurationMSPerDay < 0 || in.MaxTasksPerDay < 0 ||
		in.MaxCallsPerTask < 0 || in.MaxDurationMSPerTask < 0 || in.Version < 0 {
		return SubscriptionQuota{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "subscription.quota.set", struct {
		Workspace    string
		Subscription string
		Quota        NewSubscriptionQuota
	}{workspace, subscriptionID, in}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (SubscriptionQuota, error) {
		existing, found, err := readSubscriptionQuota(ctx, tx, p.TenantID, workspace, subscriptionID)
		if err != nil {
			return SubscriptionQuota{}, err
		}
		now := s.now()
		nowUnix := now.Unix()
		day, _ := utcDayWindow(now)
		if !found {
			if in.Version != 0 {
				return SubscriptionQuota{}, ErrConflict
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO cc_subscription_quota(tenant_id,workspace_id,subscription_id,max_concurrency,max_calls_per_day,max_rounds_per_task,max_duration_ms_per_day,max_tasks_per_day,max_calls_per_task,max_duration_ms_per_task,window_day,calls_today,duration_ms_today,tasks_today,version,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				p.TenantID, workspace, subscriptionID, in.MaxConcurrency, in.MaxCallsPerDay, in.MaxRoundsPerTask, in.MaxDurationMSPerDay, in.MaxTasksPerDay, in.MaxCallsPerTask, in.MaxDurationMSPerTask, day, 0, 0, 0, 1, p.ActorID, nowUnix,
			); err != nil {
				return SubscriptionQuota{}, err
			}
		} else {
			if existing.Version != in.Version {
				return SubscriptionQuota{}, ErrConflict
			}
			calls, dur, tasks := existing.CallsToday, existing.DurationMSToday, existing.TasksToday
			if existing.WindowDay != day {
				calls, dur, tasks = 0, 0, 0
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE cc_subscription_quota SET max_concurrency=?, max_calls_per_day=?, max_rounds_per_task=?, max_duration_ms_per_day=?, max_tasks_per_day=?, max_calls_per_task=?, max_duration_ms_per_task=?, window_day=?, calls_today=?, duration_ms_today=?, tasks_today=?, version=version+1, updated_by=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND subscription_id=? AND version=?`,
				in.MaxConcurrency, in.MaxCallsPerDay, in.MaxRoundsPerTask, in.MaxDurationMSPerDay, in.MaxTasksPerDay, in.MaxCallsPerTask, in.MaxDurationMSPerTask, day, calls, dur, tasks, p.ActorID, nowUnix, p.TenantID, workspace, subscriptionID, in.Version,
			)
			if err != nil {
				return SubscriptionQuota{}, err
			}
			n, err := res.RowsAffected()
			if err != nil || n != 1 {
				return SubscriptionQuota{}, ErrConflict
			}
		}
		updated, _, err := readSubscriptionQuota(ctx, tx, p.TenantID, workspace, subscriptionID)
		if err != nil {
			return SubscriptionQuota{}, err
		}
		detail := fmt.Sprintf("max_concurrency=%d calls_day=%d rounds_task=%d duration_ms_day=%d tasks_day=%d calls_task=%d duration_ms_task=%d", updated.MaxConcurrency, updated.MaxCallsPerDay, updated.MaxRoundsPerTask, updated.MaxDurationMSPerDay, updated.MaxTasksPerDay, updated.MaxCallsPerTask, updated.MaxDurationMSPerTask)
		return updated, s.governanceEvent(ctx, tx, p, workspace, subscriptionID, "subscription.quota_updated", detail)
	})
}

// SubscriptionQuotas lists workspace subscription quotas and today's usage counters.
func (s *Store) SubscriptionQuotas(ctx context.Context, p Principal, workspace string) ([]SubscriptionQuota, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(workspace) {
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
	rows, err := tx.QueryContext(ctx, `SELECT `+subscriptionQuotaColumns+` FROM cc_subscription_quota WHERE tenant_id=? AND workspace_id=? ORDER BY subscription_id`, p.TenantID, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	day, _ := utcDayWindow(s.now())
	out := make([]SubscriptionQuota, 0)
	for rows.Next() {
		q, err := scanSubscriptionQuota(rows)
		if err != nil {
			return nil, err
		}
		if q.WindowDay != day {
			q.WindowDay = day
			q.CallsToday, q.DurationMSToday, q.TasksToday = 0, 0, 0
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func ensureSubscriptionQuotaOnAdapterRegister(ctx context.Context, tx *sql.Tx, p Principal, workspace, subscriptionID string, adapterConcurrency, requestedSubConcurrency int, now time.Time) error {
	if subscriptionID == "" {
		return nil
	}
	existing, found, err := readSubscriptionQuota(ctx, tx, p.TenantID, workspace, subscriptionID)
	if err != nil {
		return err
	}
	if found {
		if requestedSubConcurrency > 0 && requestedSubConcurrency > existing.MaxConcurrency {
			return ErrConflict
		}
		return nil
	}
	capLimit := adapterConcurrency
	if requestedSubConcurrency > 0 && requestedSubConcurrency < capLimit {
		capLimit = requestedSubConcurrency
	}
	if requestedSubConcurrency > 0 && capLimit == 0 {
		capLimit = requestedSubConcurrency
	}
	if capLimit < 1 {
		capLimit = 1
	}
	day, _ := utcDayWindow(now)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO cc_subscription_quota(tenant_id,workspace_id,subscription_id,max_concurrency,max_calls_per_day,max_rounds_per_task,max_duration_ms_per_day,max_tasks_per_day,max_calls_per_task,max_duration_ms_per_task,window_day,calls_today,duration_ms_today,tasks_today,version,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.TenantID, workspace, subscriptionID, capLimit, 0, 0, 0, 0, 0, 0, day, 0, 0, 0, 1, p.ActorID, now.Unix(),
	)
	return err
}

func checkSubscriptionAdmissionInTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, projectID, taskID string, adapter Adapter, now time.Time) (int, bool, error) {
	if adapter.SubscriptionID == "" {
		return 0, false, nil
	}
	q, found, err := readSubscriptionQuota(ctx, tx, tenantID, workspaceID, adapter.SubscriptionID)
	if err != nil {
		return 0, false, err
	}
	if !found {
		return adapter.Capabilities.MaxConcurrency, false, nil
	}
	day, dayStart := utcDayWindow(now)
	calls, dur, tasks := q.CallsToday, q.DurationMSToday, q.TasksToday
	if q.WindowDay != day {
		calls, dur, tasks = 0, 0, 0
	}
	if q.MaxCallsPerDay > 0 && calls >= q.MaxCallsPerDay {
		return 0, false, ErrQuotaExhausted
	}
	if q.MaxDurationMSPerDay > 0 && dur >= q.MaxDurationMSPerDay {
		return 0, false, ErrQuotaExhausted
	}
	if q.MaxRoundsPerTask > 0 {
		rounds, err := countActiveTaskMessagesInTx(ctx, tx, tenantID, projectID, taskID)
		if err != nil {
			return 0, false, err
		}
		if rounds >= q.MaxRoundsPerTask {
			return 0, false, ErrQuotaExhausted
		}
	}
	if q.MaxCallsPerTask > 0 || q.MaxDurationMSPerTask > 0 {
		taskCalls, taskDurMS, err := taskSubscriptionConsumptionInTx(ctx, tx, tenantID, projectID, taskID, adapter.SubscriptionID)
		if err != nil {
			return 0, false, err
		}
		if q.MaxCallsPerTask > 0 && taskCalls >= q.MaxCallsPerTask {
			return 0, false, ErrQuotaExhausted
		}
		if q.MaxDurationMSPerTask > 0 && taskDurMS >= q.MaxDurationMSPerTask {
			return 0, false, ErrQuotaExhausted
		}
	}
	priorToday, err := exists(ctx, tx,
		`SELECT EXISTS(SELECT 1 FROM cc_execution e JOIN cc_adapter a ON a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id AND a.id=e.adapter_id WHERE e.tenant_id=? AND e.project_id=? AND e.task_id=? AND a.subscription_id=? AND e.created_at>=?)`,
		tenantID, projectID, taskID, adapter.SubscriptionID, dayStart,
	)
	if err != nil {
		return 0, false, err
	}
	if q.MaxTasksPerDay > 0 && !priorToday && tasks >= q.MaxTasksPerDay {
		return 0, false, ErrQuotaExhausted
	}
	effectiveCap := adapter.Capabilities.MaxConcurrency
	if q.MaxConcurrency < effectiveCap {
		effectiveCap = q.MaxConcurrency
	}
	return effectiveCap, !priorToday, nil
}

func taskSubscriptionConsumptionInTx(ctx context.Context, tx *sql.Tx, tenantID, projectID, taskID, subscriptionID string) (int64, int64, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT e.duration_ms, e.usage_json FROM cc_execution e JOIN cc_adapter a ON a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id AND a.id=e.adapter_id WHERE e.tenant_id=? AND e.project_id=? AND e.task_id=? AND a.subscription_id=? AND e.state NOT IN (?,?)`,
		tenantID, projectID, taskID, subscriptionID, ExecutionQuotaExhausted, ExecutionAuthRequired,
	)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var totalCalls, totalDurMS int64
	for rows.Next() {
		var durMS int64
		var usageJSON string
		if err := rows.Scan(&durMS, &usageJSON); err != nil {
			return 0, 0, err
		}
		rowCalls := int64(1)
		rowDur := durMS
		if rowDur < 0 {
			rowDur = 0
		}
		if strings.TrimSpace(usageJSON) != "" {
			var u CLIUsage
			if err := json.Unmarshal([]byte(usageJSON), &u); err == nil {
				if u.Calls > 0 {
					rowCalls = u.Calls
				}
				if u.DurationMS > rowDur {
					rowDur = u.DurationMS
				}
			}
		}
		totalCalls += rowCalls
		totalDurMS += rowDur
	}
	return totalCalls, totalDurMS, rows.Err()
}

func recordSubscriptionUsageInTx(ctx context.Context, tx *sql.Tx, tenantID, workspaceID, subscriptionID string, usage *CLIUsage, measuredMS int64, countTaskToday bool, now time.Time) error {
	if subscriptionID == "" {
		return nil
	}
	q, found, err := readSubscriptionQuota(ctx, tx, tenantID, workspaceID, subscriptionID)
	if err != nil || !found {
		return err
	}
	day, _ := utcDayWindow(now)
	calls, dur, tasks := q.CallsToday, q.DurationMSToday, q.TasksToday
	if q.WindowDay != day {
		calls, dur, tasks = 0, 0, 0
	}
	addCalls := int64(1)
	addDur := measuredMS
	if addDur < 0 {
		addDur = 0
	}
	if usage != nil {
		if usage.Calls > 0 {
			addCalls = usage.Calls
		}
		if usage.DurationMS > 0 {
			addDur = usage.DurationMS
		}
	}
	var addTasks int64
	if countTaskToday {
		addTasks = 1
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE cc_subscription_quota SET window_day=?, calls_today=?, duration_ms_today=?, tasks_today=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND subscription_id=?`,
		day, calls+addCalls, dur+addDur, tasks+addTasks, now.Unix(), tenantID, workspaceID, subscriptionID,
	)
	return err
}

// DeferTaskOnQuota returns a claimed or running task back to ready without
// consuming a retry attempt, generating a failure artifact, or releasing
// reserved budget when an adapter encounters subscription rate/quota exhaustion.
func (s *Store) DeferTaskOnQuota(ctx context.Context, p Principal, key, project, task string, in QuotaDeferral) (Task, error) {
	if !validID(project) || !validID(task) || in.Version <= 0 {
		return Task{}, ErrInvalid
	}
	if p.Kind != Human && p.Kind != Mock {
		return Task{}, ErrDenied
	}
	if p.Kind == Mock && !validID(in.LeaseID) {
		return Task{}, ErrInvalid
	}
	errClass := strings.TrimSpace(in.ErrorClass)
	if errClass == "" {
		errClass = "quota_exhausted"
	}
	if errClass != "quota_exhausted" && errClass != "rate_limit" {
		return Task{}, ErrInvalid
	}
	if in.RetryAfter < 0 || in.RetryAfter > s.now().Add(24*time.Hour).Unix() {
		return Task{}, ErrInvalid
	}
	if in.AdapterID != "" && !validID(in.AdapterID) {
		return Task{}, ErrInvalid
	}
	if in.Reason != "" && !validText(in.Reason, 400) {
		return Task{}, ErrInvalid
	}
	return s.transition(ctx, p, key, project, task, "task.quota_deferred", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != Running && t.State != Claimed {
			return ErrConflict
		}
		if sessionControlHeld(*t) {
			return ErrDenied
		}
		if p.Kind == Mock {
			if err := s.checkLease(p, t, in.LeaseID); err != nil {
				return err
			}
		}
		runningExec, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND state=?)`, p.TenantID, project, task, ExecutionRunning)
		if err != nil {
			return err
		}
		if runningExec {
			return ErrBusy
		}
		// The retry exemption must be backed by a terminal quota failure for
		// this task. A caller-supplied error class alone is not evidence.
		evidenceQuery := `SELECT EXISTS(SELECT 1 FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND state=? AND error_class=?`
		evidenceArgs := []any{p.TenantID, project, task, ExecutionQuotaExhausted, errClass}
		if in.AdapterID != "" {
			evidenceQuery += ` AND adapter_id=?`
			evidenceArgs = append(evidenceArgs, in.AdapterID)
		}
		evidenceQuery += `)`
		backed, err := exists(ctx, tx, evidenceQuery, evidenceArgs...)
		if err != nil {
			return err
		}
		if !backed {
			return ErrConflict
		}
		// One quota exemption per attempt: the exemption is recorded as an
		// immutable governance event keyed by attempt_no so it cannot be
		// consumed twice by repeatedly deferring the same attempt.
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return err
		}
		deferredBefore, err := exists(ctx, tx,
			`SELECT EXISTS(SELECT 1 FROM cc_governance_event WHERE tenant_id=? AND workspace_id=? AND subject_id=? AND action='task.quota_deferred' AND detail LIKE ?)`,
			p.TenantID, workspace, task, fmt.Sprintf("attempt_no=%d %%", t.AttemptNo))
		if err != nil {
			return err
		}
		if deferredBefore {
			return ErrConflict
		}
		if err := s.governanceEvent(ctx, tx, p, workspace, task, "task.quota_deferred",
			fmt.Sprintf("attempt_no=%d class=%s retry_after=%d adapter=%s", t.AttemptNo, errClass, in.RetryAfter, in.AdapterID)); err != nil {
			return err
		}
		t.State = Ready
		t.Claimant = ""
		t.LeaseID = ""
		t.LeaseExpires = 0
		t.QuotaDeferred = true
		t.DeferredUntil = in.RetryAfter
		return nil
	})
}

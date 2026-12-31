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
	"fmt"
	"sort"
	"time"
)

// Attention bounds. The feed is bounded by item count, not by a cursor: a
// client (typically a phone) asks "what needs a human right now" and renders
// one short list. Counts always describe the whole derived set, so a badge is
// accurate even when the item list itself was truncated.
const (
	DefaultAttentionItems = 50
	MaxAttentionItems     = 200

	// AttentionAlertWindow bounds which execution outcomes still count as an
	// alert. A failure older than this is history, not something a phone should
	// buzz for, and the window keeps the scan on recent rows.
	AttentionAlertWindow = 7 * 24 * time.Hour
)

// AttentionKind groups the three things a mobile surface is allowed to do
// according to 02-Architecture.md: approvals (审批), takeover (接管) and alerts
// (告警). Status is served by the task and project endpoints, not repeated here.
type AttentionKind string

const (
	AttentionApproval AttentionKind = "approval"
	AttentionTakeover AttentionKind = "takeover"
	AttentionAlert    AttentionKind = "alert"
)

// Attention reasons. Each one names a fact the store can prove from its own
// columns; none of them is inferred from prose or from an adapter's claims.
const (
	ReasonAwaitingReview        = "awaiting_review"
	ReasonRejected              = "rejected"
	ReasonFailedRetryable       = "failed_retryable"
	ReasonCancelRequested       = "cancel_requested"
	ReasonAgentRunning          = "agent_running"
	ReasonControlHeld           = "control_held"
	ReasonLeaseExpired          = "lease_expired"
	ReasonExecutionFailed       = "execution_failed"
	ReasonExecutionTimeout      = "execution_timed_out"
	ReasonAdapterQuotaExhausted = "adapter_quota_exhausted"
	ReasonAdapterAuthRequired   = "adapter_auth_required"
	ReasonBudgetExhausted       = "budget_exhausted"
	ReasonObjectionRaised       = "objection_raised"
)

// Attention action names are the REST verbs (as exposed under
// /v1/projects/{project}/tasks/{task}/...) that a human may invoke from this
// state. The list is derived on the server so a client never re-implements the
// state machine, which is the "no independent orchestration" constraint.
const (
	ActionReview                  = "review"
	ActionRevision                = "revision"
	ActionRetry                   = "retry"
	ActionReassign                = "reassign"
	ActionAcknowledgeCancellation = "acknowledge_cancellation"
	ActionCancel                  = "cancel"
	ActionTakeControl             = "take_control"
	ActionReleaseControl          = "release_control"
	ActionRecover                 = "recover"
)

type AttentionCounts struct {
	Approval int `json:"approval"`
	Takeover int `json:"takeover"`
	Alert    int `json:"alert"`
	Total    int `json:"total"`
}

// AttentionItem is one actionable or informational entry. Actions is always
// present (possibly empty) so a renderer can decide between buttons and a plain
// "view" affordance without guessing.
type AttentionItem struct {
	ID             string        `json:"id"`
	Kind           AttentionKind `json:"kind"`
	Reason         string        `json:"reason"`
	TaskID         string        `json:"task_id"`
	Title          string        `json:"title"`
	State          State         `json:"state"`
	Version        int64         `json:"version"`
	Actions        []string      `json:"actions"`
	Claimant       string        `json:"claimant,omitempty"`
	LeaseExpires   int64         `json:"lease_expires,omitempty"`
	TaskBudget     int64         `json:"task_budget,omitempty"`
	TaskUsage      int64         `json:"task_usage,omitempty"`
	ExecutionID    string        `json:"execution_id,omitempty"`
	MessageID      string        `json:"message_id,omitempty"`
	ObjectionCount int           `json:"objection_count,omitempty"`
	UpdatedAt      int64         `json:"updated_at"`
}

// Attention is a read-only projection. SideEffects is always false and is
// serialized explicitly so a client can assert the contract.
type Attention struct {
	ProjectID       string          `json:"project_id"`
	ProtocolVersion string          `json:"protocol_version"`
	GeneratedAt     int64           `json:"generated_at"`
	Counts          AttentionCounts `json:"counts"`
	Items           []AttentionItem `json:"items"`
	Truncated       bool            `json:"truncated"`
	SideEffects     bool            `json:"side_effects"`
}

type AttentionRequest struct {
	Limit int
}

type attentionTask struct {
	task       Task
	updatedAt  int64
	execution  string
	execState  ExecutionState
	execAt     int64
	hasFailure bool
	exhausted  bool
	objections []pendingObjection
}

// Attention answers one question: which tasks need a human right now. It is a
// pure read over cc_task, cc_event and cc_execution; it writes nothing, emits
// no event, moves no budget and never calls an adapter.
func (s *Store) Attention(ctx context.Context, p Principal, project string, in AttentionRequest) (Attention, error) {
	if err := authorize(p, Human); err != nil {
		return Attention{}, err
	}
	if !validID(project) {
		return Attention{}, ErrInvalid
	}
	if in.Limit == 0 {
		in.Limit = DefaultAttentionItems
	}
	if in.Limit < 1 || in.Limit > MaxAttentionItems {
		return Attention{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Attention{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return Attention{}, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return Attention{}, err
	}
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return Attention{}, err
	}
	if err := requireProjectOpen(ctx, tx, p, project); errors.Is(err, ErrLifecycle) {
		role = RoleNone
	} else if err != nil {
		return Attention{}, err
	}
	budget, err := readBudget(ctx, tx, p.TenantID, workspace)
	if err != nil {
		return Attention{}, err
	}
	now := s.now().Unix()
	tasks, err := attentionTasks(ctx, tx, p, project, now, budget.Available)
	if err != nil {
		return Attention{}, err
	}
	var out Attention
	out.Items, out.Counts = deriveAttention(tasks, now, in.Limit, role, p.ActorID)
	out.ProjectID = project
	out.ProtocolVersion = ProtocolVersion
	out.GeneratedAt = now
	if out.Items == nil {
		out.Items = make([]AttentionItem, 0)
	}
	out.Truncated = out.Counts.Total > len(out.Items)
	out.SideEffects = false
	return out, nil
}

// attentionTasks loads every task that is not finished, its newest event time
// and its newest recent execution in one bounded pass each. Finished tasks are
// excluded because neither a stale failure nor an exhausted budget on a
// completed or cancelled task can still need a human.
func attentionTasks(ctx context.Context, tx *sql.Tx, p Principal, project string, now, available int64) ([]attentionTask, error) {
	rows, err := tx.QueryContext(ctx, `WITH latest_event AS (
	SELECT task_id,created_at,ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY sequence DESC) AS rn
	FROM cc_event WHERE tenant_id=? AND project_id=? AND task_id<>''
)
SELECT t.id,t.title,t.state,t.version,t.claimant,t.lease_expires,t.budget,t.usage,t.control_owner,
	t.artifact_version, t.idempotent, t.attempt_no, t.max_attempts, COALESCE(a.reserved_units,0), COALESCE(e.created_at,0)
FROM cc_task t
LEFT JOIN cc_task_allocation a ON a.tenant_id=t.tenant_id AND a.project_id=t.project_id AND a.task_id=t.id
LEFT JOIN latest_event e ON e.task_id=t.id AND e.rn=1
WHERE t.tenant_id=? AND t.project_id=? AND t.state NOT IN ('completed','cancelled','failed_terminal')
ORDER BY t.id`, p.TenantID, project, p.TenantID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[string]*attentionTask)
	order := make([]string, 0)
	for rows.Next() {
		var item attentionTask
		var reserved int64
		if err := rows.Scan(&item.task.ID, &item.task.Title, &item.task.State, &item.task.Version, &item.task.Claimant, &item.task.LeaseExpires, &item.task.Budget, &item.task.Usage, &item.task.ControlOwner, &item.task.ArtifactVersion, &item.task.Idempotent, &item.task.AttemptNo, &item.task.MaxAttempts, &reserved, &item.updatedAt); err != nil {
			return nil, err
		}
		item.task.ProjectID = project
		item.exhausted = item.task.budgetExhausted() || (item.task.State == Rejected &&
			item.task.Budget-item.task.Usage-reserved > available)
		byID[item.task.ID] = &item
		order = append(order, item.task.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Newest recent execution per task. A later successful run therefore clears
	// an earlier failure, which is the only truthful reading of "is it still
	// broken".
	since := now - int64(AttentionAlertWindow/time.Second)
	execRows, err := tx.QueryContext(ctx, `SELECT task_id,id,state,created_at FROM (
	SELECT task_id,id,state,created_at,ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY created_at DESC,rowid DESC) AS rn
	FROM cc_execution WHERE tenant_id=? AND project_id=? AND created_at>=?
) WHERE rn=1`, p.TenantID, project, since)
	if err != nil {
		return nil, err
	}
	defer execRows.Close()
	for execRows.Next() {
		var taskID, id string
		var state ExecutionState
		var createdAt int64
		if err := execRows.Scan(&taskID, &id, &state, &createdAt); err != nil {
			return nil, err
		}
		item, ok := byID[taskID]
		if !ok {
			continue
		}
		item.execution, item.execState, item.execAt = id, state, createdAt
		item.hasFailure = state == ExecutionFailed || state == ExecutionTimedOut || state == ExecutionQuotaExhausted || state == ExecutionAuthRequired
	}
	if err := execRows.Err(); err != nil {
		return nil, err
	}
	pending, err := attentionObjectionIDs(ctx, tx, p, project)
	if err != nil {
		return nil, err
	}
	for id, items := range pending {
		if item, ok := byID[id]; ok {
			item.objections = items
		}
	}
	out := make([]attentionTask, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// attentionActions is the single place that knows which human verbs a state
// permits. It mirrors the guards on the corresponding store methods; the store
// re-checks them on every call, so this list is a convenience, not a grant.
func attentionActions(row attentionTask, now int64, role WorkspaceRole, actor string) []string {
	t := row.task
	if t.State == AwaitingReview && roleAllows(role, reviewPermission) {
		return []string{ActionReview}
	}
	if !roleAllows(role, writePermission) {
		return []string{}
	}
	switch t.State {
	case Rejected:
		if !row.exhausted && t.ArtifactVersion > 0 && t.ArtifactVersion < MaxArtifactVersions {
			return []string{ActionRevision, ActionCancel}
		}
		return []string{ActionCancel}
	case FailedRetryable:
		if !row.exhausted && t.Idempotent && t.AttemptNo < t.MaxAttempts {
			return []string{ActionRetry, ActionReassign, ActionCancel}
		}
		return []string{ActionCancel}
	case CancelRequested:
		return []string{ActionCancel}
	case Handoff:
		if t.ControlOwner == actor {
			return []string{ActionReleaseControl}
		}
	case Running:
		if t.LeaseExpires > 0 && t.LeaseExpires <= now {
			return []string{ActionRecover}
		}
		return []string{ActionTakeControl}
	}
	return []string{}
}

func attentionPriority(kind AttentionKind) int {
	switch kind {
	case AttentionApproval:
		return 0
	case AttentionTakeover:
		return 1
	}
	return 2
}

// deriveAttention turns loaded rows into a stable, ordered feed. Ordering is
// severity first, then the task's newest event, then identifiers, so two polls
// that see the same state return the same order.
func deriveAttention(tasks []attentionTask, now int64, limit int, role WorkspaceRole, actor string) ([]AttentionItem, AttentionCounts) {
	items := make([]AttentionItem, 0, len(tasks))
	for _, row := range tasks {
		base := AttentionItem{
			TaskID:       row.task.ID,
			Title:        row.task.Title,
			State:        row.task.State,
			Version:      row.task.Version,
			Claimant:     row.task.Claimant,
			LeaseExpires: row.task.LeaseExpires,
			TaskBudget:   row.task.Budget,
			TaskUsage:    row.task.Usage,
			UpdatedAt:    row.updatedAt,
			Actions:      attentionActions(row, now, role, actor),
		}
		switch row.task.State {
		case AwaitingReview, Rejected, FailedRetryable, CancelRequested:
			base.Kind, base.Reason = AttentionApproval, string(row.task.State)
			base.ID = fmt.Sprintf("%s:%s", AttentionApproval, row.task.ID)
			items = append(items, base)
		case Running, Handoff:
			base.Kind = AttentionTakeover
			if row.task.State == Handoff {
				base.Reason = ReasonControlHeld
			} else if row.task.LeaseExpires > 0 && row.task.LeaseExpires <= now {
				base.Reason = ReasonLeaseExpired
			} else {
				base.Reason = ReasonAgentRunning
			}
			base.ID = fmt.Sprintf("%s:%s", AttentionTakeover, row.task.ID)
			items = append(items, base)
		}
		if row.hasFailure {
			alert := base
			alert.Kind = AttentionAlert
			alert.Actions = []string{}
			alert.ExecutionID = row.execution
			alert.UpdatedAt = row.execAt
			if row.execState == ExecutionTimedOut {
				alert.Reason = ReasonExecutionTimeout
			} else if row.execState == ExecutionQuotaExhausted {
				alert.Reason = ReasonAdapterQuotaExhausted
			} else if row.execState == ExecutionAuthRequired {
				alert.Reason = ReasonAdapterAuthRequired
			} else {
				alert.Reason = ReasonExecutionFailed
			}
			alert.ID = fmt.Sprintf("%s:%s:%s:%s", AttentionAlert, row.task.ID, row.execution, row.execState)
			items = append(items, alert)
		}
		if row.exhausted {
			alert := base
			alert.Kind = AttentionAlert
			alert.Reason = ReasonBudgetExhausted
			alert.Actions = []string{}
			alert.ID = fmt.Sprintf("%s:%s:%s", AttentionAlert, row.task.ID, ReasonBudgetExhausted)
			items = append(items, alert)
		}
		if len(row.objections) > 0 {
			latest := row.objections[len(row.objections)-1]
			alert := base
			alert.Kind = AttentionAlert
			alert.Reason = ReasonObjectionRaised
			alert.Actions = []string{}
			alert.MessageID = latest.MessageID
			alert.ObjectionCount = len(row.objections)
			alert.UpdatedAt = latest.CreatedAt
			alert.ID = fmt.Sprintf("%s:%s:%s", AttentionAlert, row.task.ID, ReasonObjectionRaised)
			items = append(items, alert)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if pa, pb := attentionPriority(a.Kind), attentionPriority(b.Kind); pa != pb {
			return pa < pb
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.TaskID != b.TaskID {
			return a.TaskID < b.TaskID
		}
		return a.ID < b.ID
	})
	counts := AttentionCounts{Total: len(items)}
	for _, item := range items {
		switch item.Kind {
		case AttentionApproval:
			counts.Approval++
		case AttentionTakeover:
			counts.Takeover++
		default:
			counts.Alert++
		}
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, counts
}

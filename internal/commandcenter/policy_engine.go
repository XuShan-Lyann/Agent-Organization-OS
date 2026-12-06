// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const (
	PolicyActionAll             = "*"
	PolicyActionTaskCreate      = "task.create"
	PolicyActionAdapterRegister = "adapter.register"
	PolicyActionExecutionStart  = "execution.start"
	PolicyActionWebhookDeliver  = "webhook.deliver"
	PolicyActionArtifactPublish = "artifact.publish"

	PolicyEffectAllow = "allow"
	PolicyEffectDeny  = "deny"
)

// NewTenantPolicy declares a tenant- or workspace-scoped governance rule
// persisted in cc_tenant_policy. Policies can only restrict beyond RBAC.
type NewTenantPolicy struct {
	ID                  string        `json:"id"`
	WorkspaceID         string        `json:"workspace_id,omitempty"`
	Action              string        `json:"action"`
	Effect              string        `json:"effect"`
	MaxBudgetCents      int64         `json:"max_budget_cents,omitempty"`
	MaxRatePerMinute    int           `json:"max_rate_per_minute,omitempty"`
	AllowedAdapterKinds []AdapterKind `json:"allowed_adapter_kinds,omitempty"`
	Priority            int           `json:"priority,omitempty"`
	Active              *bool         `json:"active,omitempty"`
	Version             int64         `json:"version,omitempty"`
}

type TenantPolicy struct {
	TenantID            string        `json:"tenant_id"`
	ID                  string        `json:"id"`
	WorkspaceID         string        `json:"workspace_id,omitempty"`
	Action              string        `json:"action"`
	Effect              string        `json:"effect"`
	MaxBudgetCents      int64         `json:"max_budget_cents,omitempty"`
	MaxRatePerMinute    int           `json:"max_rate_per_minute,omitempty"`
	AllowedAdapterKinds []AdapterKind `json:"allowed_adapter_kinds,omitempty"`
	Priority            int           `json:"priority"`
	Active              bool          `json:"active"`
	Version             int64         `json:"version"`
	UpdatedBy           string        `json:"updated_by,omitempty"`
	UpdatedAt           int64         `json:"updated_at"`
}

type PolicyEvalContext struct {
	BudgetCents int64
	AdapterKind AdapterKind
	SkipRate    bool
}

// ConsumeSharedRateQuota atomically consumes one slot in the current time
// window from cc_shared_rate_quota so multiple replicas share one quota.
func (s *Store) ConsumeSharedRateQuota(ctx context.Context, tenantID, scopeKey string, limit int, windowSeconds int64) (allowed bool, remaining int, retryAfter int64, err error) {
	return s.consumeSharedRateQuotaAt(ctx, tenantID, scopeKey, limit, windowSeconds, s.now().Unix())
}

func (s *Store) consumeSharedRateQuotaAt(ctx context.Context, tenantID, scopeKey string, limit int, windowSeconds, now int64) (bool, int, int64, error) {
	tenantID = strings.TrimSpace(tenantID)
	scopeKey = strings.TrimSpace(scopeKey)
	if tenantID == "" || scopeKey == "" || limit < 1 || windowSeconds < 1 {
		return false, 0, 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, 0, err
	}
	defer tx.Rollback()
	allowed, remaining, retryAfter, err := consumeSharedRateQuotaTx(ctx, tx, tenantID, scopeKey, limit, windowSeconds, now)
	if err != nil {
		return false, 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return false, 0, 0, err
	}
	return allowed, remaining, retryAfter, nil
}

func consumeSharedRateQuotaTx(ctx context.Context, tx *sql.Tx, tenantID, scopeKey string, limit int, windowSeconds, now int64) (bool, int, int64, error) {
	windowStart := (now / windowSeconds) * windowSeconds
	var used int
	err := tx.QueryRowContext(
		ctx,
		`SELECT used_count FROM cc_shared_rate_quota WHERE tenant_id=? AND scope_key=? AND window_start=?`,
		tenantID, scopeKey, windowStart,
	).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO cc_shared_rate_quota(tenant_id,scope_key,window_start,used_count) VALUES(?,?,?,1)`,
			tenantID, scopeKey, windowStart,
		); err != nil {
			return false, 0, 0, err
		}
		return true, limit - 1, 0, nil
	}
	if err != nil {
		return false, 0, 0, err
	}
	if used >= limit {
		retryAfter := (windowStart + windowSeconds) - now
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, 0, retryAfter, nil
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE cc_shared_rate_quota SET used_count = used_count + 1 WHERE tenant_id=? AND scope_key=? AND window_start=?`,
		tenantID, scopeKey, windowStart,
	); err != nil {
		return false, 0, 0, err
	}
	return true, limit - (used + 1), 0, nil
}

func normalizeTenantPolicyInput(in NewTenantPolicy) (NewTenantPolicy, string, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.Action = strings.TrimSpace(in.Action)
	in.Effect = strings.TrimSpace(in.Effect)
	if !validID(in.ID) {
		return NewTenantPolicy{}, "", ErrInvalid
	}
	if in.WorkspaceID != "" && !validID(in.WorkspaceID) {
		return NewTenantPolicy{}, "", ErrInvalid
	}
	switch in.Action {
	case PolicyActionAll, PolicyActionTaskCreate, PolicyActionAdapterRegister, PolicyActionExecutionStart, PolicyActionWebhookDeliver, PolicyActionArtifactPublish:
	default:
		return NewTenantPolicy{}, "", ErrInvalid
	}
	switch in.Effect {
	case PolicyEffectAllow, PolicyEffectDeny:
	default:
		return NewTenantPolicy{}, "", ErrInvalid
	}
	if in.MaxBudgetCents < 0 || in.MaxRatePerMinute < 0 {
		return NewTenantPolicy{}, "", ErrInvalid
	}
	if in.Priority == 0 {
		in.Priority = 100
	}
	if in.Priority < 1 || in.Priority > 1000 {
		return NewTenantPolicy{}, "", ErrInvalid
	}
	seen := make(map[AdapterKind]bool, len(in.AllowedAdapterKinds))
	kinds := make([]AdapterKind, 0, len(in.AllowedAdapterKinds))
	for _, k := range in.AllowedAdapterKinds {
		switch k {
		case AdapterLocal, AdapterSSH, AdapterRemote:
		default:
			return NewTenantPolicy{}, "", ErrInvalid
		}
		if !seen[k] {
			seen[k] = true
			kinds = append(kinds, k)
		}
	}
	in.AllowedAdapterKinds = kinds
	rawKinds, err := json.Marshal(kinds)
	if err != nil {
		return NewTenantPolicy{}, "", err
	}
	if in.Active == nil {
		active := true
		in.Active = &active
	}
	return in, string(rawKinds), nil
}

func authorizeTenantPolicyWriteTx(ctx context.Context, tx *sql.Tx, p Principal, workspaceID string) error {
	if workspaceID != "" {
		if err := requireWorkspaceActive(ctx, tx, p, workspaceID); err != nil {
			return err
		}
		var isOrgOwner bool
		if err := tx.QueryRowContext(ctx, `SELECT owner_id=? FROM cc_organization WHERE id=?`, p.ActorID, p.TenantID).Scan(&isOrgOwner); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if isOrgOwner {
			return nil
		}
		var role WorkspaceRole
		err := tx.QueryRowContext(ctx, `SELECT role FROM cc_workspace_member WHERE tenant_id=? AND workspace_id=? AND actor_id=?`, p.TenantID, workspaceID, p.ActorID).Scan(&role)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDenied
		}
		if err != nil {
			return err
		}
		if role != RoleOwner {
			return ErrDenied
		}
		return nil
	}
	var orgID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM cc_organization WHERE id=? AND owner_id=?`, p.TenantID, p.ActorID).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	return err
}

func upsertTenantPolicyTx(ctx context.Context, tx *sql.Tx, now int64, p Principal, normalized NewTenantPolicy, rawKinds string) (TenantPolicy, error) {
	activeInt := 0
	if *normalized.Active {
		activeInt = 1
	}
	var curWorkspace string
	var curVersion int64
	err := tx.QueryRowContext(ctx, `SELECT workspace_id,version FROM cc_tenant_policy WHERE tenant_id=? AND id=?`, p.TenantID, normalized.ID).Scan(&curWorkspace, &curVersion)
	if errors.Is(err, sql.ErrNoRows) {
		if normalized.Version != 0 && normalized.Version != 1 {
			return TenantPolicy{}, ErrConflict
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO cc_tenant_policy(tenant_id,id,workspace_id,action,effect,max_budget_cents,max_rate_per_minute,allowed_adapter_kinds,priority,active,version,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,1,?,?)`,
			p.TenantID, normalized.ID, normalized.WorkspaceID, normalized.Action, normalized.Effect,
			normalized.MaxBudgetCents, normalized.MaxRatePerMinute, rawKinds, normalized.Priority, activeInt, p.ActorID, now,
		); err != nil {
			return TenantPolicy{}, err
		}
		return TenantPolicy{
			TenantID:            p.TenantID,
			ID:                  normalized.ID,
			WorkspaceID:         normalized.WorkspaceID,
			Action:              normalized.Action,
			Effect:              normalized.Effect,
			MaxBudgetCents:      normalized.MaxBudgetCents,
			MaxRatePerMinute:    normalized.MaxRatePerMinute,
			AllowedAdapterKinds: normalized.AllowedAdapterKinds,
			Priority:            normalized.Priority,
			Active:              *normalized.Active,
			Version:             1,
			UpdatedBy:           p.ActorID,
			UpdatedAt:           now,
		}, nil
	}
	if err != nil {
		return TenantPolicy{}, err
	}
	// Writes are authorized for the requested workspace. Preserve the scope
	// of an existing policy so that authorization cannot change another scope.
	if normalized.WorkspaceID != curWorkspace || normalized.Version != curVersion {
		return TenantPolicy{}, ErrConflict
	}
	nextVersion := curVersion + 1
	updated, err := tx.ExecContext(
		ctx,
		`UPDATE cc_tenant_policy SET action=?,effect=?,max_budget_cents=?,max_rate_per_minute=?,allowed_adapter_kinds=?,priority=?,active=?,version=?,updated_by=?,updated_at=? WHERE tenant_id=? AND id=? AND workspace_id=? AND version=?`,
		normalized.Action, normalized.Effect,
		normalized.MaxBudgetCents, normalized.MaxRatePerMinute, rawKinds, normalized.Priority, activeInt, nextVersion, p.ActorID, now,
		p.TenantID, normalized.ID, curWorkspace, curVersion,
	)
	if err != nil {
		return TenantPolicy{}, err
	}
	if count, err := updated.RowsAffected(); err != nil {
		return TenantPolicy{}, err
	} else if count != 1 {
		return TenantPolicy{}, ErrConflict
	}
	return TenantPolicy{
		TenantID:            p.TenantID,
		ID:                  normalized.ID,
		WorkspaceID:         normalized.WorkspaceID,
		Action:              normalized.Action,
		Effect:              normalized.Effect,
		MaxBudgetCents:      normalized.MaxBudgetCents,
		MaxRatePerMinute:    normalized.MaxRatePerMinute,
		AllowedAdapterKinds: normalized.AllowedAdapterKinds,
		Priority:            normalized.Priority,
		Active:              *normalized.Active,
		Version:             nextVersion,
		UpdatedBy:           p.ActorID,
		UpdatedAt:           now,
	}, nil
}

func (s *Store) UpsertTenantPolicy(ctx context.Context, p Principal, key string, in NewTenantPolicy) (TenantPolicy, error) {
	if err := authorize(p, Human); err != nil {
		return TenantPolicy{}, err
	}
	normalized, rawKinds, err := normalizeTenantPolicyInput(in)
	if err != nil {
		return TenantPolicy{}, err
	}
	return mutate(ctx, s, p, key, "tenant.policy.upsert", normalized, func(tx *sql.Tx) error {
		return authorizeTenantPolicyWriteTx(ctx, tx, p, normalized.WorkspaceID)
	}, func(tx *sql.Tx) (TenantPolicy, error) {
		return upsertTenantPolicyTx(ctx, tx, s.now().Unix(), p, normalized, rawKinds)
	})
}

func (s *Store) ListTenantPolicies(ctx context.Context, p Principal, workspaceID string) ([]TenantPolicy, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	workspaceID = strings.TrimSpace(workspaceID)
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if workspaceID != "" {
		if err := requireWorkspace(ctx, tx, p, workspaceID, readPermission); err != nil {
			return nil, err
		}
	} else {
		var orgID string
		err := tx.QueryRowContext(ctx, `SELECT organization_id FROM cc_org_member WHERE tenant_id=? AND actor_id=? LIMIT 1`, p.TenantID, p.ActorID).Scan(&orgID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDenied
		}
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id,workspace_id,action,effect,max_budget_cents,max_rate_per_minute,allowed_adapter_kinds,priority,active,version,updated_by,updated_at
		 FROM cc_tenant_policy
		 WHERE tenant_id=? AND (?='' OR workspace_id='' OR workspace_id=?)
		 ORDER BY priority ASC, id ASC`,
		p.TenantID, workspaceID, workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TenantPolicy, 0)
	for rows.Next() {
		var item TenantPolicy
		var rawKinds string
		var activeInt int
		item.TenantID = p.TenantID
		if err := rows.Scan(&item.ID, &item.WorkspaceID, &item.Action, &item.Effect, &item.MaxBudgetCents, &item.MaxRatePerMinute, &rawKinds, &item.Priority, &activeInt, &item.Version, &item.UpdatedBy, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Active = activeInt == 1
		if rawKinds != "" {
			if err := json.Unmarshal([]byte(rawKinds), &item.AllowedAdapterKinds); err != nil {
				return nil, err
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func evaluateTenantPolicyTx(ctx context.Context, tx *sql.Tx, now int64, tenantID, workspaceID, action string, eval PolicyEvalContext) error {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id,effect,max_budget_cents,max_rate_per_minute,allowed_adapter_kinds
		 FROM cc_tenant_policy
		 WHERE tenant_id=? AND active=1 AND (workspace_id='' OR workspace_id=?) AND (action='*' OR action=?)
		 ORDER BY priority ASC, id ASC`,
		tenantID, workspaceID, action,
	)
	if err != nil {
		return err
	}
	type rule struct {
		id        string
		effect    string
		maxBudget int64
		maxRate   int
		kindsRaw  string
	}
	var rules []rule
	for rows.Next() {
		var r rule
		if err := rows.Scan(&r.id, &r.effect, &r.maxBudget, &r.maxRate, &r.kindsRaw); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range rules {
		if r.effect == PolicyEffectDeny {
			return ErrDenied
		}
		if r.maxBudget > 0 && eval.BudgetCents > r.maxBudget {
			return ErrDenied
		}
		if r.kindsRaw != "" && r.kindsRaw != "[]" && eval.AdapterKind != "" {
			var allowed []AdapterKind
			if err := json.Unmarshal([]byte(r.kindsRaw), &allowed); err != nil {
				return err
			}
			if len(allowed) > 0 {
				matched := false
				for _, k := range allowed {
					if k == eval.AdapterKind {
						matched = true
						break
					}
				}
				if !matched {
					return ErrDenied
				}
			}
		}
		if r.maxRate > 0 && !eval.SkipRate {
			scopeKey := "policy:" + r.id + ":" + workspaceID + ":" + action
			ok, _, _, err := consumeSharedRateQuotaTx(ctx, tx, tenantID, scopeKey, r.maxRate, 60, now)
			if err != nil {
				return err
			}
			if !ok {
				return ErrDenied
			}
		}
	}
	return nil
}

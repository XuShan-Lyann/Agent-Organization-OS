// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrossReplicaSharedRateQuota(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "shared.db")
	now := time.Unix(1_700_000_000, 0)
	s1, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open replica 1: %v", err)
	}
	defer s1.Close()
	s1.now = func() time.Time { return now }

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open replica 2: %v", err)
	}
	defer s2.Close()
	s2.now = func() time.Time { return now }

	// Two independent replicas share the exact same 60 req/min token quota via cc_shared_rate_quota.
	for i := 0; i < 35; i++ {
		allowed, _, _, err := s1.ConsumeSharedRateQuota(ctx, "org-a", "mcp:tok-shared", MCPRateLimit, 60)
		if err != nil || !allowed {
			t.Fatalf("replica 1 call %d allowed=%v err=%v", i, allowed, err)
		}
	}
	for i := 0; i < 25; i++ {
		allowed, _, _, err := s2.ConsumeSharedRateQuota(ctx, "org-a", "mcp:tok-shared", MCPRateLimit, 60)
		if err != nil || !allowed {
			t.Fatalf("replica 2 call %d allowed=%v err=%v", i, allowed, err)
		}
	}
	allowed, remaining, retryAfter, err := s2.ConsumeSharedRateQuota(ctx, "org-a", "mcp:tok-shared", MCPRateLimit, 60)
	if err != nil {
		t.Fatalf("replica 2 61st call err=%v", err)
	}
	if allowed || remaining != 0 || retryAfter < 1 {
		t.Fatalf("expected 61st call rejected across replicas, got allowed=%v remaining=%d retryAfter=%d", allowed, remaining, retryAfter)
	}

	// Verify MCPHandler uses shared DB quota across two handler instances.
	if _, err := s1.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatalf("create org: %v", err)
	}
	created, err := s1.CreateAccessToken(ctx, operator, "tok-shared-mcp", DefaultWorkspace, NewAccessToken{Name: "shared", Scopes: []AccessTokenScope{"read"}, ExpiresInDays: 7})
	if err != nil {
		t.Fatalf("CreateAccessToken: %v", err)
	}
	h1 := NewMCPHandler(s1)
	h2 := NewMCPHandler(s2)
	for i := 0; i < 60; i++ {
		target := h1
		if i%2 == 1 {
			target = h2
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+created.Secret)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		target.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("mcp request %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":61,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+created.Secret)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 61st cross-replica MCP request, got %d", rec.Code)
	}
}

func TestTenantPolicyEngineEnforcesBudgetAdapterKindAndRate(t *testing.T) {
	s := setup(t)
	reviewer := Principal{TenantID: "org-a", ActorID: "reviewer", Kind: Human}
	if _, err := s.SetWorkspaceRole(ctx, operator, "add-rev", DefaultWorkspace, reviewer.ActorID, RoleReviewer); err != nil {
		t.Fatalf("add reviewer: %v", err)
	}

	// Non-owner cannot upsert workspace/tenant policy.
	_, err := s.UpsertTenantPolicy(ctx, reviewer, "pol-denied", NewTenantPolicy{
		ID:             "pol-1",
		WorkspaceID:    DefaultWorkspace,
		Action:         PolicyActionTaskCreate,
		Effect:         PolicyEffectAllow,
		MaxBudgetCents: 100,
	})
	requireError(t, err, ErrDenied)

	// Owner creates a task-budget ceiling policy.
	pol, err := s.UpsertTenantPolicy(ctx, operator, "pol-budget", NewTenantPolicy{
		ID:             "pol-budget",
		WorkspaceID:    DefaultWorkspace,
		Action:         PolicyActionTaskCreate,
		Effect:         PolicyEffectAllow,
		MaxBudgetCents: 500,
	})
	if err != nil || pol.Version != 1 {
		t.Fatalf("UpsertTenantPolicy err=%v pol=%+v", err, pol)
	}

	// Task within policy budget succeeds; task over policy budget is denied.
	_, err = s.CreateTask(ctx, operator, "t-ok", "demo", NewTask{
		ID: "t-pol-ok", Title: "OK", Objective: "obj", Acceptance: "acc", Budget: 500,
	})
	if err != nil {
		t.Fatalf("CreateTask within policy budget err=%v", err)
	}
	_, err = s.CreateTask(ctx, operator, "t-over", "demo", NewTask{
		ID: "t-pol-over", Title: "Over", Objective: "obj", Acceptance: "acc", Budget: 600,
	})
	requireError(t, err, ErrDenied)

	// Adapter kind policy restricts adapter.register to local only.
	_, err = s.UpsertTenantPolicy(ctx, operator, "pol-adapter", NewTenantPolicy{
		ID:                  "pol-adapter",
		WorkspaceID:         DefaultWorkspace,
		Action:              PolicyActionAdapterRegister,
		Effect:              PolicyEffectAllow,
		AllowedAdapterKinds: []AdapterKind{AdapterLocal},
	})
	if err != nil {
		t.Fatalf("UpsertTenantPolicy adapter err=%v", err)
	}
	_, err = s.RegisterAdapter(ctx, operator, "adp-ssh-blocked", DefaultWorkspace, NewAdapter{
		ID: "adp-ssh-pol", Kind: AdapterSSH, Version: "1", CredentialRef: "ssh-key-1",
		Capabilities: AdapterCapabilities{FileSystem: "workspace", Network: true, MaxConcurrency: 1},
		SSH: &SSHAdapterConfig{
			Host: "10.0.0.2", Port: 22, User: "runner",
			HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RemoteDir:     "/srv/agent", Programs: []string{"/srv/agent/helper"},
		},
	})
	requireError(t, err, ErrDenied)

	// Optimistic version conflict on policy update.
	_, err = s.UpsertTenantPolicy(ctx, operator, "pol-stale", NewTenantPolicy{
		ID:             "pol-budget",
		WorkspaceID:    DefaultWorkspace,
		Action:         PolicyActionTaskCreate,
		Effect:         PolicyEffectAllow,
		MaxBudgetCents: 700,
		Version:        99,
	})
	requireError(t, err, ErrConflict)

	list, err := s.ListTenantPolicies(ctx, operator, DefaultWorkspace)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListTenantPolicies err=%v len=%d", err, len(list))
	}
}

func TestSchemaMigrationFromVersion31(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v31.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql open: %v", err)
	}
	if _, err := raw.Exec(`DROP TABLE IF EXISTS cc_shared_rate_quota; DROP TABLE IF EXISTS cc_tenant_policy; PRAGMA user_version = 31;`); err != nil {
		t.Fatalf("downgrade to v31: %v", err)
	}
	raw.Close()

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen migrate v31->v32: %v", err)
	}
	defer reopened.Close()

	allowed, _, _, err := reopened.ConsumeSharedRateQuota(ctx, "org-a", "k1", 5, 60)
	if err != nil || !allowed {
		t.Fatalf("ConsumeSharedRateQuota after v31->v32 migration err=%v allowed=%v", err, allowed)
	}
}

func TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay(t *testing.T) {
	s := setup(t)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }

	hook, err := s.CreateWebhook(ctx, operator, "wh-pol-create", "demo", NewWebhook{
		ID:             "wh-pol",
		Name:           "Policy guarded webhook",
		AuthMode:       WebhookAuthBearer,
		AllowedActions: []WebhookAction{WebhookActionMessageSend},
	})
	if err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	handler := NewWebhookHandler(s)

	post := func(deliveryID, bodyText string) *httptest.ResponseRecorder {
		payload := `{"protocol":"harness-collab","version":"1.0","message_id":"msg-` + deliveryID + `","message_type":"message.send","idempotency_key":"` + deliveryID + `","payload":{"text":"` + bodyText + `"}}`
		req := httptest.NewRequest(http.MethodPost, WebhookPrefix+"/"+hook.Webhook.ID, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+hook.Secret)
		req.Header.Set("X-Command-Center-Delivery", deliveryID)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-wh-rate", NewTenantPolicy{
		ID:               "pol-wh-rate",
		WorkspaceID:      DefaultWorkspace,
		Action:           PolicyActionWebhookDeliver,
		Effect:           PolicyEffectAllow,
		MaxRatePerMinute: 1,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy rate: %v", err)
	}

	// First delivery succeeds.
	if rec := post("wh-del-1", "first delivery"); rec.Code != http.StatusOK {
		t.Fatalf("first delivery status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Exact idempotent replay succeeds without burning policy rate quota.
	if rec := post("wh-del-1", "first delivery"); rec.Code != http.StatusOK {
		t.Fatalf("idempotent replay status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Second distinct delivery in the same minute window is denied by policy.
	if rec := post("wh-del-2", "second delivery"); rec.Code != http.StatusForbidden {
		t.Fatalf("rate-limited delivery expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Next window admits a fresh delivery.
	now = now.Add(61 * time.Second)
	if rec := post("wh-del-3", "third delivery"); rec.Code != http.StatusOK {
		t.Fatalf("next-window delivery status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Deny policy immediately blocks new deliveries while keeping prior idempotent replays working.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-wh-deny", NewTenantPolicy{
		ID:          "pol-wh-rate",
		WorkspaceID: DefaultWorkspace,
		Action:      PolicyActionWebhookDeliver,
		Effect:      PolicyEffectDeny,
		Version:     1,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy deny: %v", err)
	}
	if rec := post("wh-del-4", "fourth delivery"); rec.Code != http.StatusForbidden {
		t.Fatalf("denied delivery expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := post("wh-del-1", "first delivery"); rec.Code != http.StatusOK {
		t.Fatalf("replay under deny policy status=%d body=%s", rec.Code, rec.Body.String())
	}

	msgs, err := s.Messages(ctx, operator, "demo", 0, 10, "")
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected exactly 2 committed messages, got %d", len(msgs))
	}
}

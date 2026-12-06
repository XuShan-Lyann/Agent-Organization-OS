// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestTenantPolicyArtifactPublishDenyBudgetAndRateLimit(t *testing.T) {
	s := setup(t)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }

	body1 := []byte("artifact payload one")
	sum1 := sha256.Sum256(body1)
	hash1 := hex.EncodeToString(sum1[:])
	body2 := []byte("artifact payload two")
	sum2 := sha256.Sum256(body2)
	hash2 := hex.EncodeToString(sum2[:])
	body3 := []byte("artifact payload three")
	sum3 := sha256.Sum256(body3)
	hash3 := hex.EncodeToString(sum3[:])

	pol, err := s.UpsertTenantPolicy(ctx, operator, "pol-art-rate", NewTenantPolicy{
		ID:               "pol-art-rate",
		WorkspaceID:      DefaultWorkspace,
		Action:           PolicyActionArtifactPublish,
		Effect:           PolicyEffectAllow,
		MaxBudgetCents:   10,
		MaxRatePerMinute: 1,
	})
	if err != nil || pol.Action != PolicyActionArtifactPublish {
		t.Fatalf("UpsertTenantPolicy(artifact.publish) err=%v pol=%+v", err, pol)
	}

	t1 := mustTask(t)(s.CreateTask(ctx, operator, "c-art-1", "demo", NewTask{
		ID: "t-art-1", Title: "T1", Objective: "obj", Acceptance: "acc", Budget: 10,
	}))
	r1 := start(t, s, t1)
	sub1, err := s.SubmitResult(ctx, mock, "sub-art-1", "demo", t1.ID, Result{
		LeaseCommand: LeaseCommand{Version: r1.Version, LeaseID: r1.LeaseID},
		ArtifactHash: hash1,
		Evidence:     "ready for review",
		Usage:        2,
	})
	if err != nil {
		t.Fatalf("first SubmitResult err=%v", err)
	}
	// Idempotent replay of SubmitResult must not burn artifact.publish rate quota.
	if _, err := s.SubmitResult(ctx, mock, "sub-art-1", "demo", t1.ID, Result{
		LeaseCommand: LeaseCommand{Version: r1.Version, LeaseID: r1.LeaseID},
		ArtifactHash: hash1,
		Evidence:     "ready for review",
		Usage:        2,
	}); err != nil {
		t.Fatalf("idempotent replay SubmitResult err=%v", err)
	}
	// Matching AttachArtifactContent in the same publish window uses SkipRate so it succeeds.
	if _, err := s.AttachArtifactContent(ctx, mock, "att-art-1", "demo", t1.ID, sub1.ArtifactVersion, ArtifactContentUpload{
		Hash: hash1, Content: body1,
	}); err != nil {
		t.Fatalf("AttachArtifactContent err=%v", err)
	}

	// Second distinct artifact publish in the same minute window is denied by MaxRatePerMinute=1.
	t2 := mustTask(t)(s.CreateTask(ctx, operator, "c-art-2", "demo", NewTask{
		ID: "t-art-2", Title: "T2", Objective: "obj", Acceptance: "acc", Budget: 10,
	}))
	c2 := mustTask(t)(s.Claim(ctx, mock, "claim-art-2", "demo", t2.ID, Claim{Version: t2.Version, LeaseSeconds: 300}))
	r2 := mustTask(t)(s.Start(ctx, mock, "start-art-2", "demo", t2.ID, LeaseCommand{Version: c2.Version, LeaseID: c2.LeaseID}))
	_, err = s.SubmitResult(ctx, mock, "sub-art-2", "demo", t2.ID, Result{
		LeaseCommand: LeaseCommand{Version: r2.Version, LeaseID: r2.LeaseID},
		ArtifactHash: hash2,
		Evidence:     "blocked by rate limit",
		Usage:        1,
	})
	requireError(t, err, ErrDenied)

	// Next minute window admits t2, while high-budget t3 exceeds MaxBudgetCents=10.
	now = now.Add(61 * time.Second)
	sub2, err := s.SubmitResult(ctx, mock, "sub-art-2b", "demo", t2.ID, Result{
		LeaseCommand: LeaseCommand{Version: r2.Version, LeaseID: r2.LeaseID},
		ArtifactHash: hash2,
		Evidence:     "allowed in next window",
		Usage:        1,
	})
	if err != nil {
		t.Fatalf("SubmitResult in next window err=%v", err)
	}

	now = now.Add(61 * time.Second)
	t3 := mustTask(t)(s.CreateTask(ctx, operator, "c-art-3", "demo", NewTask{
		ID: "t-art-3", Title: "T3", Objective: "obj", Acceptance: "acc", Budget: 25,
	}))
	r3 := start(t, s, t3)
	_, err = s.SubmitResult(ctx, mock, "sub-art-3", "demo", t3.ID, Result{
		LeaseCommand: LeaseCommand{Version: r3.Version, LeaseID: r3.LeaseID},
		ArtifactHash: hash3,
		Evidence:     "exceeds policy budget",
		Usage:        1,
	})
	requireError(t, err, ErrDenied)

	// Explicit deny policy blocks AttachArtifactContent even for an already-submitted artifact.
	if _, err := s.UpsertTenantPolicy(ctx, operator, "pol-art-deny", NewTenantPolicy{
		ID:          "pol-art-rate",
		WorkspaceID: DefaultWorkspace,
		Action:      PolicyActionArtifactPublish,
		Effect:      PolicyEffectDeny,
		Version:     pol.Version,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy deny err=%v", err)
	}
	_, err = s.AttachArtifactContent(ctx, mock, "att-art-2", "demo", t2.ID, sub2.ArtifactVersion, ArtifactContentUpload{
		Hash: hash2, Content: body2,
	})
	requireError(t, err, ErrDenied)
}

func TestAutoRecoverySchedulerCooldownRetryableHandoffAndLifecycleSafety(t *testing.T) {
	s := setup(t)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }

	// 1. Quota-deferred task whose cooldown has not elapsed must stay untouched;
	// once deferred_until <= now, ReconcileAutoRecoveryOnce clears deferred_until
	// while keeping quota_deferred=true for the single-use claim exemption.
	root := t.TempDir()
	runtimeHome := filepath.Join(t.TempDir(), "runtime-home")
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	quotaFixture := filepath.Join(root, "quota.json")
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), quotaFixture)
	adapter, program := registerAndProbeLocalCLI(t, s, "cli-auto-rec", root, runtimeHome, "sub-auto", 2, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})
	tQuota := create(t, s, "q-auto")
	qRun := start(t, s, tQuota)
	execRes, err := s.Execute(ctx, mock, "exec-q-auto", "demo", tQuota.ID, ExecutionRequest{
		Version:   qRun.Version,
		LeaseID:   qRun.LeaseID,
		AdapterID: adapter.ID,
		Argv:      []string{program, "emit-file", quotaFixture},
	})
	if err != nil || execRes.ErrorClass != "rate_limit" || execRes.RetryAfter <= now.Unix() {
		t.Fatalf("Execute quota err=%v res=%+v", err, execRes)
	}
	retryAt := execRes.RetryAfter
	deferred, err := s.DeferTaskOnQuota(ctx, mock, "def-q-auto", "demo", tQuota.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: qRun.Version, LeaseID: qRun.LeaseID},
		AdapterID:    adapter.ID,
		ErrorClass:   execRes.ErrorClass,
		RetryAfter:   retryAt,
	})
	if err != nil {
		t.Fatalf("DeferTaskOnQuota: %v", err)
	}

	// 2. Idempotent failed_retryable task recovers to ready via platform:state-machine
	// without changing trace_id, reserved budget, or starting executions.
	tRetry := mustTask(t)(s.CreateTask(ctx, operator, "c-retry-auto", "demo", NewTask{
		ID: "t-retry-auto", Title: "Retryable", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
	}))
	rRetry := start(t, s, tRetry)
	failedRetry := mustTask(t)(s.FailTask(ctx, mock, "fail-retry-auto", "demo", tRetry.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: rRetry.Version, LeaseID: rRetry.LeaseID},
		Reason:       "transient fault",
		Retryable:    true,
		Usage:        2,
	}))

	// 3. Task under human takeover (session_control_lease) must never be modified.
	tHandoff := mustTask(t)(s.CreateTask(ctx, operator, "c-handoff-auto", "demo", NewTask{
		ID: "t-handoff-auto", Title: "Handoff", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
	}))
	rHandoff := start(t, s, tHandoff)
	taken, err := s.TakeControl(ctx, operator, "tc-auto", "demo", tHandoff.ID, HandoffRequest{Version: rHandoff.Version, Reason: "human inspection"})
	if err != nil {
		t.Fatalf("TakeControl: %v", err)
	}

	// 4. Expired lease task must NOT be auto-recovered (human RecoverExpired invariant).
	tExpired := create(t, s, "exp-auto")
	cExpired, err := s.Claim(ctx, mock, "c-exp-auto", "demo", tExpired.ID, Claim{Version: tExpired.Version, LeaseSeconds: 5})
	cExpired = must(t, cExpired, err)

	// Advance clock by 10s: lease expired, cooldown NOT yet elapsed; only retryable task recovers.
	now = now.Add(10 * time.Second)
	report1, err := s.ReconcileAutoRecoveryOnce(ctx)
	if err != nil {
		t.Fatalf("ReconcileAutoRecoveryOnce #1: %v", err)
	}
	if report1.RetriedTasks != 1 || report1.CooldownCleared != 0 {
		t.Fatalf("unexpected report #1: %+v", report1)
	}

	gotRetry := mustTask(t)(s.GetTask(ctx, operator, "demo", tRetry.ID))
	if gotRetry.State != Ready || gotRetry.Version != failedRetry.Version+1 || gotRetry.FailureReason != "" {
		t.Fatalf("auto-retried task mismatch: %+v", gotRetry)
	}
	events, err := s.Events(ctx, operator, "demo", 0, 200)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var sawAutoRetried bool
	for _, ev := range events {
		if ev.TaskID == tRetry.ID && ev.Type == "task.auto_retried" && ev.Actor == "platform:state-machine" {
			sawAutoRetried = true
		}
	}
	if !sawAutoRetried {
		t.Fatalf("expected task.auto_retried event by platform:state-machine, got %+v", events)
	}
	gotHandoff := mustTask(t)(s.GetTask(ctx, operator, "demo", tHandoff.ID))
	if gotHandoff.State != Handoff || gotHandoff.Version != taken.Version || gotHandoff.ControlOwner != operator.ActorID {
		t.Fatalf("handoff task must not be modified: %+v", gotHandoff)
	}
	gotExpired := mustTask(t)(s.GetTask(ctx, operator, "demo", tExpired.ID))
	if gotExpired.State != Claimed || gotExpired.Version != cExpired.Version {
		t.Fatalf("expired lease must still require human RecoverExpired: %+v", gotExpired)
	}
	gotQuota := mustTask(t)(s.GetTask(ctx, operator, "demo", tQuota.ID))
	if gotQuota.DeferredUntil != retryAt || gotQuota.Version != deferred.Version {
		t.Fatalf("quota cooldown must not clear early: %+v", gotQuota)
	}

	// Advance past cooldown: deferred_until clears and quota_deferred stays true.
	now = time.Unix(retryAt+5, 0)
	report2, err := s.ReconcileAutoRecoveryOnce(ctx)
	if err != nil {
		t.Fatalf("ReconcileAutoRecoveryOnce #2: %v", err)
	}
	if report2.CooldownCleared != 1 || report2.RetriedTasks != 0 {
		t.Fatalf("unexpected report #2: %+v", report2)
	}
	gotQuota = mustTask(t)(s.GetTask(ctx, operator, "demo", tQuota.ID))
	if gotQuota.State != Ready || gotQuota.DeferredUntil != 0 || !gotQuota.QuotaDeferred {
		t.Fatalf("expected cooldown cleared with quota_deferred preserved: %+v", gotQuota)
	}
	reclaimed, err := s.Claim(ctx, mock, "reclaim-q-auto", "demo", tQuota.ID, Claim{Version: gotQuota.Version, LeaseSeconds: 30})
	if err != nil || reclaimed.AttemptNo != qRun.AttemptNo || reclaimed.QuotaDeferred {
		t.Fatalf("reclaim after cooldown err=%v task=%+v", err, reclaimed)
	}

	// Paused project blocks auto-recovery.
	tPaused := mustTask(t)(s.CreateTask(ctx, operator, "c-paused-auto", "demo", NewTask{
		ID: "t-paused-auto", Title: "Paused", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 2, Idempotent: true,
	}))
	rPaused := start(t, s, tPaused)
	failedPaused := mustTask(t)(s.FailTask(ctx, mock, "fail-paused-auto", "demo", tPaused.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: rPaused.Version, LeaseID: rPaused.LeaseID},
		Reason:       "fault before pause",
		Retryable:    true,
		Usage:        1,
	}))
	if _, err := s.PauseProject(ctx, operator, "pause-auto", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatalf("PauseProject: %v", err)
	}
	report3, err := s.ReconcileAutoRecoveryOnce(ctx)
	if err != nil {
		t.Fatalf("ReconcileAutoRecoveryOnce #3: %v", err)
	}
	if report3.RetriedTasks != 0 || report3.CooldownCleared != 0 {
		t.Fatalf("paused project must not auto-recover: %+v", report3)
	}
	gotPaused := mustTask(t)(s.GetTask(ctx, operator, "demo", tPaused.ID))
	if gotPaused.State != FailedRetryable || gotPaused.Version != failedPaused.Version {
		t.Fatalf("paused project task mutated: %+v", gotPaused)
	}

	// Background ticker runs and stops cleanly on cancel.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := s.StartAutoRecovery(runCtx, 5*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	stop()
}

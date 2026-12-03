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
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stubWebhookSecretResolver struct {
	secrets map[string]Secret
}

func (r stubWebhookSecretResolver) Resolve(_ context.Context, _ SecretScope, reference string) (Secret, error) {
	sec, ok := r.secrets[reference]
	if !ok {
		return Secret{}, ErrNotFound
	}
	return sec, nil
}

func hmacHeader(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func hmacHeaderForDelivery(secret, deliveryID, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("command-center-v2\n" + deliveryID + "\n" + body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func postWebhook(t *testing.T, url, bearer, sig, deliveryID, ghEvent, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if sig != "" {
		req.Header.Set("X-Hub-Signature-256", sig)
	}
	if deliveryID != "" {
		req.Header.Set("X-Command-Center-Delivery", deliveryID)
	}
	if ghEvent != "" {
		req.Header.Set("X-GitHub-Event", ghEvent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func TestWebhookLifecycleAndPermissions(t *testing.T) {
	s := setup(t)
	viewer := Principal{TenantID: operator.TenantID, ActorID: "viewer", Kind: Human}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleViewer)
	_, err := s.CreateWebhook(ctx, viewer, "viewer-wh", "demo", NewWebhook{Name: "Denied", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 100})
	requireError(t, err, ErrDenied) // Invalid configurations fail validation.
	_, err = s.CreateWebhook(ctx, operator, "bad-budget", "demo", NewWebhook{Name: "No budget", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 0})
	requireError(t, err, ErrInvalid)
	_, err = s.CreateWebhook(ctx, operator, "bad-hmac", "demo", NewWebhook{Name: "Missing ref", AuthMode: WebhookAuthHMAC, AllowedActions: []WebhookAction{WebhookActionMessageSend}, MaxTaskBudget: 0})
	requireError(t, err, ErrInvalid)
	created, err := s.CreateWebhook(ctx, operator, "wh-create-1", "demo", NewWebhook{ID: "gh-hooks", Name: "GitHub Issues", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionMessageSend, WebhookActionTaskCreate}, MaxTaskBudget: 250})
	created = must(t, created, err)
	if !strings.HasPrefix(created.Secret, WebhookSecretPrefix) || created.Webhook.Hint == "" || len(created.Webhook.AllowedActions) != 2 {
		t.Fatalf("created=%+v", created)
	} // Replay must not leak the one-time secret again.
	replayed, err := s.CreateWebhook(ctx, operator, "wh-create-1", "demo", NewWebhook{ID: "gh-hooks", Name: "GitHub Issues", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate, WebhookActionMessageSend}, MaxTaskBudget: 250})
	replayed = must(t, replayed, err)
	if replayed.Secret != "" || replayed.Webhook.ID != "gh-hooks" {
		t.Fatalf("replayed=%+v", replayed)
	}
	hooks, err := s.Webhooks(ctx, viewer, "demo")
	hooks = must(t, hooks, err)
	if len(hooks) != 1 || hooks[0].ID != "gh-hooks" || !hooks[0].Enabled {
		t.Fatalf("hooks=%+v", hooks)
	}
	_, err = s.DisableWebhook(ctx, viewer, "viewer-disable", "demo", "gh-hooks")
	requireError(t, err, ErrDenied)
	disabled, err := s.DisableWebhook(ctx, operator, "disable-wh", "demo", "gh-hooks")
	disabled = must(t, disabled, err)
	if disabled.Enabled || disabled.DisabledAt == 0 {
		t.Fatalf("disabled=%+v", disabled)
	} // Idempotent disable.
	disabledAgain, err := s.DisableWebhook(ctx, operator, "disable-wh-2", "demo", "gh-hooks")
	disabledAgain = must(t, disabledAgain, err)
	if disabledAgain.DisabledAt != disabled.DisabledAt {
		t.Fatalf("disabledAgain=%+v", disabledAgain)
	}
}

func TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity(t *testing.T) {
	s := setup(t)
	created, err := s.CreateWebhook(ctx, operator, "wh-create", "demo", NewWebhook{ID: "ci-hook", Name: "GitHub & CI", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate, WebhookActionMessageSend}, MaxTaskBudget: 150})
	created = must(t, created, err)
	server := httptest.NewServer(NewWebhookHandler(s))
	defer server.Close()
	endpoint := server.URL + WebhookPrefix + "/" + created.Webhook.ID // Ping event succeeds.
	resp, data := postWebhook(t, endpoint, created.Secret, "", "deliv-ping", "ping", `{"zen":"Keep it logically awesome."}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"action":"ping"`) {
		t.Fatalf("ping status=%d body=%s", resp.StatusCode, data)
	} // GitHub issue opened creates a task with sanitized fields and budget cap.
	issueBody := `{"action":"opened","repository":{"full_name":"openagent/core"},"issue":{"number":42,"title":"Fix\u0007 parser","body":"Details\u0001\nhere","html_url":"https://github.com/openagent/core/issues/42","user":{"login":"octocat"}}}`
	resp, data = postWebhook(t, endpoint, created.Secret, "", "gh-42", "issues", issueBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("issue status=%d body=%s", resp.StatusCode, data)
	}
	var issueDelivery struct {
		TargetID string `json:"target_id"`
	}
	if err := json.Unmarshal(data, &issueDelivery); err != nil || issueDelivery.TargetID == "" {
		t.Fatalf("issue response=%s err=%v", data, err)
	}
	task, err := s.GetTask(ctx, operator, "demo", issueDelivery.TargetID)
	task = must(t, task, err)
	if task.Budget != 150 || strings.Contains(task.Title, "\x07") {
		t.Fatalf("task=%+v", task)
	} // Exact replay returns the same payload without double-reserving budget.
	budgetBefore, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetBefore = must(t, budgetBefore, err)
	resp, replayData := postWebhook(t, endpoint, created.Secret, "", "gh-42", "issues", issueBody)
	if resp.StatusCode != http.StatusOK || string(replayData) != string(data) {
		t.Fatalf("replay status=%d body=%s want=%s", resp.StatusCode, replayData, data)
	}
	budgetAfter, err := s.WorkspaceBudget(ctx, operator, DefaultWorkspace)
	budgetAfter = must(t, budgetAfter, err)
	if budgetAfter.Reserved != budgetBefore.Reserved {
		t.Fatalf("budget mutated on replay: before=%+v after=%+v", budgetBefore, budgetAfter)
	} // The same exact body under a fresh delivery id is also a replay; a
	// client-controlled header must not create a second side effect.
	resp, sameBodyData := postWebhook(t, endpoint, created.Secret, "", "gh-42-again", "issues", issueBody)
	if resp.StatusCode != http.StatusOK || string(sameBodyData) != string(data) {
		t.Fatalf("same-body replay status=%d body=%s want=%s", resp.StatusCode, sameBodyData, data)
	} // Reusing delivery id with changed body conflicts.
	resp, _ = postWebhook(t, endpoint, created.Secret, "", "gh-42", "issues", `{"action":"opened","repository":{"full_name":"openagent/core"},"issue":{"number":43,"title":"Different","body":"","html_url":"https://github.com/openagent/core/issues/43","user":{"login":"octocat"}}}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("conflict status=%d", resp.StatusCode)
	} // harness-collab v1.0 protocol envelope exceeding max_task_budget is denied.
	overBudget := `{"protocol":"harness-collab","version":"1.0","message_id":"m1","message_type":"task.create","idempotency_key":"proto-over","payload":{"title":"Big","objective":"Big","acceptance":"Big","budget":999}}`
	resp, _ = postWebhook(t, endpoint, created.Secret, "", "proto-over", "", overBudget)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("over-budget status=%d", resp.StatusCode)
	} // harness-collab v1.0 message.send appends an observation/message without changing tasks.
	protoMsg := fmt.Sprintf(`{"protocol":"harness-collab","version":"1.0","message_id":"m2","message_type":"message.send","idempotency_key":"proto-msg","payload":{"task_id":%q,"text":"External CI note"}}`, issueDelivery.TargetID)
	resp, data = postWebhook(t, endpoint, created.Secret, "", "proto-msg", "", protoMsg)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"action":"message.send"`) {
		t.Fatalf("proto msg status=%d body=%s", resp.StatusCode, data)
	} // GitHub workflow_run failure creates remediation task.
	ciBody := `{"action":"completed","repository":{"full_name":"openagent/core"},"workflow_run":{"id":777,"name":"CI","status":"completed","conclusion":"failure","html_url":"https://github.com/openagent/core/actions/runs/777","head_sha":"abcdef1"}}`
	resp, data = postWebhook(t, endpoint, created.Secret, "", "ci-777", "workflow_run", ciBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ci status=%d body=%s", resp.StatusCode, data)
	}
	var ciDelivery struct {
		TargetID string `json:"target_id"`
	}
	if err := json.Unmarshal(data, &ciDelivery); err != nil || !strings.HasPrefix(ciDelivery.TargetID, "ci-run-") {
		t.Fatalf("ci response=%s err=%v", data, err)
	} // Deliveries audit log records the deliveries cleanly.
	deliveries, err := s.WebhookDeliveries(ctx, operator, "demo", 0, 50)
	deliveries = must(t, deliveries, err)
	if len(deliveries) != 4 {
		t.Fatalf("deliveries=%+v", deliveries)
	} // Bad credentials, query string, wrong method, and disabled webhook fail closed.
	resp, _ = postWebhook(t, endpoint+"?token=bad", created.Secret, "", "q", "ping", `{}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query status=%d", resp.StatusCode)
	}
	resp, _ = postWebhook(t, endpoint, "ccwhk_wrong", "", "bad-auth", "ping", `{}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad auth status=%d", resp.StatusCode)
	}
	if _, err := s.DisableWebhook(ctx, operator, "disable-now", "demo", created.Webhook.ID); err != nil {
		t.Fatal(err)
	}
	resp, _ = postWebhook(t, endpoint, created.Secret, "", "after-disable", "ping", `{}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled webhook status=%d", resp.StatusCode)
	}
}

func TestWebhookDeliveryFinalizesAfterContextCancellation(t *testing.T) {
	s := setup(t)
	created, err := s.CreateWebhook(ctx, operator, "cancel-finish-create", "demo", NewWebhook{ID: "cancel-finish", Name: "Cancel finish", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionMessageSend}})
	created = must(t, created, err)
	seq, _, err := s.beginWebhookDelivery(ctx, operator.TenantID, created.Webhook, "cancel-finish-1", "github.ping", sha256Hex([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.finishWebhookDelivery(canceled, operator.TenantID, seq, "ping", "", "", `{"ok":true}`); err != nil {
		t.Fatalf("finish after cancellation: %v", err)
	}
	deliveries, err := s.WebhookDeliveries(ctx, operator, "demo", 0, 10)
	deliveries = must(t, deliveries, err)
	if len(deliveries) != 1 || deliveries[0].Outcome != "ok" || deliveries[0].Action != "ping" {
		t.Fatalf("delivery was not finalized: %+v", deliveries)
	} // A second finalizer sees a terminal row and does not turn a committed
	// side effect into an error.
	if err := s.finishWebhookDelivery(canceled, operator.TenantID, seq, "ping", "", "", `{"ok":true}`); err != nil {
		t.Fatalf("second finish: %v", err)
	}
}

func TestWebhookDeliveryRetryRearmsAndLateFinishCannotOverwrite(t *testing.T) {
	s := setup(t)
	created, err := s.CreateWebhook(ctx, operator, "retry-rearm-create", "demo", NewWebhook{ID: "retry-rearm", Name: "Retry rearm", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 50})
	created = must(t, created, err)
	body := []byte(`{"protocol":"harness-collab"}`)
	seq, _, err := s.beginWebhookDelivery(ctx, operator.TenantID, created.Webhook, "retry-rearm-1", "harness.ping", sha256Hex(body))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.finishWebhookDelivery(ctx, operator.TenantID, seq, "task.create", "task-old", "quota", ""); err != nil {
		t.Fatal(err)
	}
	deliveries, err := s.WebhookDeliveries(ctx, operator, "demo", 0, 10)
	deliveries = must(t, deliveries, err)
	if len(deliveries) != 1 || deliveries[0].Outcome != "error" || deliveries[0].Action != "task.create" || deliveries[0].TargetID != "task-old" || deliveries[0].ErrorCode != "quota" {
		t.Fatalf("failed attempt was not recorded: %+v", deliveries)
	}
	rearmed, replay, err := s.beginWebhookDelivery(ctx, operator.TenantID, created.Webhook, "retry-rearm-1", "harness.ping", sha256Hex(body))
	if err != nil || replay != nil || rearmed != seq {
		t.Fatalf("re-arm seq=%d replay=%q err=%v", rearmed, replay, err)
	}
	deliveries, err = s.WebhookDeliveries(ctx, operator, "demo", 0, 10)
	deliveries = must(t, deliveries, err)
	if len(deliveries) != 1 || deliveries[0].Outcome != "started" || deliveries[0].Action != "" || deliveries[0].TargetID != "" || deliveries[0].ErrorCode != "" {
		t.Fatalf("re-arm retained failed-attempt fields: %+v", deliveries)
	}
	var response string
	if err := s.db.QueryRow(`SELECT response FROM cc_webhook_delivery WHERE tenant_id=? AND sequence=?`, operator.TenantID, seq).Scan(&response); err != nil {
		t.Fatal(err)
	}
	if response != "" {
		t.Fatalf("re-arm retained stale response %q", response)
	}
	if err := s.finishWebhookDelivery(ctx, operator.TenantID, seq, "ping", "target-new", "", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	if err := s.finishWebhookDelivery(ctx, operator.TenantID, seq, "task.create", "target-late", "", `{"late":true}`); err != nil {
		t.Fatalf("late finish must be a no-op, got %v", err)
	}
	deliveries, err = s.WebhookDeliveries(ctx, operator, "demo", 0, 10)
	deliveries = must(t, deliveries, err)
	if len(deliveries) != 1 || deliveries[0].Outcome != "ok" || deliveries[0].Action != "ping" || deliveries[0].TargetID != "target-new" {
		t.Fatalf("late finish overwrote the terminal result: %+v", deliveries)
	}
	if err := s.db.QueryRow(`SELECT response FROM cc_webhook_delivery WHERE tenant_id=? AND sequence=?`, operator.TenantID, seq).Scan(&response); err != nil {
		t.Fatal(err)
	}
	if response != `{"ok":true}` {
		t.Fatalf("late finish overwrote response: %q", response)
	}
}

func TestParseWebhookRejectsUnknownGitHubEvent(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/webhooks/scope-hook", nil)
	req.Header.Set("X-GitHub-Event", "deployment")
	req.Header.Set("X-GitHub-Delivery", "unknown-1")
	hook := Webhook{ID: "scope-hook", MaxTaskBudget: 50, AllowedActions: []WebhookAction{WebhookActionTaskCreate}}
	if _, err := parseWebhookPayload(req, hook, []byte(`{"action":"created"}`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown GitHub event error = %v, want ErrInvalid", err)
	}
}

func TestGitHubWebhookTaskIDsAreRepositoryScoped(t *testing.T) {
	hook := Webhook{ID: "scope-hook", MaxTaskBudget: 50, AllowedActions: []WebhookAction{WebhookActionTaskCreate}}
	issue := func(repo string) []byte {
		return []byte(fmt.Sprintf(`{"action":"opened","repository":{"full_name":%q},"issue":{"number":42,"title":"Scoped","body":"","html_url":"https://github.com/%s/issues/42","user":{"login":"octocat"}}}`, repo, repo))
	}
	parse := func(repo string) webhookPlan {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/webhooks/scope-hook", nil)
		req.Header.Set("X-GitHub-Event", "issues")
		req.Header.Set("X-GitHub-Delivery", "scope-1")
		plan, err := parseGitHubWebhook(req, hook, "issues", issue(repo))
		if err != nil {
			t.Fatalf("parse %s: %v", repo, err)
		}
		return plan
	}
	first := parse("openagent/core")
	second := parse("openagent/docs")
	if first.task.ID == "" || second.task.ID == "" || first.task.ID == second.task.ID {
		t.Fatalf("repository scope collision: %q %q", first.task.ID, second.task.ID)
	}
	if again := parse("openagent/core"); again.task.ID != first.task.ID {
		t.Fatalf("same repository changed task id: %q != %q", again.task.ID, first.task.ID)
	}
	ci := func(repo string) []byte {
		return []byte(fmt.Sprintf(`{"action":"completed","repository":{"full_name":%q},"workflow_run":{"id":777,"name":"CI","status":"completed","conclusion":"failure","html_url":"https://github.com/%s/actions/runs/777","head_sha":"abcdef1"}}`, repo, repo))
	}
	parseCI := func(repo string) webhookPlan {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/webhooks/scope-hook", nil)
		req.Header.Set("X-GitHub-Event", "workflow_run")
		req.Header.Set("X-GitHub-Delivery", "scope-ci")
		plan, err := parseGitHubWebhook(req, hook, "workflow_run", ci(repo))
		if err != nil {
			t.Fatalf("parse ci %s: %v", repo, err)
		}
		return plan
	}
	ciFirst := parseCI("openagent/core")
	ciSecond := parseCI("openagent/docs")
	if ciFirst.task.ID == "" || ciSecond.task.ID == "" || ciFirst.task.ID == ciSecond.task.ID {
		t.Fatalf("repository scope collision for CI: %q %q", ciFirst.task.ID, ciSecond.task.ID)
	}
}

func TestWebhookHMACAndCreatorRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hmac.db")
	s, err := OpenWithSecrets(path, stubWebhookSecretResolver{secrets: map[string]Secret{"gh-hmac-ref": {WebhookSecret: []byte("super-secret-hmac-key")}}})
	s = must(t, s, err)
	defer s.Close()
	if _, err := s.CreateOrganization(ctx, operator, "org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "proj", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	op2 := Principal{TenantID: operator.TenantID, ActorID: "op2", Kind: Human}
	if _, err := s.SetWorkspaceRole(ctx, operator, "grant-op2", DefaultWorkspace, op2.ActorID, RoleOperator); err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateWebhook(ctx, op2, "hmac-wh", "demo", NewWebhook{ID: "gh-hmac", Name: "GitHub HMAC", AuthMode: WebhookAuthHMAC, CredentialRef: "gh-hmac-ref", AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 100})
	created = must(t, created, err)
	if created.Secret != "" {
		t.Fatalf("hmac webhook should not return plaintext secret: %+v", created)
	}
	server := httptest.NewServer(NewWebhookHandler(s))
	defer server.Close()
	endpoint := server.URL + WebhookPrefix + "/" + created.Webhook.ID
	body := `{"protocol":"harness-collab","version":"1.0","message_id":"m1","message_type":"task.create","idempotency_key":"hmac-1","payload":{"title":"Signed","objective":"Verify HMAC","acceptance":"Passes","budget":50}}` // Wrong signature fails 401.
	resp, _ := postWebhook(t, endpoint, "", hmacHeader("wrong-key", body), "hmac-1", "", body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad sig status=%d", resp.StatusCode)
	} // Valid signature succeeds.
	signature := hmacHeaderForDelivery("super-secret-hmac-key", "hmac-1", body)
	resp, data := postWebhook(t, endpoint, "", signature, "hmac-1", "", body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"action":"task.create"`) {
		t.Fatalf("valid hmac status=%d body=%s", resp.StatusCode, data)
	} // The delivery id is part of the MAC: swapping only that header must fail
	// authentication instead of reaching beginWebhookDelivery as a new id.
	resp, _ = postWebhook(t, endpoint, "", signature, "hmac-2", "", body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("swapped delivery id status=%d", resp.StatusCode)
	} // Downgrading the webhook creator immediately blocks future deliveries.
	if _, err := s.SetWorkspaceRole(ctx, operator, "downgrade-op2", DefaultWorkspace, op2.ActorID, RoleViewer); err != nil {
		t.Fatal(err)
	}
	body2 := `{"protocol":"harness-collab","version":"1.0","message_id":"m2","message_type":"task.create","idempotency_key":"hmac-2","payload":{"title":"After downgrade","objective":"Denied","acceptance":"Denied","budget":50}}`
	resp, _ = postWebhook(t, endpoint, "", hmacHeaderForDelivery("super-secret-hmac-key", "hmac-2", body2), "hmac-2", "", body2)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("downgraded creator status=%d", resp.StatusCode)
	}
}

func TestWebhookRateLimitAndRetryAfterQuotaError(t *testing.T) {
	s := setup(t)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }
	if _, err := s.SetWorkspaceBudget(ctx, operator, "tight-budget", DefaultWorkspace, BudgetLimit{Limit: 10, Version: 1}); err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateWebhook(ctx, operator, "wh-retry", "demo", NewWebhook{ID: "retry-hook", Name: "Retry Hook", AuthMode: WebhookAuthBearer, AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 50})
	created = must(t, created, err)
	server := httptest.NewServer(NewWebhookHandler(s))
	defer server.Close()
	endpoint := server.URL + WebhookPrefix + "/" + created.Webhook.ID // Initial delivery fails with 409 budget_exhausted.
	body := `{"protocol":"harness-collab","version":"1.0","message_id":"m1","message_type":"task.create","idempotency_key":"retry-1","payload":{"id":"t-retry","title":"Retryable","objective":"Test","acceptance":"OK","budget":20}}`
	resp, _ := postWebhook(t, endpoint, created.Secret, "", "retry-1", "", body)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("quota status=%d", resp.StatusCode)
	} // Raise budget and retry with exact same delivery_id + body -> succeeds!
	if _, err := s.SetWorkspaceBudget(ctx, operator, "raise-budget", DefaultWorkspace, BudgetLimit{Limit: 100, Version: 2}); err != nil {
		t.Fatal(err)
	}
	resp, _ = postWebhook(t, endpoint, created.Secret, "", "retry-1", "", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry status=%d", resp.StatusCode)
	} // Exhaust 60 req/min rate limit (2 requests already counted).
	for i := 2; i < WebhookRateLimit; i++ {
		resp, _ = postWebhook(t, endpoint, created.Secret, "", "ping-"+string(rune('a'+i%26))+hex.EncodeToString([]byte{byte(i)}), "ping", `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("req %d status=%d", i, resp.StatusCode)
		}
	}
	resp, _ = postWebhook(t, endpoint, created.Secret, "", "ping-over", "ping", `{}`)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("rate limit status=%d retry-after=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestA2ACompositeTeamAndCLI(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateWorkspace(ctx, operator, "ws-other", "other", "Other"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateProjectInWorkspace(ctx, operator, "proj-other", "other", "other-proj", "Other Proj"); err != nil {
		t.Fatal(err)
	}
	created := createToken(t, s, operator, "a2a-token", NewAccessToken{Name: "a2a", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate, ScopeMessageSend}, ExpiresInDays: 7})
	mux := http.NewServeMux()
	mux.Handle("POST "+MCPPath, NewMCPHandler(s))
	a2a := NewA2AHandler(s)
	mux.Handle("GET "+A2APrefix+"/agent-card", a2a)
	mux.Handle("POST "+A2APrefix+"/tasks", a2a)
	mux.Handle("GET "+A2APrefix+"/tasks/{project}/{task}", a2a)
	mux.Handle("GET "+A2APrefix+"/projects/{project}/replay", a2a)
	mux.Handle("GET "+A2APrefix+"/projects/{project}/traces", a2a)
	mux.Handle("GET "+A2APrefix+"/projects/{project}/metrics", a2a)
	server := httptest.NewServer(mux)
	defer server.Close()
	client := &Client{BaseURL: server.URL, Token: created.Secret}
	card, err := client.GetAgentCard(ctx)
	card = must(t, card, err)
	if card.Protocol != A2AProtocolVersion || card.WorkspaceID != DefaultWorkspace || len(card.Skills) < 2 {
		t.Fatalf("card=%+v", card)
	} // Foreign workspace project must not appear in agent card skills.
	for _, skill := range card.Skills {
		if skill.ID == "other-proj" {
			t.Fatalf("foreign project leaked into card: %+v", card.Skills)
		}
	} // Foreign project creation via A2A returns error (404).
	if _, err := client.CreateCompositeTask(ctx, "other-proj", "a2a-foreign", NewTask{Title: "Bad", Objective: "Bad", Acceptance: "Bad", Budget: 10}); err == nil {
		t.Fatal("expected foreign workspace rejection")
	} // CLI end-to-end: agent-card, task-create, task-get, message-send, events.
	getenv := func(k string) string {
		switch k {
		case "CC_BASE_URL":
			return server.URL
		case "CC_TOKEN":
			return created.Secret
		default:
			return ""
		}
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"task-create", "--project", "demo", "--id", "cli-task", "--title", "CLI Task", "--objective", "Ship CLI", "--acceptance", "Tests pass", "--budget", "40", "--key", "cli-1"}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli task-create failed (%d): %s", code, stderr.String())
	}
	stdout.Reset()
	if code := RunCLI(ctx, []string{"task-get", "--project", "demo", "--task", "cli-task"}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli task-get failed (%d): %s", code, stderr.String())
	}
	var status CompositeTaskStatus
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil || status.Task.ID != "cli-task" {
		t.Fatalf("cli task-get=%s err=%v", stdout.String(), err)
	}
	stdout.Reset()
	if code := RunCLI(ctx, []string{"message-send", "--project", "demo", "--task", "cli-task", "--text", "CLI note", "--key", "cli-msg-1"}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli message-send failed (%d): %s", code, stderr.String())
	} // A2A replay is a read-only projection of the same event log.
	replay, err := client.GetCompositeReplay(ctx, "demo", ReplayRequest{Limit: 10})
	replay = must(t, replay, err)
	if replay.Protocol != A2AProtocolVersion || replay.ProjectID != "demo" || replay.SideEffects || len(replay.Frames) == 0 || len(replay.States) == 0 {
		t.Fatalf("a2a replay=%+v", replay)
	}
	session, err := client.GetCompositeReplay(ctx, "demo", ReplayRequest{Task: "cli-task", Limit: 10})
	session = must(t, session, err)
	if session.TaskID != "cli-task" || len(session.Messages) == 0 {
		t.Fatalf("a2a task replay=%+v", session)
	}
	if _, err := client.GetCompositeReplay(ctx, "other-proj", ReplayRequest{}); err == nil {
		t.Fatal("expected foreign workspace replay rejection")
	}
	if _, err := client.GetCompositeReplay(ctx, "demo", ReplayRequest{After: -1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("replay bound err=%v", err)
	}
	unknown := httptest.NewRequest(http.MethodGet, server.URL+A2APrefix+"/projects/demo/replay?secret=x", nil)
	unknown.Header.Set("Authorization", "Bearer "+created.Secret)
	unknown.RequestURI = ""
	unknownResponse, err := server.Client().Do(unknown)
	if err != nil {
		t.Fatal(err)
	}
	_ = unknownResponse.Body.Close()
	if unknownResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown replay query status=%d", unknownResponse.StatusCode)
	} // Verify A2A calls are recorded in cc_mcp_call audit log.
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	calls = must(t, calls, err)
	if len(calls) < 3 {
		t.Fatalf("expected audit rows for A2A & MCP calls, got %+v", calls)
	}
}

func TestA2ARejectedProjectIsNotPersistedInAudit(t *testing.T) {
	s := setup(t)
	token := createToken(t, s, operator, "a2a-audit-token", NewAccessToken{
		Name: "a2a audit", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate}, ExpiresInDays: 7,
	})
	body, err := json.Marshal(map[string]any{
		"project": "other-project", "title": "Foreign", "objective": "Must be rejected",
		"acceptance": "Not persisted", "budget": 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, A2APrefix+"/tasks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token.Secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "a2a-audit-foreign")
	recorder := httptest.NewRecorder()
	NewA2AHandler(s).ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if call.Tool != "a2a.task.create" {
			continue
		}
		if call.ProjectID != "" {
			t.Fatalf("rejected project leaked into audit: %+v", call)
		}
		if call.Outcome != "error" || call.ErrorCode != "not_found" {
			t.Fatalf("audit outcome = %+v, want not_found", call)
		}
		return
	}
	t.Fatalf("no audit row for rejected A2A call: %+v", calls)
}

func TestA2ACreateTaskIsIdempotentAcrossActors(t *testing.T) {
	s := setup(t)
	secondActor := Principal{TenantID: operator.TenantID, ActorID: "operator-two", Kind: Human}
	if _, err := s.SetWorkspaceRole(ctx, operator, "a2a-add-actor", DefaultWorkspace, secondActor.ActorID, RoleOperator); err != nil {
		t.Fatal(err)
	}
	scopes := []AccessTokenScope{ScopeRead, ScopeTaskCreate}
	firstToken := createToken(t, s, operator, "a2a-first-token", NewAccessToken{Name: "first", Scopes: scopes, ExpiresInDays: 7})
	secondToken := createToken(t, s, secondActor, "a2a-second-token", NewAccessToken{Name: "second", Scopes: scopes, ExpiresInDays: 7})
	body, err := json.Marshal(map[string]any{
		"project": "demo", "title": "Shared key", "objective": "Create a task",
		"acceptance": "Task exists", "budget": 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewA2AHandler(s)
	create := func(secret string) (int, CompositeTaskCreated) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, A2APrefix+"/tasks", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "same-key")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		var result CompositeTaskCreated
		if recorder.Code == http.StatusOK {
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return recorder.Code, result
	}

	firstStatus, first := create(firstToken.Secret)
	secondStatus, second := create(secondToken.Secret)
	replayStatus, replay := create(firstToken.Secret)
	if firstStatus != http.StatusOK || secondStatus != http.StatusOK || replayStatus != http.StatusOK {
		t.Fatalf("create statuses = %d, %d, %d; want all 200", firstStatus, secondStatus, replayStatus)
	}
	if first.Task.ID == second.Task.ID {
		t.Fatalf("different actors received colliding task ID %q", first.Task.ID)
	}
	if replay.Task.ID != first.Task.ID {
		t.Fatalf("same-actor replay task ID = %q, want %q", replay.Task.ID, first.Task.ID)
	}
}

func TestMigrationPreservesDataThroughV13(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v12.db")
	s, err := Open(path)
	s = must(t, s, err)
	if _, err := s.CreateOrganization(ctx, operator, "org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "proj", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(ctx, operator, "msg-before", "demo", NewMessage{Type: MessageSend, Text: "Survives v13"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	} // Simulate an older v12 database by dropping v13 tables and resetting user_version.
	db, err := sql.Open("sqlite", path)
	db = must(t, db, err)
	for _, query := range []string{`DROP TABLE cc_webhook_delivery`, `DROP TABLE cc_webhook`, `PRAGMA user_version = 12`} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	reopened = must(t, reopened, err)
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("version=%d err=%v", version, err)
	}
	msgs, err := reopened.Messages(ctx, operator, "demo", 0, 10, "")
	msgs = must(t, msgs, err)
	if len(msgs) != 1 || msgs[0].Text != "Survives v13" {
		t.Fatalf("msgs=%+v", msgs)
	}
}

func TestClientRejectsUnsafeURLsAndOversizedResponses(t *testing.T) {
	badUser := &Client{BaseURL: "https://user:pass@host.example/api/command-center", Token: "ccpat_test"}
	if _, err := badUser.GetAgentCard(ctx); err == nil || !strings.Contains(err.Error(), "userinfo") {
		t.Fatalf("expected userinfo error, got %v", err)
	}
	badPlain := &Client{BaseURL: "http://remote.example/api/command-center", Token: "ccpat_test"}
	if _, err := badPlain.GetAgentCard(ctx); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("expected https error, got %v", err)
	}
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(bytes.Repeat([]byte("a"), MaxClientResponseBytes+10))
	}))
	defer huge.Close()
	client := &Client{BaseURL: huge.URL, Token: "ccpat_test", HTTPClient: huge.Client()}
	if _, err := client.GetAgentCard(ctx); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized response error, got %v", err)
	}
}

func TestA2ACreateTaskDependencyGates(t *testing.T) {
	s := setup(t)
	created := createToken(t, s, operator, "a2a-gates-token", NewAccessToken{
		Name: "a2a-gates", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate}, ExpiresInDays: 7,
	})
	mux := http.NewServeMux()
	a2a := NewA2AHandler(s)
	mux.Handle("POST "+A2APrefix+"/tasks", a2a)
	mux.Handle("GET "+A2APrefix+"/tasks/{project}/{task}", a2a)
	server := httptest.NewServer(mux)
	defer server.Close()

	client := &Client{BaseURL: server.URL, Token: created.Secret}
	rootCreated, err := client.CreateCompositeTask(ctx, "demo", "a2a-gate-root", NewTask{
		ID: "a2a-gate-root", Title: "Root", Objective: "Primary", Acceptance: "Done", Budget: 15,
	})
	rootCreated = must(t, rootCreated, err)
	fallbackCreated, err := client.CreateCompositeTask(ctx, "demo", "a2a-gate-fallback", NewTask{
		ID:              "a2a-gate-fallback",
		Title:           "Fallback",
		Objective:       "Run when root cancels",
		Acceptance:      "Unblocked on cancel",
		DependencyGates: []DependencyGate{{DependsOn: "a2a-gate-root", Condition: DependencyOnCancelled}},
		Budget:          15,
		MaxRounds:       3,
	})
	fallbackCreated = must(t, fallbackCreated, err)
	if fallbackCreated.Task.State != Blocked || fallbackCreated.Task.MaxRounds != 3 {
		t.Fatalf("fallback=%+v, want blocked + max_rounds=3", fallbackCreated.Task)
	}
	if _, err := client.CreateCompositeTask(ctx, "demo", "a2a-gate-bad", NewTask{
		ID:              "a2a-gate-bad",
		Title:           "Invalid",
		Objective:       "Reject",
		Acceptance:      "Rejected",
		DependencyGates: []DependencyGate{{DependsOn: "a2a-gate-root", Condition: "on_invalid"}},
		Budget:          10,
	}); err == nil {
		t.Fatal("expected error for invalid dependency condition")
	}

	if _, err := s.Cancel(ctx, operator, "a2a-gate-root-cancel", "demo", "a2a-gate-root", Versioned{Version: rootCreated.Task.Version}); err != nil {
		t.Fatal(err)
	}
	status, err := client.GetCompositeTask(ctx, "demo", "a2a-gate-fallback")
	status = must(t, status, err)
	if status.Task.State != Ready {
		t.Fatalf("fallback state after root cancel=%s, want %s", status.Task.State, Ready)
	}
}

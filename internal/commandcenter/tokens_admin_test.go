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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// hostIdentity returns a copy of p carrying a verified host account identity.
func hostIdentity(p Principal) Principal {
	p.HostProvider = "openagent:basic"
	p.HostSubject = `["admin","user-1","2026-01-01T00:00:00Z"]`
	p.HostName = "runtime-user"
	return p
}

// TestRotateAdoptsCallerProvenanceForLegacyToken covers the v14 upgrade path: a
// token created before host provenance existed can still be rotated by its own
// actor, and the replacement inherits the caller's already verified identity
// instead of being minted dead.
func TestRotateAdoptsCallerProvenanceForLegacyToken(t *testing.T) {
	s := setup(t)
	legacy := createToken(t, s, operator, "legacy-token", NewAccessToken{
		Name: "legacy", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	if legacy.Token.HostProvider != "" || legacy.Token.HostSubject != "" || legacy.Token.HostName != "" {
		t.Fatalf("fixture unexpectedly has provenance: %+v", legacy.Token)
	}
	host := hostIdentity(operator)
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		if provider == host.HostProvider && subject == host.HostSubject && name == host.HostName {
			return nil
		}
		return ErrDenied
	})

	rotated, err := s.RotateAccessToken(ctx, host, "rotate-legacy", DefaultWorkspace, legacy.Token.ID, AccessTokenRotation{ExpiresInDays: 7})
	rotated = must(t, rotated, err)
	if rotated.Secret == "" {
		t.Fatal("rotation returned no secret")
	}
	if rotated.Token.HostProvider != host.HostProvider || rotated.Token.HostSubject != host.HostSubject || rotated.Token.HostName != host.HostName {
		t.Fatalf("replacement did not adopt caller provenance: %+v", rotated.Token)
	}
	authenticated, _, err := s.AuthenticateAccessToken(ctx, rotated.Secret)
	if err != nil || authenticated.ActorID != operator.ActorID {
		t.Fatalf("replacement is not usable: %+v err=%v", authenticated, err)
	}
}

// TestRotateAdminRejectsLegacyTokenWithoutProvenance proves an owner rotating
// someone else's pre-v14 token is refused instead of minting a credential that
// authenticates as that member but always fails closed.
func TestRotateAdminRejectsLegacyTokenWithoutProvenance(t *testing.T) {
	s := setup(t)
	member := secondHuman(t, s, "member", RoleOperator)
	legacy := createToken(t, s, member, "legacy-member-token", NewAccessToken{
		Name: "legacy-member", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	host := hostIdentity(operator)
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		if provider == host.HostProvider && subject == host.HostSubject && name == host.HostName {
			return nil
		}
		return ErrDenied
	})
	_, err := s.RotateAccessToken(ctx, host, "rotate-member", DefaultWorkspace, legacy.Token.ID, AccessTokenRotation{ExpiresInDays: 7})
	requireError(t, err, ErrProvenanceRequired)
	// The old token must remain untouched so the member can still use it until
	// it expires, or create a fresh token from their own session.
	stored, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range stored {
		if token.ID == legacy.Token.ID && token.RevokedAt != 0 {
			t.Fatalf("refused rotation revoked the source token: %+v", token)
		}
	}
}

// TestRotateQuotaCountsTargetActor ensures the per-actor cap is evaluated for
// the token's actor. Counting the caller let an owner rotate past a member's
// limit.
func TestRotateQuotaCountsTargetActor(t *testing.T) {
	s := setup(t)
	member := secondHuman(t, s, "member", RoleOperator)
	ids := make([]string, 0, MaxAccessTokensPerActor)
	for index := 0; index < MaxAccessTokensPerActor; index++ {
		created := createToken(t, s, member, fmt.Sprintf("member-token-%d", index), NewAccessToken{
			Name: fmt.Sprintf("member-%d", index), Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
		})
		ids = append(ids, created.Token.ID)
	}
	host := hostIdentity(operator)
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		if provider == host.HostProvider && subject == host.HostSubject && name == host.HostName {
			return nil
		}
		return ErrDenied
	})
	_, err := s.RotateAccessToken(ctx, host, "rotate-over-quota", DefaultWorkspace, ids[0], AccessTokenRotation{ExpiresInDays: 7})
	requireError(t, err, ErrTokenLimit)
}

// TestHMACWebhookRequiresSecretStore rejects a webhook that could never verify
// a delivery, instead of creating a record that only fails with 503 later.
func TestHMACWebhookRequiresSecretStore(t *testing.T) {
	s := setup(t)
	_, err := s.CreateWebhook(ctx, operator, "hmac-no-store", "demo", NewWebhook{
		ID: "hmac-no-store", Name: "HMAC", AuthMode: WebhookAuthHMAC, CredentialRef: "hook-secret",
		AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 100,
	})
	requireError(t, err, ErrSecretStoreUnavailable)
}

// TestCredentialRefHiddenFromReadRoles keeps opaque credential references out
// of viewer/reviewer responses while owners and operators still see them.
func TestCredentialRefHiddenFromReadRoles(t *testing.T) {
	s := setupWithSecrets(t, fixedSecrets{"hook-secret": {WebhookSecret: []byte("hook-secret-value")}})
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-viewer", DefaultWorkspace,
		sshAdapterFor(22, "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"))
	adapter = must(t, adapter, err)
	if adapter.CredentialRef != "ssh-main" {
		t.Fatalf("adapter=%+v", adapter)
	}
	viewer := Principal{TenantID: operator.TenantID, ActorID: "viewer", Kind: Human}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleViewer)

	listed, err := s.Adapters(ctx, viewer, DefaultWorkspace)
	listed = must(t, listed, err)
	if len(listed) != 1 || listed[0].CredentialRef != "" {
		t.Fatalf("viewer sees credential reference: %+v", listed)
	}
	if listed[0].ID != adapter.ID || listed[0].Kind != adapter.Kind {
		t.Fatalf("redaction damaged the record: %+v", listed[0])
	}
	ownerView, err := s.Adapters(ctx, operator, DefaultWorkspace)
	ownerView = must(t, ownerView, err)
	if len(ownerView) != 1 || ownerView[0].CredentialRef != "ssh-main" {
		t.Fatalf("owner lost the credential reference: %+v", ownerView)
	}

	hook, err := s.CreateWebhook(ctx, operator, "hmac-ref", "demo", NewWebhook{
		ID: "hmac-ref", Name: "HMAC", AuthMode: WebhookAuthHMAC, CredentialRef: "hook-secret",
		AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 100,
	})
	hook = must(t, hook, err)
	hooks, err := s.Webhooks(ctx, viewer, "demo")
	hooks = must(t, hooks, err)
	if len(hooks) != 1 || hooks[0].CredentialRef != "" {
		t.Fatalf("viewer sees webhook credential reference: %+v", hooks)
	}
	if hooks[0].ID != hook.Webhook.ID || !hooks[0].Enabled {
		t.Fatalf("redaction damaged the webhook: %+v", hooks[0])
	}
}

// TestVerifierRunsOutsideThePooledConnection proves the host callback never
// runs while the store's single connection is held by a transaction. The
// callback deliberately queries the database: if a transaction were open, the
// query would wait for the connection until its own deadline.
func TestVerifierRunsOutsideThePooledConnection(t *testing.T) {
	s := setup(t)
	host := hostIdentity(operator)
	created := createToken(t, s, host, "host-token", NewAccessToken{
		Name: "host", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	s.SetActorVerifier(func(ctx context.Context, provider, subject, name string) error {
		probe, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		var one int
		return s.db.QueryRowContext(probe, `SELECT 1`).Scan(&one)
	})
	done := make(chan error, 1)
	go func() {
		_, _, err := s.AuthenticateAccessToken(ctx, created.Secret)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("host callback could not use the pool: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("authentication blocked: the transaction held the only connection while the verifier ran")
	}
}

// dbProbeResolver verifies the same invariant for webhook HMAC resolution.
type dbProbeResolver struct {
	store *Store
}

func (r *dbProbeResolver) Resolve(ctx context.Context, _ SecretScope, reference string) (Secret, error) {
	if r.store == nil {
		return Secret{}, ErrDenied
	}
	probe, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	var one int
	if err := r.store.db.QueryRowContext(probe, `SELECT 1`).Scan(&one); err != nil {
		return Secret{}, err
	}
	if reference != "hook-secret" {
		return Secret{}, ErrDenied
	}
	return Secret{WebhookSecret: []byte("super-secret-hmac-key")}, nil
}

func TestWebhookSecretResolvedOutsideThePooledConnection(t *testing.T) {
	resolver := &dbProbeResolver{}
	s := setupWithSecrets(t, resolver)
	resolver.store = s
	if _, err := s.CreateWebhook(ctx, operator, "hmac-probe", "demo", NewWebhook{
		ID: "hmac-probe", Name: "HMAC probe", AuthMode: WebhookAuthHMAC, CredentialRef: "hook-secret",
		AllowedActions: []WebhookAction{WebhookActionTaskCreate}, MaxTaskBudget: 100,
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := s.authenticateWebhook(ctx, "hmac-probe", "", hmacHeader("super-secret-hmac-key",
			`{"protocol":"harness-collab","version":"1.0","message_id":"m1","message_type":"task.create","idempotency_key":"probe","payload":{"title":"T","objective":"O","acceptance":"A","budget":10}}`),
			[]byte(`{"protocol":"harness-collab","version":"1.0","message_id":"m1","message_type":"task.create","idempotency_key":"probe","payload":{"title":"T","objective":"O","acceptance":"A","budget":10}}`))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resolver could not use the pool: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook authentication blocked: the transaction held the only connection while the resolver ran")
	}
}

func TestHostCapabilitiesReportsSecretStore(t *testing.T) {
	withoutSecrets := setup(t)
	hWithout := NewHTTPHandler(withoutSecrets, func(*http.Request) (Principal, error) { return operator, nil })
	rec := httptest.NewRecorder()
	hWithout.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities without secrets status=%d body=%s", rec.Code, rec.Body.String())
	}
	var caps HostCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil || caps.SecretStore {
		t.Fatalf("caps without secrets=%+v err=%v", caps, err)
	}

	withSecrets := setupWithSecrets(t, &dbProbeResolver{})
	hWith := NewHTTPHandler(withSecrets, func(*http.Request) (Principal, error) { return operator, nil })
	rec = httptest.NewRecorder()
	hWith.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities with secrets status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil || !caps.SecretStore {
		t.Fatalf("caps with secrets=%+v err=%v", caps, err)
	}

	hMock := NewHTTPHandler(withSecrets, func(*http.Request) (Principal, error) { return mock, nil })
	rec = httptest.NewRecorder()
	hMock.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mock capabilities status=%d want 403", rec.Code)
	}

	allowed := false
	for _, route := range HostRoutes() {
		if route.Path == "/v1/capabilities" {
			allowed = true
		}
	}
	if !allowed {
		t.Fatal("/v1/capabilities missing from HostRoutes")
	}
}

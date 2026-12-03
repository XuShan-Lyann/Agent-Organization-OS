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
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// A webhook must retain the host account that created it. Without this check a
// disabled account keeps creating tasks and messages through its old webhook.
func TestWebhookCreatorHostLifecycleAndCreateAdmission(t *testing.T) {
	s := setup(t)
	host := hostIdentity(operator)
	disabled := false
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		if disabled {
			return ErrDenied
		}
		if provider != host.HostProvider || subject != host.HostSubject || name != host.HostName {
			return ErrDenied
		}
		return nil
	})

	// A host-integrated store must not accept a webhook that cannot be tied back
	// to a re-checkable account.
	_, err := s.CreateWebhook(ctx, operator, "wh-without-host", "demo", NewWebhook{
		Name: "No host", AuthMode: WebhookAuthBearer,
		AllowedActions: []WebhookAction{WebhookActionMessageSend},
	})
	requireError(t, err, ErrDenied)

	created, err := s.CreateWebhook(ctx, host, "wh-with-host", "demo", NewWebhook{
		ID: "host-hook", Name: "Host hook", AuthMode: WebhookAuthBearer,
		AllowedActions: []WebhookAction{WebhookActionMessageSend},
	})
	created = must(t, created, err)

	server := httptest.NewServer(NewWebhookHandler(s))
	defer server.Close()
	endpoint := server.URL + WebhookPrefix + "/" + created.Webhook.ID
	resp, data := postWebhook(t, endpoint, created.Secret, "", "host-before-disable", "ping", `{"zen":"before"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("active account status=%d body=%s", resp.StatusCode, data)
	}

	disabled = true
	resp, data = postWebhook(t, endpoint, created.Secret, "", "host-after-disable", "ping", `{"zen":"after"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled account status=%d body=%s", resp.StatusCode, data)
	}
	_, _, err = s.authenticateWebhook(ctx, created.Webhook.ID, created.Secret, "", []byte(`{"zen":"after"}`))
	requireError(t, err, ErrDenied)
}

// The host callback can query the database. It must run before the write
// transaction, otherwise the store's single pooled connection deadlocks.
func TestWebhookHostVerifierRunsOutsideThePooledConnection(t *testing.T) {
	s := setup(t)
	host := hostIdentity(operator)
	created, err := s.CreateWebhook(ctx, host, "wh-probe", "demo", NewWebhook{
		ID: "verifier-probe", Name: "Verifier probe", AuthMode: WebhookAuthBearer,
		AllowedActions: []WebhookAction{WebhookActionMessageSend},
	})
	created = must(t, created, err)
	s.SetActorVerifier(func(ctx context.Context, provider, subject, name string) error {
		probe, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		var one int
		return s.db.QueryRowContext(probe, `SELECT 1`).Scan(&one)
	})

	done := make(chan error, 1)
	go func() {
		_, _, err := s.authenticateWebhook(ctx, created.Webhook.ID, created.Secret, "", []byte(`{}`))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("host callback could not use the pool: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook authentication blocked: the transaction held the only connection while the verifier ran")
	}
}

// Rows created before v19 without recoverable token provenance remain empty and
// fail closed once a host verifier is installed.
func TestLegacyWebhookWithoutProvenanceFailsClosed(t *testing.T) {
	s := setup(t)
	created, err := s.CreateWebhook(ctx, operator, "wh-legacy", "demo", NewWebhook{
		ID: "legacy-hook", Name: "Legacy hook", AuthMode: WebhookAuthBearer,
		AllowedActions: []WebhookAction{WebhookActionMessageSend},
	})
	created = must(t, created, err)
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		return nil
	})
	_, _, err = s.authenticateWebhook(ctx, created.Webhook.ID, created.Secret, "", []byte(`{}`))
	requireError(t, err, ErrDenied)
}

// v19 adds creator provenance columns and backfills them from the creator's
// newest access token. A row with no matching token stays empty.
func TestWebhookProvenanceMigrationBackfillsFromTokenHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v18.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`CREATE TABLE cc_organization(id TEXT PRIMARY KEY,name TEXT NOT NULL,owner_id TEXT NOT NULL,created_at INTEGER NOT NULL)`,
		`CREATE TABLE cc_workspace(tenant_id TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived')),version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),created_at INTEGER NOT NULL,PRIMARY KEY(tenant_id,id))`,
		`CREATE TABLE cc_project(tenant_id TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived')),version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),created_at INTEGER NOT NULL,PRIMARY KEY(tenant_id,id))`,
		`CREATE TABLE cc_access_token(tenant_id TEXT NOT NULL,id TEXT NOT NULL,workspace_id TEXT NOT NULL,actor_id TEXT NOT NULL,name TEXT NOT NULL,token_hash TEXT NOT NULL UNIQUE,hint TEXT NOT NULL,scopes TEXT NOT NULL,created_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,revoked_at INTEGER NOT NULL DEFAULT 0,last_used_at INTEGER NOT NULL DEFAULT 0,host_provider TEXT NOT NULL DEFAULT '',host_subject TEXT NOT NULL DEFAULT '',host_name TEXT NOT NULL DEFAULT '',grace_until INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(tenant_id,id))`,
		`CREATE TABLE cc_mcp_call(tenant_id TEXT NOT NULL,workspace_id TEXT NOT NULL,outcome TEXT NOT NULL,sequence INTEGER NOT NULL)`,
		`CREATE TABLE cc_webhook(tenant_id TEXT NOT NULL,project_id TEXT NOT NULL,id TEXT NOT NULL UNIQUE,workspace_id TEXT NOT NULL,name TEXT NOT NULL,auth_mode TEXT NOT NULL,secret_hash TEXT NOT NULL DEFAULT '',hint TEXT NOT NULL DEFAULT '',credential_ref TEXT NOT NULL DEFAULT '',allowed_actions TEXT NOT NULL,max_task_budget INTEGER NOT NULL DEFAULT 0,created_by TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 1,created_at INTEGER NOT NULL,disabled_at INTEGER NOT NULL DEFAULT 0,last_delivery_at INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(tenant_id,project_id,id))`,
		`INSERT INTO cc_organization(id,name,owner_id,created_at) VALUES('org-a','Organization','owner',1)`,
		`INSERT INTO cc_workspace(tenant_id,id,name,created_at) VALUES('org-a','default','Default',1)`,
		`INSERT INTO cc_project(tenant_id,id,name,created_at) VALUES('org-a','demo','Demo',1)`,
		`INSERT INTO cc_access_token(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,host_provider,host_subject,host_name) VALUES('org-a','tok-1','default','operator','old','hash-old','old','["read"]',10,999999,'openagent:basic','["admin","old"]','old-user')`,
		`INSERT INTO cc_access_token(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,host_provider,host_subject,host_name) VALUES('org-a','tok-2','default','operator','new','hash-new','new','["read"]',20,999999,'openagent:basic','["admin","new"]','new-user')`,
		`INSERT INTO cc_webhook(tenant_id,project_id,id,workspace_id,name,auth_mode,allowed_actions,max_task_budget,created_by,enabled,created_at) VALUES('org-a','demo','legacy-hook','default','Legacy','bearer_token','["message.send"]',0,'operator',1,15)`,
		`PRAGMA user_version = 18`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var provider, subject, name string
	if err := s.db.QueryRow(`SELECT creator_host_provider,creator_host_subject,creator_host_name FROM cc_webhook WHERE tenant_id='org-a' AND project_id='demo' AND id='legacy-hook'`).Scan(&provider, &subject, &name); err != nil {
		t.Fatal(err)
	}
	if provider != "openagent:basic" || subject != `["admin","new"]` || name != "new-user" {
		t.Fatalf("backfilled provenance = %q / %q / %q", provider, subject, name)
	}
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
}

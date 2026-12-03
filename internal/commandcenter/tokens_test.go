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
	"errors"
	"fmt"
	"testing"
	"time"
)

func createToken(t *testing.T, s *Store, p Principal, key string, in NewAccessToken) CreatedAccessToken {
	t.Helper()
	created, err := s.CreateAccessToken(ctx, p, key, DefaultWorkspace, in)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestAccessTokenLifecycleAndReplay(t *testing.T) {
	s := setup(t)
	created := createToken(t, s, operator, "token-create", NewAccessToken{
		Name: "ci-reader", Scopes: []AccessTokenScope{ScopeTaskCreate, ScopeRead}, ExpiresInDays: 7,
	})
	if created.Secret == "" || created.Token.Hint == "" || created.Token.ID == "" {
		t.Fatalf("incomplete token: %+v", created)
	}
	if len(created.Token.Scopes) != 2 || created.Token.Scopes[0] != ScopeRead || created.Token.Scopes[1] != ScopeTaskCreate {
		t.Fatalf("scopes not canonical: %+v", created.Token.Scopes)
	}
	var storedHash, hint string
	if err := s.db.QueryRow(`SELECT token_hash,hint FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, created.Token.ID).Scan(&storedHash, &hint); err != nil {
		t.Fatal(err)
	}
	if storedHash == created.Secret || storedHash != accessTokenHash(created.Secret) || hint == created.Secret {
		t.Fatalf("token not stored as hash/hint")
	}
	p, token, err := s.AuthenticateAccessToken(ctx, created.Secret)
	if err != nil || p != operator || token.ID != created.Token.ID || token.WorkspaceID != DefaultWorkspace {
		t.Fatalf("authenticate p=%+v token=%+v err=%v", p, token, err)
	}
	if token.LastUsedAt == 0 {
		t.Fatal("last_used_at not updated")
	}
	list, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	if err != nil || len(list) != 1 || list[0].ID != created.Token.ID {
		t.Fatalf("list=%+v err=%v", list, err)
	}

	replay := createToken(t, s, operator, "token-create", NewAccessToken{
		Name: "ci-reader", Scopes: []AccessTokenScope{ScopeTaskCreate, ScopeRead}, ExpiresInDays: 7,
	})
	if replay.Token.ID != created.Token.ID || replay.Secret != "" {
		t.Fatalf("replay leaked secret or changed id: %+v", replay)
	}
	_, err = s.CreateAccessToken(ctx, operator, "token-create", DefaultWorkspace, NewAccessToken{
		Name: "different", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	requireError(t, err, ErrConflict)

	revoked, err := s.RevokeAccessToken(ctx, operator, "token-revoke", DefaultWorkspace, created.Token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.RevokedAt == 0 {
		t.Fatalf("not revoked: %+v", revoked)
	}
	_, _, err = s.AuthenticateAccessToken(ctx, created.Secret)
	requireError(t, err, ErrDenied)
}

func TestAccessTokenExpiryAndMembershipRevocation(t *testing.T) {
	s := setup(t)
	member := secondHuman(t, s, "member", RoleOperator)
	created := createToken(t, s, member, "member-token", NewAccessToken{
		Name: "member", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 1,
	})
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != nil {
		t.Fatal(err)
	}
	original := s.now
	s.now = func() time.Time { return original().Add(48 * time.Hour) }
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != ErrDenied {
		t.Fatalf("expired token err=%v", err)
	}
	s.now = original

	created = createToken(t, s, member, "member-token-2", NewAccessToken{
		Name: "member-2", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	if _, err := s.SetWorkspaceRole(ctx, operator, "remove-member", DefaultWorkspace, member.ActorID, RoleNone); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != ErrDenied {
		t.Fatalf("removed member token err=%v", err)
	}
}

func TestAccessTokenIdempotencyIsWorkspaceBound(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateWorkspace(ctx, operator, "private-workspace", "private", "Private"); err != nil {
		t.Fatal(err)
	}
	first := createToken(t, s, operator, "shared-key", NewAccessToken{
		Name: "default", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	if first.Token.WorkspaceID != DefaultWorkspace {
		t.Fatalf("first workspace=%q", first.Token.WorkspaceID)
	}
	_, err := s.CreateAccessToken(ctx, operator, "shared-key", "private", NewAccessToken{
		Name: "private", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	requireError(t, err, ErrConflict)
	list, err := s.AccessTokens(ctx, operator, "private")
	if err != nil || len(list) != 0 {
		t.Fatalf("private tokens leaked across workspace: %+v err=%v", list, err)
	}
}

func TestAccessTokenHostAccountLifecycle(t *testing.T) {
	s := setup(t)
	hostless := createToken(t, s, operator, "hostless-token", NewAccessToken{
		Name: "hostless", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	host := operator
	host.HostProvider, host.HostSubject, host.HostName = "openagent:basic", `["admin","user-1","2026-01-01T00:00:00Z"]`, "runtime-user"
	active := true
	var verified int
	s.SetActorVerifier(func(_ context.Context, provider, subject, name string) error {
		verified++
		if !active || provider != host.HostProvider || subject != host.HostSubject || name != host.HostName {
			return ErrDenied
		}
		return nil
	})
	created := createToken(t, s, host, "host-token", NewAccessToken{
		Name: "host", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	if created.Token.HostProvider != host.HostProvider || created.Token.HostSubject != host.HostSubject || created.Token.HostName != host.HostName {
		t.Fatalf("host identity not persisted: %+v", created.Token)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != nil || verified != 1 {
		t.Fatalf("active host auth err=%v verified=%d", err, verified)
	}
	active = false
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); !errors.Is(err, ErrDenied) {
		t.Fatalf("disabled host token err=%v", err)
	}

	// A token minted before the verifier was installed, or with missing host
	// provenance, must fail closed rather than fall back to membership alone.
	if _, _, err := s.AuthenticateAccessToken(ctx, hostless.Secret); !errors.Is(err, ErrDenied) {
		t.Fatalf("hostless token err=%v", err)
	}
	if _, err := s.CreateAccessToken(ctx, operator, "new-hostless", DefaultWorkspace, NewAccessToken{
		Name: "hostless", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	}); !errors.Is(err, ErrDenied) {
		t.Fatalf("new hostless token err=%v", err)
	}
}

func TestAccessTokenBoundariesAndListing(t *testing.T) {
	s := setup(t)
	member := secondHuman(t, s, "member", RoleViewer)
	if _, err := s.CreateAccessToken(ctx, member, "bad-scope", DefaultWorkspace, NewAccessToken{
		Name: "bad", Scopes: []AccessTokenScope{"admin"}, ExpiresInDays: 7,
	}); err != ErrInvalid {
		t.Fatalf("bad scope err=%v", err)
	}
	if _, err := s.CreateAccessToken(ctx, member, "bad-days", DefaultWorkspace, NewAccessToken{
		Name: "bad", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 0,
	}); err != ErrInvalid {
		t.Fatalf("bad days err=%v", err)
	}
	for i := 0; i < MaxAccessTokensPerActor; i++ {
		createToken(t, s, member, "member-"+string(rune('a'+i)), NewAccessToken{
			Name: "member", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
		})
	}
	if _, err := s.CreateAccessToken(ctx, member, "member-limit", DefaultWorkspace, NewAccessToken{
		Name: "limit", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	}); err != ErrTokenLimit {
		t.Fatalf("limit err=%v", err)
	}
	ownerList, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	if err != nil || len(ownerList) != MaxAccessTokensPerActor {
		t.Fatalf("owner list=%d err=%v", len(ownerList), err)
	}
	memberList, err := s.AccessTokens(ctx, member, DefaultWorkspace)
	if err != nil || len(memberList) != MaxAccessTokensPerActor {
		t.Fatalf("member list=%d err=%v", len(memberList), err)
	}
	other := secondHuman(t, s, "other", RoleViewer)
	otherList, err := s.AccessTokens(ctx, other, DefaultWorkspace)
	if err != nil || len(otherList) != 0 {
		t.Fatalf("other list=%+v err=%v", otherList, err)
	}
	encoded, err := json.Marshal(otherList)
	if err != nil || string(encoded) != "[]" {
		t.Fatalf("empty list json=%s err=%v", encoded, err)
	}
	if _, err := s.RevokeAccessToken(ctx, other, "other-revoke", DefaultWorkspace, memberList[0].ID); err != ErrDenied {
		t.Fatalf("cross-actor revoke err=%v", err)
	}
}

func TestAccessTokenHistoryPruningKeepsCurrentAndAudited(t *testing.T) {
	s := setup(t)
	legacyID := func(i int) string { return fmt.Sprintf("legacy-%03d", i) }
	for i := 0; i < MaxAccessTokenHistory+5; i++ {
		id := legacyID(i)
		if _, err := s.db.Exec(`INSERT INTO cc_access_token
			(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, id, DefaultWorkspace, operator.ActorID, "legacy",
			accessTokenHash("legacy-"+id), "0000", `["read"]`, 1, 2, 3); err != nil {
			t.Fatal(err)
		}
	}
	audited, pruned := legacyID(0), legacyID(1)
	if _, err := s.db.Exec(`INSERT INTO cc_mcp_call
		(tenant_id,token_id,workspace_id,actor_id,tool,outcome,created_at)
		VALUES (?,?,?,?,?,?,?)`,
		operator.TenantID, audited, DefaultWorkspace, operator.ActorID, "workspace.get", "ok", 1); err != nil {
		t.Fatal(err)
	}
	recent := "recent-revoked"
	if _, err := s.db.Exec(`INSERT INTO cc_access_token
		(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		operator.TenantID, recent, DefaultWorkspace, operator.ActorID, "recent",
		accessTokenHash("recent"), "0000", `["read"]`, s.now().Unix()-10*86400, s.now().Unix()+3600, s.now().Unix()); err != nil {
		t.Fatal(err)
	}
	created := createToken(t, s, operator, "after-history-prune", NewAccessToken{
		Name: "current", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	var keptAudited, keptPruned, keptCurrent, keptRecent, total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, audited).Scan(&keptAudited); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, pruned).Scan(&keptPruned); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, created.Token.ID).Scan(&keptCurrent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, recent).Scan(&keptRecent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND workspace_id=?`, operator.TenantID, DefaultWorkspace).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if keptAudited != 1 || keptCurrent != 1 || keptPruned != 0 || keptRecent != 1 {
		t.Fatalf("prune kept audited=%d current=%d pruned=%d recent=%d", keptAudited, keptCurrent, keptPruned, keptRecent)
	}
	if total != 3 {
		t.Fatalf("age retention left %d rows, want audited+recent+current", total)
	}
}

func TestAccessTokenListingKeepsOldActiveTokens(t *testing.T) {
	s := setup(t)
	for i := 0; i < MaxAccessTokenHistory+5; i++ {
		id := fmt.Sprintf("revoked-%03d", i)
		if _, err := s.db.Exec(`INSERT INTO cc_access_token
			(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, id, DefaultWorkspace, operator.ActorID, "revoked",
			accessTokenHash("revoked-"+id), "0000", `["read"]`, s.now().Unix()+int64(i), s.now().Unix()+3600, 1); err != nil {
			t.Fatal(err)
		}
	}
	active := "active-old"
	if _, err := s.db.Exec(`INSERT INTO cc_access_token
		(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		operator.TenantID, active, DefaultWorkspace, operator.ActorID, "active",
		accessTokenHash("active-old"), "0000", `["read"]`, 1, s.now().Unix()+3600, 0); err != nil {
		t.Fatal(err)
	}
	list, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, token := range list {
		if token.ID == active {
			found = true
		}
	}
	if !found {
		t.Fatalf("active token hidden by history cap: %+v", list)
	}
}

func TestAccessTokenMCPCallAudit(t *testing.T) {
	s := setup(t)
	created := createToken(t, s, operator, "audit-token", NewAccessToken{
		Name: "audit", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	p, token, err := s.AuthenticateAccessToken(ctx, created.Secret)
	if err != nil {
		t.Fatal(err)
	}
	sequence, err := s.beginMCPCall(ctx, p, token, "workspace.get", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.finishMCPCall(ctx, p.TenantID, sequence, ""); err != nil {
		t.Fatal(err)
	}
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) != 1 || calls[0].Outcome != "ok" || calls[0].Tool != "workspace.get" || calls[0].TokenID != token.ID {
		t.Fatalf("calls=%+v err=%v", calls, err)
	}
	if _, err := s.MCPCalls(ctx, secondHuman(t, s, "auditor", RoleOperator), DefaultWorkspace); err != ErrDenied {
		t.Fatalf("non-owner audit err=%v", err)
	}
}

func TestMCPCallAuditSurvivesCanceledContext(t *testing.T) {
	s := setup(t)
	created := createToken(t, s, operator, "audit-cancel", NewAccessToken{
		Name: "audit", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	p, token, err := s.AuthenticateAccessToken(ctx, created.Secret)
	if err != nil {
		t.Fatal(err)
	}
	callCtx, cancel := context.WithCancel(ctx)
	sequence, err := s.beginMCPCall(callCtx, p, token, "events.list", "")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := s.finishMCPCall(callCtx, p.TenantID, sequence, "timeout"); err != nil {
		t.Fatalf("finish canceled audit: %v", err)
	}
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) != 1 || calls[0].Outcome != "error" || calls[0].ErrorCode != "timeout" {
		t.Fatalf("calls=%+v err=%v", calls, err)
	}
	if err := s.finishMCPCall(ctx, p.TenantID, sequence+999, "timeout"); err == nil {
		t.Fatal("missing audit row was silently accepted")
	}
}

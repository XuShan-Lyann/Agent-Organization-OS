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
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// External MCP clients authenticate with a workspace-scoped personal access
// token. The token is an identity reference, not a capability: every call
// re-reads current organization membership, workspace role, project scope and
// budget, so removing a member or revoking a token takes effect immediately.
// Only a SHA-256 hash and a four-character hint are stored; the plaintext is
// returned exactly once at creation.
const (
	AccessTokenPrefix           = "ccpat_"
	MaxAccessTokensPerWorkspace = 20
	MaxAccessTokensPerActor     = 5
	// MaxAccessTokenHistory bounds the management list only. Retention is
	// age-based (AuditTokenRetentionDays) so a burst of rotations cannot delete
	// token metadata younger than the documented window.
	MaxAccessTokenHistory   = 100
	MaxAccessTokenNameBytes = 100
	MinAccessTokenDays      = 1
	MaxAccessTokenDays      = 365
	// AccessTokenExpiryWarningDays is the server-side threshold used by the
	// management list. Clients must not compute their own local-time warning.
	AccessTokenExpiryWarningDays = 7
	DefaultRotateGraceSeconds    = 60
	MaxRotateGraceSeconds        = 300
	MaxMCPAuditRows              = 500
	// AuditMCPCallRetentionDays is the hot window for cc_mcp_call. Older rows
	// move to cc_mcp_call_archive instead of being deleted outright.
	AuditMCPCallRetentionDays = 180
	// AuditTokenRetentionDays bounds token metadata after it is no longer active
	// and no longer referenced by a hot audit row. Archived audit rows keep a
	// token hint, so cold evidence remains readable without permanent metadata.
	AuditTokenRetentionDays = 365
)

// ActorVerifier re-reads the host account that created a personal access
// token. The provider/subject pair is the immutable identity captured by the
// host session; name is the provider lookup key. Any error is treated as an
// authentication failure so a disabled, deleted, or replaced account cannot
// keep using a previously issued token.
type ActorVerifier func(ctx context.Context, provider, subject, name string) error

// SetActorVerifier installs the host-account lifecycle check. It is intended
// to be called once during host startup, before the store begins serving.
func (s *Store) SetActorVerifier(verify ActorVerifier) {
	s.actorVerifier = verify
}

type AccessTokenScope string

const (
	ScopeRead        AccessTokenScope = "read"
	ScopeTaskCreate  AccessTokenScope = "task.create"
	ScopeMessageSend AccessTokenScope = "message.send"
)

var accessTokenScopeOrder = []AccessTokenScope{ScopeRead, ScopeTaskCreate, ScopeMessageSend}

func (s AccessTokenScope) valid() bool {
	for _, candidate := range accessTokenScopeOrder {
		if s == candidate {
			return true
		}
	}
	return false
}

type AccessToken struct {
	ID          string             `json:"id"`
	WorkspaceID string             `json:"workspace_id"`
	ActorID     string             `json:"actor_id"`
	Name        string             `json:"name"`
	Hint        string             `json:"hint"`
	Scopes      []AccessTokenScope `json:"scopes"`
	CreatedAt   int64              `json:"created_at"`
	ExpiresAt   int64              `json:"expires_at"`
	RevokedAt   int64              `json:"revoked_at,omitempty"`
	LastUsedAt  int64              `json:"last_used_at,omitempty"`
	GraceUntil  int64              `json:"grace_until,omitempty"`

	// Derived from the server clock when the management list is built. They
	// are not stored and are deliberately absent from idempotency receipts.
	ExpiresInDays int64 `json:"expires_in_days,omitempty"`
	ExpiringSoon  bool  `json:"expiring_soon,omitempty"`

	// Host identity is internal credential provenance. It is intentionally not
	// serialized to API clients or idempotency receipts.
	HostProvider string `json:"-"`
	HostSubject  string `json:"-"`
	HostName     string `json:"-"`
}

func (t AccessToken) HasScope(scope AccessTokenScope) bool {
	for _, candidate := range t.Scopes {
		if candidate == scope {
			return true
		}
	}
	return false
}

func (t AccessToken) Active(now int64) bool {
	return t.RevokedAt == 0 && t.ExpiresAt > now
}

// Usable includes the bounded window after rotation. A rotated secret is
// accepted only while both its own expiry and the grace deadline are valid;
// every other check (host account, membership, role) still runs.
func (t AccessToken) Usable(now int64) bool {
	if t.ExpiresAt <= now {
		return false
	}
	if t.RevokedAt == 0 {
		return true
	}
	return t.GraceUntil > now
}

type AccessTokenRotation struct {
	ExpiresInDays int  `json:"expires_in_days"`
	GraceSeconds  *int `json:"grace_seconds,omitempty"`
}

func (in AccessTokenRotation) grace() int {
	if in.GraceSeconds == nil {
		return DefaultRotateGraceSeconds
	}
	return *in.GraceSeconds
}

func annotateAccessToken(token *AccessToken, now int64) {
	if !token.Active(now) {
		return
	}
	remaining := token.ExpiresAt - now
	token.ExpiresInDays = remaining / 86400
	if remaining%86400 != 0 {
		token.ExpiresInDays++
	}
	token.ExpiringSoon = remaining <= int64(AccessTokenExpiryWarningDays)*86400
}

type NewAccessToken struct {
	ID            string             `json:"id,omitempty"`
	Name          string             `json:"name"`
	Scopes        []AccessTokenScope `json:"scopes"`
	ExpiresInDays int                `json:"expires_in_days"`
}

// CreatedAccessToken carries the one-time plaintext secret. The secret is not
// part of the idempotency receipt: a replay returns an empty secret rather than
// keeping a recoverable credential in the command log.
type CreatedAccessToken struct {
	Token  AccessToken `json:"token"`
	Secret string      `json:"secret,omitempty"`
}

type MCPCall struct {
	Sequence    int64  `json:"sequence"`
	TokenID     string `json:"token_id"`
	WorkspaceID string `json:"workspace_id"`
	ActorID     string `json:"actor_id"`
	Tool        string `json:"tool"`
	ProjectID   string `json:"project_id,omitempty"`
	Outcome     string `json:"outcome"`
	ErrorCode   string `json:"error_code,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

func canonicalScopes(in []AccessTokenScope) ([]AccessTokenScope, error) {
	if len(in) == 0 {
		return nil, ErrInvalid
	}
	seen := make(map[AccessTokenScope]bool, len(in))
	for _, scope := range in {
		if !scope.valid() {
			return nil, ErrInvalid
		}
		seen[scope] = true
	}
	out := make([]AccessTokenScope, 0, len(seen))
	for _, scope := range accessTokenScopeOrder {
		if seen[scope] {
			out = append(out, scope)
		}
	}
	return out, nil
}

func encodeScopes(scopes []AccessTokenScope) (string, error) {
	data, err := json.Marshal(scopes)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeScopes(value string) ([]AccessTokenScope, error) {
	var scopes []AccessTokenScope
	if err := json.Unmarshal([]byte(value), &scopes); err != nil {
		return nil, err
	}
	return canonicalScopes(scopes)
}

func newAccessTokenSecret() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return AccessTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func accessTokenHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func requireWorkspaceOwner(ctx context.Context, tx *sql.Tx, p Principal, workspace string) error {
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return err
	}
	if role != RoleOwner {
		return ErrDenied
	}
	return nil
}

// CreateAccessToken is self-service for any current workspace member. A token
// acts as its creator, so it can never be minted for someone else. Scope is an
// additional filter, not an escalation: a viewer token with task.create still
// fails the write-permission check in the store. The per-actor limit applies to
// every member, including owners; only an owner can see other members' tokens.
func (s *Store) CreateAccessToken(ctx context.Context, p Principal, key, workspace string, in NewAccessToken) (CreatedAccessToken, error) {
	if err := authorize(p, Human); err != nil {
		return CreatedAccessToken{}, err
	}
	if !validID(workspace) || !validText(in.Name, MaxAccessTokenNameBytes) ||
		in.ExpiresInDays < MinAccessTokenDays || in.ExpiresInDays > MaxAccessTokenDays ||
		in.ID != "" && !validID(in.ID) {
		return CreatedAccessToken{}, ErrInvalid
	}
	scopes, err := canonicalScopes(in.Scopes)
	if err != nil {
		return CreatedAccessToken{}, err
	}
	encodedScopes, err := encodeScopes(scopes)
	if err != nil {
		return CreatedAccessToken{}, err
	}
	if s.actorVerifier != nil && (!validText(p.HostProvider, 500) || !validText(p.HostSubject, 500) || !validText(p.HostName, 100)) {
		// A host-integrated store must never mint a token that cannot be tied
		// back to a re-checkable host account.
		return CreatedAccessToken{}, ErrDenied
	}
	var secret string
	payload := struct {
		Workspace string
		Token     NewAccessToken
	}{workspace, in}
	record, replayed, err := mutateReplay(ctx, s, p, key, "access_token.create", payload,
		func(tx *sql.Tx) error { return requireWorkspace(ctx, tx, p, workspace, readPermission) },
		func(tx *sql.Tx) (AccessToken, error) {
			now := s.now().Unix()
			active, err := countValue(ctx, tx, `SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND workspace_id=? AND revoked_at=0 AND expires_at>?`, p.TenantID, workspace, now)
			if err != nil {
				return AccessToken{}, err
			}
			if active >= MaxAccessTokensPerWorkspace {
				return AccessToken{}, ErrTokenLimit
			}
			mine, err := countValue(ctx, tx, `SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND workspace_id=? AND actor_id=? AND revoked_at=0 AND expires_at>?`, p.TenantID, workspace, p.ActorID, now)
			if err != nil {
				return AccessToken{}, err
			}
			if mine >= MaxAccessTokensPerActor {
				return AccessToken{}, ErrTokenLimit
			}
			id := in.ID
			if id == "" {
				id, err = newID()
				if err != nil {
					return AccessToken{}, err
				}
			}
			secret, err = newAccessTokenSecret()
			if err != nil {
				return AccessToken{}, err
			}
			token := AccessToken{
				ID:           id,
				WorkspaceID:  workspace,
				ActorID:      p.ActorID,
				Name:         strings.TrimSpace(in.Name),
				Hint:         secret[len(secret)-4:],
				Scopes:       scopes,
				CreatedAt:    now,
				ExpiresAt:    now + int64(in.ExpiresInDays)*86400,
				HostProvider: p.HostProvider,
				HostSubject:  p.HostSubject,
				HostName:     p.HostName,
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_access_token(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,host_provider,host_subject,host_name,grace_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
				p.TenantID, token.ID, workspace, p.ActorID, token.Name, accessTokenHash(secret), token.Hint, encodedScopes, token.CreatedAt, token.ExpiresAt, token.HostProvider, token.HostSubject, token.HostName); err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return AccessToken{}, ErrConflict
				}
				return AccessToken{}, err
			}
			if err := pruneAccessTokenHistory(ctx, tx, p.TenantID, workspace, token.ID, now); err != nil {
				return AccessToken{}, err
			}
			detail, _ := json.Marshal(map[string]any{"scopes": scopes, "expires_at": token.ExpiresAt})
			if err := s.governanceEvent(ctx, tx, p, workspace, token.ID, "access_token.created", string(detail)); err != nil {
				return AccessToken{}, err
			}
			return token, nil
		})
	if err != nil {
		return CreatedAccessToken{}, err
	}
	if replayed {
		secret = ""
	}
	return CreatedAccessToken{Token: record, Secret: secret}, nil
}

func (s *Store) AccessTokens(ctx context.Context, p Principal, workspace string) ([]AccessToken, error) {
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
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return nil, err
	}
	now := s.now().Unix()
	const tokenListColumns = `SELECT id,workspace_id,actor_id,name,hint,scopes,created_at,expires_at,revoked_at,last_used_at,host_provider,host_subject,host_name,grace_until FROM cc_access_token`
	query := tokenListColumns + ` WHERE tenant_id=? AND workspace_id=? AND actor_id=? ORDER BY CASE WHEN revoked_at=0 AND expires_at>? THEN 0 ELSE 1 END, created_at DESC,id DESC LIMIT ?`
	args := []any{p.TenantID, workspace, p.ActorID, now, MaxAccessTokenHistory}
	if role == RoleOwner {
		query = tokenListColumns + ` WHERE tenant_id=? AND workspace_id=? ORDER BY CASE WHEN revoked_at=0 AND expires_at>? THEN 0 ELSE 1 END, created_at DESC,id DESC LIMIT ?`
		args = []any{p.TenantID, workspace, now, MaxAccessTokenHistory}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AccessToken, 0)
	for rows.Next() {
		var token AccessToken
		var scopes string
		if err := rows.Scan(&token.ID, &token.WorkspaceID, &token.ActorID, &token.Name, &token.Hint, &scopes, &token.CreatedAt, &token.ExpiresAt, &token.RevokedAt, &token.LastUsedAt, &token.HostProvider, &token.HostSubject, &token.HostName, &token.GraceUntil); err != nil {
			return nil, err
		}
		if token.Scopes, err = decodeScopes(scopes); err != nil {
			return nil, err
		}
		annotateAccessToken(&token, now)
		out = append(out, token)
	}
	return out, rows.Err()
}

// pruneAccessTokenHistory removes revoked/expired token metadata only after the
// 365-day retention window and without breaking the MCP audit foreign key. The
// current token and any token that already has a hot audit row are kept; count
// is not a deletion trigger, so recent rotations cannot shorten the window.
func pruneAccessTokenHistory(ctx context.Context, tx *sql.Tx, tenant, workspace, keep string, now int64) error {
	cutoff := now - int64(AuditTokenRetentionDays)*86400
	_, err := tx.ExecContext(ctx, `DELETE FROM cc_access_token
		WHERE tenant_id=? AND workspace_id=? AND id<>? AND (revoked_at>0 OR expires_at<=?)
		AND created_at<?
		AND NOT EXISTS (SELECT 1 FROM cc_mcp_call WHERE cc_mcp_call.tenant_id=cc_access_token.tenant_id AND cc_mcp_call.token_id=cc_access_token.id)`,
		tenant, workspace, keep, now, cutoff)
	return err
}

// RevokeAccessToken is idempotent: revoking an already revoked token returns
// the original record without creating a second governance event.
func (s *Store) RevokeAccessToken(ctx context.Context, p Principal, key, workspace, id string) (AccessToken, error) {
	if err := authorize(p, Human); err != nil {
		return AccessToken{}, err
	}
	if !validID(workspace) || !validID(id) {
		return AccessToken{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "access_token.revoke", map[string]string{"workspace": workspace, "id": id},
		func(tx *sql.Tx) error {
			if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
				return err
			}
			token, err := readAccessToken(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return err
			}
			if token.ActorID != p.ActorID {
				return requireWorkspaceOwner(ctx, tx, p, workspace)
			}
			return nil
		},
		func(tx *sql.Tx) (AccessToken, error) {
			token, err := readAccessToken(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return AccessToken{}, err
			}
			if token.RevokedAt != 0 {
				// A rotated token is already revoked but may still be inside its
				// grace window. Revoking it must end that window immediately;
				// otherwise the caller receives a success while the old secret
				// remains usable until grace_until.
				if token.GraceUntil == 0 {
					return token, nil
				}
				if _, err := tx.ExecContext(ctx, `UPDATE cc_access_token SET grace_until=0 WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id); err != nil {
					return AccessToken{}, err
				}
				token.GraceUntil = 0
				return token, nil
			}
			now := s.now().Unix()
			if _, err := tx.ExecContext(ctx, `UPDATE cc_access_token SET revoked_at=?, grace_until=0 WHERE tenant_id=? AND workspace_id=? AND id=?`, now, p.TenantID, workspace, id); err != nil {
				return AccessToken{}, err
			}
			if err := pruneAccessTokenHistory(ctx, tx, p.TenantID, workspace, id, now); err != nil {
				return AccessToken{}, err
			}
			token.RevokedAt = now
			token.GraceUntil = 0
			if err := s.governanceEvent(ctx, tx, p, workspace, id, "access_token.revoked", ""); err != nil {
				return AccessToken{}, err
			}
			return token, nil
		})
}

// RotateAccessToken issues a replacement secret for an active token and
// revokes the old one with a bounded grace window. The old secret is accepted
// only until grace_until and remains subject to the same host-account,
// membership, role and scope checks on every call. The plaintext replacement
// is returned once; an idempotent replay returns an empty secret.
func (s *Store) RotateAccessToken(ctx context.Context, p Principal, key, workspace, id string, in AccessTokenRotation) (CreatedAccessToken, error) {
	if err := authorize(p, Human); err != nil {
		return CreatedAccessToken{}, err
	}
	if !validID(workspace) || !validID(id) ||
		in.ExpiresInDays < MinAccessTokenDays || in.ExpiresInDays > MaxAccessTokenDays {
		return CreatedAccessToken{}, ErrInvalid
	}
	grace := in.grace()
	if grace < 0 || grace > MaxRotateGraceSeconds {
		return CreatedAccessToken{}, ErrInvalid
	}
	if s.actorVerifier != nil && (!validText(p.HostProvider, 500) || !validText(p.HostSubject, 500) || !validText(p.HostName, 100)) {
		return CreatedAccessToken{}, ErrDenied
	}
	var secret string
	payload := struct {
		Workspace string
		ID        string
		Rotation  AccessTokenRotation
	}{workspace, id, in}
	record, replayed, err := mutateReplay(ctx, s, p, key, "access_token.rotate", payload,
		func(tx *sql.Tx) error {
			if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
				return err
			}
			old, err := readAccessToken(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return err
			}
			if old.ActorID != p.ActorID {
				return requireWorkspaceOwner(ctx, tx, p, workspace)
			}
			return nil
		},
		func(tx *sql.Tx) (AccessToken, error) {
			now := s.now().Unix()
			old, err := readAccessToken(ctx, tx, p.TenantID, workspace, id)
			if err != nil {
				return AccessToken{}, err
			}
			if !old.Active(now) {
				return AccessToken{}, ErrConflict
			}
			// Tokens in a grace window still occupy the quota until the
			// window closes; rotation must not bypass the cap.
			active, err := countValue(ctx, tx, `SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND workspace_id=? AND expires_at>? AND (revoked_at=0 OR grace_until>?)`, p.TenantID, workspace, now, now)
			if err != nil {
				return AccessToken{}, err
			}
			if active >= MaxAccessTokensPerWorkspace {
				return AccessToken{}, ErrTokenLimit
			}
			// The per-actor cap belongs to the token's actor, not to whoever runs
			// the rotation. Counting the caller let an owner rotate a member's token
			// even when that member was already at the cap.
			mine, err := countValue(ctx, tx, `SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND workspace_id=? AND actor_id=? AND expires_at>? AND (revoked_at=0 OR grace_until>?)`, p.TenantID, workspace, old.ActorID, now, now)
			if err != nil {
				return AccessToken{}, err
			}
			if mine >= MaxAccessTokensPerActor {
				return AccessToken{}, ErrTokenLimit
			}
			newID, err := newID()
			if err != nil {
				return AccessToken{}, err
			}
			secret, err = newAccessTokenSecret()
			if err != nil {
				return AccessToken{}, err
			}
			replacement := AccessToken{
				ID:           newID,
				WorkspaceID:  workspace,
				ActorID:      old.ActorID,
				Name:         old.Name,
				Hint:         secret[len(secret)-4:],
				Scopes:       old.Scopes,
				CreatedAt:    now,
				ExpiresAt:    now + int64(in.ExpiresInDays)*86400,
				HostProvider: old.HostProvider,
				HostSubject:  old.HostSubject,
				HostName:     old.HostName,
			}
			// v14 tokens predate host provenance. Copying an empty provenance into
			// the replacement mints a token that fails closed on every later call,
			// so the rotation either adopts the (already verified) caller identity
			// for a self-rotation, or refuses an administrator rotation outright.
			if s.actorVerifier != nil && (!validText(old.HostProvider, 500) || !validText(old.HostSubject, 500) || !validText(old.HostName, 100)) {
				if old.ActorID != p.ActorID {
					return AccessToken{}, ErrProvenanceRequired
				}
				replacement.HostProvider, replacement.HostSubject, replacement.HostName = p.HostProvider, p.HostSubject, p.HostName
			}
			encodedScopes, err := encodeScopes(replacement.Scopes)
			if err != nil {
				return AccessToken{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_access_token(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,host_provider,host_subject,host_name,grace_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
				p.TenantID, replacement.ID, workspace, replacement.ActorID, replacement.Name, accessTokenHash(secret), replacement.Hint, encodedScopes, replacement.CreatedAt, replacement.ExpiresAt, replacement.HostProvider, replacement.HostSubject, replacement.HostName); err != nil {
				return AccessToken{}, err
			}
			graceUntil := now + int64(grace)
			if _, err := tx.ExecContext(ctx, `UPDATE cc_access_token SET revoked_at=?,grace_until=? WHERE tenant_id=? AND workspace_id=? AND id=?`, now, graceUntil, p.TenantID, workspace, id); err != nil {
				return AccessToken{}, err
			}
			if err := pruneAccessTokenHistory(ctx, tx, p.TenantID, workspace, replacement.ID, now); err != nil {
				return AccessToken{}, err
			}
			detail, _ := json.Marshal(map[string]any{"rotated_from": id, "grace_until": graceUntil, "expires_at": replacement.ExpiresAt})
			if err := s.governanceEvent(ctx, tx, p, workspace, replacement.ID, "access_token.rotated", string(detail)); err != nil {
				return AccessToken{}, err
			}
			// An owner rotating another actor's token mints a credential that
			// authenticates as that actor. Keep the capability (it is documented)
			// but leave an explicit, separately queryable audit trail.
			if old.ActorID != p.ActorID {
				attribution, _ := json.Marshal(map[string]any{"actor_id": old.ActorID, "rotated_by": p.ActorID, "rotated_from": id})
				if err := s.governanceEvent(ctx, tx, p, workspace, replacement.ID, "access_token.rotated_by_admin", string(attribution)); err != nil {
					return AccessToken{}, err
				}
			}
			return replacement, nil
		})
	if err != nil {
		return CreatedAccessToken{}, err
	}
	if replayed {
		secret = ""
	}
	return CreatedAccessToken{Token: record, Secret: secret}, nil
}

// AuthenticateAccessToken exchanges a plaintext bearer token for the acting
// human principal. The row read, host actor verification and membership
// re-check are deliberately ordered so that no database transaction (and with
// it the single pooled connection) is held across the host callback.
//
// Every failure is ErrDenied so callers cannot probe token existence, expiry or
// revocation separately.
func (s *Store) AuthenticateAccessToken(ctx context.Context, secret string) (Principal, AccessToken, error) {
	if !strings.HasPrefix(secret, AccessTokenPrefix) || len(secret) < 40 || len(secret) > 200 {
		return Principal{}, AccessToken{}, ErrDenied
	}
	tenant, token, err := readAccessTokenByHash(ctx, s.db, accessTokenHash(secret))
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, AccessToken{}, ErrDenied
	}
	if err != nil {
		return Principal{}, AccessToken{}, err
	}
	p := Principal{TenantID: tenant, ActorID: token.ActorID, Kind: Human}
	if !token.Usable(s.now().Unix()) {
		return Principal{}, AccessToken{}, ErrDenied
	}
	// A workspace membership row is not enough: the host account that created
	// the credential may have been disabled, deleted or replaced. Re-read that
	// account through the host callback before accepting the token. The callback
	// can be arbitrarily slow, so it runs without a transaction or connection.
	if s.actorVerifier != nil {
		if !validText(token.HostProvider, 500) || !validText(token.HostSubject, 500) || !validText(token.HostName, 100) {
			return Principal{}, AccessToken{}, ErrDenied
		}
		if err := s.actorVerifier(ctx, token.HostProvider, token.HostSubject, token.HostName); err != nil {
			return Principal{}, AccessToken{}, ErrDenied
		}
		p.HostProvider, p.HostSubject, p.HostName = token.HostProvider, token.HostSubject, token.HostName
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Principal{}, AccessToken{}, err
	}
	defer tx.Rollback()
	// The row may have been revoked, rotated, expired or rebound while the host
	// callback ran. Re-check the security-relevant columns before accepting it.
	var expiresAt, revokedAt, graceUntil int64
	if err := tx.QueryRowContext(ctx, `SELECT expires_at,revoked_at,grace_until FROM cc_access_token WHERE tenant_id=? AND id=?`, tenant, token.ID).
		Scan(&expiresAt, &revokedAt, &graceUntil); errors.Is(err, sql.ErrNoRows) {
		return Principal{}, AccessToken{}, ErrDenied
	} else if err != nil {
		return Principal{}, AccessToken{}, err
	}
	if expiresAt != token.ExpiresAt || revokedAt != token.RevokedAt || graceUntil != token.GraceUntil {
		return Principal{}, AccessToken{}, ErrDenied
	}
	if _, err := workspaceRole(ctx, tx, p, token.WorkspaceID); err != nil {
		if errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound) {
			return Principal{}, AccessToken{}, ErrDenied
		}
		return Principal{}, AccessToken{}, err
	}
	now := s.now().Unix()
	if token.LastUsedAt == 0 || now-token.LastUsedAt >= 60 {
		if _, err := tx.ExecContext(ctx, `UPDATE cc_access_token SET last_used_at=? WHERE tenant_id=? AND id=?`, now, tenant, token.ID); err != nil {
			return Principal{}, AccessToken{}, err
		}
		token.LastUsedAt = now
	}
	if err := tx.Commit(); err != nil {
		return Principal{}, AccessToken{}, err
	}
	return p, token, nil
}

// rowQueryer is satisfied by *sql.DB and *sql.Tx, letting token lookup run both
// inside and outside a transaction without duplicating the scan.
type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readAccessTokenByHash(ctx context.Context, q rowQueryer, hash string) (string, AccessToken, error) {
	var token AccessToken
	var scopes string
	var tenant string
	err := q.QueryRowContext(ctx, `SELECT tenant_id,id,workspace_id,actor_id,name,hint,scopes,created_at,expires_at,revoked_at,last_used_at,host_provider,host_subject,host_name,grace_until FROM cc_access_token WHERE token_hash=?`, hash).
		Scan(&tenant, &token.ID, &token.WorkspaceID, &token.ActorID, &token.Name, &token.Hint, &scopes, &token.CreatedAt, &token.ExpiresAt, &token.RevokedAt, &token.LastUsedAt, &token.HostProvider, &token.HostSubject, &token.HostName, &token.GraceUntil)
	if err != nil {
		return "", AccessToken{}, err
	}
	token.Scopes, err = decodeScopes(scopes)
	return tenant, token, err
}

func readAccessToken(ctx context.Context, tx *sql.Tx, tenant, workspace, id string) (AccessToken, error) {
	var token AccessToken
	var scopes string
	err := tx.QueryRowContext(ctx, `SELECT id,workspace_id,actor_id,name,hint,scopes,created_at,expires_at,revoked_at,last_used_at,host_provider,host_subject,host_name,grace_until FROM cc_access_token WHERE tenant_id=? AND workspace_id=? AND id=?`, tenant, workspace, id).
		Scan(&token.ID, &token.WorkspaceID, &token.ActorID, &token.Name, &token.Hint, &scopes, &token.CreatedAt, &token.ExpiresAt, &token.RevokedAt, &token.LastUsedAt, &token.HostProvider, &token.HostSubject, &token.HostName, &token.GraceUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessToken{}, ErrNotFound
	}
	if err != nil {
		return AccessToken{}, err
	}
	token.Scopes, err = decodeScopes(scopes)
	return token, err
}

func (s *Store) beginMCPCall(ctx context.Context, p Principal, token AccessToken, tool, project string) (int64, error) {
	s.maybePruneAudit(ctx)
	result, err := s.db.ExecContext(ctx, `INSERT INTO cc_mcp_call(tenant_id,token_id,workspace_id,actor_id,tool,project_id,outcome,created_at) VALUES(?,?,?,?,?,?,'started',?)`,
		p.TenantID, token.ID, token.WorkspaceID, token.ActorID, tool, project, s.now().Unix())
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (s *Store) finishMCPCall(ctx context.Context, tenant string, sequence int64, code string) error {
	outcome, errorCode := "ok", ""
	if code != "" {
		outcome, errorCode = "error", code
	}
	// The request context may already be canceled because the tool timed out or
	// the client disconnected. Audit finalization must still run; otherwise the
	// row remains "started" forever and the advertised timeout code is lost.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	result, err := s.db.ExecContext(auditCtx, `UPDATE cc_mcp_call SET outcome=?,error_code=? WHERE tenant_id=? AND sequence=?`, outcome, errorCode, tenant, sequence)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("mcp audit row not updated")
	}
	return nil
}

// MCPCallFilter is bounded and fully parameterized. Only known tool/outcome
// values and numeric cursors are accepted; project IDs are compared literally
// and never interpolated into SQL.
type MCPCallFilter struct {
	TokenID string `json:"token_id,omitempty"`
	ActorID string `json:"actor_id,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Project string `json:"project,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	After   int64  `json:"after,omitempty"`
	Before  int64  `json:"before,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// MCPCalls is an owner-only audit view for the management surface and tests.
func (s *Store) MCPCalls(ctx context.Context, p Principal, workspace string) ([]MCPCall, error) {
	return s.MCPCallsFiltered(ctx, p, workspace, MCPCallFilter{Limit: 100})
}

// MCPCallsFiltered returns a bounded, owner-only audit page. Filters narrow an
// already workspace-scoped query; an invalid filter is rejected rather than
// silently ignored so an export cannot claim more coverage than it has.
func (s *Store) MCPCallsFiltered(ctx context.Context, p Principal, workspace string, filter MCPCallFilter) ([]MCPCall, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	if filter.Limit == 0 {
		filter.Limit = 100
	}
	if filter.Limit < 1 || filter.Limit > MaxMCPAuditRows || filter.After < 0 || filter.Before < 0 {
		return nil, ErrInvalid
	}
	switch filter.Outcome {
	case "", "started", "ok", "error":
	default:
		return nil, ErrInvalid
	}
	if filter.Tool != "" && !validID(filter.Tool) {
		return nil, ErrInvalid
	}
	if filter.TokenID != "" && !validID(filter.TokenID) {
		return nil, ErrInvalid
	}
	if filter.ActorID != "" && !validID(filter.ActorID) {
		return nil, ErrInvalid
	}
	if filter.Project != "" && !validID(filter.Project) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspaceOwner(ctx, tx, p, workspace); err != nil {
		return nil, err
	}
	query := `SELECT sequence,token_id,workspace_id,actor_id,tool,project_id,outcome,error_code,created_at FROM cc_mcp_call WHERE tenant_id=? AND workspace_id=?`
	args := []any{p.TenantID, workspace}
	if filter.TokenID != "" {
		query += ` AND token_id=?`
		args = append(args, filter.TokenID)
	}
	if filter.ActorID != "" {
		query += ` AND actor_id=?`
		args = append(args, filter.ActorID)
	}
	if filter.Tool != "" {
		query += ` AND tool=?`
		args = append(args, filter.Tool)
	}
	if filter.Project != "" {
		query += ` AND project_id=?`
		args = append(args, filter.Project)
	}
	if filter.Outcome != "" {
		query += ` AND outcome=?`
		args = append(args, filter.Outcome)
	}
	if filter.After > 0 {
		query += ` AND sequence>?`
		args = append(args, filter.After)
	}
	if filter.Before > 0 {
		query += ` AND sequence<?`
		args = append(args, filter.Before)
	}
	query += ` ORDER BY sequence DESC LIMIT ?`
	args = append(args, filter.Limit)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MCPCall, 0)
	for rows.Next() {
		var call MCPCall
		if err := rows.Scan(&call.Sequence, &call.TokenID, &call.WorkspaceID, &call.ActorID, &call.Tool, &call.ProjectID, &call.Outcome, &call.ErrorCode, &call.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, call)
	}
	return out, rows.Err()
}

func countValue(ctx context.Context, tx *sql.Tx, query string, args ...any) (int64, error) {
	var value int64
	err := tx.QueryRowContext(ctx, query, args...).Scan(&value)
	return value, err
}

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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccessTokenRotationGraceAndIdempotency(t *testing.T) {
	s := setup(t)
	original := s.now
	start := original()
	s.now = func() time.Time { return start }
	defer func() { s.now = original }()

	created := createToken(t, s, operator, "create-before-rotation", NewAccessToken{
		Name: "rotating-client", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 30,
	})
	grace := 120
	rotatedValue, err := s.RotateAccessToken(ctx, operator, "rotate-once", DefaultWorkspace, created.Token.ID,
		AccessTokenRotation{ExpiresInDays: 20, GraceSeconds: &grace})
	rotated := must(t, rotatedValue, err)
	if rotated.Secret == "" || rotated.Secret == created.Secret || rotated.Token.ID == created.Token.ID {
		t.Fatalf("rotation did not mint a distinct credential: %+v", rotated)
	}
	if rotated.Token.ExpiresAt <= start.Unix() || rotated.Token.ExpiresAt > start.Add(21*24*time.Hour).Unix() {
		t.Fatalf("unexpected replacement expiry: %d", rotated.Token.ExpiresAt)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != nil {
		t.Fatalf("old credential rejected inside grace: %v", err)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, rotated.Secret); err != nil {
		t.Fatalf("replacement credential rejected: %v", err)
	}

	// A replay rechecks authorization and state but never reissues a secret.
	replayValue, err := s.RotateAccessToken(ctx, operator, "rotate-once", DefaultWorkspace, created.Token.ID,
		AccessTokenRotation{ExpiresInDays: 20, GraceSeconds: &grace})
	replay := must(t, replayValue, err)
	if replay.Token.ID != rotated.Token.ID || replay.Secret != "" {
		t.Fatalf("rotation replay leaked secret or changed id: %+v", replay)
	}

	// The grace window is bounded by server time and does not renew on reads.
	s.now = func() time.Time { return start.Add(121 * time.Second) }
	_, _, err = s.AuthenticateAccessToken(ctx, created.Secret)
	requireError(t, err, ErrDenied)
	if _, _, err := s.AuthenticateAccessToken(ctx, rotated.Secret); err != nil {
		t.Fatalf("replacement expired with old credential: %v", err)
	}
	listValue, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	list := must(t, listValue, err)
	byID := map[string]AccessToken{}
	for _, token := range list {
		byID[token.ID] = token
	}
	oldRecord, ok := byID[created.Token.ID]
	if !ok || oldRecord.RevokedAt == 0 || oldRecord.GraceUntil <= start.Unix() {
		t.Fatalf("rotation did not record bounded revocation: %+v", oldRecord)
	}
	events, err := s.GovernanceEvents(ctx, operator, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Action == "access_token.rotated" && event.SubjectID == rotated.Token.ID && strings.Contains(event.Detail, created.Token.ID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing rotation audit event: %+v", events)
	}
}

func TestRevokeAccessTokenEndsRotationGrace(t *testing.T) {
	s := setup(t)
	original := s.now
	start := original()
	s.now = func() time.Time { return start }
	defer func() { s.now = original }()

	created := createToken(t, s, operator, "revoke-grace-create", NewAccessToken{
		Name: "revoke-grace", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 30,
	})
	grace := 120
	rotatedValue, err := s.RotateAccessToken(ctx, operator, "revoke-grace-rotate", DefaultWorkspace, created.Token.ID,
		AccessTokenRotation{ExpiresInDays: 20, GraceSeconds: &grace})
	rotated := must(t, rotatedValue, err)
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); err != nil {
		t.Fatalf("old credential rejected inside grace before revoke: %v", err)
	}
	revokedValue, err := s.RevokeAccessToken(ctx, operator, "revoke-grace-revoke", DefaultWorkspace, created.Token.ID)
	revoked := must(t, revokedValue, err)
	if revoked.GraceUntil != 0 {
		t.Fatalf("revoke did not clear grace: %+v", revoked)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, created.Secret); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked grace credential still accepted: %v", err)
	}
	if _, _, err := s.AuthenticateAccessToken(ctx, rotated.Secret); err != nil {
		t.Fatalf("replacement credential rejected after old revoke: %v", err)
	}
	// Repeating the revoke call is idempotent and does not resurrect grace.
	replayedValue, err := s.RevokeAccessToken(ctx, operator, "revoke-grace-revoke", DefaultWorkspace, created.Token.ID)
	replayed := must(t, replayedValue, err)
	if replayed.GraceUntil != 0 || replayed.RevokedAt == 0 {
		t.Fatalf("revoke replay changed terminal state: %+v", replayed)
	}
	listValue, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	list := must(t, listValue, err)
	for _, token := range list {
		if token.ID == created.Token.ID && token.GraceUntil != 0 {
			t.Fatalf("stored token retained grace after revoke: %+v", token)
		}
	}
}

func TestAccessTokenRotationAuthorizationAndValidation(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "rotation-viewer", RoleViewer)
	created := createToken(t, s, operator, "rotate-owner-token", NewAccessToken{
		Name: "owner-token", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 10,
	})
	_, err := s.RotateAccessToken(ctx, viewer, "viewer-rotate", DefaultWorkspace, created.Token.ID,
		AccessTokenRotation{ExpiresInDays: 10})
	requireError(t, err, ErrDenied)

	foreign := createToken(t, s, viewer, "rotate-viewer-token", NewAccessToken{
		Name: "viewer-token", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 10,
	})
	rotatedByOwnerValue, err := s.RotateAccessToken(ctx, operator, "owner-rotate-foreign", DefaultWorkspace, foreign.Token.ID,
		AccessTokenRotation{ExpiresInDays: 10})
	rotatedByOwner := must(t, rotatedByOwnerValue, err)
	if rotatedByOwner.Secret == "" || rotatedByOwner.Token.ActorID != viewer.ActorID {
		t.Fatalf("owner rotation changed actor or lost secret: %+v", rotatedByOwner)
	}

	for _, in := range []AccessTokenRotation{
		{ExpiresInDays: 0},
		{ExpiresInDays: 366},
		{ExpiresInDays: 10, GraceSeconds: intPtr(-1)},
		{ExpiresInDays: 10, GraceSeconds: intPtr(MaxRotateGraceSeconds + 1)},
	} {
		if _, err := s.RotateAccessToken(ctx, operator, "bad-rotation", DefaultWorkspace, created.Token.ID, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid rotation accepted: %+v err=%v", in, err)
		}
	}
	_, err = s.RevokeAccessToken(ctx, operator, "revoke-before-rotation", DefaultWorkspace, created.Token.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.RotateAccessToken(ctx, operator, "rotate-revoked", DefaultWorkspace, created.Token.ID, AccessTokenRotation{ExpiresInDays: 10})
	requireError(t, err, ErrConflict)
}

func intPtr(value int) *int { return &value }

func mustTokens(t *testing.T) func([]AccessToken, error) []AccessToken {
	return func(value []AccessToken, err error) []AccessToken { return must(t, value, err) }
}

func mustCalls(t *testing.T) func([]MCPCall, error) []MCPCall {
	return func(value []MCPCall, err error) []MCPCall { return must(t, value, err) }
}

func TestAccessTokenExpiryWarningUsesServerClock(t *testing.T) {
	s := setup(t)
	original := s.now
	start := original()
	s.now = func() time.Time { return start }
	defer func() { s.now = original }()

	created := createToken(t, s, operator, "warning-token", NewAccessToken{
		Name: "warning-client", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 30,
	})
	firstValue, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	first := must(t, firstValue, err)
	if len(first) != 1 || first[0].ExpiringSoon || first[0].ExpiresInDays != 30 {
		t.Fatalf("unexpected initial warning: %+v", first)
	}
	s.now = func() time.Time { return start.Add(24 * time.Hour) }
	laterValue, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	later := must(t, laterValue, err)
	if later[0].ExpiringSoon || later[0].ExpiresInDays != 29 {
		t.Fatalf("warning did not follow server clock: %+v", later)
	}
	s.now = func() time.Time { return start.Add(24 * time.Hour * 25) }
	nearValue, err := s.AccessTokens(ctx, operator, DefaultWorkspace)
	near := must(t, nearValue, err)
	if !near[0].ExpiringSoon || near[0].ExpiresInDays != 5 {
		t.Fatalf("expiry warning missing near deadline: %+v", near)
	}
	_ = created
}

func TestMCPAuditFilterIsOwnerBoundedAndParameterized(t *testing.T) {
	s := setup(t)
	manager := secondHuman(t, s, "audit-manager", RoleReviewer)
	created := createToken(t, s, manager, "audit-owner-token", NewAccessToken{
		Name: "audited-client", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 10,
	})
	first, err := s.beginMCPCall(ctx, manager, created.Token, "task.get", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.finishMCPCall(ctx, manager.TenantID, first, ""); err != nil {
		t.Fatal(err)
	}
	second, err := s.beginMCPCall(ctx, manager, created.Token, "task.create", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.finishMCPCall(ctx, manager.TenantID, second, "authorization"); err != nil {
		t.Fatal(err)
	}

	all := mustCalls(t)(s.MCPCallsFiltered(ctx, operator, DefaultWorkspace, MCPCallFilter{Limit: 10}))
	if len(all) != 2 || all[0].Sequence < all[1].Sequence {
		t.Fatalf("unexpected audit order: %+v", all)
	}
	errorsOnly := mustCalls(t)(s.MCPCallsFiltered(ctx, operator, DefaultWorkspace, MCPCallFilter{Outcome: "error", Limit: 10}))
	if len(errorsOnly) != 1 || errorsOnly[0].ErrorCode != "authorization" {
		t.Fatalf("outcome filter failed: %+v", errorsOnly)
	}
	byTool := mustCalls(t)(s.MCPCallsFiltered(ctx, operator, DefaultWorkspace, MCPCallFilter{Tool: "task.get", Limit: 10}))
	if len(byTool) != 1 || byTool[0].Outcome != "ok" {
		t.Fatalf("tool filter failed: %+v", byTool)
	}
	one := mustCalls(t)(s.MCPCallsFiltered(ctx, operator, DefaultWorkspace, MCPCallFilter{Limit: 1}))
	if len(one) != 1 || one[0].Sequence != all[0].Sequence {
		t.Fatalf("limit not applied: %+v", one)
	}
	viewer := secondHuman(t, s, "audit-viewer", RoleViewer)
	if _, err := s.MCPCallsFiltered(ctx, viewer, DefaultWorkspace, MCPCallFilter{}); !errors.Is(err, ErrDenied) {
		t.Fatalf("viewer read audit: %v", err)
	}
	for _, filter := range []MCPCallFilter{
		{Outcome: "drop table"},
		{Tool: "bad tool"},
		{Limit: MaxMCPAuditRows + 1},
		{After: -1},
	} {
		if _, err := s.MCPCallsFiltered(ctx, operator, DefaultWorkspace, filter); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid filter accepted: %+v", filter)
		}
	}
}

func TestMCPAuditExportHTTPContract(t *testing.T) {
	s := setup(t)
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	request := httptest.NewRequest(http.MethodGet, "/v1/workspaces/"+DefaultWorkspace+"/mcp-calls?outcome=ok&limit=5", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("audit export status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var calls []MCPCall
	if err := json.Unmarshal(recorder.Body.Bytes(), &calls); err != nil {
		t.Fatal(err)
	}

	repeated := httptest.NewRequest(http.MethodGet, "/v1/workspaces/"+DefaultWorkspace+"/mcp-calls?outcome=ok&outcome=error", nil)
	repeatedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(repeatedRecorder, repeated)
	if repeatedRecorder.Code != http.StatusBadRequest {
		t.Fatalf("repeated filter status=%d body=%s", repeatedRecorder.Code, repeatedRecorder.Body.String())
	}
	badLimit := httptest.NewRequest(http.MethodGet, "/v1/workspaces/"+DefaultWorkspace+"/mcp-calls?limit=501", nil)
	badRecorder := httptest.NewRecorder()
	handler.ServeHTTP(badRecorder, badLimit)
	if badRecorder.Code != http.StatusBadRequest {
		t.Fatalf("oversized limit status=%d body=%s", badRecorder.Code, badRecorder.Body.String())
	}
}

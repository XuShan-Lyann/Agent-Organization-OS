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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditRetentionArchivesOldCallsAndPrunesTokens(t *testing.T) {
	s := setup(t)
	now := time.Unix(2_000_000_000, 0)
	original := s.now
	s.now = func() time.Time { return now }
	defer func() { s.now = original }()

	insertToken := func(id, hint string, created, expires, revoked int64) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO cc_access_token
			(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, id, DefaultWorkspace, operator.ActorID, id,
			accessTokenHash(id), hint, `["read"]`, created, expires, revoked); err != nil {
			t.Fatal(err)
		}
	}
	oldAudited := now.Add(-400 * 24 * time.Hour).Unix()
	oldReferenced := now.Add(-500 * 24 * time.Hour).Unix()
	expired := now.Add(-100 * 24 * time.Hour).Unix()
	insertToken("tok-old-audited", "old1", oldAudited, expired, 0)
	insertToken("tok-old-orphan", "old2", oldAudited, expired, 0)
	insertToken("tok-old-hot", "hot1", oldReferenced, expired, 0)
	insertToken("tok-recent", "new1", now.Add(-10*24*time.Hour).Unix(), now.Add(30*24*time.Hour).Unix(), 0)
	insertToken("tok-recent-revoked", "rev1", now.Add(-2*24*time.Hour).Unix(), now.Add(30*24*time.Hour).Unix(), now.Add(-24*time.Hour).Unix())

	insertCall := func(token, outcome string, created time.Time) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO cc_mcp_call
			(tenant_id,token_id,workspace_id,actor_id,tool,outcome,created_at)
			VALUES (?,?,?,?,?,?,?)`,
			operator.TenantID, token, DefaultWorkspace, operator.ActorID, "workspace.get", outcome, created.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	insertCall("tok-old-audited", "ok", now.Add(-181*24*time.Hour))
	insertCall("tok-old-audited", "error", now.Add(-200*24*time.Hour))
	insertCall("tok-old-hot", "ok", now.Add(-10*24*time.Hour))
	insertCall("tok-recent", "ok", now.Add(-2*24*time.Hour))

	result, err := s.pruneAudit(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.MCPCallsArchived != 2 || result.AccessTokensPruned != 2 {
		t.Fatalf("retention result=%+v", result)
	}

	var hotCalls, archivedCalls, tokens int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_mcp_call`).Scan(&hotCalls); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_mcp_call_archive`).Scan(&archivedCalls); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=?`, operator.TenantID).Scan(&tokens); err != nil {
		t.Fatal(err)
	}
	if hotCalls != 2 || archivedCalls != 2 || tokens != 3 {
		t.Fatalf("hot=%d archive=%d tokens=%d", hotCalls, archivedCalls, tokens)
	}
	var hint string
	if err := s.db.QueryRow(`SELECT token_hint FROM cc_mcp_call_archive WHERE token_id='tok-old-audited' LIMIT 1`).Scan(&hint); err != nil {
		t.Fatal(err)
	}
	if hint != "old1" {
		t.Fatalf("archived token hint=%q", hint)
	}
	for _, id := range []string{"tok-old-hot", "tok-recent", "tok-recent-revoked"} {
		var kept int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, id).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept != 1 {
			t.Fatalf("token %s kept=%d", id, kept)
		}
	}
	for _, id := range []string{"tok-old-audited", "tok-old-orphan"} {
		var kept int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_access_token WHERE tenant_id=? AND id=?`, operator.TenantID, id).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept != 0 {
			t.Fatalf("token %s kept=%d", id, kept)
		}
	}

	again, err := s.pruneAudit(ctx, now)
	if err != nil || again.MCPCallsArchived != 0 || again.AccessTokensPruned != 0 {
		t.Fatalf("second retention=%+v err=%v", again, err)
	}
}

func TestAuditRetentionSchemaMigratesFromVersion20(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v20.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	created := createToken(t, s, operator, "retention-migration", NewAccessToken{
		Name: "migration", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	sequence, err := s.beginMCPCall(ctx, operator, created.Token, "workspace.get", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.finishMCPCall(ctx, operator.TenantID, sequence, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{`DROP TABLE cc_mcp_call_archive`, `PRAGMA user_version = 20`} {
		if _, err := raw.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var version, calls int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM cc_mcp_call`).Scan(&calls); err != nil || calls != 1 {
		t.Fatalf("calls after migration=%d err=%v", calls, err)
	}
	var archive int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM cc_mcp_call_archive`).Scan(&archive); err != nil || archive != 0 {
		t.Fatalf("archive after migration=%d err=%v", archive, err)
	}
}

func TestMCPCallArchiveExportAndVerifiedPurge(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "archive-export.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateOrganization(ctx, operator, "org", "Demo organization"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(2_000_000_000, 0)
	s.now = func() time.Time { return now }

	if _, err := s.db.Exec(`INSERT INTO cc_access_token
		(tenant_id,id,workspace_id,actor_id,name,token_hash,hint,scopes,created_at,expires_at,revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		operator.TenantID, "tok-cold", DefaultWorkspace, operator.ActorID, "cold",
		accessTokenHash("tok-cold"), "cld1", `["read"]`,
		now.Add(-400*24*time.Hour).Unix(), now.Add(-100*24*time.Hour).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := s.db.Exec(`INSERT INTO cc_mcp_call
			(tenant_id,token_id,workspace_id,actor_id,tool,project_id,outcome,created_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			operator.TenantID, "tok-cold", DefaultWorkspace, operator.ActorID, "workspace.get", "demo", "ok",
			now.Add(-time.Duration(200+i)*24*time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.pruneAudit(ctx, now); err != nil {
		t.Fatal(err)
	}

	viewer := secondHuman(t, s, "archive-viewer", RoleViewer)
	if _, err := s.MCPCallArchive(ctx, viewer, DefaultWorkspace, MCPCallArchiveFilter{Limit: 10}); !errors.Is(err, ErrDenied) {
		t.Fatalf("viewer archive read = %v, want ErrDenied", err)
	}

	page1, err := s.MCPCallArchive(ctx, operator, DefaultWorkspace, MCPCallArchiveFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Calls) != 2 || !page1.Truncated || page1.NextAfter != 2 || page1.ThroughSequence != 2 || page1.Count != 2 || page1.Calls[0].TokenHint != "cld1" {
		t.Fatalf("page1 = %+v", page1)
	}
	page2, err := s.MCPCallArchive(ctx, operator, DefaultWorkspace, MCPCallArchiveFilter{After: page1.NextAfter, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Calls) != 2 || page2.Truncated || page2.ThroughSequence != 4 {
		t.Fatalf("page2 = %+v", page2)
	}

	// Purging with a mismatched count or digest must fail closed and delete nothing.
	if _, err := s.PurgeMCPCallArchive(ctx, operator, "purge-bad-count", DefaultWorkspace, PurgeMCPCallArchiveInput{
		ThroughSequence: page1.ThroughSequence,
		ExpectedCount:   1,
		ExportDigest:    page1.ExportDigest,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("bad count purge = %v, want ErrConflict", err)
	}
	if _, err := s.PurgeMCPCallArchive(ctx, operator, "purge-bad-digest", DefaultWorkspace, PurgeMCPCallArchiveInput{
		ThroughSequence: page1.ThroughSequence,
		ExpectedCount:   page1.Count,
		ExportDigest:    strings.Repeat("0", 64),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("bad digest purge = %v, want ErrConflict", err)
	}

	// HTTP route & host allowlist check.
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	req := httptest.NewRequest(http.MethodGet, "/v1/workspaces/default/mcp-calls/archive?limit=2", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("http archive status=%d body=%s", rec.Code, rec.Body.String())
	}
	var httpPage MCPCallArchivePage
	if err := json.Unmarshal(rec.Body.Bytes(), &httpPage); err != nil || httpPage.ExportDigest != page1.ExportDigest {
		t.Fatalf("http page=%+v err=%v", httpPage, err)
	}

	purgeBody, _ := json.Marshal(PurgeMCPCallArchiveInput{
		ThroughSequence: page1.ThroughSequence,
		ExpectedCount:   page1.Count,
		ExportDigest:    page1.ExportDigest,
	})
	purgeReq := httptest.NewRequest(http.MethodPost, "/v1/workspaces/default/mcp-calls/archive/purge", bytes.NewReader(purgeBody))
	purgeReq.Header.Set("Content-Type", "application/json")
	purgeReq.Header.Set("Idempotency-Key", "http-purge-page1")
	purgeRec := httptest.NewRecorder()
	handler.ServeHTTP(purgeRec, purgeReq)
	if purgeRec.Code != http.StatusOK {
		t.Fatalf("http purge status=%d body=%s", purgeRec.Code, purgeRec.Body.String())
	}
	// Idempotent replay succeeds even though rows 1..2 were already removed.
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/workspaces/default/mcp-calls/archive/purge", bytes.NewReader(purgeBody))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("Idempotency-Key", "http-purge-page1")
	replayRec := httptest.NewRecorder()
	handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("http purge replay status=%d body=%s", replayRec.Code, replayRec.Body.String())
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Exercise ccctl CLI cold export + tamper detection + verified purge on remaining rows (3..4).
	coldPath := filepath.Join(t.TempDir(), "cold-batch.ndjson")
	var stdout, stderr bytes.Buffer
	code := RunCLI(ctx, []string{
		"audit-archive-export",
		"--db", dbPath,
		"--tenant", operator.TenantID,
		"--workspace", DefaultWorkspace,
		"--actor", operator.ActorID,
		"--out", coldPath,
		"--batch", "1",
	}, func(string) string { return "" }, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("export cli code=%d stderr=%s", code, stderr.String())
	}
	var manifest auditArchiveExportManifest
	if err := json.Unmarshal(stdout.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest=%s err=%v", stdout.String(), err)
	}
	if manifest.ExportedCount != 2 || manifest.ThroughSequence != 4 || manifest.ExportDigest == "" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	rawCold, err := os.ReadFile(coldPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawCold)
	if hex.EncodeToString(sum[:]) != manifest.ExportDigest {
		t.Fatalf("cold file digest mismatch")
	}

	// Tampered cold file must fail verification before deleting any database rows.
	tamperedPath := filepath.Join(t.TempDir(), "tampered.ndjson")
	if err := os.WriteFile(tamperedPath, append(rawCold, []byte("\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if badCode := RunCLI(ctx, []string{
		"audit-archive-purge",
		"--db", dbPath,
		"--tenant", operator.TenantID,
		"--workspace", DefaultWorkspace,
		"--actor", operator.ActorID,
		"--through", "4",
		"--count", "2",
		"--digest", manifest.ExportDigest,
		"--key", "cli-purge-tampered",
		"--verify-file", tamperedPath,
	}, func(string) string { return "" }, &stdout, &stderr, nil); badCode == 0 {
		t.Fatal("expected tampered file verification to fail")
	}

	stdout.Reset()
	stderr.Reset()
	if okCode := RunCLI(ctx, []string{
		"audit-archive-purge",
		"--db", dbPath,
		"--tenant", operator.TenantID,
		"--workspace", DefaultWorkspace,
		"--actor", operator.ActorID,
		"--through", "4",
		"--count", "2",
		"--digest", manifest.ExportDigest,
		"--key", "cli-purge-ok",
		"--verify-file", coldPath,
	}, func(string) string { return "" }, &stdout, &stderr, nil); okCode != 0 {
		t.Fatalf("purge cli code=%d stderr=%s", okCode, stderr.String())
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var remaining int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM cc_mcp_call_archive`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining archive rows=%d err=%v", remaining, err)
	}
	events, err := reopened.GovernanceEvents(ctx, operator, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundPurgeAudit := false
	for _, ev := range events {
		if ev.Action == "audit.archive.purged" {
			foundPurgeAudit = true
		}
	}
	if !foundPurgeAudit {
		t.Fatalf("missing audit.archive.purged governance event: %+v", events)
	}
}

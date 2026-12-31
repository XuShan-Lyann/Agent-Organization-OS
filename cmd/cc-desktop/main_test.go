// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

func TestSecretVaultSealsAndNeverPersistsPlaintext(t *testing.T) {
	dir := t.TempDir()
	vault, err := NewSecretVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "ccpat_synthetic_vault_secret_value_9988"
	if err := vault.Set("desk-ref-1", secret); err != nil {
		t.Fatal(err)
	}
	got, err := vault.Get("desk-ref-1")
	if err != nil || got != secret {
		t.Fatalf("Get() = %q, err=%v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("plaintext secret leaked in %s", entry.Name())
		}
	}
	if err := vault.Delete("desk-ref-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Get("desk-ref-1"); err != ErrSecretNotFound {
		t.Fatalf("expected ErrSecretNotFound after delete, got %v", err)
	}
}

func TestProfileStoreRejectsPlaintextSecretsAndInsecureRemoteHTTP(t *testing.T) {
	store := NewProfileStore(t.TempDir())
	valid := Profile{
		ID:            "work-1",
		Label:         "Workstation",
		BaseURL:       "https://cc.example.com",
		WorkspaceID:   "default",
		AuthMode:      "bearer",
		CredentialRef: "desk-pat-1",
		DeviceID:      "desk-1",
		DeviceLabel:   "Desktop",
	}
	if _, err := store.Upsert(valid); err != nil {
		t.Fatalf("expected valid profile: %v", err)
	}
	loaded, err := store.Load()
	if err != nil || len(loaded) != 1 || loaded[0].ID != "work-1" {
		t.Fatalf("Load() = %+v, err=%v", loaded, err)
	}

	if _, err := DecodeStrictProfile([]byte(`{"id":"x","label":"L","baseUrl":"https://cc.example.com","workspaceId":"default","authMode":"bearer","credentialRef":"r","deviceId":"d","deviceLabel":"D","token":"secret"}`)); err == nil {
		t.Fatal("expected unknown secret field rejection")
	}
	if _, err := ValidateProfile(Profile{
		ID: "p2", Label: "ccpat_leaked", BaseURL: "https://cc.example.com",
		WorkspaceID: "default", AuthMode: "bearer", CredentialRef: "r", DeviceID: "d", DeviceLabel: "D",
	}); err == nil {
		t.Fatal("expected ccpat_ rejection")
	}
	if _, err := NormalizeBaseURL("http://remote.example.com"); err == nil {
		t.Fatal("expected insecure remote http rejection")
	}
	if _, err := ValidateWorkbenchNavigation("https://cc.example.com", "https://evil.example/command-center"); err == nil {
		t.Fatal("expected cross-origin navigation rejection")
	}
	if _, err := ValidateWorkbenchNavigation("https://cc.example.com", "/command-center?token=leak"); err == nil {
		t.Fatal("expected credential query param rejection")
	}
}

func TestDesktopCompanionSecurityHeadersCSRFAndNonLoopbackRejection(t *testing.T) {
	for _, bad := range []string{"0.0.0.0:14001", "localhost:14001", "192.168.1.10:14001", ":14001"} {
		if _, err := ValidateLoopbackListenAddr(bad); err == nil {
			t.Fatalf("expected rejection for non-literal-loopback addr %q", bad)
		}
	}
	if _, err := ValidateLoopbackListenAddr("127.0.0.1:0"); err != nil {
		t.Fatalf("expected 127.0.0.1:0 allowed: %v", err)
	}

	const host = "127.0.0.1:19444"
	app, err := newDesktopApp(host, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Wrong Host rejected.
	rHost := httptest.NewRequest(http.MethodGet, "http://evil.example/api/state", nil)
	wHost := httptest.NewRecorder()
	app.ServeHTTP(wHost, rHost)
	if wHost.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Host, got %d", wHost.Code)
	}

	// CSP header present on /desktop and zero inline style/event attributes.
	rPage := httptest.NewRequest(http.MethodGet, "http://"+host+desktopPath, nil)
	wPage := httptest.NewRecorder()
	app.ServeHTTP(wPage, rPage)
	if wPage.Code != http.StatusOK || !strings.Contains(wPage.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("unexpected /desktop response: code=%d csp=%q", wPage.Code, wPage.Header().Get("Content-Security-Policy"))
	}
	pageBody := wPage.Body.String()
	if strings.Contains(pageBody, `style="`) || strings.Contains(pageBody, `onclick=`) {
		t.Fatal("desktop.html must not contain inline style or event handler attributes under strict CSP")
	}

	// Missing CSRF rejected.
	rCSRF := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/open-workbench", strings.NewReader(`{"target":"/command-center"}`))
	rCSRF.Header.Set("Origin", "http://"+host)
	wCSRF := httptest.NewRecorder()
	app.ServeHTTP(wCSRF, rCSRF)
	if wCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF, got %d", wCSRF.Code)
	}

	// Cross-origin POST rejected even with valid CSRF.
	rOrigin := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/open-workbench", strings.NewReader(`{"target":"/command-center"}`))
	rOrigin.Header.Set("Origin", "https://evil.example")
	rOrigin.Header.Set("X-CSRF-Token", app.csrf)
	wOrigin := httptest.NewRecorder()
	app.ServeHTTP(wOrigin, rOrigin)
	if wOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Origin, got %d", wOrigin.Code)
	}
}

func TestDesktopCompanionEndToEndAgainstCommandCenterLoopback(t *testing.T) {
	ctx := context.Background()
	store, err := cc.Open(filepath.Join(t.TempDir(), "cc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-desk", ActorID: "owner-1", Kind: cc.Human}
	reviewer := cc.Principal{TenantID: "org-desk", ActorID: "reviewer-1", Kind: cc.Human}
	mock := cc.Principal{TenantID: "org-desk", ActorID: "mock-1", Kind: cc.Mock}
	org, err := store.CreateOrganization(ctx, owner, "desk-org", "Desktop Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	reviewer.TenantID = org.ID
	mock.TenantID = org.ID
	if _, err := store.SetWorkspaceRole(ctx, owner, "desk-grant-rev", cc.DefaultWorkspace, reviewer.ActorID, cc.RoleReviewer); err != nil {
		t.Fatal(err)
	}

	const projectID = "desk-proj"
	const taskID = "desk-task-1"
	if _, err := store.CreateProject(ctx, owner, "desk-p", projectID, "Desktop Project"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAgent(ctx, owner, "desk-agent", cc.DefaultWorkspace, mock.ActorID, "Mock Agent"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterMock(ctx, owner, "desk-reg-mock", projectID, mock.ActorID); err != nil {
		t.Fatal(err)
	}

	payload := []byte("verified desktop artifact payload\n")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])

	task, err := store.CreateTask(ctx, owner, "desk-create-t", projectID, cc.NewTask{
		ID:         taskID,
		Title:      "Desktop verify task",
		Objective:  "Verify end-to-end desktop companion",
		Acceptance: "Passes verifier and review",
		Budget:     10,
		Verifier: &cc.VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       10,
			RequiredEvidenceTerms:  []string{"checked"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, mock, "desk-claim", projectID, task.ID, cc.Claim{Version: task.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.Start(ctx, mock, "desk-start", projectID, task.ID, cc.LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	submitted, err := store.SubmitResult(ctx, mock, "desk-res", projectID, task.ID, cc.Result{
		LeaseCommand: cc.LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
		ArtifactHash: hash,
		Evidence:     "desktop artifact checked",
		Usage:        1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AttachArtifactContent(ctx, mock, "desk-art", projectID, task.ID, submitted.ArtifactVersion, cc.ArtifactContentUpload{
		Hash:    hash,
		Content: payload,
	}); err != nil {
		t.Fatal(err)
	}

	tok, err := store.CreateAccessToken(ctx, reviewer, "desk-tok", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "desktop-e2e", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	authFn := func(r *http.Request) (cc.Principal, error) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(secret) == "" {
			return cc.Principal{}, cc.ErrDenied
		}
		p, _, authErr := store.AuthenticateAccessToken(r.Context(), strings.TrimSpace(secret))
		return p, authErr
	}
	mux := http.NewServeMux()
	mux.Handle(cc.MCPPath, cc.NewMCPHandler(store))
	mux.Handle("/", cc.NewHTTPHandler(store, authFn))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Create local workspace fixture with a protected .env file.
	localWS := t.TempDir()
	if err := os.WriteFile(filepath.Join(localWS, ".env"), []byte("DUMMY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localWS, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	configDir := t.TempDir()
	const host = "127.0.0.1:19445"
	app, err := newDesktopApp(host, configDir, true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	post := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-CSRF-Token", app.csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}

	// 1. Save profile & register desktop device + start live WS watcher.
	wSave := post("/api/profile", map[string]any{
		"profile": map[string]any{
			"id":                 "e2e-profile",
			"label":              "E2E Desktop",
			"baseUrl":            srv.URL,
			"workspaceId":        cc.DefaultWorkspace,
			"authMode":           "bearer",
			"credentialRef":      "desk-e2e-ref",
			"deviceId":           "desk-e2e-1",
			"deviceLabel":        "E2E Workstation",
			"defaultProjectId":   projectID,
			"localWorkspaceRoot": localWS,
		},
		"secret": tok.Secret,
	})
	if wSave.Code != http.StatusOK {
		t.Fatalf("POST /api/profile = %d %s", wSave.Code, wSave.Body.String())
	}
	var saveResp struct {
		Device cc.Device `json:"device"`
	}
	if err := json.Unmarshal(wSave.Body.Bytes(), &saveResp); err != nil || saveResp.Device.Platform != cc.PlatformDesktop {
		t.Fatalf("unexpected device registration: %+v err=%v", saveResp, err)
	}

	// 2. Wait for live WS watcher to reach ready and populate pointer-only deliveries.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		wState := get("/api/state")
		var st struct {
			StreamStatus string        `json:"stream_status"`
			Deliveries   []cc.Delivery `json:"deliveries"`
		}
		_ = json.Unmarshal(wState.Body.Bytes(), &st)
		if st.StreamStatus == "ready" && len(st.Deliveries) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	wState := get("/api/state")
	if strings.Contains(wState.Body.String(), tok.Secret) {
		t.Fatal("secret leaked in /api/state")
	}
	var st struct {
		StreamStatus string        `json:"stream_status"`
		Deliveries   []cc.Delivery `json:"deliveries"`
	}
	_ = json.Unmarshal(wState.Body.Bytes(), &st)
	if st.StreamStatus != "ready" || len(st.Deliveries) == 0 {
		t.Fatalf("expected ready stream and delivery pointers, got %+v", st)
	}

	// 3. ADE bootstrap + RBAC-enforced message send (RoleReviewer denied 403, owner allowed 200) + read-only git status.
	wMsgDenied := post("/api/messages/send", map[string]any{
		"project_id":      projectID,
		"task_id":         taskID,
		"message_type":    "message.send",
		"text":            "reviewer must not write messages",
		"idempotency_key": "desk-e2e-msg-denied",
	})
	if wMsgDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for RoleReviewer on /api/messages/send, got %d %s", wMsgDenied.Code, wMsgDenied.Body.String())
	}
	ownerTok, err := store.CreateAccessToken(ctx, owner, "desk-owner-tok", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "desktop-owner-msg", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ownerApp, err := newDesktopApp(host, t.TempDir(), true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer ownerApp.Close()
	ownerPost := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-CSRF-Token", ownerApp.csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ownerApp.ServeHTTP(w, req)
		return w
	}
	if wOwnerSave := ownerPost("/api/profile", map[string]any{
		"profile": map[string]any{
			"id":            "owner-profile",
			"label":         "Owner",
			"baseUrl":       srv.URL,
			"workspaceId":   cc.DefaultWorkspace,
			"authMode":      "bearer",
			"credentialRef": "desk-owner-ref",
			"deviceId":      "desk-owner-1",
			"deviceLabel":   "Owner Desktop",
		},
		"secret": ownerTok.Secret,
	}); wOwnerSave.Code != http.StatusOK {
		t.Fatalf("owner POST /api/profile = %d %s", wOwnerSave.Code, wOwnerSave.Body.String())
	}
	newTask := cc.NewTask{Title: "Desktop task", Objective: "Check ID", Acceptance: "Created once", Budget: 1}
	create := func() *httptest.ResponseRecorder {
		return ownerPost("/api/tasks/create", map[string]any{"project_id": projectID, "idempotency_key": "desk-new-task", "task": newTask})
	}
	for _, id := range []string{"", ".", "..", "a:b", "bad id", strings.Repeat("z", 101)} {
		newTask.ID = id
		if w := create(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "task.id") {
			t.Errorf("invalid ID %q did not produce a local task.id error (status %d)", id, w.Code)
		}
	}
	newTask.ID = "Task-1.a_b"
	for i := 0; i < 2; i++ {
		w := create()
		var got cc.Task
		if w.Code < 200 || w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID != newTask.ID || got.Version != 1 {
			t.Fatalf("create replay %d status=%d", i, w.Code)
		}
	}
	wMsg := ownerPost("/api/messages/send", map[string]any{
		"project_id":      projectID,
		"task_id":         taskID,
		"message_type":    "message.send",
		"text":            "human review note from ADE",
		"idempotency_key": "desk-e2e-msg-1",
	})
	if wMsg.Code < 200 || wMsg.Code >= 300 {
		t.Fatalf("owner POST /api/messages/send = %d %s", wMsg.Code, wMsg.Body.String())
	}
	wADE := get("/api/ade/bootstrap?project=" + projectID + "&task=" + taskID)
	if wADE.Code != http.StatusOK {
		t.Fatalf("GET /api/ade/bootstrap = %d %s", wADE.Code, wADE.Body.String())
	}
	adeBody := wADE.Body.String()
	if strings.Contains(adeBody, tok.Secret) {
		t.Fatal("secret leaked in /api/ade/bootstrap")
	}
	if !strings.Contains(adeBody, `"configured":true`) || !strings.Contains(adeBody, "human review note from ADE") || !strings.Contains(adeBody, `"ide_workspace"`) || !strings.Contains(adeBody, `"task_facts"`) || !strings.Contains(adeBody, `"deliverables"`) {
		t.Fatalf("unexpected /api/ade/bootstrap payload: %s", adeBody)
	}
	if wGit := get("/api/git/status"); wGit.Code != http.StatusOK || !strings.Contains(wGit.Body.String(), `"diagnostic_only_non_authoritative"`) {
		t.Fatalf("unexpected /api/git/status: %d %s", wGit.Code, wGit.Body.String())
	}

	// 4. Run allowlisted ccctl ide-workspace via MCP in-process.
	wCLI := post("/api/ccctl", map[string]any{"command": "ide-workspace", "project_id": projectID, "task_id": taskID})
	if wCLI.Code != http.StatusOK {
		t.Fatalf("POST /api/ccctl = %d %s", wCLI.Code, wCLI.Body.String())
	}
	var cliOut struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	if err := json.Unmarshal(wCLI.Body.Bytes(), &cliOut); err != nil || cliOut.ExitCode != 0 || !strings.Contains(cliOut.Stdout, taskID) {
		t.Fatalf("unexpected ccctl ide-workspace output: %+v err=%v", cliOut, err)
	}

	// 4. Governed 1-to-1 verify -> review -> ack.
	wVerify := post("/api/triage", map[string]any{
		"action":          "verify",
		"project_id":      projectID,
		"task_id":         taskID,
		"idempotency_key": "desk-e2e-verify",
		"body": map[string]any{
			"version":          submitted.Version,
			"artifact_version": submitted.ArtifactVersion,
			"artifact_hash":    hash,
		},
	})
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify failed: %d %s", wVerify.Code, wVerify.Body.String())
	}
	wReview := post("/api/triage", map[string]any{
		"action":          "review",
		"project_id":      projectID,
		"task_id":         taskID,
		"idempotency_key": "desk-e2e-review",
		"body": map[string]any{
			"version":          submitted.Version,
			"artifact_version": submitted.ArtifactVersion,
			"artifact_hash":    hash,
			"approve":          true,
			"reason":           "approved from desktop companion",
		},
	})
	if wReview.Code != http.StatusOK || !strings.Contains(wReview.Body.String(), `"completed"`) {
		t.Fatalf("review failed: %d %s", wReview.Code, wReview.Body.String())
	}
	wAck := post("/api/deliveries/ack", map[string]any{
		"ids":             []string{st.Deliveries[0].ID},
		"idempotency_key": "desk-e2e-ack",
	})
	if wAck.Code != http.StatusOK {
		t.Fatalf("ack failed: %d %s", wAck.Code, wAck.Body.String())
	}
	if w := post("/api/deliveries/poll", map[string]any{"limit": 20}); w.Code != http.StatusOK {
		t.Fatalf("poll after ack: %d", w.Code)
	}
	var after struct{ Deliveries []cc.Delivery }
	if err := json.Unmarshal(get("/api/state").Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	for _, d := range after.Deliveries {
		if d.ID == st.Deliveries[0].ID {
			t.Fatal("acknowledged delivery still visible after polling the real store")
		}
	}

	// 5. Cross-origin workbench navigation rejected; internal pointer accepted.
	if wBadNav := post("/api/open-workbench", map[string]any{"target": "https://evil.example/command-center"}); wBadNav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on cross-origin nav, got %d", wBadNav.Code)
	}
	if wGoodNav := post("/api/open-workbench", map[string]any{"target": "/projects/" + projectID + "/tasks/" + taskID}); wGoodNav.Code != http.StatusOK || !strings.Contains(wGoodNav.Body.String(), "/command-center") {
		t.Fatalf("unexpected good nav: %d %s", wGoodNav.Code, wGoodNav.Body.String())
	}

	// 6. Local workspace protects .env and blocks .. traversal.
	wLocal := get("/api/local-workspace")
	if wLocal.Code != http.StatusOK {
		t.Fatalf("local-workspace failed: %d %s", wLocal.Code, wLocal.Body.String())
	}
	var lw struct {
		Entries []LocalEntry `json:"entries"`
	}
	_ = json.Unmarshal(wLocal.Body.Bytes(), &lw)
	sawEnvProtected := false
	for _, entry := range lw.Entries {
		if entry.Name == ".env" && entry.Protected {
			sawEnvProtected = true
		}
	}
	if !sawEnvProtected {
		t.Fatalf("expected .env marked protected, got %+v", lw.Entries)
	}
	if wEsc := get("/api/local-workspace?path=.."); wEsc.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal, got %d", wEsc.Code)
	}

	// 7. Revoking workspace role closes open WS with 1008 and halts watcher permanently as "revoked".
	if _, err := store.SetWorkspaceRole(ctx, owner, "desk-rev-role", cc.DefaultWorkspace, reviewer.ActorID, cc.RoleNone); err != nil {
		t.Fatal(err)
	}
	revDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(revDeadline) {
		var cur struct {
			StreamStatus string `json:"stream_status"`
		}
		_ = json.Unmarshal(get("/api/state").Body.Bytes(), &cur)
		if cur.StreamStatus == "revoked" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	var afterRev struct {
		StreamStatus string `json:"stream_status"`
	}
	_ = json.Unmarshal(get("/api/state").Body.Bytes(), &afterRev)
	if afterRev.StreamStatus != "revoked" {
		t.Fatalf("expected stream_status=revoked after role revocation, got %q", afterRev.StreamStatus)
	}
	// Revoking the access token also rejects subsequent REST polls fail-closed.
	if _, err := store.RevokeAccessToken(ctx, owner, "desk-rev-tok", cc.DefaultWorkspace, tok.Token.ID); err != nil {
		t.Fatal(err)
	}
	if wPollDenied := post("/api/deliveries/poll", map[string]any{"limit": 10}); wPollDenied.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on delivery poll after token revocation, got %d %s", wPollDenied.Code, wPollDenied.Body.String())
	}

	// Confirm zero plaintext secrets on disk in configDir.
	dirEntries, err := os.ReadDir(configDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range dirEntries {
		data, readErr := os.ReadFile(filepath.Join(configDir, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if bytes.Contains(data, []byte(tok.Secret)) {
			t.Fatalf("plaintext token leaked on disk in %s", entry.Name())
		}
	}
}

func TestDesktopGitDiffSeparatesIndexWorktreeAndUntrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		flags := []string{
			"-C", repo, "-c", "core.longpaths=true", "-c", "core.autocrlf=false", "-c", "commit.gpgSign=false",
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		}
		if out, err := exec.Command("git", append(flags, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("fixture git %v: %v %s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	diff := func(name string, staged bool) string {
		t.Helper()
		got, err := ReadLocalGitDiff(context.Background(), repo, "", name, staged)
		if err != nil || got.Path != name || got.Staged != staged {
			t.Fatalf("diff %s staged=%v err=%v", name, staged, err)
		}
		return got.Diff
	}
	run("init")
	write("app.txt", "base")
	write("file1.txt", "other")
	write(".gitignore", "ignored.txt")
	run("add", "--", "app.txt", "file1.txt", ".gitignore")
	run("commit", "-m", "synthetic baseline")
	if diff("app.txt", false) != "" {
		t.Error("clean file displayed as added")
	}
	write("app.txt", "indexed")
	run("add", "--", "app.txt")
	if diff("app.txt", false) != "" {
		t.Error("staged-only edit displayed as a working change")
	}
	if got := diff("app.txt", true); !strings.Contains(got, "-base\n+indexed") {
		t.Error("missing staged delta")
	}
	write("app.txt", "working")
	if got := diff("app.txt", false); !strings.Contains(got, "-indexed\n+working") {
		t.Error("working delta must compare against the index")
	}
	if got := diff("app.txt", true); !strings.Contains(got, "+indexed") || strings.Contains(got, "+working") {
		t.Error("working changes leaked into staged view")
	}
	write("ignored.txt", "ignored")
	if diff("ignored.txt", false) != "" {
		t.Error("ignored file previewed")
	}
	write("file1.txt", "different-file")
	write("file[1].txt", "literal-path")
	if got := diff("file[1].txt", false); !strings.Contains(got, "+literal-path") || strings.Contains(got, "different-file") {
		t.Error("file name was interpreted as a pattern")
	}
	if diff("file[1].txt", true) != "" {
		t.Error("untracked file appeared in the index")
	}
}

func TestLocalGitInspectorUsesGitDiagnosticsProtectsSecretsAndReadsDiff(t *testing.T) {
	ctx := context.Background()

	emptySnap, err := InspectLocalGitWorkspace(ctx, "", "")
	if err != nil || emptySnap.Configured || emptySnap.DiagnosticAuthority != "diagnostic_only_non_authoritative" {
		t.Fatalf("unexpected empty snapshot: %+v err=%v", emptySnap, err)
	}

	nonGitDir := t.TempDir()
	nonGitSnap, err := InspectLocalGitWorkspace(ctx, nonGitDir, "")
	if err != nil || !nonGitSnap.Configured || nonGitSnap.IsGitRepo {
		t.Fatalf("unexpected non-git snapshot: %+v err=%v", nonGitSnap, err)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}

	repo := t.TempDir()
	foreign := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, runErr, string(out))
		}
	}
	gitRun("init")
	gitRun("config", "user.email", "test@example.invalid")
	gitRun("config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc Hello() string { return \"old\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "app.go")
	gitRun("commit", "-m", "initial")

	// Modify tracked file with a synthetic token, add untracked file and protected .env file.
	const syntheticToken = "ccpat_test_secret_token_123456"
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nconst tok = \""+syntheticToken+"\"\nfunc Hello() string { return \"new\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("untracked preview line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("API_KEY=super_secret_env\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	snap, err := InspectLocalGitWorkspace(ctx, repo, "")
	if err != nil {
		t.Fatalf("InspectLocalGitWorkspace: %v", err)
	}
	if !snap.IsGitRepo || len(snap.Worktrees) == 0 || snap.Head == "" {
		t.Fatalf("unexpected git snapshot: %+v", snap)
	}
	sawApp, sawNotes, sawEnvProtected := false, false, false
	for _, ch := range snap.Changes {
		switch ch.Path {
		case "app.go":
			sawApp = ch.Unstaged && !ch.Protected
		case "notes.txt":
			sawNotes = ch.Untracked && !ch.Protected
		case ".env":
			sawEnvProtected = ch.Protected
		}
	}
	if !sawApp || !sawNotes || !sawEnvProtected {
		t.Fatalf("expected app.go/notes.txt/.env(protected) in changes, got %+v", snap.Changes)
	}

	// Tracked diff must include '+' lines and scrub synthetic ccpat_ token.
	appDiff, err := ReadLocalGitDiff(ctx, repo, "", "app.go", false)
	if err != nil {
		t.Fatalf("ReadLocalGitDiff(app.go): %v", err)
	}
	if !strings.Contains(appDiff.Diff, "+const tok") || strings.Contains(appDiff.Diff, syntheticToken) || !strings.Contains(appDiff.Diff, "[REDACTED]") {
		t.Fatalf("unexpected redacted diff for app.go: %+v", appDiff)
	}

	// Untracked file preview.
	notesDiff, err := ReadLocalGitDiff(ctx, repo, "", "notes.txt", false)
	if err != nil || !strings.Contains(notesDiff.Diff, "+untracked preview line") {
		t.Fatalf("unexpected untracked diff: %+v err=%v", notesDiff, err)
	}

	// Protected file must never leak content or diff.
	envDiff, err := ReadLocalGitDiff(ctx, repo, "", ".env", false)
	if err != nil || !envDiff.Protected || envDiff.Diff != "" {
		t.Fatalf("expected protected empty diff for .env, got %+v err=%v", envDiff, err)
	}

	// Path traversal, flag injection, and foreign worktree must be rejected.
	if _, err := ReadLocalGitDiff(ctx, repo, "", "../escape.txt", false); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if _, err := ReadLocalGitDiff(ctx, repo, "", "--output=/tmp/x", false); err == nil {
		t.Fatal("expected flag injection rejection")
	}
	if _, err := InspectLocalGitWorkspace(ctx, repo, foreign); err == nil {
		t.Fatal("expected foreign worktree rejection")
	}
}

func TestDesktopDeliveryAckFencesLatePollAndPreservesOtherIDs(t *testing.T) {
	started, resume := make(chan struct{}), make(chan struct{})
	items := func(ids ...string) cc.DeviceDeliveries {
		out := cc.DeviceDeliveries{DeviceID: "desktop", WorkspaceID: "default"}
		for _, id := range ids {
			out.Items = append(out.Items, cc.Delivery{ID: id, TaskID: "work", ProjectID: "demo"})
		}
		return out
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			switch r.URL.Query().Get("limit") {
			case "1":
				close(started)
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
				writeJSON(w, 200, items("old"))
			case "2":
				writeJSON(w, 200, items("new"))
			default:
				writeJSON(w, 200, items("old", "other"))
			}
			return
		}
		switch r.Header.Get("Idempotency-Key") {
		case "failed":
			w.WriteHeader(503)
		case "wrong-device":
			writeJSON(w, 200, cc.DeliveryAck{DeviceID: "other", Acknowledged: 1})
		case "missing-count":
			writeJSON(w, 200, map[string]string{"device_id": "desktop"})
		default:
			// Upstream may already have stored the acknowledgement.
			writeJSON(w, 200, cc.DeliveryAck{DeviceID: "desktop", Acknowledged: 0})
		}
	}))
	defer srv.Close()
	app, err := newDesktopApp("127.0.0.1:19449", t.TempDir(), true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	p := Profile{BaseURL: srv.URL, WorkspaceID: "default", DeviceID: "desktop", CredentialRef: "fixture", AuthMode: "bearer"}
	app.activeProfile = &p
	if err := app.vault.Set(p.CredentialRef, "synthetic-token"); err != nil {
		t.Fatal(err)
	}
	poll := func(n int) {
		t.Helper()
		if _, status, err := app.pollDeliveriesFor(context.Background(), p, n); status != 200 || err != nil {
			t.Fatalf("poll status=%d err=%v", status, err)
		}
	}
	ack := func(key string, status int) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"ids": []string{"old"}, "idempotency_key": key})
		w := httptest.NewRecorder()
		app.handleAckDeliveries(w, httptest.NewRequest(http.MethodPost, "/api/deliveries/ack", bytes.NewReader(raw)))
		if w.Code != status {
			t.Errorf("ack %s status=%d want %d", key, w.Code, status)
		}
	}
	check := func(want string) {
		t.Helper()
		app.mu.Lock()
		defer app.mu.Unlock()
		var ids []string
		for _, d := range app.deliveries {
			ids = append(ids, d.ID)
		}
		if strings.Join(ids, ",") != want {
			t.Errorf("cached %v, want %s", ids, want)
		}
	}
	poll(3)
	ack("failed", 503)
	ack("wrong-device", 502)
	ack("missing-count", 502)
	check("old,other")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = app.pollDeliveriesFor(context.Background(), p, 1)
	}()
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("poll did not start")
	}
	ack("retry", 200)
	check("other")
	ack("retry", 200)
	poll(2)
	close(resume)
	<-done
	check("other,new")
}

func TestDesktopJSContextIsolationAndRaceRegression(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node binary unavailable for desktop.js unit tests: %v", err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "desktop.test.mjs")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--test", "--test-reporter=tap", script)
	out, runErr := cmd.CombinedOutput()
	text := string(out)
	if runErr != nil {
		t.Fatalf("desktop.test.mjs failed: %v\n%s", runErr, text)
	}
	// AGENTS.md §6: a zero-test or skipped-only run is not a pass.
	passCount, failCount, skipCount := -1, -1, -1
	if m := regexp.MustCompile(`(?m)^# pass ([0-9]+)$`).FindStringSubmatch(text); len(m) == 2 {
		passCount, _ = strconv.Atoi(m[1])
	}
	if m := regexp.MustCompile(`(?m)^# fail ([0-9]+)$`).FindStringSubmatch(text); len(m) == 2 {
		failCount, _ = strconv.Atoi(m[1])
	}
	if m := regexp.MustCompile(`(?m)^# skipped ([0-9]+)$`).FindStringSubmatch(text); len(m) == 2 {
		skipCount, _ = strconv.Atoi(m[1])
	}
	if passCount < 26 || failCount != 0 || skipCount != 0 {
		t.Fatalf("unexpected TAP summary (pass=%d fail=%d skip=%d):\n%s", passCount, failCount, skipCount, text)
	}
}

func TestDesktopProfileSwitchCommitsAfterRegistration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspaces/default/devices" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-accepted" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, cc.Device{ID: "device"})
	}))
	defer srv.Close()
	const host = "127.0.0.1:19448"
	app, err := newDesktopApp(host, t.TempDir(), true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	old := Profile{
		ID: "local", Label: "Original", BaseURL: srv.URL, WorkspaceID: "default",
		CredentialRef: "ref", AuthMode: "bearer", DeviceID: "device", DeviceLabel: "Desktop", DefaultProjectID: "alpha",
	}
	if _, err := app.profiles.Upsert(old); err != nil {
		t.Fatal(err)
	}
	if err := app.vault.Set(old.CredentialRef, "synthetic-old"); err != nil {
		t.Fatal(err)
	}
	app.activeProfile = &old
	app.watchedProjectID = "alpha"
	app.recentStreamEvents = []json.RawMessage{json.RawMessage(`{"project_id":"alpha"}`)}
	next := old
	next.Label, next.DefaultProjectID = "New", ""
	save := func(secret string, status int) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"profile": next, "secret": secret})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/profile", bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", app.csrf)
		app.ServeHTTP(w, req)
		if w.Code != status || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("profile response status=%d, want %d without secret", w.Code, status)
		}
	}
	save("synthetic-rejected", http.StatusForbidden)
	if got, err := app.currentProfile(); err != nil || got.Label != old.Label {
		t.Error("rejected registration replaced the active profile")
	}
	if stored, err := app.profiles.Load(); err != nil || len(stored) != 1 || stored[0].Label != old.Label {
		t.Error("rejected registration changed persisted profiles")
	}
	if secret, err := app.resolveAuth(old); err != nil || secret != "synthetic-old" {
		t.Error("rejected registration replaced the active credential")
	}
	save("synthetic-accepted", http.StatusOK)
	if got, err := app.currentProfile(); err != nil || got.Label != next.Label || app.watchedProjectID != "" || len(app.recentStreamEvents) != 0 {
		t.Error("accepted profile inherited the previous stream selection")
	}
	if secret, err := app.resolveAuth(next); err != nil || secret != "synthetic-accepted" {
		t.Error("accepted credential was not persisted")
	}
}

func TestADEBootstrapRejectsUnavailableOrMismatchedTaskScope(t *testing.T) {
	for _, failure := range []string{"scoped-fetch", "project", "task", "graph", "facts", "facts-version", "deliverables", "artifact", "artifact-ref"} {
		t.Run(failure, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/projects":
					writeJSON(w, http.StatusOK, []cc.Project{{ID: "alpha", WorkspaceID: "default"}})
				case "/v1/projects/alpha/ide-workspace":
					ide := cc.IDEWorkspaceView{
						ProtocolVersion: cc.ProtocolVersion, WorkspaceID: "default",
						Project: cc.Project{ID: "alpha", WorkspaceID: "default"},
						Graph:   cc.Graph{Tasks: []cc.Task{{ProjectID: "alpha", ID: "work", Version: 3}}},
						TaskID:  r.URL.Query().Get("task"),
					}
					if ide.TaskID != "" {
						switch failure {
						case "scoped-fetch":
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						case "project":
							ide.Project.ID = "beta"
						case "task":
							ide.TaskID = "different"
						case "graph":
							ide.Graph.Tasks[0].ProjectID = "beta"
						case "artifact":
							ide.Graph.Tasks[0].ArtifactVersion = 1
							ide.Graph.Tasks[0].ArtifactHash = "expected"
						case "artifact-ref":
							ide.ScopedArtifacts = []cc.IDEArtifactRef{{TaskID: "different"}}
						}
					}
					writeJSON(w, http.StatusOK, ide)
				case "/v1/projects/alpha/tasks/work/facts":
					facts := cc.TaskFactModel{ProjectID: "alpha", TaskID: "work", TaskVersion: 3}
					if failure == "facts" {
						facts.ProjectID = "beta"
					} else if failure == "facts-version" {
						facts.TaskVersion++
					}
					writeJSON(w, http.StatusOK, facts)
				case "/v1/projects/alpha/tasks/work/deliverables":
					if failure == "deliverables" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					d := cc.Deliverables{Artifacts: []cc.ArtifactVersion{}}
					if failure == "artifact" {
						d.Artifacts = append(d.Artifacts, cc.ArtifactVersion{Version: 1, Hash: "unrelated"})
					}
					writeJSON(w, http.StatusOK, d)
				default:
					writeJSON(w, http.StatusOK, struct{}{})
				}
			}))
			defer srv.Close()
			app, err := newDesktopApp("127.0.0.1:19447", t.TempDir(), true, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			app.activeProfile = &Profile{BaseURL: srv.URL, WorkspaceID: "default", CredentialRef: "test-ref", AuthMode: "bearer"}
			if err := app.vault.Set("test-ref", "synthetic-desktop-token"); err != nil {
				t.Fatal(err)
			}
			for _, query := range []string{"?project=alpha", "?project=alpha&task=work"} {
				w := httptest.NewRecorder()
				app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19447/api/ade/bootstrap"+query, nil))
				if w.Code < 400 || strings.Contains(w.Body.String(), `"ide_workspace"`) {
					t.Errorf("%s %s: unsafe bootstrap response status=%d", failure, query, w.Code)
				}
			}
		})
	}
}

func TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables(t *testing.T) {
	ctx := context.Background()
	store, err := cc.Open(filepath.Join(t.TempDir(), "bootstrap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-boot", ActorID: "owner-boot", Kind: cc.Human}
	mock := cc.Principal{TenantID: "org-boot", ActorID: "mock-boot", Kind: cc.Mock}
	org, err := store.CreateOrganization(ctx, owner, "boot-org", "Bootstrap Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	mock.TenantID = org.ID

	const projectID = "boot-proj"
	if _, err := store.CreateProject(ctx, owner, "boot-proj-key", projectID, "Bootstrap Project"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAgent(ctx, owner, "boot-agent-key", cc.DefaultWorkspace, mock.ActorID, "Bootstrap Mock"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterMock(ctx, owner, "boot-reg-mock", projectID, mock.ActorID); err != nil {
		t.Fatal(err)
	}

	// Two tasks each carrying a distinct immutable artifact hash.
	taskIDs := []string{"boot-task-a", "boot-task-b"}
	hashes := map[string]string{}
	for i, id := range taskIDs {
		task, err := store.CreateTask(ctx, owner, "boot-create-"+id, projectID, cc.NewTask{
			ID: id, Title: id, Objective: "objective " + id, Acceptance: "accept " + id, Budget: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := store.Claim(ctx, mock, "boot-claim-"+id, projectID, id, cc.Claim{Version: task.Version, LeaseSeconds: 120})
		if err != nil {
			t.Fatal(err)
		}
		started, err := store.Start(ctx, mock, "boot-start-"+id, projectID, id, cc.LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
		if err != nil {
			t.Fatal(err)
		}
		payload := []byte("bootstrap artifact content for " + id + "\n")
		sum := sha256.Sum256(payload)
		hash := hex.EncodeToString(sum[:])
		hashes[id] = hash
		submitted, err := store.SubmitResult(ctx, mock, "boot-submit-"+id, projectID, id, cc.Result{
			LeaseCommand: cc.LeaseCommand{Version: started.Version, LeaseID: started.LeaseID},
			ArtifactHash: hash,
			Evidence:     "evidence " + id,
			Usage:        int64(i + 1),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.AttachArtifactContent(ctx, mock, "boot-attach-"+id, projectID, id, submitted.ArtifactVersion, cc.ArtifactContentUpload{
			Hash: hash, Content: payload,
		}); err != nil {
			t.Fatal(err)
		}
	}

	tok, err := store.CreateAccessToken(ctx, owner, "boot-tok", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "bootstrap-owner", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	authFn := func(r *http.Request) (cc.Principal, error) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(secret) == "" {
			return cc.Principal{}, cc.ErrDenied
		}
		p, _, authErr := store.AuthenticateAccessToken(r.Context(), strings.TrimSpace(secret))
		return p, authErr
	}
	mux := http.NewServeMux()
	mux.Handle("/", cc.NewHTTPHandler(store, authFn))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	app, err := newDesktopApp("127.0.0.1:19446", t.TempDir(), true, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	wSave := httptest.NewRecorder()
	rawSave, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id": "boot-profile", "label": "Boot", "baseUrl": srv.URL, "workspaceId": cc.DefaultWorkspace,
			"authMode": "bearer", "credentialRef": "boot-cred", "deviceId": "boot-dev-1", "deviceLabel": "Boot Device",
		},
		"secret": tok.Secret,
	})
	wSaveReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19446/api/profile", bytes.NewReader(rawSave))
	wSaveReq.Header.Set("Origin", "http://127.0.0.1:19446")
	wSaveReq.Header.Set("X-CSRF-Token", app.csrf)
	wSaveReq.Header.Set("Content-Type", "application/json")
	app.ServeHTTP(wSave, wSaveReq)
	if wSave.Code != http.StatusOK {
		t.Fatalf("save profile failed: %d %s", wSave.Code, wSave.Body.String())
	}

	type scopedArt struct {
		TaskID string `json:"task_id"`
		Hash   string `json:"hash"`
	}
	type artifactItem struct {
		Hash string `json:"hash"`
	}
	fetchBootstrap := func(query string) (string, string, []string, []string, []string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19446/api/ade/bootstrap"+query, nil)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("bootstrap %s = %d %s", query, w.Code, w.Body.String())
		}
		var payload struct {
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
			IDE       struct {
				TaskID          string      `json:"task_id"`
				ScopedArtifacts []scopedArt `json:"scoped_artifacts"`
			} `json:"ide_workspace"`
			Deliverables *struct {
				Artifacts []artifactItem `json:"artifacts"`
			} `json:"deliverables"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		var scopedTaskIDs, scopedHashes, deliverableHashes []string
		for _, s := range payload.IDE.ScopedArtifacts {
			scopedTaskIDs = append(scopedTaskIDs, s.TaskID)
			scopedHashes = append(scopedHashes, s.Hash)
		}
		if payload.Deliverables != nil {
			for _, a := range payload.Deliverables.Artifacts {
				deliverableHashes = append(deliverableHashes, a.Hash)
			}
		}
		return payload.ProjectID, payload.TaskID, scopedTaskIDs, scopedHashes, deliverableHashes
	}

	// 1. Bootstrap without explicit task query: resolved task_id, ide_workspace.task_id, scoped_artifacts and deliverables must all match.
	pid, gotTask, scopedTaskIDs, scopedHashes, delHashes := fetchBootstrap("?project=" + projectID)
	if pid != projectID || gotTask != taskIDs[0] {
		t.Fatalf("default task must resolve to %q, got project=%q task=%q", taskIDs[0], pid, gotTask)
	}
	for _, id := range scopedTaskIDs {
		if id != gotTask {
			t.Fatalf("scoped_artifacts contains another task %q when resolved task is %q", id, gotTask)
		}
	}
	if len(scopedHashes) != 1 || scopedHashes[0] != hashes[taskIDs[0]] {
		t.Fatalf("scoped_artifacts hashes = %v, want only %s", scopedHashes, hashes[taskIDs[0]])
	}
	if len(delHashes) != 1 || delHashes[0] != hashes[taskIDs[0]] {
		t.Fatalf("deliverables hashes = %v, want only %s (never %s)", delHashes, hashes[taskIDs[0]], hashes[taskIDs[1]])
	}

	// 2. Explicit second task: deliverables and scoped artifacts strictly bound to that task.
	_, gotTask2, scopedTaskIDs2, _, delHashes2 := fetchBootstrap("?project=" + projectID + "&task=" + taskIDs[1])
	if gotTask2 != taskIDs[1] {
		t.Fatalf("explicit task_id = %q, want %q", gotTask2, taskIDs[1])
	}
	for _, id := range scopedTaskIDs2 {
		if id != taskIDs[1] {
			t.Fatalf("explicit task scoped_artifacts leaked %q", id)
		}
	}
	if len(delHashes2) != 1 || delHashes2[0] != hashes[taskIDs[1]] {
		t.Fatalf("explicit task deliverables hashes = %v, want only %s", delHashes2, hashes[taskIDs[1]])
	}
}

func TestDesktopTaskGroupChatStructuredMessagesAndReadState(t *testing.T) {
	ctx := context.Background()
	store, err := cc.Open(filepath.Join(t.TempDir(), "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-chat", ActorID: "owner-chat", Kind: cc.Human}
	viewer := cc.Principal{TenantID: "org-chat", ActorID: "viewer-chat", Kind: cc.Human}
	mock1 := cc.Principal{TenantID: "org-chat", ActorID: "mock-1", Kind: cc.Mock}
	mock2 := cc.Principal{TenantID: "org-chat", ActorID: "mock-2", Kind: cc.Mock}
	org, err := store.CreateOrganization(ctx, owner, "chat-org", "Chat Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	viewer.TenantID = org.ID
	mock1.TenantID = org.ID
	mock2.TenantID = org.ID

	if _, err := store.SetWorkspaceRole(ctx, owner, "chat-viewer-role", cc.DefaultWorkspace, viewer.ActorID, cc.RoleViewer); err != nil {
		t.Fatal(err)
	}
	const projectID = "chat-proj"
	if _, err := store.CreateProject(ctx, owner, "chat-proj-key", projectID, "Chat Project"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []cc.Principal{mock1, mock2} {
		if _, err := store.CreateAgent(ctx, owner, "chat-agent-"+m.ActorID, cc.DefaultWorkspace, m.ActorID, m.ActorID); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterMock(ctx, owner, "chat-reg-"+m.ActorID, projectID, m.ActorID); err != nil {
			t.Fatal(err)
		}
	}

	task, err := store.CreateTask(ctx, owner, "chat-task-key", projectID, cc.NewTask{
		ID: "room-1", Title: "Room Task", Objective: "group chat test", Acceptance: "messages isolated", Budget: 25, MaxRounds: 4,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Owner sends 1 lobby message and 1 task message; mock-1 & mock-2 send structured messages.
	if _, err := store.SendMessage(ctx, owner, "chat-lobby-1", projectID, cc.NewMessage{
		Type: cc.MessageSend, Text: "Project lobby announcement",
	}); err != nil {
		t.Fatal(err)
	}
	ownerTok, err := store.CreateAccessToken(ctx, owner, "chat-owner-tok", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "chat-owner", Scopes: []cc.AccessTokenScope{cc.ScopeRead, cc.ScopeMessageSend}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	viewerTok, err := store.CreateAccessToken(ctx, viewer, "chat-viewer-tok", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "chat-viewer", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	authFn := func(r *http.Request) (cc.Principal, error) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(secret) == "" {
			return cc.Principal{}, cc.ErrDenied
		}
		p, _, authErr := store.AuthenticateAccessToken(r.Context(), strings.TrimSpace(secret))
		return p, authErr
	}
	mux := http.NewServeMux()
	mux.Handle("/", cc.NewHTTPHandler(store, authFn))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	makeApp := func(host, credRef, secret string) *desktopApp {
		t.Helper()
		app, err := newDesktopApp(host, t.TempDir(), true, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		if err := app.vault.Set(credRef, secret); err != nil {
			t.Fatal(err)
		}
		app.activeProfile = &Profile{
			ID: credRef, Label: credRef, BaseURL: srv.URL, WorkspaceID: cc.DefaultWorkspace,
			AuthMode: "bearer", CredentialRef: credRef, DeviceID: credRef, DeviceLabel: credRef, DefaultProjectID: projectID,
		}
		return app
	}
	postDesktop := func(app *desktopApp, host, path string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-CSRF-Token", app.csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}

	ownerHost := "127.0.0.1:19451"
	ownerApp := makeApp(ownerHost, "owner-chat-cred", ownerTok.Secret)

	// Send 4 task-room messages (MaxRounds = 4): text, request.help, request.tool, proposal.replan (with causation_id).
	w1 := postDesktop(ownerApp, ownerHost, "/api/messages/send", map[string]any{
		"project_id": projectID, "task_id": task.ID, "message_type": "message.send",
		"text": "Room kickoff", "idempotency_key": "chat-m1",
	})
	if w1.Code != http.StatusOK {
		t.Fatalf("message 1 failed: %d %s", w1.Code, w1.Body.String())
	}
	var m1 cc.Message
	_ = json.Unmarshal(w1.Body.Bytes(), &m1)

	helpMsg, err := store.SendMessage(ctx, mock1, "chat-m2", projectID, cc.NewMessage{
		Type: cc.MessageHelp, TaskID: task.ID, CausationID: m1.ID,
		Payload: json.RawMessage(`{"question":"Need schema check","blocking":true}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SendMessage(ctx, mock2, "chat-m3", projectID, cc.NewMessage{
		Type: cc.MessageTool, TaskID: task.ID, CausationID: helpMsg.ID,
		Payload: json.RawMessage(`{"tool":"git-status","reason":"verify diff"}`),
	}); err != nil {
		t.Fatal(err)
	}
	w4 := postDesktop(ownerApp, ownerHost, "/api/messages/send", map[string]any{
		"project_id": projectID, "task_id": task.ID, "message_type": "proposal.replan",
		"causation_id": helpMsg.ID, "payload": map[string]any{"summary": "Split task", "changes": []string{"step-1", "step-2"}},
		"idempotency_key": "chat-m4",
	})
	if w4.Code != http.StatusOK {
		t.Fatalf("message 4 (proposal.replan) failed: %d %s", w4.Code, w4.Body.String())
	}

	// 5th message must hit MaxRounds=4 -> HTTP 409 Conflict.
	w5 := postDesktop(ownerApp, ownerHost, "/api/messages/send", map[string]any{
		"project_id": projectID, "task_id": task.ID, "message_type": "message.send",
		"text": "Overflow round", "idempotency_key": "chat-m5",
	})
	if w5.Code != http.StatusConflict {
		t.Fatalf("expected HTTP 409 on MaxRounds overflow, got %d %s", w5.Code, w5.Body.String())
	}

	// Task state, version, and budget must be completely untouched by chat messages.
	afterTask, err := store.GetTask(ctx, owner, projectID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterTask.State != task.State || afterTask.Version != task.Version || afterTask.Usage != task.Usage || afterTask.Budget != task.Budget {
		t.Fatalf("group chat mutated task: before=%+v after=%+v", task, afterTask)
	}

	// Viewer boots desktop ADE -> sees project_messages, workspace_agents, chat_policy, and unread_count > 0.
	viewerHost := "127.0.0.1:19452"
	viewerApp := makeApp(viewerHost, "viewer-chat-cred", viewerTok.Secret)
	type chatBootstrap struct {
		ProjectMessages  []cc.Message        `json:"project_messages"`
		ProjectThrough   int64               `json:"project_messages_through"`
		TaskThrough      int64               `json:"task_messages_through"`
		WorkspaceAgents  []cc.AgentIdentity  `json:"workspace_agents"`
		ProjectReadState cc.MessageReadState `json:"project_read_state"`
		TaskReadState    cc.MessageReadState `json:"task_read_state"`
		ChatPolicy       map[string]string   `json:"chat_policy"`
	}
	loadChat := func() chatBootstrap {
		t.Helper()
		wBoot := httptest.NewRecorder()
		viewerApp.ServeHTTP(wBoot, httptest.NewRequest(http.MethodGet, "http://"+viewerHost+"/api/ade/bootstrap?project="+projectID+"&task="+task.ID, nil))
		if wBoot.Code != http.StatusOK {
			t.Fatalf("viewer bootstrap failed: %d %s", wBoot.Code, wBoot.Body.String())
		}
		var boot chatBootstrap
		if err := json.Unmarshal(wBoot.Body.Bytes(), &boot); err != nil {
			t.Fatal(err)
		}
		return boot
	}
	boot := loadChat()
	if len(boot.ProjectMessages) != 5 {
		t.Fatalf("expected 5 project_messages (1 lobby + 4 task), got %d", len(boot.ProjectMessages))
	}
	if len(boot.WorkspaceAgents) != 2 {
		t.Fatalf("expected 2 workspace_agents, got %d", len(boot.WorkspaceAgents))
	}
	if boot.ChatPolicy["context_isolation"] != "isolated_discussion_only" || boot.ChatPolicy["agent_scope"] != "project_registered_agents" {
		t.Fatalf("unexpected chat_policy: %+v", boot.ChatPolicy)
	}
	if boot.ProjectReadState.ProjectID != projectID || boot.ProjectReadState.TaskID != "" || boot.ProjectReadState.UnreadCount != 5 {
		t.Fatalf("expected 5 unread project messages, got %+v", boot.ProjectReadState)
	}
	if boot.TaskReadState.UnreadCount != 4 || boot.TaskReadState.LatestSequence <= 0 {
		t.Fatalf("expected task unread_count=4, got %+v", boot.TaskReadState)
	}

	// Viewer marks task room read -> unread_count becomes 0 on subsequent bootstrap.
	wRead := postDesktop(viewerApp, viewerHost, "/api/chat/read", map[string]any{
		"project_id": projectID, "task_id": task.ID,
		"cursor": boot.TaskReadState.LatestSequence, "version": boot.TaskReadState.Version,
		"idempotency_key": "chat-read-1",
	})
	if wRead.Code != http.StatusOK {
		t.Fatalf("viewer mark read failed: %d %s", wRead.Code, wRead.Body.String())
	}
	var readAfter cc.MessageReadState
	if err := json.Unmarshal(wRead.Body.Bytes(), &readAfter); err != nil {
		t.Fatal(err)
	}
	if readAfter.UnreadCount != 0 || readAfter.Cursor != boot.TaskReadState.LatestSequence {
		t.Fatalf("expected unread_count=0 after mark read, got %+v", readAfter)
	}
	if readAfter.ProjectID != projectID || readAfter.TaskID != task.ID || readAfter.Version != boot.TaskReadState.Version+1 {
		t.Fatalf("unexpected task scope or version after mark read: %+v", readAfter)
	}
	refreshed := loadChat()
	if refreshed.TaskReadState != readAfter {
		t.Fatalf("reloaded task cursor = %+v, want %+v", refreshed.TaskReadState, readAfter)
	}
	if refreshed.ProjectReadState != boot.ProjectReadState {
		t.Fatalf("task read changed project cursor: before=%+v after=%+v", boot.ProjectReadState, refreshed.ProjectReadState)
	}
	t.Run("task_after_full_project_page", func(t *testing.T) {
		for i := 0; i < 200; i++ {
			if _, err := store.SendMessage(ctx, owner, "fill-"+strconv.Itoa(i), projectID, cc.NewMessage{Type: cc.MessageSend, Text: "synthetic lobby"}); err != nil {
				t.Fatal(err)
			}
		}
		late, err := store.CreateTask(ctx, owner, "new-room", projectID, cc.NewTask{ID: "late-room", Title: "Late", Objective: "page", Acceptance: "read", Budget: 5})
		if err != nil {
			t.Fatal(err)
		}
		msg, err := store.SendMessage(ctx, owner, "late-msg", projectID, cc.NewMessage{Type: cc.MessageSend, Text: "late fixture", TaskID: late.ID})
		if err != nil {
			t.Fatal(err)
		}
		previous := task
		task = late
		defer func() { task = previous }()
		page := loadChat()
		if len(page.ProjectMessages) != 201 || page.ProjectMessages[200].ID != msg.ID || page.TaskThrough != msg.Sequence || page.ProjectThrough != page.ProjectMessages[199].Sequence || page.ProjectThrough >= msg.Sequence {
			t.Fatalf("merged rows=%d project=%d task=%d", len(page.ProjectMessages), page.ProjectThrough, page.TaskThrough)
		}
		marked := postDesktop(viewerApp, viewerHost, "/api/chat/read", map[string]any{"project_id": projectID, "cursor": page.ProjectThrough, "version": page.ProjectReadState.Version, "idempotency_key": "first-project-page"})
		if marked.Code != http.StatusOK {
			t.Fatalf("mark first page: %d %s", marked.Code, marked.Body)
		}
		next := loadChat()
		if next.ProjectThrough != msg.Sequence || next.TaskThrough != msg.Sequence || next.TaskReadState.UnreadCount != 1 || next.ProjectReadState.UnreadCount != 6 {
			t.Fatalf("project=%+v task=%+v", next.ProjectReadState, next.TaskReadState)
		}
		for i, m := range next.ProjectMessages {
			if i > 0 && m.Sequence <= next.ProjectMessages[i-1].Sequence {
				t.Fatal("duplicate or unordered message")
			}
		}
	})
}

func buildDesktopLoopbackHelper(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "helper.go")
	code := `package main
import (
	"fmt"
	"os"
	"time"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "sleep" {
		if len(os.Args) > 2 {
			_ = os.WriteFile(os.Args[2], []byte("ready"), 0o600)
		}
		time.Sleep(15 * time.Second)
		return
	}
	fmt.Println("ok")
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "helper"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", out, src)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper binary: %v\n%s", err, string(outBytes))
	}
	return out
}

func TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback(t *testing.T) {
	ctx := context.Background()
	store, err := cc.Open(filepath.Join(t.TempDir(), "ade-loop.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-ade", ActorID: "owner-1", Kind: cc.Human}
	mock1 := cc.Principal{TenantID: "org-ade", ActorID: "mock-1", Kind: cc.Mock}
	mock2 := cc.Principal{TenantID: "org-ade", ActorID: "mock-2", Kind: cc.Mock}
	org, err := store.CreateOrganization(ctx, owner, "ade-org", "ADE Loopback Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	mock1.TenantID = org.ID
	mock2.TenantID = org.ID

	const projectID = "ade-proj"
	if _, err := store.CreateProject(ctx, owner, "ade-p", projectID, "ADE Project"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mock1.ActorID, mock2.ActorID} {
		if _, err := store.CreateAgent(ctx, owner, "ade-ag-"+id, cc.DefaultWorkspace, id, id); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterMock(ctx, owner, "ade-rm-"+id, projectID, id); err != nil {
			t.Fatal(err)
		}
	}

	root := t.TempDir()
	helperBin := buildDesktopLoopbackHelper(t, root)
	for _, adpID := range []string{"adapter-1", "adapter-2"} {
		if _, err := store.RegisterAdapter(ctx, owner, "ade-adp-"+adpID, cc.DefaultWorkspace, cc.NewAdapter{
			ID:      adpID,
			Kind:    cc.AdapterLocal,
			Version: "test-1",
			Capabilities: cc.AdapterCapabilities{
				MaxConcurrency: 1,
				FileSystem:     "workspace",
			},
			Local: &cc.LocalAdapterConfig{
				Root:     root,
				Programs: []string{helperBin},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CheckAdapterHealth(ctx, owner, "ade-hlth-"+adpID, cc.DefaultWorkspace, adpID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.BindAgentRuntime(ctx, owner, "ade-bind-m1", cc.DefaultWorkspace, mock1.ActorID, cc.BindAgentRuntimeInput{
		ActiveAdapterID: "adapter-1", AllowedAdapters: []string{"adapter-1", "adapter-2"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindAgentRuntime(ctx, owner, "ade-bind-m2", cc.DefaultWorkspace, mock2.ActorID, cc.BindAgentRuntimeInput{
		ActiveAdapterID: "adapter-1", AllowedAdapters: []string{"adapter-1"},
	}); err != nil {
		t.Fatal(err)
	}

	const ownerSecret = "ccpat_synthetic_ade_owner_token_123456"
	bearerAuth := func(r *http.Request) (cc.Principal, error) {
		if r.Header.Get("Authorization") != "Bearer "+ownerSecret {
			return cc.Principal{}, cc.ErrDenied
		}
		return owner, nil
	}
	bearerSrv := httptest.NewServer(cc.NewHTTPHandler(store, bearerAuth))
	defer bearerSrv.Close()

	sessionHandler, err := cc.NewHostHTTPHandler(store, func(r *http.Request) (cc.SessionIdentity, error) {
		if r.Header.Get("Cookie") != "cc_session=ok" {
			return cc.SessionIdentity{}, cc.ErrDenied
		}
		return cc.SessionIdentity{Provider: "desktop-test", Subject: "owner-1", AccountName: "owner-1"}, nil
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	sessionSrv := httptest.NewServer(sessionHandler)
	defer sessionSrv.Close()

	makeApp := func(host, baseURL, authMode, credRef, secret string, client *http.Client) *desktopApp {
		t.Helper()
		app, err := newDesktopApp(host, t.TempDir(), true, client)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		if err := app.vault.Set(credRef, secret); err != nil {
			t.Fatal(err)
		}
		app.activeProfile = &Profile{
			ID: credRef, Label: credRef, BaseURL: baseURL, WorkspaceID: cc.DefaultWorkspace,
			OrganizationID: org.ID, Origin: baseURL, AuthMode: authMode, CredentialRef: credRef,
			DeviceID: credRef, DeviceLabel: credRef, DefaultProjectID: projectID,
		}
		return app
	}
	postDesktop := func(app *desktopApp, host, path string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-CSRF-Token", app.csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}

	deskHost := "127.0.0.1:19455"
	app := makeApp(deskHost, bearerSrv.URL, "bearer", "ade-owner-cred", ownerSecret, bearerSrv.Client())
	sessHost := "127.0.0.1:19456"
	sessApp := makeApp(sessHost, sessionSrv.URL+"/api/command-center", "session", "ade-sess-cred", "cc_session=ok", sessionSrv.Client())

	// Sub-check 1: Stop real running execution via POST /api/executions/cancel, replay, conflict, and session 404 hint.
	execTask, err := store.CreateTask(ctx, owner, "ade-ct-exec", projectID, cc.NewTask{
		ID: "exec-cancel-task", Title: "Exec cancel", Objective: "Cancel running exec", Acceptance: "cancelled", Budget: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	execClaim, err := store.Claim(ctx, mock1, "ade-cl-exec", projectID, execTask.ID, cc.Claim{Version: execTask.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	execRun, err := store.Start(ctx, mock1, "ade-st-exec", projectID, execTask.ID, cc.LeaseCommand{Version: execClaim.Version, LeaseID: execClaim.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	readyFile := filepath.Join(t.TempDir(), "ready.txt")
	execDone := make(chan struct{})
	go func() {
		defer close(execDone)
		_, _ = store.Execute(ctx, mock1, "ade-run-sleep", projectID, execTask.ID, cc.ExecutionRequest{
			Version: execRun.Version, LeaseID: execRun.LeaseID, AdapterID: "adapter-1",
			Argv: []string{helperBin, "sleep", readyFile}, TimeoutSeconds: 30, MaxOutputBytes: 4096,
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper process did not signal ready in time")
		}
		time.Sleep(25 * time.Millisecond)
	}
	execs, err := store.Executions(ctx, owner, projectID, execTask.ID)
	if err != nil || len(execs) != 1 || execs[0].State != cc.ExecutionRunning {
		t.Fatalf("expected 1 running execution, got %+v err=%v", execs, err)
	}
	execID := execs[0].ID

	wCancel := postDesktop(app, deskHost, "/api/executions/cancel", map[string]any{
		"project_id": projectID, "task_id": execTask.ID, "execution_id": execID, "idempotency_key": "desk-cancel-1",
	})
	if wCancel.Code != http.StatusOK {
		t.Fatalf("cancel execution failed: %d %s", wCancel.Code, wCancel.Body.String())
	}
	var cancelledExec cc.Execution
	if err := json.Unmarshal(wCancel.Body.Bytes(), &cancelledExec); err != nil {
		t.Fatal(err)
	}
	if cancelledExec.State != cc.ExecutionCancelled || cancelledExec.TerminationUnconfirmed {
		t.Fatalf("expected confirmed cancelled execution, got %+v", cancelledExec)
	}
	<-execDone

	wReplay := postDesktop(app, deskHost, "/api/executions/cancel", map[string]any{
		"project_id": projectID, "task_id": execTask.ID, "execution_id": execID, "idempotency_key": "desk-cancel-1",
	})
	if wReplay.Code != http.StatusOK || strings.TrimSpace(wReplay.Body.String()) != strings.TrimSpace(wCancel.Body.String()) {
		t.Fatalf("expected identical cancel replay, got %d %s (want %s)", wReplay.Code, wReplay.Body.String(), wCancel.Body.String())
	}

	// Reusing the same idempotency key on a different execution returns 409 conflict.
	wConflict := postDesktop(app, deskHost, "/api/executions/cancel", map[string]any{
		"project_id": projectID, "task_id": execTask.ID, "execution_id": "other-exec-id", "idempotency_key": "desk-cancel-1",
	})
	if wConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 on cancel key conflict, got %d %s", wConflict.Code, wConflict.Body.String())
	}

	// Session mode excludes /executions in HostRoutes -> clear 404 guidance.
	wSessCancel := postDesktop(sessApp, sessHost, "/api/executions/cancel", map[string]any{
		"project_id": projectID, "task_id": execTask.ID, "execution_id": execID, "idempotency_key": "desk-sess-cancel",
	})
	if wSessCancel.Code != http.StatusNotFound || (!strings.Contains(wSessCancel.Body.String(), "bearer") && !strings.Contains(wSessCancel.Body.String(), "ccctl execution-cancel")) {
		t.Fatalf("expected session 404 guidance, got %d %s", wSessCancel.Code, wSessCancel.Body.String())
	}

	// Sub-check 2: Artifact content read-only preview (redacted UTF-8, binary, 404).
	textTask, err := store.CreateTask(ctx, owner, "ade-ct-text", projectID, cc.NewTask{
		ID: "art-text-task", Title: "Artifact text", Objective: "Preview text artifact", Acceptance: "clean preview", Budget: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	textClaim, _ := store.Claim(ctx, mock1, "ade-cl-text", projectID, textTask.ID, cc.Claim{Version: textTask.Version, LeaseSeconds: 120})
	textRun, _ := store.Start(ctx, mock1, "ade-st-text", projectID, textTask.ID, cc.LeaseCommand{Version: textClaim.Version, LeaseID: textClaim.LeaseID})
	textBytes := []byte("report line\ntoken=ccpat_secret_in_artifact_998877\n")
	textSum := sha256.Sum256(textBytes)
	textHash := hex.EncodeToString(textSum[:])
	textSubmitted, err := store.SubmitResult(ctx, mock1, "ade-sub-text", projectID, textTask.ID, cc.Result{
		LeaseCommand: cc.LeaseCommand{Version: textRun.Version, LeaseID: textRun.LeaseID},
		ArtifactHash: textHash, Evidence: "report ready", Usage: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AttachArtifactContent(ctx, mock1, "ade-att-text", projectID, textTask.ID, 1, cc.ArtifactContentUpload{Hash: textHash, Content: textBytes}); err != nil {
		t.Fatal(err)
	}

	wPreview := httptest.NewRecorder()
	app.ServeHTTP(wPreview, httptest.NewRequest(http.MethodGet, "http://"+deskHost+"/api/artifacts/content?project="+projectID+"&task="+textTask.ID+"&version=1", nil))
	if wPreview.Code != http.StatusOK {
		t.Fatalf("artifact preview failed: %d %s", wPreview.Code, wPreview.Body.String())
	}
	var preview struct {
		ProjectID string `json:"project_id"`
		TaskID    string `json:"task_id"`
		Version   int64  `json:"version"`
		Hash      string `json:"hash"`
		Verified  bool   `json:"verified"`
		Binary    bool   `json:"binary"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(wPreview.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.ProjectID != projectID || preview.TaskID != textTask.ID || preview.Version != 1 || preview.Hash != textHash || !preview.Verified || preview.Binary {
		t.Fatalf("unexpected text artifact preview: %+v", preview)
	}
	if !strings.Contains(preview.Text, "[REDACTED]") || strings.Contains(preview.Text, "ccpat_secret_in_artifact_998877") {
		t.Fatalf("expected redacted artifact text, got %q", preview.Text)
	}

	binTask, err := store.CreateTask(ctx, owner, "ade-ct-bin", projectID, cc.NewTask{
		ID: "art-bin-task", Title: "Artifact binary", Objective: "Preview binary artifact", Acceptance: "binary flag", Budget: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	binClaim, _ := store.Claim(ctx, mock1, "ade-cl-bin", projectID, binTask.ID, cc.Claim{Version: binTask.Version, LeaseSeconds: 120})
	binRun, _ := store.Start(ctx, mock1, "ade-st-bin", projectID, binTask.ID, cc.LeaseCommand{Version: binClaim.Version, LeaseID: binClaim.LeaseID})
	binBytes := []byte{0x00, 0x89, 0x50, 0x4e}
	binSum := sha256.Sum256(binBytes)
	binHash := hex.EncodeToString(binSum[:])
	if _, err := store.SubmitResult(ctx, mock1, "ade-sub-bin", projectID, binTask.ID, cc.Result{
		LeaseCommand: cc.LeaseCommand{Version: binRun.Version, LeaseID: binRun.LeaseID},
		ArtifactHash: binHash, Evidence: "binary ready", Usage: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AttachArtifactContent(ctx, mock1, "ade-att-bin", projectID, binTask.ID, 1, cc.ArtifactContentUpload{Hash: binHash, Content: binBytes}); err != nil {
		t.Fatal(err)
	}
	wBin := httptest.NewRecorder()
	app.ServeHTTP(wBin, httptest.NewRequest(http.MethodGet, "http://"+deskHost+"/api/artifacts/content?project="+projectID+"&task="+binTask.ID+"&version=1", nil))
	if wBin.Code != http.StatusOK {
		t.Fatalf("binary preview failed: %d %s", wBin.Code, wBin.Body.String())
	}
	var binPreview struct {
		Verified bool   `json:"verified"`
		Binary   bool   `json:"binary"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(wBin.Body.Bytes(), &binPreview); err != nil {
		t.Fatal(err)
	}
	if !binPreview.Verified || !binPreview.Binary || binPreview.Text != "" {
		t.Fatalf("unexpected binary preview: %+v", binPreview)
	}

	wMiss := httptest.NewRecorder()
	app.ServeHTTP(wMiss, httptest.NewRequest(http.MethodGet, "http://"+deskHost+"/api/artifacts/content?project="+projectID+"&task="+textTask.ID+"&version=2", nil))
	if wMiss.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing artifact content, got %d %s", wMiss.Code, wMiss.Body.String())
	}

	// Sub-check 3: Review reject -> Revision -> bootstrap succeeds with cleared hash.
	wReject := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "review", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-rej-1",
		"body": map[string]any{"version": textSubmitted.Version, "artifact_version": 1, "artifact_hash": textHash, "approve": false, "reason": "needs revision"},
	})
	if wReject.Code != http.StatusOK {
		t.Fatalf("review reject failed: %d %s", wReject.Code, wReject.Body.String())
	}
	var rejected cc.Task
	if err := json.Unmarshal(wReject.Body.Bytes(), &rejected); err != nil {
		t.Fatal(err)
	}
	wRev := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "revision", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-rev-1",
		"body": map[string]any{"version": rejected.Version, "reason": "fix token"},
	})
	if wRev.Code != http.StatusOK {
		t.Fatalf("revision failed: %d %s", wRev.Code, wRev.Body.String())
	}
	var revised cc.Task
	if err := json.Unmarshal(wRev.Body.Bytes(), &revised); err != nil {
		t.Fatal(err)
	}
	if revised.State != cc.Ready || revised.ArtifactVersion != 1 || revised.ArtifactHash != "" {
		t.Fatalf("unexpected revised task: %+v", revised)
	}
	wBoot := httptest.NewRecorder()
	app.ServeHTTP(wBoot, httptest.NewRequest(http.MethodGet, "http://"+deskHost+"/api/ade/bootstrap?project="+projectID+"&task="+textTask.ID, nil))
	if wBoot.Code != http.StatusOK {
		t.Fatalf("bootstrap after revision failed: %d %s", wBoot.Code, wBoot.Body.String())
	}

	// Sub-check 4: Reassign & objective-only HarnessHandoff (reject context_text, clear control lease).
	wReassign := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "reassign", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-reassign-1",
		"body": map[string]any{"version": revised.Version, "target_actor": mock2.ActorID, "reason": "rebalance"},
	})
	if wReassign.Code != http.StatusOK {
		t.Fatalf("reassign failed: %d %s", wReassign.Code, wReassign.Body.String())
	}
	var reassigned cc.Task
	if err := json.Unmarshal(wReassign.Body.Bytes(), &reassigned); err != nil {
		t.Fatal(err)
	}
	if reassigned.AssignedClaimant != mock2.ActorID {
		t.Fatalf("expected assigned_claimant=%s, got %+v", mock2.ActorID, reassigned)
	}

	wBadHandoff := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "harness-handoff", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-hoff-bad",
		"body": map[string]any{
			"version": reassigned.Version, "target_actor": mock1.ActorID, "target_adapter_id": "adapter-2",
			"reason": "leak test", "context_text": "leak",
		},
	})
	if wBadHandoff.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting context_text in harness-handoff, got %d %s", wBadHandoff.Code, wBadHandoff.Body.String())
	}

	reassignedClaim, err := store.Claim(ctx, mock2, "ade-cl-m2", projectID, textTask.ID, cc.Claim{Version: reassigned.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	reassignedRun, err := store.Start(ctx, mock2, "ade-st-m2", projectID, textTask.ID, cc.LeaseCommand{Version: reassignedClaim.Version, LeaseID: reassignedClaim.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	wTake := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "take-control", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-take-1",
		"body": map[string]any{"version": reassignedRun.Version, "reason": "handoff prep"},
	})
	if wTake.Code != http.StatusOK {
		t.Fatalf("take-control failed: %d %s", wTake.Code, wTake.Body.String())
	}
	var held cc.Task
	if err := json.Unmarshal(wTake.Body.Bytes(), &held); err != nil {
		t.Fatal(err)
	}
	wHandoff := postDesktop(app, deskHost, "/api/triage", map[string]any{
		"action": "harness-handoff", "project_id": projectID, "task_id": textTask.ID, "idempotency_key": "ade-hoff-1",
		"body": map[string]any{
			"version": held.Version, "target_actor": mock1.ActorID, "target_adapter_id": "adapter-2",
			"control_lease_id": held.ControlLeaseID, "reason": "switch runtime",
		},
	})
	if wHandoff.Code != http.StatusOK {
		t.Fatalf("harness-handoff failed: %d %s", wHandoff.Code, wHandoff.Body.String())
	}
	var hoff cc.HarnessHandoffRecord
	if err := json.Unmarshal(wHandoff.Body.Bytes(), &hoff); err != nil {
		t.Fatal(err)
	}
	if !hoff.ControlLeaseCleared || hoff.ToActor != mock1.ActorID || hoff.ToAdapterID != "adapter-2" {
		t.Fatalf("unexpected handoff record: %+v", hoff)
	}
}

func TestCrossPlatformKeyringAdaptersAndFallback(t *testing.T) {
	// 1. Portable fileGCMVault (posix-aes256gcm-0600) round-trip and tamper checks.
	gcmDir := t.TempDir()
	gv, err := newFileGCMVault(gcmDir)
	if err != nil {
		t.Fatal(err)
	}
	if gv.Backend() != "posix-aes256gcm-0600" {
		t.Fatalf("unexpected gcm backend: %s", gv.Backend())
	}
	const gcmSecret = "ccpat_gcm_synthetic_secret_1122"
	if err := gv.Set("ref-gcm", gcmSecret); err != nil {
		t.Fatal(err)
	}
	got, err := gv.Get("ref-gcm")
	if err != nil || got != gcmSecret {
		t.Fatalf("fileGCMVault Get = %q err=%v", got, err)
	}
	entries, err := os.ReadDir(gcmDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, _ := os.ReadFile(filepath.Join(gcmDir, entry.Name()))
		if bytes.Contains(data, []byte(gcmSecret)) {
			t.Fatalf("plaintext secret leaked in %s", entry.Name())
		}
	}
	if err := gv.Delete("ref-gcm"); err != nil {
		t.Fatal(err)
	}
	if _, err := gv.Get("ref-gcm"); err != ErrSecretNotFound {
		t.Fatalf("expected ErrSecretNotFound after delete, got %v", err)
	}
	// Corrupt ciphertext must fail closed.
	if err := os.WriteFile(filepath.Join(gcmDir, posixVaultFile), []byte(`{"ref-bad":"AAAA"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := gv.Get("ref-bad"); err == nil {
		t.Fatal("expected error for corrupt ciphertext")
	}
	// Invalid key length must fail closed.
	badKeyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badKeyDir, posixKeyFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	badGV, err := newFileGCMVault(badKeyDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := badGV.Set("ref-k", "secret"); err == nil {
		t.Fatal("expected error for invalid key length")
	}

	// 2. macOS Keychain adapter: stdin-only security -i, special characters, stderr fail-closed, legacy migration.
	macStore := map[string]string{}
	macDir := t.TempDir()
	macLegacy, err := newFileGCMVault(macDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := macLegacy.Set("legacy-ref", "legacy-secret-value"); err != nil {
		t.Fatal(err)
	}
	var lastMacArgs []string
	var lastMacStdin string
	failStderr := false
	macRunner := func(_ context.Context, name string, args []string, stdin string, _ []string) (string, string, error) {
		lastMacArgs = append([]string(nil), args...)
		lastMacStdin = stdin
		if failStderr {
			return "", "security: SecKeychainSearchCopyNext: error", nil
		}
		if name != "/usr/bin/security" || !reflect.DeepEqual(args, []string{"-i"}) {
			return "", "unexpected invocation", os.ErrInvalid
		}
		fields := strings.Fields(strings.TrimSpace(stdin))
		if len(fields) == 0 {
			return "", "", nil
		}
		switch fields[0] {
		case "add-generic-password":
			var acct, val string
			for i := 1; i < len(fields)-1; i++ {
				if fields[i] == "-a" {
					acct = fields[i+1]
				}
				if fields[i] == "-w" {
					val = fields[i+1]
				}
			}
			macStore[acct] = val
			return "", "", nil
		case "find-generic-password":
			var acct string
			for i := 1; i < len(fields)-1; i++ {
				if fields[i] == "-a" {
					acct = fields[i+1]
				}
			}
			val, ok := macStore[acct]
			if !ok {
				return "", "security: The specified item could not be found in the keychain.", os.ErrNotExist
			}
			return val + "\n", "", nil
		case "delete-generic-password":
			var acct string
			for i := 1; i < len(fields)-1; i++ {
				if fields[i] == "-a" {
					acct = fields[i+1]
				}
			}
			delete(macStore, acct)
			return "", "", nil
		default:
			return "", "unknown command", os.ErrInvalid
		}
	}
	macVault := newMacOSKeychainVault("/usr/bin/security", macLegacy, macRunner)
	if macVault.Backend() != "macos-keychain" {
		t.Fatalf("unexpected macOS backend: %s", macVault.Backend())
	}
	const trickySecret = "cc_session=a b; q=\"1\"\n2"
	if err := macVault.Set("desk-mac", trickySecret); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lastMacArgs, []string{"-i"}) {
		t.Fatalf("expected security -i argv only, got %v", lastMacArgs)
	}
	if strings.Contains(lastMacStdin, trickySecret) {
		t.Fatal("macOS stdin must use oa1_ encoded envelope, not raw secret")
	}
	if !strings.Contains(lastMacStdin, "oa1_") || !strings.Contains(lastMacStdin, "ref:desk-mac") {
		t.Fatalf("unexpected macOS stdin payload: %q", lastMacStdin)
	}
	gotMac, err := macVault.Get("desk-mac")
	if err != nil || gotMac != trickySecret {
		t.Fatalf("macOS Get = %q err=%v", gotMac, err)
	}
	// Legacy fallback read on keyring miss, then purge on Set.
	legacyGot, err := macVault.Get("legacy-ref")
	if err != nil || legacyGot != "legacy-secret-value" {
		t.Fatalf("macOS legacy fallback Get = %q err=%v", legacyGot, err)
	}
	if err := macVault.Set("legacy-ref", "migrated-value"); err != nil {
		t.Fatal(err)
	}
	if _, err := macLegacy.Get("legacy-ref"); err != ErrSecretNotFound {
		t.Fatalf("expected legacy file entry purged on Set, got %v", err)
	}
	failStderr = true
	if err := macVault.Set("desk-mac-fail", "must-fail"); err == nil {
		t.Fatal("expected error when security -i writes to stderr even with nil err")
	}
	failStderr = false
	if err := macVault.Delete("desk-mac"); err != nil {
		t.Fatal(err)
	}
	if _, err := macVault.Get("desk-mac"); err != ErrSecretNotFound {
		t.Fatalf("expected ErrSecretNotFound after macOS Delete, got %v", err)
	}

	// 3. Linux Secret Service adapter and headless fallback selection.
	linuxStore := map[string]string{}
	var lastLinuxArgs []string
	var lastLinuxStdin string
	linuxRunner := func(_ context.Context, name string, args []string, stdin string, _ []string) (string, string, error) {
		lastLinuxArgs = append([]string(nil), args...)
		lastLinuxStdin = stdin
		if name != "/usr/bin/secret-tool" || len(args) == 0 {
			return "", "bad invocation", os.ErrInvalid
		}
		acct := ""
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "account" {
				acct = args[i+1]
			}
		}
		switch args[0] {
		case "store":
			linuxStore[acct] = strings.TrimSpace(stdin)
			return "", "", nil
		case "lookup":
			val, ok := linuxStore[acct]
			if !ok {
				return "", "", os.ErrNotExist
			}
			return val + "\n", "", nil
		case "clear":
			delete(linuxStore, acct)
			return "", "", nil
		case "search":
			return "", "", nil
		default:
			return "", "unknown op", os.ErrInvalid
		}
	}
	linuxLegacy, _ := newFileGCMVault(t.TempDir())
	linuxVault := newLinuxSecretServiceVault("/usr/bin/secret-tool", linuxLegacy, linuxRunner)
	if linuxVault.Backend() != "linux-secret-service" {
		t.Fatalf("unexpected linux backend: %s", linuxVault.Backend())
	}
	if err := linuxVault.Set("desk-lin", trickySecret); err != nil {
		t.Fatal(err)
	}
	for _, arg := range lastLinuxArgs {
		if strings.Contains(arg, trickySecret) || strings.Contains(arg, "oa1_") {
			t.Fatalf("secret leaked in secret-tool argv: %q", arg)
		}
	}
	if !strings.HasPrefix(lastLinuxStdin, "oa1_") {
		t.Fatalf("expected oa1_ envelope on secret-tool stdin, got %q", lastLinuxStdin)
	}
	gotLin, err := linuxVault.Get("desk-lin")
	if err != nil || gotLin != trickySecret {
		t.Fatalf("linux Get = %q err=%v", gotLin, err)
	}
	if err := linuxVault.Delete("desk-lin"); err != nil {
		t.Fatal(err)
	}
	if _, err := linuxVault.Get("desk-lin"); err != ErrSecretNotFound {
		t.Fatalf("expected ErrSecretNotFound after linux Delete, got %v", err)
	}

	lookPathOK := func(bin string) (string, error) { return "/usr/bin/" + bin, nil }
	// OPENAGENT_DESKTOP_VAULT=file forces fallback.
	vForce, err := selectPosixSecretVault("linux", t.TempDir(), func(k string) string {
		if k == "OPENAGENT_DESKTOP_VAULT" {
			return "file"
		}
		if k == "DBUS_SESSION_BUS_ADDRESS" {
			return "unix:path=/run/user/1000/bus"
		}
		return ""
	}, lookPathOK, linuxRunner)
	if err != nil || vForce.Backend() != "posix-aes256gcm-0600" {
		t.Fatalf("expected forced file fallback, got %v err=%v", vForce, err)
	}
	// Missing DBUS_SESSION_BUS_ADDRESS falls back on Linux.
	vNoDBus, err := selectPosixSecretVault("linux", t.TempDir(), func(string) string { return "" }, lookPathOK, linuxRunner)
	if err != nil || vNoDBus.Backend() != "posix-aes256gcm-0600" {
		t.Fatalf("expected headless D-Bus fallback, got %v err=%v", vNoDBus, err)
	}
	// Probe writing stderr falls back on Linux.
	vBadProbe, err := selectPosixSecretVault("linux", t.TempDir(), func(k string) string {
		if k == "DBUS_SESSION_BUS_ADDRESS" {
			return "unix:path=/run/user/1000/bus"
		}
		return ""
	}, lookPathOK, func(context.Context, string, []string, string, []string) (string, string, error) {
		return "", "Cannot autolaunch D-Bus without X11", nil
	})
	if err != nil || vBadProbe.Backend() != "posix-aes256gcm-0600" {
		t.Fatalf("expected probe-stderr fallback, got %v err=%v", vBadProbe, err)
	}
	// Healthy D-Bus selects linux-secret-service.
	vLinuxNative, err := selectPosixSecretVault("linux", t.TempDir(), func(k string) string {
		if k == "DBUS_SESSION_BUS_ADDRESS" {
			return "unix:path=/run/user/1000/bus"
		}
		return ""
	}, lookPathOK, linuxRunner)
	if err != nil || vLinuxNative.Backend() != "linux-secret-service" {
		t.Fatalf("expected linux-secret-service, got %v err=%v", vLinuxNative, err)
	}
}

func TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation(t *testing.T) {
	ctx := context.Background()
	makeServer := func(orgName, tokenSecret string) (*cc.Store, cc.Principal, *httptest.Server, *int) {
		t.Helper()
		store, err := cc.Open(filepath.Join(t.TempDir(), orgName+".db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		owner := cc.Principal{TenantID: orgName, ActorID: "owner-" + orgName, Kind: cc.Human}
		org, err := store.CreateOrganization(ctx, owner, "org-"+orgName, orgName)
		if err != nil {
			t.Fatal(err)
		}
		owner.TenantID = org.ID
		var leakedHits int
		srv := httptest.NewServer(cc.NewHTTPHandler(store, func(r *http.Request) (cc.Principal, error) {
			auth := r.Header.Get("Authorization")
			if auth != "Bearer "+tokenSecret {
				if auth != "" {
					leakedHits++
				}
				return cc.Principal{}, cc.ErrDenied
			}
			return owner, nil
		}))
		t.Cleanup(srv.Close)
		return store, owner, srv, &leakedHits
	}

	const tokA = "ccpat_multi_server_a_secret_1111"
	const tokB = "ccpat_multi_server_b_secret_2222"
	storeA, ownerA, srvA, _ := makeServer("srv-a", tokA)
	_, _, srvB, leakedB := makeServer("srv-b", tokB)

	configDir := t.TempDir()
	host := "127.0.0.1:19461"
	app, err := newDesktopApp(host, configDir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	post := func(target *desktopApp, path string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-CSRF-Token", target.csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		target.ServeHTTP(w, req)
		return w
	}

	profA := Profile{
		ID: "prof-a", Label: "Server A", BaseURL: srvA.URL, WorkspaceID: cc.DefaultWorkspace,
		AuthMode: "bearer", CredentialRef: "cred-a", DeviceID: "dev-a", DeviceLabel: "Desk A",
	}
	profB := Profile{
		ID: "prof-b", Label: "Server B", BaseURL: srvB.URL, WorkspaceID: cc.DefaultWorkspace,
		AuthMode: "bearer", CredentialRef: "cred-b", DeviceID: "dev-b", DeviceLabel: "Desk B",
	}

	if w := post(app, "/api/profile", map[string]any{"profile": profA, "secret": tokA}); w.Code != http.StatusOK {
		t.Fatalf("save prof-a failed: %d %s", w.Code, w.Body.String())
	}
	if w := post(app, "/api/profile", map[string]any{"profile": profB, "secret": tokB}); w.Code != http.StatusOK {
		t.Fatalf("save prof-b failed: %d %s", w.Code, w.Body.String())
	}

	// Cross-profile credential isolation: prof-c on srvB cannot share cred-a.
	profC := profB
	profC.ID, profC.CredentialRef, profC.DeviceID = "prof-c", "cred-a", "dev-c"
	if w := post(app, "/api/profile", map[string]any{"profile": profC, "secret": "ccpat_other_3333"}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting shared credentialRef across origins, got %d %s", w.Code, w.Body.String())
	}
	// Editing prof-a baseUrl to srvB with empty secret must be rejected without calling srvB.
	hijackA := profA
	hijackA.BaseURL = srvB.URL
	if w := post(app, "/api/profile", map[string]any{"profile": hijackA, "secret": ""}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting secret reuse after baseUrl change, got %d %s", w.Code, w.Body.String())
	}
	if *leakedB != 0 {
		t.Fatalf("server A credential leaked to server B (%d hits)", *leakedB)
	}

	// GET /api/state returns both profiles and active_profile == prof-b.
	wState := httptest.NewRecorder()
	app.ServeHTTP(wState, httptest.NewRequest(http.MethodGet, "http://"+host+"/api/state", nil))
	var st struct {
		ActiveProfile *Profile  `json:"active_profile"`
		Profiles      []Profile `json:"profiles"`
	}
	if err := json.Unmarshal(wState.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Profiles) != 2 || st.ActiveProfile == nil || st.ActiveProfile.ID != "prof-b" {
		t.Fatalf("unexpected state profiles: active=%+v count=%d", st.ActiveProfile, len(st.Profiles))
	}

	// Reopening app restores persisted active_profile.json (prof-b).
	app2, err := newDesktopApp(host, configDir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	if cur, err := app2.currentProfile(); err != nil || cur.ID != "prof-b" {
		t.Fatalf("expected reopened app to restore prof-b, got %+v err=%v", cur, err)
	}

	// Switch back to prof-a.
	if w := post(app, "/api/profile/select", map[string]any{"id": "prof-a"}); w.Code != http.StatusOK {
		t.Fatalf("select prof-a failed: %d %s", w.Code, w.Body.String())
	}
	if cur, err := app.currentProfile(); err != nil || cur.ID != "prof-a" {
		t.Fatalf("expected active prof-a after select, got %+v err=%v", cur, err)
	}

	// Delete prof-a with revoke_device=true -> revokes dev-a on srvA, deletes cred-a, promotes prof-b.
	wDelA := post(app, "/api/profile/delete", map[string]any{"id": "prof-a", "revoke_device": true, "idempotency_key": "del-a-1"})
	if wDelA.Code != http.StatusOK {
		t.Fatalf("delete prof-a failed: %d %s", wDelA.Code, wDelA.Body.String())
	}
	var delA struct {
		DeviceRevoked bool      `json:"device_revoked"`
		VaultDeleted  bool      `json:"vault_deleted"`
		ActiveProfile *Profile  `json:"active_profile"`
		Profiles      []Profile `json:"profiles"`
	}
	if err := json.Unmarshal(wDelA.Body.Bytes(), &delA); err != nil {
		t.Fatal(err)
	}
	if !delA.DeviceRevoked || !delA.VaultDeleted || delA.ActiveProfile == nil || delA.ActiveProfile.ID != "prof-b" || len(delA.Profiles) != 1 {
		t.Fatalf("unexpected delete prof-a result: %+v", delA)
	}
	if _, err := app.vault.Get("cred-a"); err != ErrSecretNotFound {
		t.Fatalf("expected cred-a deleted from vault, got %v", err)
	}
	devsA, err := storeA.Devices(ctx, ownerA, cc.DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devsA.Items {
		if d.ID == "dev-a" && d.RevokedAt == 0 {
			t.Fatalf("expected dev-a revoked/inactive on server A, got %+v", d)
		}
	}

	// Delete last profile prof-b -> active_profile becomes nil and profiles empty.
	wDelB := post(app, "/api/profile/delete", map[string]any{"id": "prof-b", "revoke_device": false})
	if wDelB.Code != http.StatusOK {
		t.Fatalf("delete prof-b failed: %d %s", wDelB.Code, wDelB.Body.String())
	}
	var delB struct {
		VaultDeleted  bool      `json:"vault_deleted"`
		ActiveProfile *Profile  `json:"active_profile"`
		Profiles      []Profile `json:"profiles"`
	}
	if err := json.Unmarshal(wDelB.Body.Bytes(), &delB); err != nil {
		t.Fatal(err)
	}
	if !delB.VaultDeleted || delB.ActiveProfile != nil || len(delB.Profiles) != 0 {
		t.Fatalf("unexpected delete prof-b result: %+v", delB)
	}
}

func TestDesktopSingleInstanceReuseDeepLinkAndShutdown(t *testing.T) {
	// Deep-link URL builder invariants.
	u, err := BuildDesktopOpenURL("127.0.0.1:14002", "alpha", "task-1")
	if err != nil || u != "http://127.0.0.1:14002/desktop?project=alpha&task=task-1" {
		t.Fatalf("BuildDesktopOpenURL unexpected: %q err=%v", u, err)
	}
	for _, tc := range []struct {
		host, proj, task string
	}{
		{"example.com:14002", "alpha", ""},
		{"127.0.0.1:14002", "", "orphan"},
		{"127.0.0.1:14002", "ccpat_secret", ""},
		{"127.0.0.1:14002", "..", ""},
		{"127.0.0.1:14002", "alpha", "bad/id"},
	} {
		if got, err := BuildDesktopOpenURL(tc.host, tc.proj, tc.task); err == nil {
			t.Fatalf("expected error for %+v, got %q", tc, got)
		}
	}

	// HTTP /desktop query rejection & /api/instance auth/browser isolation.
	host := "127.0.0.1:19471"
	app, err := newDesktopApp(host, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	for _, rawURL := range []string{
		"http://" + host + "/desktop?project=alpha&token=abc",
		"http://" + host + "/desktop?project=alpha&secret=abc",
		"http://" + host + "/desktop?project=alpha&task=ccpat_leak",
		"http://" + host + "/desktop?task=orphan",
		"http://" + host + "/desktop?project=..",
	} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, rawURL, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400 (%s)", rawURL, w.Code, w.Body.String())
		}
	}
	wOK := httptest.NewRecorder()
	app.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "http://"+host+"/desktop?project=alpha&task=t-1", nil))
	if wOK.Code != http.StatusOK {
		t.Fatalf("GET valid /desktop = %d, want 200", wOK.Code)
	}

	// Instance endpoints reject missing token, Origin, and Sec-Fetch-Site.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		hdrs   map[string]string
	}{
		{"status-no-token", http.MethodGet, "/api/instance", nil},
		{"status-with-origin", http.MethodGet, "/api/instance", map[string]string{"X-Desktop-Instance-Token": app.wakeupToken, "Origin": "http://" + host}},
		{"status-with-sec-fetch", http.MethodGet, "/api/instance", map[string]string{"X-Desktop-Instance-Token": app.wakeupToken, "Sec-Fetch-Site": "same-origin"}},
		{"shutdown-no-token", http.MethodPost, "/api/instance/shutdown", nil},
		{"shutdown-with-origin", http.MethodPost, "/api/instance/shutdown", map[string]string{"X-Desktop-Instance-Token": app.wakeupToken, "Origin": "http://" + host}},
		{"shutdown-with-sec-fetch", http.MethodPost, "/api/instance/shutdown", map[string]string{"X-Desktop-Instance-Token": app.wakeupToken, "Sec-Fetch-Site": "cross-site"}},
	} {
		req := httptest.NewRequest(tc.method, "http://"+host+tc.path, nil)
		for k, v := range tc.hdrs {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: status=%d want 403 (%s)", tc.name, w.Code, w.Body.String())
		}
	}

	// Tampered non-loopback instance.json fails closed without dialing.
	badCfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(badCfg, instanceFileName), []byte(`{"pid":123,"host":"192.0.2.1:9999","wakeup_token":"`+strings.Repeat("a", 64)+`","started_at":"2026-12-29T00:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ProbeRunningInstance(context.Background(), badCfg); err == nil {
		t.Fatal("expected error for non-loopback instance.json")
	}

	// Live single-instance serve -> doctor (no token leak) -> warm serve/open reuse -> stop cleanup.
	cfgDir := t.TempDir()
	origLauncher := windowLauncherFunc
	origStarter := backgroundStarterFunc
	t.Cleanup(func() {
		windowLauncherFunc = origLauncher
		backgroundStarterFunc = origStarter
	})
	var launched []string
	windowLauncherFunc = func(appURL, _ string) error {
		launched = append(launched, appURL)
		return nil
	}

	serveDone := make(chan int, 1)
	go func() {
		var out, errBuf bytes.Buffer
		serveDone <- runCLI([]string{"serve", "-listen", "127.0.0.1:0", "-config-dir", cfgDir, "-no-launch"}, &out, &errBuf)
	}()

	var live *InstanceInfo
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		info, pErr := ProbeRunningInstance(context.Background(), cfgDir)
		if pErr == nil && info != nil {
			live = info
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if live == nil {
		t.Fatal("serve did not publish healthy instance.json in time")
	}

	// doctor must report running_instance without leaking wakeup_token.
	var docOut bytes.Buffer
	if code := runDoctor(cfgDir, &docOut); code != 0 {
		t.Fatalf("doctor exit=%d out=%s", code, docOut.String())
	}
	if strings.Contains(docOut.String(), live.WakeupToken) || strings.Contains(docOut.String(), "wakeup_token") {
		t.Fatalf("doctor leaked wakeup token: %s", docOut.String())
	}
	var docReport struct {
		RunningInstance *PublicInstanceReport `json:"running_instance"`
	}
	if err := json.Unmarshal(docOut.Bytes(), &docReport); err != nil {
		t.Fatal(err)
	}
	if docReport.RunningInstance == nil || docReport.RunningInstance.Host != live.Host || docReport.RunningInstance.PID != live.PID {
		t.Fatalf("unexpected doctor running_instance: %+v", docReport.RunningInstance)
	}

	// Warm second `serve` reuses running instance and opens deep-link URL.
	var reuseOut, reuseErr bytes.Buffer
	if code := runCLI([]string{"serve", "-config-dir", cfgDir, "-project", "alpha", "-task", "t-7"}, &reuseOut, &reuseErr); code != 0 {
		t.Fatalf("warm serve exit=%d stderr=%s", code, reuseErr.String())
	}
	wantURL := "http://" + live.Host + "/desktop?project=alpha&task=t-7"
	if len(launched) != 1 || launched[0] != wantURL {
		t.Fatalf("expected warm serve launch %q, got %+v", wantURL, launched)
	}

	// Warm `open` reports reused=true and never triggers backgroundStarterFunc.
	starterCalls := 0
	backgroundStarterFunc = func(cDir, lAddr string) error {
		starterCalls++
		go func() {
			var o, e bytes.Buffer
			_ = runCLI([]string{"serve", "-listen", lAddr, "-config-dir", cDir, "-no-launch"}, &o, &e)
		}()
		return nil
	}
	var openOut, openErr bytes.Buffer
	if code := runCLI([]string{"open", "-config-dir", cfgDir, "-project", "beta", "-task", "t-9"}, &openOut, &openErr); code != 0 {
		t.Fatalf("warm open exit=%d stderr=%s", code, openErr.String())
	}
	if starterCalls != 0 {
		t.Fatalf("expected warm open not to spawn new server, starterCalls=%d", starterCalls)
	}
	var openResp struct {
		OK     bool   `json:"ok"`
		Reused bool   `json:"reused"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(openOut.Bytes(), &openResp); err != nil {
		t.Fatal(err)
	}
	if !openResp.OK || !openResp.Reused || openResp.URL != "http://"+live.Host+"/desktop?project=beta&task=t-9" {
		t.Fatalf("unexpected warm open response: %+v", openResp)
	}

	// Graceful `stop` shuts down live server and removes instance.json.
	var stopOut, stopErr bytes.Buffer
	if code := runCLI([]string{"stop", "-config-dir", cfgDir}, &stopOut, &stopErr); code != 0 {
		t.Fatalf("stop exit=%d stderr=%s", code, stopErr.String())
	}
	select {
	case code := <-serveDone:
		if code != 0 {
			t.Fatalf("serve exited with %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serve did not terminate after stop")
	}
	if _, err := os.Stat(filepath.Join(cfgDir, instanceFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected instance.json removed after stop, stat err=%v", err)
	}

	// Cold `open` spawns server via backgroundStarterFunc and returns reused=false.
	openOut.Reset()
	openErr.Reset()
	if code := runCLI([]string{"open", "-config-dir", cfgDir, "-project", "gamma", "-no-launch"}, &openOut, &openErr); code != 0 {
		t.Fatalf("cold open exit=%d stderr=%s", code, openErr.String())
	}
	if starterCalls != 1 {
		t.Fatalf("expected cold open to spawn server once, starterCalls=%d", starterCalls)
	}
	var coldResp struct {
		OK     bool   `json:"ok"`
		Reused bool   `json:"reused"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(openOut.Bytes(), &coldResp); err != nil {
		t.Fatal(err)
	}
	if !coldResp.OK || coldResp.Reused || !strings.HasSuffix(coldResp.URL, "/desktop?project=gamma") {
		t.Fatalf("unexpected cold open response: %+v", coldResp)
	}
	stopOut.Reset()
	stopErr.Reset()
	if code := runCLI([]string{"stop", "-config-dir", cfgDir}, &stopOut, &stopErr); code != 0 {
		t.Fatalf("final stop exit=%d stderr=%s", code, stopErr.String())
	}
}

func TestDesktopInstallUninstallAndReproducibleReleasePackaging(t *testing.T) {
	// Platform default install directories (must be target-OS deterministic on every host).
	const wantWinDir = `C:\Users\alice\AppData\Local\Programs\OpenAgentDesktop`
	winDir, err := DefaultInstallDirFor("windows", `C:\Users\alice`, `C:\Users\alice\AppData\Local`)
	if err != nil || winDir != wantWinDir {
		t.Fatalf("unexpected Windows install dir: %q want %q err=%v", winDir, wantWinDir, err)
	}
	winFallbackDir, err := DefaultInstallDirFor("windows", `C:\Users\alice`, "")
	if err != nil || winFallbackDir != wantWinDir {
		t.Fatalf("unexpected Windows fallback install dir: %q want %q err=%v", winFallbackDir, wantWinDir, err)
	}
	macDir, err := DefaultInstallDirFor("darwin", "/Users/alice", "")
	if err != nil || macDir != "/Users/alice/.local/share/openagent-desktop/bin" {
		t.Fatalf("unexpected darwin install dir: %q err=%v", macDir, err)
	}
	linDir, err := DefaultInstallDirFor("linux", "/home/alice", "")
	if err != nil || linDir != "/home/alice/.local/share/openagent-desktop/bin" {
		t.Fatalf("unexpected linux install dir: %q err=%v", linDir, err)
	}

	// Synthetic binary for install/uninstall/package tests.
	srcDir := t.TempDir()
	srcBin := filepath.Join(srcDir, "synth-bin")
	srcContent := []byte("openagent-synthetic-desktop-binary-v1")
	if err := os.WriteFile(srcBin, srcContent, 0o755); err != nil {
		t.Fatal(err)
	}
	srcHashBytes := sha256.Sum256(srcContent)
	wantBinHash := hex.EncodeToString(srcHashBytes[:])

	cfgDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "install-root")
	binDir := filepath.Join(t.TempDir(), "bin-root")
	userFile := filepath.Join(installDir, "keep-me.txt")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("user data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, profilesFileName), []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Start a live instance and confirm install refuses without -stop-running.
	serveDone := make(chan int, 1)
	go func() {
		var o, e bytes.Buffer
		serveDone <- runCLI([]string{"serve", "-listen", "127.0.0.1:0", "-config-dir", cfgDir, "-no-launch"}, &o, &e)
	}()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := ProbeRunningInstance(context.Background(), cfgDir); err == nil && info != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"install", "-config-dir", cfgDir, "-install-dir", installDir, "-bin-dir", binDir, "-source", srcBin}, &out, &errBuf); code == 0 {
		t.Fatal("expected install to refuse overwriting while companion is running")
	}

	// Re-run with -stop-running -> stops instance, installs primary & secondary, writes manifest.
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"install", "-config-dir", cfgDir, "-install-dir", installDir, "-bin-dir", binDir, "-source", srcBin, "-stop-running"}, &out, &errBuf); code != 0 {
		t.Fatalf("install -stop-running exit=%d stderr=%s", code, errBuf.String())
	}
	<-serveDone
	var manifest InstallManifest
	if err := json.Unmarshal(out.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != InstallManifestSchema || manifest.BinarySHA256 != wantBinHash || manifest.BinaryBytes != int64(len(srcContent)) {
		t.Fatalf("unexpected install manifest: %+v", manifest)
	}

	// Self-install (source == installed binary) must succeed via os.SameFile.
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"install", "-config-dir", cfgDir, "-install-dir", installDir, "-source", manifest.BinaryPath}, &out, &errBuf); code != 0 {
		t.Fatalf("self-install exit=%d stderr=%s", code, errBuf.String())
	}

	// Uninstall without -purge-config removes known binaries & manifest but keeps user file and configDir.
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"uninstall", "-config-dir", cfgDir, "-install-dir", installDir, "-bin-dir", binDir}, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall exit=%d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(manifest.BinaryPath); !os.IsNotExist(err) {
		t.Fatalf("expected primary binary removed, err=%v", err)
	}
	if _, err := os.Stat(manifest.SecondaryBinPath); !os.IsNotExist(err) {
		t.Fatalf("expected secondary binary removed, err=%v", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("expected unrelated user file preserved, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, profilesFileName)); err != nil {
		t.Fatalf("expected profiles.json preserved without -purge-config, err=%v", err)
	}

	// Uninstall with -purge-config removes known config files cleanly.
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"uninstall", "-config-dir", cfgDir, "-install-dir", installDir, "-purge-config"}, &out, &errBuf); code != 0 {
		t.Fatalf("uninstall -purge-config exit=%d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(cfgDir, profilesFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected profiles.json removed with -purge-config, err=%v", err)
	}

	// Reproducible deterministic multi-OS packaging (.zip for windows, .tar.gz for linux/darwin).
	readme := filepath.Join(srcDir, "README.md")
	license := filepath.Join(srcDir, "LICENSE")
	_ = os.WriteFile(readme, []byte("# OpenAgent Desktop\n"), 0o644)
	_ = os.WriteFile(license, []byte("Apache-2.0\n"), 0o644)
	targetsSpec := "windows/amd64=" + srcBin + ",linux/amd64=" + srcBin + ",darwin/arm64=" + srcBin
	outA := filepath.Join(t.TempDir(), "bundle-a")
	outB := filepath.Join(t.TempDir(), "bundle-b")
	for _, dest := range []string{outA, outB} {
		out.Reset()
		errBuf.Reset()
		if code := runCLI([]string{"package", "-out-dir", dest, "-version", "0.4.0", "-commit", "deadbeef", "-targets", targetsSpec, "-readme", readme, "-license", license}, &out, &errBuf); code != 0 {
			t.Fatalf("package %s exit=%d stderr=%s", dest, code, errBuf.String())
		}
	}

	// Compare SHA256SUMS and every archive byte-for-byte.
	sumA, err := os.ReadFile(filepath.Join(outA, checksumsFileName))
	if err != nil {
		t.Fatal(err)
	}
	sumB, err := os.ReadFile(filepath.Join(outB, checksumsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sumA, sumB) {
		t.Fatalf("SHA256SUMS not reproducible:\nA:\n%s\nB:\n%s", string(sumA), string(sumB))
	}
	for _, arch := range []string{
		"cc-desktop-0.4.0-windows-amd64.zip",
		"cc-desktop-0.4.0-linux-amd64.tar.gz",
		"cc-desktop-0.4.0-darwin-arm64.tar.gz",
	} {
		bA, err := os.ReadFile(filepath.Join(outA, arch))
		if err != nil {
			t.Fatal(err)
		}
		bB, err := os.ReadFile(filepath.Join(outB, arch))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bA, bB) {
			t.Fatalf("archive %s bytes differ across runs", arch)
		}
	}

	// Inspect metadata inside zip and tar.gz archives to verify unsigned flags.
	zr, err := zip.OpenReader(filepath.Join(outA, "cc-desktop-0.4.0-windows-amd64.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	foundMeta := false
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/package-metadata.json") {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(rc)
			_ = rc.Close()
			var pm PackageMetadata
			if err := json.Unmarshal(raw, &pm); err != nil {
				t.Fatal(err)
			}
			if pm.SchemaVersion != PackageMetadataSchema || pm.CodeSigned || pm.Notarized || pm.AutoUpdate || pm.BinarySHA256 != wantBinHash {
				t.Fatalf("unexpected zip package-metadata: %+v", pm)
			}
			foundMeta = true
		}
	}
	if !foundMeta {
		t.Fatal("package-metadata.json missing from windows zip")
	}

	tf, err := os.Open(filepath.Join(outA, "cc-desktop-0.4.0-linux-amd64.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tf.Close() }()
	gr, err := gzip.NewReader(tf)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gr.Close() }()
	tr := tar.NewReader(gr)
	foundTarMeta := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(hdr.Name, "/package-metadata.json") {
			raw, _ := io.ReadAll(tr)
			var pm PackageMetadata
			if err := json.Unmarshal(raw, &pm); err != nil {
				t.Fatal(err)
			}
			if pm.SchemaVersion != PackageMetadataSchema || pm.CodeSigned || pm.Notarized || pm.AutoUpdate || pm.BinaryName != "cc-desktop" {
				t.Fatalf("unexpected tar.gz package-metadata: %+v", pm)
			}
			foundTarMeta = true
		}
	}
	if !foundTarMeta {
		t.Fatal("package-metadata.json missing from linux tar.gz")
	}

	// VerifyReleaseChecksums fail-closed checks: unlisted archive, tamper, path traversal.
	extra := filepath.Join(outA, "evil-extra.zip")
	_ = os.WriteFile(extra, []byte("extra"), 0o644)
	if _, err := VerifyReleaseChecksums(outA); err == nil {
		t.Fatal("expected error for unlisted archive")
	}
	_ = os.Remove(extra)

	badSumPath := filepath.Join(outB, checksumsFileName)
	if err := os.WriteFile(badSumPath, []byte(wantBinHash+"  ../escape.zip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReleaseChecksums(outB); err == nil {
		t.Fatal("expected error for path traversal in SHA256SUMS")
	}

	// Tamper one archive byte -> verify-only fails.
	zipPath := filepath.Join(outA, "cc-desktop-0.4.0-windows-amd64.zip")
	origZip, _ := os.ReadFile(zipPath)
	origZip[len(origZip)-1] ^= 0xff
	_ = os.WriteFile(zipPath, origZip, 0o644)
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"package", "-out-dir", outA, "-verify-only"}, &out, &errBuf); code == 0 {
		t.Fatal("expected verify-only to fail after archive tamper")
	}
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	// CSP header present on /desktop.
	rPage := httptest.NewRequest(http.MethodGet, "http://"+host+desktopPath, nil)
	wPage := httptest.NewRecorder()
	app.ServeHTTP(wPage, rPage)
	if wPage.Code != http.StatusOK || !strings.Contains(wPage.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("unexpected /desktop response: code=%d csp=%q", wPage.Code, wPage.Header().Get("Content-Security-Policy"))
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

	// 3. Run allowlisted ccctl ide-workspace via MCP in-process.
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

func TestDesktopPollRejectsMalformedJSON(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"workspace_id":"default","device_id":"desk-1","items":[]}`))
	}))
	defer upstream.Close()

	app, err := newDesktopApp("127.0.0.1:19446", t.TempDir(), true, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	p, err := ValidateProfile(Profile{
		ID: "poll-profile", Label: "Poll", BaseURL: upstream.URL, WorkspaceID: "default",
		AuthMode: "bearer", CredentialRef: "poll-ref", DeviceID: "desk-1", DeviceLabel: "Desktop",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.vault.Set(p.CredentialRef, "synthetic-secret"); err != nil {
		t.Fatal(err)
	}
	app.activeProfile = &p

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19446/api/deliveries/poll", strings.NewReader(`{"limit":`))
	req.Header.Set("Origin", "http://127.0.0.1:19446")
	req.Header.Set("X-CSRF-Token", app.csrf)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("malformed poll JSON: got %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestSavingProfileWithoutProjectStopsPreviousWatcher(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"desk-2","workspace_id":"default","platform":"desktop"}`))
	}))
	defer upstream.Close()

	app, err := newDesktopApp("127.0.0.1:19447", t.TempDir(), true, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.vault.Set("profile-ref", "synthetic-secret"); err != nil {
		t.Fatal(err)
	}
	cancelled := false
	app.mu.Lock()
	app.streamCancel = func() { cancelled = true }
	app.streamStatus = "ready"
	app.mu.Unlock()

	body := []byte(`{"profile":{"id":"next-profile","label":"Next","baseUrl":"` + upstream.URL + `","workspaceId":"default","authMode":"bearer","credentialRef":"profile-ref","deviceId":"desk-2","deviceLabel":"Next Desktop"},"secret":""}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:19447/api/profile", bytes.NewReader(body))
	req.Header.Set("Origin", "http://127.0.0.1:19447")
	req.Header.Set("X-CSRF-Token", app.csrf)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save profile: got %d, body=%s", w.Code, w.Body.String())
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if !cancelled || app.streamCancel != nil || app.streamStatus != "idle" {
		t.Fatalf("previous watcher survived projectless profile: cancelled=%v cancel=%v status=%q", cancelled, app.streamCancel != nil, app.streamStatus)
	}
}

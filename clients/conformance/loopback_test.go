//go:build !skipCi

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/internal/testenv"
)

func hostSessionActorID(provider, subject string) string {
	sum := sha256.Sum256([]byte(provider + "\x00" + subject))
	return "user-" + hex.EncodeToString(sum[:])
}

func TestSurfaceClientsLiveLoopback(t *testing.T) {
	node := testenv.RequireBinary(t, "node")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	store, err := cc.Open(filepath.Join(t.TempDir(), "surface.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-surface", ActorID: "owner-1", Kind: cc.Human}
	mock := cc.Principal{TenantID: "org-surface", ActorID: "mock-1", Kind: cc.Mock}
	const (
		projectID     = "surface-demo"
		hostProvider  = "surface-fixture"
		hostSubject   = "operator-subject-1"
		hostCookieVal = "cc_fixture_session=synthetic-cookie-12345"
		verifyTaskID  = "task-verify"
		controlTaskID = "task-control"
		retryTaskID   = "task-retry"
	)

	org, err := store.CreateOrganization(ctx, owner, "create-org", "Surface Test Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	mock.TenantID = org.ID

	hostActorID := hostSessionActorID(hostProvider, hostSubject)
	if _, err := store.SetWorkspaceRole(ctx, owner, "grant-host", cc.DefaultWorkspace, hostActorID, cc.RoleOperator); err != nil {
		t.Fatal(err)
	}

	if _, err := store.CreateProject(ctx, owner, "create-proj", projectID, "Surface Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAgent(ctx, owner, "create-agent", cc.DefaultWorkspace, mock.ActorID, "Mock Agent"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterMock(ctx, owner, "reg-mock", projectID, mock.ActorID); err != nil {
		t.Fatal(err)
	}

	// Task 1: awaiting_review with VerifierSpec + matching artifact content.
	verifyPayload := []byte("verified objective artifact bytes\n")
	sum := sha256.Sum256(verifyPayload)
	verifyHash := hex.EncodeToString(sum[:])

	vt, err := store.CreateTask(ctx, owner, "create-vt", projectID, cc.NewTask{
		ID:         verifyTaskID,
		Title:      "Verify artifact",
		Objective:  "Produce verified deliverable",
		Acceptance: "Passes verifier gate",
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
	vtClaim, err := store.Claim(ctx, mock, "claim-vt", projectID, vt.ID, cc.Claim{Version: vt.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	vtStart, err := store.Start(ctx, mock, "start-vt", projectID, vt.ID, cc.LeaseCommand{Version: vtClaim.Version, LeaseID: vtClaim.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	vtRes, err := store.SubmitResult(ctx, mock, "res-vt", projectID, vt.ID, cc.Result{
		LeaseCommand: cc.LeaseCommand{Version: vtStart.Version, LeaseID: vtStart.LeaseID},
		ArtifactHash: verifyHash,
		Evidence:     "artifact checked by mock",
		Usage:        2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AttachArtifactContent(ctx, mock, "content-vt", projectID, vt.ID, vtRes.ArtifactVersion, cc.ArtifactContentUpload{
		Hash:    verifyHash,
		Content: verifyPayload,
	}); err != nil {
		t.Fatal(err)
	}

	// Task 2: running task for single-writer handoff control lease test.
	ct, err := store.CreateTask(ctx, owner, "create-ct", projectID, cc.NewTask{
		ID:         controlTaskID,
		Title:      "Control handoff task",
		Objective:  "Verify single-writer lease",
		Acceptance: "Blocks mock while human holds control",
		Budget:     10,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctClaim, err := store.Claim(ctx, mock, "claim-ct", projectID, ct.ID, cc.Claim{Version: ct.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	ctStart, err := store.Start(ctx, mock, "start-ct", projectID, ct.ID, cc.LeaseCommand{Version: ctClaim.Version, LeaseID: ctClaim.LeaseID})
	if err != nil {
		t.Fatal(err)
	}

	// Task 3: idempotent failed_retryable task for RetryTask test.
	rt, err := store.CreateTask(ctx, owner, "create-rt", projectID, cc.NewTask{
		ID:          retryTaskID,
		Title:       "Retryable task",
		Objective:   "Verify governed retry",
		Acceptance:  "Moves back to ready",
		Budget:      10,
		MaxAttempts: 3,
		Idempotent:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rtClaim, err := store.Claim(ctx, mock, "claim-rt", projectID, rt.ID, cc.Claim{Version: rt.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	rtStart, err := store.Start(ctx, mock, "start-rt", projectID, rt.ID, cc.LeaseCommand{Version: rtClaim.Version, LeaseID: rtClaim.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FailTask(ctx, mock, "fail-rt", projectID, rt.ID, cc.FailureReport{
		LeaseCommand: cc.LeaseCommand{Version: rtStart.Version, LeaseID: rtStart.LeaseID},
		Reason:       "transient fixture error",
		Retryable:    true,
		Usage:        1,
	}); err != nil {
		t.Fatal(err)
	}

	tok1, err := store.CreateAccessToken(ctx, owner, "tok-1", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "surface-loopback-1", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := store.CreateAccessToken(ctx, owner, "tok-2", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "surface-loopback-2", Scopes: []cc.AccessTokenScope{cc.ScopeRead}, ExpiresInDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Server 1: Direct /v1/ API authenticated via Bearer access token.
	bearerHandler := cc.NewHTTPHandler(store, func(r *http.Request) (cc.Principal, error) {
		auth := r.Header.Get("Authorization")
		secret, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || strings.TrimSpace(secret) == "" {
			return cc.Principal{}, cc.ErrDenied
		}
		p, _, authErr := store.AuthenticateAccessToken(r.Context(), strings.TrimSpace(secret))
		return p, authErr
	})
	bearerSrv := httptest.NewServer(bearerHandler)
	defer bearerSrv.Close()

	// Server 2: Production HostRoutes (/api/command-center) with session Cookie + Origin.
	hostSrv := httptest.NewUnstartedServer(nil)
	verifySession := func(r *http.Request) (cc.SessionIdentity, error) {
		if strings.Contains(r.Header.Get("Cookie"), hostCookieVal) {
			return cc.SessionIdentity{Provider: hostProvider, Subject: hostSubject, AccountName: "host-operator"}, nil
		}
		return cc.SessionIdentity{}, cc.ErrDenied
	}
	hostSrv.Start()
	defer hostSrv.Close()
	hostHandler, err := cc.NewHostHTTPHandler(store, verifySession, hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	hostSrv.Config.Handler = hostHandler

	// Test-only loopback control plane to inject mock/admin transitions during live.mjs.
	controlMux := http.NewServeMux()
	controlMux.HandleFunc("POST /assert-mock-blocked", func(w http.ResponseWriter, r *http.Request) {
		cur, getErr := store.GetTask(r.Context(), owner, projectID, controlTaskID)
		if getErr != nil {
			http.Error(w, getErr.Error(), http.StatusInternalServerError)
			return
		}
		_, submitErr := store.SubmitResult(r.Context(), mock, "blocked-submit", projectID, controlTaskID, cc.Result{
			LeaseCommand: cc.LeaseCommand{Version: cur.Version, LeaseID: ctStart.LeaseID},
			ArtifactHash: strings.Repeat("0", 64),
			Evidence:     "must be denied under handoff",
			Usage:        1,
		})
		if !errors.Is(submitErr, cc.ErrDenied) {
			http.Error(w, "expected ErrDenied under human handoff", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"blocked": true})
	})
	controlMux.HandleFunc("POST /append-event", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  string `json:"key"`
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		msgKey := in.Key
		if msgKey == "" {
			msgKey = "msg-post-reconnect"
		}
		msg, sendErr := store.SendMessage(r.Context(), owner, msgKey, projectID, cc.NewMessage{
			Type: cc.MessageSend,
			Text: in.Text,
		})
		if sendErr != nil {
			http.Error(w, sendErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"message_id": msg.ID})
	})
	controlMux.HandleFunc("POST /revoke-host-member", func(w http.ResponseWriter, r *http.Request) {
		if _, revErr := store.SetWorkspaceRole(r.Context(), owner, "revoke-host", cc.DefaultWorkspace, hostActorID, cc.RoleNone); revErr != nil {
			http.Error(w, revErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true})
	})
	controlSrv := httptest.NewServer(controlMux)
	defer controlSrv.Close()

	cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", filepath.Join(repo, "clients", "conformance", "live.mjs"))
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"NO_PROXY=127.0.0.1,localhost",
		"CC_BEARER_BASE_URL="+bearerSrv.URL,
		"CC_BEARER_TOKEN="+tok1.Secret,
		"CC_BEARER_TOKEN_ROTATED="+tok2.Secret,
		"CC_HOST_BASE_URL="+hostSrv.URL+cc.HostPrefix,
		"CC_HOST_ORIGIN="+hostSrv.URL,
		"CC_HOST_COOKIE="+hostCookieVal,
		"CC_HOST_ORG="+org.ID,
		"CC_CONTROL_URL="+controlSrv.URL,
		"CC_WORKSPACE_ID="+cc.DefaultWorkspace,
		"CC_PROJECT_ID="+projectID,
		"CC_VERIFY_TASK_ID="+verifyTaskID,
		"CC_VERIFY_ARTIFACT_HASH="+verifyHash,
		"CC_CONTROL_TASK_ID="+controlTaskID,
		"CC_RETRY_TASK_ID="+retryTaskID,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("live surface conformance failed: %v\n%s", err, strings.ReplaceAll(string(out), tok1.Secret, "[redacted]"))
	}
	report, err := ValidateReport(out)
	if err != nil {
		t.Fatalf("invalid surface conformance report: %v\n%s", err, string(out))
	}
	t.Logf("Surface loopback conformance passed: %d scenarios, secret_leaks=%d", len(report.Results), report.SecretLeaks)
}

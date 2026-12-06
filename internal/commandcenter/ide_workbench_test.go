// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestIDEWorkspaceReadOnlyProjectionScopesDataAndStripsSecrets(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "ide-viewer", RoleViewer)

	adapter, _ := registerNamedLocalAdapter(t, s, "ide-local")
	if _, err := s.db.Exec(
		`UPDATE cc_adapter SET credential_ref=?, health_detail=? WHERE tenant_id=? AND workspace_id=? AND id=?`,
		"secret-ref-do-not-leak", "host-path-diagnostic", operator.TenantID, DefaultWorkspace, adapter.ID,
	); err != nil {
		t.Fatal(err)
	}

	task := start(t, s, create(t, s, "ide-task"))
	payload := []byte("immutable deliverable bytes")
	digest := sha256.Sum256(payload)
	hash := hex.EncodeToString(digest[:])
	if _, err := s.SubmitResult(ctx, mock, "submit-ide", "demo", task.ID, Result{
		LeaseCommand: LeaseCommand{Version: task.Version, LeaseID: task.LeaseID},
		ArtifactHash: hash,
		Evidence:     "Synthetic evidence",
		Usage:        1,
	}); err != nil {
		t.Fatalf("SubmitResult: %v", err)
	}
	if _, err := s.AttachArtifactContent(ctx, mock, "upload-ide", "demo", task.ID, 1, ArtifactContentUpload{
		Hash:    hash,
		Content: payload,
	}); err != nil {
		t.Fatalf("AttachArtifactContent: %v", err)
	}

	msg, err := s.SendMessage(ctx, operator, "msg-1", "demo", NewMessage{
		Type:   MessageSend,
		TaskID: task.ID,
		Text:   "Sensitive note later redacted",
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if _, err := s.RedactMessage(ctx, operator, "redact-1", "demo", msg.ID, RedactMessageInput{
		Reason: RedactConfidential,
	}); err != nil {
		t.Fatalf("RedactMessage: %v", err)
	}

	// Agent cannot query human IDE workspace projection.
	if _, err := s.IDEWorkspace(ctx, mock, "demo", task.ID); err == nil {
		t.Fatal("expected agent call to fail")
	}

	// Viewer gets read-only projection with credential references and probe diagnostics stripped.
	view, err := s.IDEWorkspace(ctx, viewer, "demo", task.ID)
	if err != nil {
		t.Fatalf("IDEWorkspace viewer: %v", err)
	}
	if view.SideEffects || view.ProtocolVersion != ProtocolVersion || view.Project.ID != "demo" || view.TaskID != task.ID {
		t.Fatalf("unexpected IDEWorkspace header: %+v", view)
	}
	if len(view.ScopedArtifacts) != 1 || view.ScopedArtifacts[0].Hash != hash || view.ScopedArtifacts[0].Version != 1 {
		t.Fatalf("unexpected ScopedArtifacts: %+v", view.ScopedArtifacts)
	}
	if len(view.Transcripts) != 1 || view.Transcripts[0].RedactedAt <= 0 || view.Transcripts[0].Text != "" {
		t.Fatalf("redacted message leaked into transcript: %+v", view.Transcripts)
	}
	if len(view.Adapters) != 1 || view.Adapters[0].CredentialRef != "" || view.Adapters[0].HealthDetail != "" {
		t.Fatalf("viewer adapter view leaked credential_ref or health_detail: %+v", view.Adapters)
	}

	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-ref-do-not-leak") || strings.Contains(string(encoded), "Sensitive note later redacted") {
		t.Fatalf("IDEWorkspace JSON leaked sensitive data: %s", encoded)
	}
}

func TestIDEWorkspaceHostRouteAndQueryValidation(t *testing.T) {
	found := false
	for _, route := range HostRoutes() {
		if route.Path == "/v1/projects/{project}/ide-workspace" {
			found = len(route.Methods) == 1 && route.Methods[0] == http.MethodGet
		}
	}
	if !found {
		t.Fatal("missing GET /v1/projects/{project}/ide-workspace in HostRoutes()")
	}

	s, err := Open(filepath.Join(t.TempDir(), "ide-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:14000"
	if w := hostRequest(h, http.MethodPost, "/v1/organizations", "owner", origin, "org-1", `{"name":"IDE Org"}`, nil); w.Code != 200 {
		t.Fatalf("org=%d %s", w.Code, w.Body.String())
	}
	if w := hostRequest(h, http.MethodPost, "/v1/projects", "owner", origin, "proj-1", `{"id":"demo","name":"Demo"}`, nil); w.Code != 200 {
		t.Fatalf("proj=%d %s", w.Code, w.Body.String())
	}

	if w := hostRequest(h, http.MethodGet, "/v1/projects/demo/ide-workspace", "", "", "", "", nil); w.Code != 401 {
		t.Fatalf("unauth=%d want 401", w.Code)
	}
	if w := hostRequest(h, http.MethodGet, "/v1/projects/demo/ide-workspace?arbitrary=1", "owner", "", "", "", nil); w.Code != 400 {
		t.Fatalf("unknown query=%d want 400", w.Code)
	}
	if w := hostRequest(h, http.MethodGet, "/v1/projects/demo/ide-workspace", "owner", "", "", "", nil); w.Code != 200 {
		t.Fatalf("GET ide-workspace=%d %s", w.Code, w.Body.String())
	} else {
		var view IDEWorkspaceView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.SideEffects || view.Project.ID != "demo" {
			t.Fatalf("bad host IDEWorkspace payload: %+v err=%v", view, err)
		}
	}
}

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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mustReceipt(t *testing.T) func(ArtifactContentReceipt, error) ArtifactContentReceipt {
	return func(value ArtifactContentReceipt, err error) ArtifactContentReceipt {
		t.Helper()
		return must(t, value, err)
	}
}

func mustContent(t *testing.T) func(ArtifactContent, error) ArtifactContent {
	return func(value ArtifactContent, err error) ArtifactContent { return must(t, value, err) }
}

func contentHash(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func submittedTask(t *testing.T, s *Store, id, fixture string) Task {
	t.Helper()
	task := mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", taskInput(id)))
	running := start(t, s, task)
	return mustTask(t)(s.SubmitResult(ctx, mock, "result-"+id, "demo", task.ID, MockResult(running, fixture, 2)))
}

func TestArtifactContentIsVerifiedAndReadableByReviewer(t *testing.T) {
	s := setup(t)
	content := []byte("synthetic reviewable bytes")
	submitted := submittedTask(t, s, "content", string(content))
	receipt := mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{Hash: contentHash(content), Content: content}))
	if receipt.Version != 1 || receipt.Size != int64(len(content)) || receipt.Hash != contentHash(content) {
		t.Fatal(receipt)
	}

	history := mustDeliverables(t)(s.TaskDeliverables(ctx, operator, "demo", submitted.ID))
	if len(history.Artifacts) != 1 || !history.Artifacts[0].ContentStored || history.Artifacts[0].ContentSize != int64(len(content)) {
		t.Fatal(history)
	}

	reviewer := secondHuman(t, s, "content-reviewer", RoleReviewer)
	stored := mustContent(t)(s.ArtifactContent(ctx, reviewer, "demo", submitted.ID, 1))
	if !stored.Verified || stored.ContentType != "application/octet-stream" || !bytes.Equal(stored.Content, content) || stored.Size != int64(len(content)) {
		t.Fatal(stored)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "artifact.content_attached") {
		t.Fatal(events)
	}
}

func TestArtifactContentRejectsInvalidInputsAndUnauthorizedActors(t *testing.T) {
	s := setup(t)
	content := []byte("valid bytes")
	submitted := submittedTask(t, s, "invalid-content", string(content))

	_, err := s.AttachArtifactContent(ctx, mock, "wrong-hash", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash([]byte("other")), Content: content})
	requireError(t, err, ErrConflict)
	_, err = s.AttachArtifactContent(ctx, mock, "bad-hash", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: "short", Content: content})
	requireError(t, err, ErrInvalid)
	oversized := bytes.Repeat([]byte("x"), MaxArtifactContentBytes+1)
	_, err = s.AttachArtifactContent(ctx, mock, "too-large", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(oversized), Content: oversized})
	requireError(t, err, ErrInvalid)
	_, err = s.AttachArtifactContent(ctx, mock, "missing-version", "demo", submitted.ID, 2, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrNotFound)
	_, err = s.AttachArtifactContent(ctx, operator, "human-attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrDenied)

	if _, err := s.CreateAgent(ctx, operator, "other-agent", DefaultWorkspace, "mock-other", "Other mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "register-other", "demo", "mock-other"); err != nil {
		t.Fatal(err)
	}
	other := Principal{TenantID: "org-a", ActorID: "mock-other", Kind: Mock}
	_, err = s.AttachArtifactContent(ctx, other, "other-attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrDenied)

	reviewer := secondHuman(t, s, "authorized-reviewer", RoleReviewer)
	viewer := secondHuman(t, s, "content-viewer", RoleViewer)
	_, err = s.ArtifactContent(ctx, viewer, "demo", submitted.ID, 1)
	requireError(t, err, ErrDenied)
	_, err = s.ArtifactContent(ctx, reviewer, "demo", submitted.ID, 1)
	requireError(t, err, ErrNotFound)
}

func TestArtifactContentIsImmutableAndDetectsCorruption(t *testing.T) {
	s := setup(t)
	content := []byte("first bytes")
	submitted := submittedTask(t, s, "immutable", string(content))
	first := mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content}))
	replay := mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content}))
	if replay != first {
		t.Fatalf("replay changed receipt: %+v vs %+v", first, replay)
	}
	other := []byte("different bytes")
	_, err := s.AttachArtifactContent(ctx, mock, "attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(other), Content: other})
	requireError(t, err, ErrConflict)
	_, err = s.AttachArtifactContent(ctx, mock, "second-attach", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrConflict)

	reviewer := secondHuman(t, s, "immutable-reviewer", RoleReviewer)
	stored := mustContent(t)(s.ArtifactContent(ctx, reviewer, "demo", submitted.ID, 1))
	if !bytes.Equal(stored.Content, content) {
		t.Fatal(stored)
	}
	if _, err := s.db.Exec(`UPDATE cc_artifact_content SET content=? WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`, []byte("tampered"), "org-a", "demo", submitted.ID, 1); err != nil {
		t.Fatal(err)
	}
	_, err = s.ArtifactContent(ctx, reviewer, "demo", submitted.ID, 1)
	requireError(t, err, ErrConflict)
}

func TestArtifactContentCannotFollowCancellation(t *testing.T) {
	s := setup(t)
	content := []byte("late cancelled bytes")
	submitted := submittedTask(t, s, "cancelled-content", string(content))
	if _, err := s.CancelProject(ctx, operator, "cancel-project", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	_, err := s.AttachArtifactContent(ctx, mock, "late-after-cancel", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrLifecycle)
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cc_artifact_content WHERE tenant_id=? AND project_id=? AND task_id=?`, operator.TenantID, "demo", submitted.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("cancelled task stored %d artifact content row(s)", count)
	}
}

func TestArtifactContentCannotFollowAReview(t *testing.T) {
	s := setup(t)
	content := []byte("late bytes")
	submitted := submittedTask(t, s, "late-content", string(content))
	reviewed := mustTask(t)(s.Review(ctx, operator, "review", "demo", submitted.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, true, "metadata only"}))
	_, err := s.AttachArtifactContent(ctx, mock, "late", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(content), Content: content})
	requireError(t, err, ErrConflict)
	if reviewed.State != Completed {
		t.Fatal(reviewed)
	}
}

func TestArtifactContentAllowsEmptyBytes(t *testing.T) {
	s := setup(t)
	empty := []byte{}
	submitted := submittedTask(t, s, "empty-content", "")
	receipt := mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "empty", "demo", submitted.ID, 1, ArtifactContentUpload{Hash: contentHash(empty), Content: empty}))
	if receipt.Size != 0 {
		t.Fatal(receipt)
	}
	reviewer := secondHuman(t, s, "empty-reviewer", RoleReviewer)
	stored := mustContent(t)(s.ArtifactContent(ctx, reviewer, "demo", submitted.ID, 1))
	if !stored.Verified || len(stored.Content) != 0 || stored.Size != 0 {
		t.Fatal(stored)
	}
}

func TestArtifactContentHTTPContractAndHostAllowlist(t *testing.T) {
	s := setup(t)
	content := []byte("encoded through the internal API")
	submitted := submittedTask(t, s, "http-content", string(content))
	reviewer := secondHuman(t, s, "http-reviewer", RoleReviewer)
	handler := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		if r.Method == http.MethodGet {
			return reviewer, nil
		}
		return mock, nil
	})
	path := "/v1/projects/demo/tasks/" + submitted.ID + "/artifacts/1/content"
	body, err := json.Marshal(ArtifactContentUpload{Hash: contentHash(content), Content: content})
	if err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("Idempotency-Key", "http-attach")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, post)
	if recorder.Code != http.StatusOK {
		t.Fatalf("attach status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	get := httptest.NewRequest(http.MethodGet, path, nil)
	getRecorder := httptest.NewRecorder()
	handler.ServeHTTP(getRecorder, get)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("read status=%d body=%s", getRecorder.Code, getRecorder.Body.String())
	}
	var response ArtifactContent
	if err := json.Unmarshal(getRecorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Verified || string(response.Content) != string(content) {
		t.Fatal(response)
	}
	encoded := base64.StdEncoding.EncodeToString(content)
	if !strings.Contains(getRecorder.Body.String(), encoded) {
		t.Fatalf("expected base64 content in response: %s", getRecorder.Body.String())
	}

	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	if !allowed[http.MethodGet+" "+"/v1/projects/{project}/tasks/{task}/artifacts/{version}/content"] {
		t.Fatal("reviewer content read is not host-allowlisted")
	}
	if allowed[http.MethodPost+" "+"/v1/projects/{project}/tasks/{task}/artifacts/{version}/content"] {
		t.Fatal("harness content upload must not be host-allowlisted")
	}
}

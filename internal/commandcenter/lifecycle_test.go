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
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestProjectLifecycleBlocksAdmissionAndDrainsBeforeArchive(t *testing.T) {
	s := setup(t)
	running := start(t, s, create(t, s, "lifecycle-running"))
	queued := create(t, s, "lifecycle-queued")

	paused, err := s.PauseProject(ctx, operator, "pause-project", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if paused.State != LifecyclePaused || paused.Version != 2 {
		t.Fatalf("paused project = %+v", paused)
	}
	if _, err := s.CreateTask(ctx, operator, "blocked-create", "demo", taskInput("blocked-create")); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create while paused = %v, want ErrLifecycle", err)
	}
	if _, err := s.Claim(ctx, mock, "blocked-claim", "demo", queued.ID, Claim{queued.Version, 60}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("claim while paused = %v, want ErrLifecycle", err)
	}
	// Pausing stops new work but does not cut the conversation needed to settle
	// the work already in flight.
	if _, err := s.SendMessage(ctx, operator, "paused-message", "demo", NewMessage{Type: MessageSend, Text: "still coordinating"}); err != nil {
		t.Fatalf("message while paused: %v", err)
	}
	if _, err := s.ArchiveProject(ctx, operator, "archive-in-flight", "demo", LifecycleCommand{Version: paused.Version}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("archive with running task = %v, want ErrLifecycle", err)
	}

	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "paused-result", "demo", running.ID, MockResult(running, "finished while paused", 1)))
	reviewed := mustTask(t)(s.Review(ctx, operator, "paused-review", "demo", running.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, true, "accepted"}))
	archived, err := s.ArchiveProject(ctx, operator, "archive-drained", "demo", LifecycleCommand{Version: paused.Version})
	if err != nil {
		t.Fatal(err)
	}
	if archived.State != LifecycleArchived || archived.Version != 3 || reviewed.State != Completed {
		t.Fatalf("archived=%+v reviewed=%+v", archived, reviewed)
	}
	if _, err := s.CreateTask(ctx, operator, "archived-create", "demo", taskInput("archived-create")); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create while archived = %v, want ErrLifecycle", err)
	}
	if _, err := s.SendMessage(ctx, operator, "archived-message", "demo", NewMessage{Type: MessageSend, Text: "closed"}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("message while archived = %v, want ErrLifecycle", err)
	}
	if _, err := s.ResumeProject(ctx, operator, "resume-archived", "demo", LifecycleCommand{Version: archived.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume archived = %v, want ErrConflict", err)
	}
	if _, err := s.GetTask(ctx, operator, "demo", running.ID); err != nil {
		t.Fatalf("read archived task: %v", err)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "project.paused") || !hasEventType(events, "project.archived") {
		t.Fatalf("missing lifecycle events: %+v", events)
	}
}

func TestWorkspaceLifecycleGatesNewWorkAndRequiresArchivedProjects(t *testing.T) {
	s := setup(t)
	paused, err := s.PauseWorkspace(ctx, operator, "pause-workspace", DefaultWorkspace, LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if paused.State != LifecyclePaused || paused.Version != 2 {
		t.Fatalf("paused workspace = %+v", paused)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "workspace-paused-project", DefaultWorkspace, "blocked", "Blocked"); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create project while paused = %v, want ErrLifecycle", err)
	}
	if _, err := s.CreateAgent(ctx, operator, "workspace-paused-agent", DefaultWorkspace, "blocked-agent", "Blocked"); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create agent while paused = %v, want ErrLifecycle", err)
	}
	if _, err := s.CreateTask(ctx, operator, "workspace-paused-task", "demo", taskInput("workspace-paused-task")); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create task while workspace paused = %v, want ErrLifecycle", err)
	}

	resumed, err := s.ResumeWorkspace(ctx, operator, "resume-workspace", DefaultWorkspace, LifecycleCommand{Version: paused.Version})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.State != LifecycleActive || resumed.Version != 3 {
		t.Fatalf("resumed workspace = %+v", resumed)
	}
	create(t, s, "after-workspace-resume")

	if _, err := s.ArchiveWorkspace(ctx, operator, "archive-workspace-open", DefaultWorkspace, LifecycleCommand{Version: resumed.Version}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("archive workspace with open project = %v, want ErrLifecycle", err)
	}
	archivedProject, err := s.ArchiveProject(ctx, operator, "archive-project-first", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	archivedWorkspace, err := s.ArchiveWorkspace(ctx, operator, "archive-workspace", DefaultWorkspace, LifecycleCommand{Version: resumed.Version})
	if err != nil {
		t.Fatal(err)
	}
	if archivedProject.State != LifecycleArchived || archivedWorkspace.State != LifecycleArchived || archivedWorkspace.Version != 4 {
		t.Fatalf("project=%+v workspace=%+v", archivedProject, archivedWorkspace)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "archived-workspace-project", DefaultWorkspace, "closed", "Closed"); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create project while archived = %v, want ErrLifecycle", err)
	}
	if _, err := s.ResumeWorkspace(ctx, operator, "resume-archived-workspace", DefaultWorkspace, LifecycleCommand{Version: archivedWorkspace.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume archived workspace = %v, want ErrConflict", err)
	}
	workspaces, err := s.Workspaces(ctx, operator)
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].State != LifecycleArchived || workspaces[0].Version != 4 {
		t.Fatalf("workspaces = %+v", workspaces)
	}
}

func TestLifecycleAuthorizationVersionAndReplay(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "lifecycle-viewer", RoleViewer)
	editor := secondHuman(t, s, "lifecycle-editor", RoleOperator)

	if _, err := s.PauseProject(ctx, viewer, "viewer-pause", "demo", LifecycleCommand{Version: 1}); !errors.Is(err, ErrDenied) {
		t.Fatalf("viewer pause = %v, want ErrDenied", err)
	}
	first, err := s.PauseProject(ctx, editor, "editor-pause", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.PauseProject(ctx, editor, "editor-pause", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if replay != first {
		t.Fatalf("replay = %+v, want %+v", replay, first)
	}
	if _, err := s.PauseProject(ctx, editor, "stale-pause", "demo", LifecycleCommand{Version: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale pause = %v, want ErrConflict", err)
	}
	if _, err := s.ResumeProject(ctx, viewer, "viewer-resume", "demo", LifecycleCommand{Version: first.Version}); !errors.Is(err, ErrDenied) {
		t.Fatalf("viewer resume = %v, want ErrDenied", err)
	}
	if _, err := s.PauseWorkspace(ctx, editor, "editor-workspace", DefaultWorkspace, LifecycleCommand{Version: 1}); !errors.Is(err, ErrDenied) {
		t.Fatalf("operator workspace pause = %v, want ErrDenied", err)
	}
	workspace, err := s.PauseWorkspace(ctx, operator, "owner-workspace", DefaultWorkspace, LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PauseWorkspace(ctx, operator, "stale-workspace", DefaultWorkspace, LifecycleCommand{Version: 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale workspace pause = %v, want ErrConflict", err)
	}
	_ = workspace
}

func TestHostRoutesExposeLifecycleCommands(t *testing.T) {
	required := []string{
		"POST /v1/projects/{project}/pause",
		"POST /v1/projects/{project}/resume",
		"POST /v1/projects/{project}/archive",
		"POST /v1/projects/{project}/cancel",
		"POST /v1/workspaces/{workspace}/pause",
		"POST /v1/workspaces/{workspace}/resume",
		"POST /v1/workspaces/{workspace}/archive",
		"POST /v1/workspaces/{workspace}/cancel",
	}
	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	for _, route := range required {
		if !allowed[route] {
			t.Fatalf("lifecycle route not mounted by host: %s", route)
		}
	}
}

// TestHostSessionLifecycleCommandsEndToEnd crosses the real host mount, not
// only the HostRoutes allowlist. The fixture session is the sole credential:
// bootstrap creates its personal organization, and every lifecycle command
// below passes the same-origin, JSON and bounded-body checks that a browser
// request would. It also proves that a non-member session cannot resume, that
// cancel keeps message history, and that a workspace cancel cascades open
// projects while archived projects stay archived.
func TestHostSessionLifecycleCommandsEndToEnd(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "host-lifecycle.db"))
	s = must(t, s, err)
	defer s.Close()
	handler, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	handler = must(t, handler, err)
	const origin = "http://localhost:14000"
	requireStatus := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body.String())
		}
	}
	post := func(path, session, key, body string) *httptest.ResponseRecorder {
		return hostRequest(handler, http.MethodPost, path, session, origin, key, body, nil)
	}
	decodeProject := func(w *httptest.ResponseRecorder) Project {
		t.Helper()
		var project Project
		if err := json.Unmarshal(w.Body.Bytes(), &project); err != nil {
			t.Fatalf("project body=%s err=%v", w.Body.String(), err)
		}
		return project
	}
	decodeWorkspace := func(w *httptest.ResponseRecorder) Workspace {
		t.Helper()
		var workspace Workspace
		if err := json.Unmarshal(w.Body.Bytes(), &workspace); err != nil {
			t.Fatalf("workspace body=%s err=%v", w.Body.String(), err)
		}
		return workspace
	}

	created := post("/v1/organizations", "owner", "host-lifecycle-org", `{"name":"Personal"}`)
	requireStatus(created, http.StatusOK)
	var org Organization
	if err := json.Unmarshal(created.Body.Bytes(), &org); err != nil || org.ID == "" {
		t.Fatalf("organization body=%s err=%v", created.Body.String(), err)
	}
	requireStatus(post("/v1/projects", "owner", "host-lifecycle-project-demo", `{"id":"demo","name":"Demo"}`), http.StatusOK)
	requireStatus(post("/v1/projects", "owner", "host-lifecycle-project-cancel", `{"id":"cancelme","name":"Cancel me"}`), http.StatusOK)
	requireStatus(post("/v1/projects/cancelme/messages", "owner", "host-lifecycle-message", `{"message_type":"message.send","text":"keep this audit row"}`), http.StatusOK)

	paused := post("/v1/projects/demo/pause", "owner", "host-lifecycle-pause", `{"version":1}`)
	requireStatus(paused, http.StatusOK)
	if project := decodeProject(paused); project.State != LifecyclePaused || project.Version != 2 {
		t.Fatalf("paused project = %+v", project)
	}
	blocked := post("/v1/projects/demo/tasks", "owner", "host-lifecycle-blocked-task", `{"id":"blocked","title":"T","objective":"O","acceptance":"A","dependencies":[],"budget":10}`)
	requireStatus(blocked, http.StatusConflict)
	var failure map[string]string
	if err := json.Unmarshal(blocked.Body.Bytes(), &failure); err != nil || failure["error"] != "lifecycle" {
		t.Fatalf("blocked task body=%s err=%v", blocked.Body.String(), err)
	}

	// A verified session that is not a member of the selected organization is
	// denied even when it names that organization explicitly.
	viewerResume := hostRequest(handler, http.MethodPost, "/v1/projects/demo/resume", "viewer", origin, "host-lifecycle-viewer-resume", `{"version":2}`, func(r *http.Request) {
		r.Header.Set(OrganizationHeader, org.ID)
	})
	requireStatus(viewerResume, http.StatusForbidden)

	resumed := post("/v1/projects/demo/resume", "owner", "host-lifecycle-resume", `{"version":2}`)
	requireStatus(resumed, http.StatusOK)
	if project := decodeProject(resumed); project.State != LifecycleActive || project.Version != 3 {
		t.Fatalf("resumed project = %+v", project)
	}
	archived := post("/v1/projects/demo/archive", "owner", "host-lifecycle-archive", `{"version":3}`)
	requireStatus(archived, http.StatusOK)
	if project := decodeProject(archived); project.State != LifecycleArchived || project.Version != 4 {
		t.Fatalf("archived project = %+v", project)
	}

	cancelled := post("/v1/projects/cancelme/cancel", "owner", "host-lifecycle-cancel", `{"version":1}`)
	requireStatus(cancelled, http.StatusOK)
	first := decodeProject(cancelled)
	if first.State != LifecycleCancelled || first.Version != 2 {
		t.Fatalf("cancelled project = %+v", first)
	}
	replay := decodeProject(post("/v1/projects/cancelme/cancel", "owner", "host-lifecycle-cancel", `{"version":1}`))
	if replay.State != first.State || replay.Version != first.Version {
		t.Fatalf("cancel replay = %+v, want %+v", replay, first)
	}
	requireStatus(post("/v1/projects/cancelme/resume", "owner", "host-lifecycle-resume-cancelled", `{"version":2}`), http.StatusConflict)
	requireStatus(post("/v1/projects/cancelme/tasks", "owner", "host-lifecycle-cancelled-task", `{"id":"late","title":"T","objective":"O","acceptance":"A","dependencies":[],"budget":10}`), http.StatusConflict)
	history := hostRequest(handler, http.MethodGet, "/v1/projects/cancelme/messages", "owner", "", "", "", nil)
	requireStatus(history, http.StatusOK)
	if !bytes.Contains(history.Body.Bytes(), []byte("keep this audit row")) {
		t.Fatalf("cancelled project message history missing: %s", history.Body.String())
	}

	workspacePaused := post("/v1/workspaces/default/pause", "owner", "host-lifecycle-workspace-pause", `{"version":1}`)
	requireStatus(workspacePaused, http.StatusOK)
	if workspace := decodeWorkspace(workspacePaused); workspace.State != LifecyclePaused || workspace.Version != 2 {
		t.Fatalf("paused workspace = %+v", workspace)
	}
	requireStatus(post("/v1/projects", "owner", "host-lifecycle-project-blocked", `{"id":"blocked","name":"Blocked"}`), http.StatusConflict)
	workspaceResumed := post("/v1/workspaces/default/resume", "owner", "host-lifecycle-workspace-resume", `{"version":2}`)
	requireStatus(workspaceResumed, http.StatusOK)
	if workspace := decodeWorkspace(workspaceResumed); workspace.State != LifecycleActive || workspace.Version != 3 {
		t.Fatalf("resumed workspace = %+v", workspace)
	}
	requireStatus(post("/v1/projects", "owner", "host-lifecycle-project-work", `{"id":"work","name":"Work"}`), http.StatusOK)
	workspaceCancelled := post("/v1/workspaces/default/cancel", "owner", "host-lifecycle-workspace-cancel", `{"version":3}`)
	requireStatus(workspaceCancelled, http.StatusOK)
	if workspace := decodeWorkspace(workspaceCancelled); workspace.State != LifecycleCancelled || workspace.Version != 4 {
		t.Fatalf("cancelled workspace = %+v", workspace)
	}

	list := hostRequest(handler, http.MethodGet, "/v1/projects", "owner", "", "", "", nil)
	requireStatus(list, http.StatusOK)
	var projects []Project
	if err := json.Unmarshal(list.Body.Bytes(), &projects); err != nil {
		t.Fatalf("projects body=%s err=%v", list.Body.String(), err)
	}
	byID := make(map[string]Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	if byID["demo"].State != LifecycleArchived || byID["cancelme"].State != LifecycleCancelled || byID["work"].State != LifecycleCancelled {
		t.Fatalf("projects after workspace cancel = %+v", byID)
	}
	requireStatus(post("/v1/projects", "owner", "host-lifecycle-project-closed", `{"id":"closed","name":"Closed"}`), http.StatusConflict)
}

func TestLifecycleHTTPContract(t *testing.T) {
	s := setup(t)
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	post := func(path, body, key string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	recorder := post("/v1/projects/demo/pause", `{"version":1}`, "http-pause")
	if recorder.Code != http.StatusOK {
		t.Fatalf("pause status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var project Project
	if err := json.Unmarshal(recorder.Body.Bytes(), &project); err != nil || project.State != LifecyclePaused || project.Version != 2 {
		t.Fatalf("pause body=%s err=%v", recorder.Body.String(), err)
	}
	recorder = post("/v1/projects/demo/tasks", `{"id":"http-blocked","title":"T","objective":"O","acceptance":"A","dependencies":[],"budget":10}`, "http-task")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("paused task status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var failure map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil || failure["error"] != "lifecycle" {
		t.Fatalf("paused task body=%s err=%v", recorder.Body.String(), err)
	}
	if recorder = post("/v1/projects/demo/resume", `{"version":2}`, "http-resume"); recorder.Code != http.StatusOK {
		t.Fatalf("resume status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder = post("/v1/workspaces/default/pause", `{"version":1}`, "http-workspace-pause"); recorder.Code != http.StatusOK {
		t.Fatalf("workspace pause status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder = post("/v1/workspaces/default/archive", `{"version":2}`, "http-workspace-archive"); recorder.Code != http.StatusConflict {
		t.Fatalf("workspace archive status=%d body=%s", recorder.Code, recorder.Body.String())
	}

	viewer := secondHuman(t, s, "lifecycle-http-viewer", RoleViewer)
	viewerHandler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return viewer, nil })
	request := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/pause", bytes.NewBufferString(`{"version":3}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "http-viewer-pause")
	recorder = httptest.NewRecorder()
	viewerHandler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("viewer pause status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestLifecycleStatePersistsAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lifecycle.db")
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
	if _, err := s.PauseProject(ctx, operator, "pause", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	projects, err := reopened.Projects(ctx, operator)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].State != LifecyclePaused || projects[0].Version != 2 {
		t.Fatalf("projects after reopen = %+v", projects)
	}
}

func TestProjectCancelStopsWorkReleasesBudgetAndKeepsAudit(t *testing.T) {
	s := setup(t)
	if _, err := s.SendMessage(ctx, operator, "cancel-message", "demo", NewMessage{Type: MessageSend, Text: "keep this audit row"}); err != nil {
		t.Fatal(err)
	}
	running := start(t, s, create(t, s, "cancel-running"))
	queued := create(t, s, "cancel-queued")

	cancelled, err := s.CancelProject(ctx, operator, "cancel-project", "demo", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != LifecycleCancelled || cancelled.Version != 2 {
		t.Fatalf("cancelled project = %+v", cancelled)
	}
	for _, want := range []struct {
		id      string
		version int64
	}{{running.ID, running.Version + 1}, {queued.ID, queued.Version + 1}} {
		task, err := s.GetTask(ctx, operator, "demo", want.id)
		if err != nil {
			t.Fatal(err)
		}
		if task.State != Cancelled || task.Version != want.version {
			t.Fatalf("task %s = %+v, want cancelled version %d", want.id, task, want.version)
		}
	}
	if budget := budgetSnapshot(t, s); budget.Reserved != 0 || budget.Spent != 0 || budget.Available != DefaultWorkspaceBudget {
		t.Fatalf("budget after cancel = %+v", budget)
	}
	if _, err := s.CreateTask(ctx, operator, "cancel-create", "demo", taskInput("cancel-create")); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create after cancel = %v, want ErrLifecycle", err)
	}
	if _, err := s.SendMessage(ctx, operator, "cancel-message-after", "demo", NewMessage{Type: MessageSend, Text: "closed"}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("message after cancel = %v, want ErrLifecycle", err)
	}
	if _, err := s.Claim(ctx, mock, "cancel-claim", "demo", queued.ID, Claim{queued.Version, 60}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("claim after cancel = %v, want ErrLifecycle", err)
	}
	if _, err := s.ResumeProject(ctx, operator, "cancel-resume", "demo", LifecycleCommand{Version: cancelled.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume after cancel = %v, want ErrConflict", err)
	}
	if _, err := s.ArchiveProject(ctx, operator, "cancel-archive", "demo", LifecycleCommand{Version: cancelled.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("archive after cancel = %v, want ErrConflict", err)
	}
	messages, err := s.Messages(ctx, operator, "demo", 0, 10, "")
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages after cancel = %+v err=%v", messages, err)
	}
	replay, err := s.CancelProject(ctx, operator, "cancel-project", "demo", LifecycleCommand{Version: 1})
	if err != nil || replay != cancelled {
		t.Fatalf("cancel replay = %+v err=%v", replay, err)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	taskCancelled := 0
	for _, event := range events {
		if event.Type == "task.cancelled" {
			taskCancelled++
		}
	}
	if taskCancelled != 2 || !hasEventType(events, "project.cancelled") {
		t.Fatalf("cancel events = %+v", events)
	}
}

func TestWorkspaceCancelCascadesOpenProjectsButKeepsArchivedOnes(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "closed-project", DefaultWorkspace, "closed", "Closed"); err != nil {
		t.Fatal(err)
	}
	closed, err := s.ArchiveProject(ctx, operator, "archive-closed", "closed", LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	running := start(t, s, create(t, s, "workspace-cancel-running"))

	cancelled, err := s.CancelWorkspace(ctx, operator, "cancel-workspace", DefaultWorkspace, LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != LifecycleCancelled || cancelled.Version != 2 {
		t.Fatalf("cancelled workspace = %+v", cancelled)
	}
	projects, err := s.Projects(ctx, operator)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	if demo := byID["demo"]; demo.State != LifecycleCancelled || demo.Version != 2 {
		t.Fatalf("demo after workspace cancel = %+v", demo)
	}
	if archived := byID["closed"]; archived.State != LifecycleArchived || archived.Version != closed.Version {
		t.Fatalf("archived project changed = %+v, want %+v", archived, closed)
	}
	task, err := s.GetTask(ctx, operator, "demo", running.ID)
	if err != nil || task.State != Cancelled {
		t.Fatalf("task after workspace cancel = %+v err=%v", task, err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "workspace-cancel-new", DefaultWorkspace, "new", "New"); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create project after workspace cancel = %v, want ErrLifecycle", err)
	}
	if _, err := s.ResumeWorkspace(ctx, operator, "workspace-cancel-resume", DefaultWorkspace, LifecycleCommand{Version: cancelled.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume after workspace cancel = %v, want ErrConflict", err)
	}
	if _, err := s.GetTask(ctx, operator, "demo", running.ID); err != nil {
		t.Fatalf("read task after workspace cancel: %v", err)
	}
}

func TestCancelAuthorizationAndHTTPContract(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "cancel-viewer", RoleViewer)
	editor := secondHuman(t, s, "cancel-editor", RoleOperator)
	if _, err := s.CancelProject(ctx, viewer, "viewer-cancel", "demo", LifecycleCommand{Version: 1}); !errors.Is(err, ErrDenied) {
		t.Fatalf("viewer project cancel = %v, want ErrDenied", err)
	}
	if _, err := s.CancelProject(ctx, editor, "editor-cancel", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelWorkspace(ctx, editor, "editor-cancel-workspace", DefaultWorkspace, LifecycleCommand{Version: 1}); !errors.Is(err, ErrDenied) {
		t.Fatalf("operator workspace cancel = %v, want ErrDenied", err)
	}

	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	request := httptest.NewRequest(http.MethodPost, "/v1/workspaces/default/cancel", bytes.NewBufferString(`{"version":1}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "http-workspace-cancel")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("workspace cancel status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var workspace Workspace
	if err := json.Unmarshal(recorder.Body.Bytes(), &workspace); err != nil || workspace.State != LifecycleCancelled || workspace.Version != 2 {
		t.Fatalf("workspace cancel body=%s err=%v", recorder.Body.String(), err)
	}

	fresh := setup(t)
	httpViewer := secondHuman(t, fresh, "http-cancel-viewer", RoleViewer)
	viewerHandler := NewHTTPHandler(fresh, func(*http.Request) (Principal, error) {
		return httpViewer, nil
	})
	request = httptest.NewRequest(http.MethodPost, "/v1/projects/demo/cancel", bytes.NewBufferString(`{"version":1}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "http-viewer-cancel")
	recorder = httptest.NewRecorder()
	viewerHandler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("viewer HTTP cancel status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestProjectCancelToleratesLegacyTaskWithoutAllocation(t *testing.T) {
	s := setup(t)
	_, err := s.db.Exec(`INSERT INTO cc_task(tenant_id,project_id,id,title,objective,acceptance,state,version,budget,usage,claimant,lease_id,lease_expires,artifact_hash,artifact_version,evidence,review_reason,control_owner,control_lease_id,control_expires,prior_state)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		operator.TenantID, "demo", "legacy-no-allocation", "Legacy", "Objective", "Acceptance", Ready, 1, 10, 0,
		"", "", 0, "", 0, "", "", "", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelProject(ctx, operator, "cancel-legacy", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := s.GetTask(ctx, operator, "demo", "legacy-no-allocation")
	if err != nil || task.State != Cancelled || task.Version != 2 {
		t.Fatalf("legacy task after cancel = %+v err=%v", task, err)
	}
}

func TestLifecycleCancelledMigrationPreservesTaskGraph(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v19-with-tasks.db")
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
	create(t, s, "migration-task")
	if _, err := s.PauseProject(ctx, operator, "pause-before-migration", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 19`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
	projects, err := reopened.Projects(ctx, operator)
	if err != nil || len(projects) != 1 || projects[0].State != LifecyclePaused {
		t.Fatalf("projects after migration = %+v err=%v", projects, err)
	}
	task, err := reopened.GetTask(ctx, operator, "demo", "migration-task")
	if err != nil || task.State != Ready {
		t.Fatalf("task after migration = %+v err=%v", task, err)
	}
}

func TestLifecycleMigrationAddsColumnsToVersion17(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v17.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// A v17 database has the project and workspace tables without lifecycle
	// columns. The two extra tables satisfy indexes that migrate applies outside
	// the versioned list; no other table is needed for this additive migration.
	statements := []string{
		`CREATE TABLE cc_organization(id TEXT PRIMARY KEY,name TEXT NOT NULL,owner_id TEXT NOT NULL,created_at INTEGER NOT NULL)`,
		`CREATE TABLE cc_project(tenant_id TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(tenant_id,id))`,
		`CREATE TABLE cc_workspace(tenant_id TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(tenant_id,id))`,
		`CREATE TABLE cc_access_token(tenant_id TEXT NOT NULL,workspace_id TEXT NOT NULL,grace_until INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE cc_mcp_call(tenant_id TEXT NOT NULL,workspace_id TEXT NOT NULL,outcome TEXT NOT NULL,sequence INTEGER NOT NULL)`,
		`INSERT INTO cc_organization(id,name,owner_id,created_at) VALUES('org-a','Organization','owner',1)`,
		`INSERT INTO cc_workspace(tenant_id,id,name,created_at) VALUES('org-a','default','Default',1)`,
		`INSERT INTO cc_project(tenant_id,id,name,created_at) VALUES('org-a','demo','Demo',1)`,
		`PRAGMA user_version = 17`,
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
	for _, table := range []string{"cc_project", "cc_workspace"} {
		var state LifecycleState
		var version int64
		if err := s.db.QueryRow(`SELECT state,version FROM `+table+` WHERE tenant_id='org-a'`).Scan(&state, &version); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if state != LifecycleActive || version != 1 {
			t.Fatalf("%s state=%s version=%d", table, state, version)
		}
	}
	var schemaVersion int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&schemaVersion); err != nil || schemaVersion != currentSchemaVersion {
		t.Fatalf("schema version=%d err=%v", schemaVersion, err)
	}
	for _, table := range []string{"cc_project", "cc_workspace"} {
		if _, err := s.db.Exec(`UPDATE ` + table + ` SET state='cancelled' WHERE tenant_id='org-a'`); err != nil {
			t.Fatalf("%s cancelled state rejected: %v", table, err)
		}
	}
}

func TestWorkspaceArchiveAllowsCancelledProjectsWhileKeepingCancelledTerminal(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "ws-archive-cancelled-p1", DefaultWorkspace, "cancelled-proj", "Cancelled Project"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "ws-archive-cancelled-p2", DefaultWorkspace, "archived-proj", "Archived Project"); err != nil {
		t.Fatal(err)
	}
	cancelledProj, err := s.CancelProject(ctx, operator, "cancel-p1", "cancelled-proj", LifecycleCommand{Version: 1})
	if err != nil || cancelledProj.State != LifecycleCancelled {
		t.Fatalf("cancel project = %+v err=%v", cancelledProj, err)
	}
	// A cancelled project itself cannot transition to archived.
	if _, err := s.ArchiveProject(ctx, operator, "archive-cancelled-proj", "cancelled-proj", LifecycleCommand{Version: cancelledProj.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("archive cancelled project = %v, want ErrConflict", err)
	}
	archivedProj, err := s.ArchiveProject(ctx, operator, "archive-p2", "archived-proj", LifecycleCommand{Version: 1})
	if err != nil || archivedProj.State != LifecycleArchived {
		t.Fatalf("archive project = %+v err=%v", archivedProj, err)
	}
	// Open project "demo" still blocks workspace archive.
	if _, err := s.ArchiveWorkspace(ctx, operator, "archive-ws-with-open", DefaultWorkspace, LifecycleCommand{Version: 1}); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("archive workspace with active project = %v, want ErrLifecycle", err)
	}
	// Once "demo" is also terminal (cancelled), workspace archive succeeds while
	// cancelled projects remain cancelled.
	if _, err := s.CancelProject(ctx, operator, "cancel-demo", "demo", LifecycleCommand{Version: 1}); err != nil {
		t.Fatal(err)
	}
	ws, err := s.ArchiveWorkspace(ctx, operator, "archive-ws-after-cancel", DefaultWorkspace, LifecycleCommand{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if ws.State != LifecycleArchived || ws.Version != 2 {
		t.Fatalf("archived workspace = %+v", ws)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "post-archive-proj", DefaultWorkspace, "later", "Later"); !errors.Is(err, ErrLifecycle) {
		t.Fatalf("create project after workspace archive = %v, want ErrLifecycle", err)
	}
	// A workspace that was itself cancelled still cannot be archived.
	s2 := setup(t)
	wsCancelled, err := s2.CancelWorkspace(ctx, operator, "cancel-ws", DefaultWorkspace, LifecycleCommand{Version: 1})
	if err != nil || wsCancelled.State != LifecycleCancelled {
		t.Fatalf("cancel workspace = %+v err=%v", wsCancelled, err)
	}
	if _, err := s2.ArchiveWorkspace(ctx, operator, "archive-cancelled-ws", DefaultWorkspace, LifecycleCommand{Version: wsCancelled.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("archive cancelled workspace = %v, want ErrConflict", err)
	}
}

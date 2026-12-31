// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// cc-desktop is the zero-new-dependency native desktop companion host defined
// by ADR-0037. It binds strictly to a literal loopback IP, stores credentials
// encrypted via OS DPAPI (Windows) or 0600 AES-256-GCM (POSIX), and proxies
// governed commands 1-to-1 to the shared Command Center /v1/ API.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

//go:embed desktop.html
var desktopHTML string

//go:embed desktop.css
var desktopCSS []byte

//go:embed desktop.js
var desktopJS []byte

const (
	desktopPath             = "/desktop"
	maxRequestBodyBytes     = 64 << 10
	maxUpstreamBytes        = 4 << 20
	maxNotifiedDeliveries   = 512
	defaultStreamRetryDelay = 150 * time.Millisecond
)

var allowedCcctlCommands = map[string]string{
	"workspace":         "none",
	"projects":          "none",
	"team-matrix":       "none",
	"policies":          "none",
	"graph":             "project",
	"attention":         "project",
	"ide-workspace":     "project-opt-task",
	"harness-handoffs":  "project-opt-task",
	"task-get":          "project-task",
	"deliverables":      "project-task",
	"facts":             "project-task",
	"recovery-evidence": "project-task",
}

var allowedTriageActions = map[string]string{
	"verify":          "verify",
	"review":          "review",
	"revision":        "revision",
	"take-control":    "control",
	"release-control": "control/release",
	"cancel-request":  "cancel-request",
	"force-cancel":    "cancel",
	"retry":           "retry",
	"reassign":        "reassign",
	"harness-handoff": "harness-handoff",
}

var allowedMessageTypes = map[string]bool{
	"message.send":     true,
	"request.help":     true,
	"request.tool":     true,
	"proposal.replan":  true,
	"observation":      true,
	"evidence.submit":  true,
	"approval.request": true,
}

const maxRecentStreamEvents = 50

type desktopApp struct {
	host        string
	configDir   string
	noLaunch    bool
	csrf        string
	wakeupToken string
	startedAt   string
	shutdownFn  func()
	page        *template.Template
	profiles    *ProfileStore
	vault       SecretVault
	httpClient  *http.Client

	profileSaveMu      sync.Mutex
	mu                 sync.Mutex
	activeProfile      *Profile
	watchedProjectID   string
	recentStreamEvents []json.RawMessage
	streamStatus       string
	streamCursor       int64
	streamCancel       context.CancelFunc
	streamWG           sync.WaitGroup
	deliveries         []cc.Delivery
	seenDeliveries     map[string]bool
	deliveryRevision   uint64
}

func newDesktopApp(host, configDir string, noLaunch bool, httpClient *http.Client) (*desktopApp, error) {
	vault, err := NewSecretVault(configDir)
	if err != nil {
		return nil, err
	}
	profiles := NewProfileStore(configDir)
	loaded, err := profiles.Load()
	if err != nil {
		return nil, err
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	page, err := template.New("desktop").Parse(desktopHTML)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	app := &desktopApp{
		host:           host,
		configDir:      configDir,
		noLaunch:       noLaunch,
		csrf:           hex.EncodeToString(token[:]),
		wakeupToken:    randomHex(32),
		startedAt:      time.Now().UTC().Format(time.RFC3339),
		page:           page,
		profiles:       profiles,
		vault:          vault,
		httpClient:     httpClient,
		streamStatus:   "idle",
		seenDeliveries: map[string]bool{},
	}
	if len(loaded) > 0 {
		selected := loaded[0]
		if activeID, aErr := profiles.LoadActiveID(); aErr == nil && activeID != "" {
			for _, candidate := range loaded {
				if candidate.ID == activeID {
					selected = candidate
					break
				}
			}
		}
		app.activeProfile = &selected
	}
	return app, nil
}

func (a *desktopApp) Close() {
	a.mu.Lock()
	cancel := a.streamCancel
	a.streamCancel = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.streamWG.Wait()
}

func (a *desktopApp) currentProfile() (Profile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.activeProfile == nil {
		return Profile{}, errors.New("no active profile configured")
	}
	return *a.activeProfile, nil
}

func (a *desktopApp) resolveAuth(p Profile) (string, error) {
	return a.vault.Get(p.CredentialRef)
}

func (a *desktopApp) setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func (a *desktopApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != a.host {
		http.Error(w, "Invalid host", http.StatusForbidden)
		return
	}
	a.setSecurityHeaders(w)

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, desktopPath, http.StatusSeeOther)
		case desktopPath:
			if _, _, qErr := ValidateDesktopPageQuery(r.URL); qErr != nil {
				writeError(w, http.StatusBadRequest, qErr.Error())
				return
			}
			var buf bytes.Buffer
			if err := a.page.Execute(&buf, map[string]string{"CSRF": a.csrf}); err != nil {
				writeError(w, http.StatusInternalServerError, "render error")
				return
			}
			serveAsset(w, r, "text/html; charset=utf-8", buf.Bytes())
		case "/desktop.css":
			serveAsset(w, r, "text/css; charset=utf-8", desktopCSS)
		case "/desktop.js":
			serveAsset(w, r, "text/javascript; charset=utf-8", desktopJS)
		case "/healthz":
			serveAsset(w, r, "text/plain; charset=utf-8", []byte("desktop companion ready\n"))
		case "/api/instance":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			a.handleInstanceStatus(w, r)
		case "/api/state":
			a.handleState(w, r)
		case "/api/local-workspace":
			a.handleLocalWorkspace(w, r)
		case "/api/ade/bootstrap":
			a.handleADEBootstrap(w, r)
		case "/api/git/status":
			a.handleGitStatus(w, r)
		case "/api/git/diff":
			a.handleGitDiff(w, r)
		case "/api/artifacts/content":
			a.handleArtifactContent(w, r)
		default:
			http.NotFound(w, r)
		}
		return
	}

	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}

	if r.URL.Path == "/api/instance/shutdown" {
		a.handleInstanceShutdown(w, r)
		return
	}

	origin := r.Header.Get("Origin")
	if origin != "" && origin != "http://"+a.host {
		writeError(w, http.StatusForbidden, "invalid origin")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(a.csrf)) != 1 {
		writeError(w, http.StatusForbidden, "invalid csrf token")
		return
	}

	switch r.URL.Path {
	case "/api/profile":
		a.handleSaveProfile(w, r)
	case "/api/profile/select":
		a.handleSelectProfile(w, r)
	case "/api/profile/delete":
		a.handleDeleteProfile(w, r)
	case "/api/deliveries/poll":
		a.handlePollDeliveries(w, r)
	case "/api/deliveries/ack":
		a.handleAckDeliveries(w, r)
	case "/api/open-workbench":
		a.handleOpenWorkbench(w, r)
	case "/api/triage":
		a.handleTriage(w, r)
	case "/api/executions/cancel":
		a.handleCancelExecution(w, r)
	case "/api/ccctl":
		a.handleCcctl(w, r)
	case "/api/stream/select":
		a.handleStreamSelect(w, r)
	case "/api/messages/send":
		a.handleSendMessage(w, r)
	case "/api/chat/read":
		a.handleMarkChatRead(w, r)
	case "/api/tasks/create":
		a.handleCreateTask(w, r)
	default:
		http.NotFound(w, r)
	}
}

func serveAsset(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (a *desktopApp) handleState(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	var profileCopy *Profile
	if a.activeProfile != nil {
		cp := *a.activeProfile
		profileCopy = &cp
	}
	status := a.streamStatus
	cursor := a.streamCursor
	watchedProject := a.watchedProjectID
	recentEvents := make([]json.RawMessage, len(a.recentStreamEvents))
	copy(recentEvents, a.recentStreamEvents)
	deliveries := make([]cc.Delivery, len(a.deliveries))
	copy(deliveries, a.deliveries)
	a.mu.Unlock()

	var localEntries []LocalEntry
	if profileCopy != nil && profileCopy.LocalWorkspaceRoot != "" {
		if entries, err := ListLocalWorkspaceEntries(profileCopy.LocalWorkspaceRoot, ""); err == nil {
			localEntries = entries
		}
	}
	allProfiles, _ := a.profiles.Load()
	if allProfiles == nil {
		allProfiles = []Profile{}
	}
	if len(allProfiles) == 0 && profileCopy != nil {
		allProfiles = []Profile{*profileCopy}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"vault_backend":      a.vault.Backend(),
		"stream_status":      status,
		"stream_cursor":      cursor,
		"watched_project_id": watchedProject,
		"recent_events":      recentEvents,
		"active_profile":     profileCopy,
		"profiles":           allProfiles,
		"deliveries":         deliveries,
		"local_entries":      localEntries,
	})
}

func matchesADEProject(ide cc.IDEWorkspaceView, projectID, taskID string) bool {
	if ide.ProtocolVersion != cc.ProtocolVersion || ide.SideEffects || ide.Project.ID != projectID ||
		ide.WorkspaceID == "" || ide.Project.WorkspaceID != ide.WorkspaceID || ide.TaskID != taskID || ide.Graph.Tasks == nil {
		return false
	}
	for _, task := range ide.Graph.Tasks {
		if task.ProjectID != projectID || !validIDPattern.MatchString(task.ID) || task.Version < 1 {
			return false
		}
	}
	for _, ref := range ide.ScopedArtifacts {
		if taskID != "" && ref.TaskID != taskID {
			return false
		}
	}
	return true
}

func matchesADEArtifact(task cc.Task, artifacts []cc.ArtifactVersion) bool {
	if len(artifacts) == 0 {
		return artifacts != nil && task.ArtifactVersion == 0 && task.ArtifactHash == ""
	}
	latest := artifacts[len(artifacts)-1]
	// A requested revision clears the current hash but retains version history.
	return latest.Version == task.ArtifactVersion && latest.Version > 0 &&
		(task.ArtifactHash == "" || latest.Hash == task.ArtifactHash)
}

// The project and task cursors advance independently. Always load a page in
// each requested scope. A task's later rows must not move the project cursor
// past a gap (or vice versa).
type chatPage struct {
	messages []cc.Message
	read     *cc.MessageReadState
	through  int64
}

func (a *desktopApp) loadChatPage(ctx context.Context, p Profile, base, project, task string, scrubJSON func([]byte) json.RawMessage) chatPage {
	var page chatPage
	query := url.Values{}
	if task != "" {
		query.Set("task", task)
	}
	path := base + "/messages/read-state"
	if task != "" {
		path += "?" + query.Encode()
	}
	raw, status, err := a.callUpstream(ctx, p, http.MethodGet, path, nil, "")
	var rs cc.MessageReadState
	if err == nil && status >= 200 && status < 300 && json.Unmarshal(scrubJSON(raw), &rs) == nil &&
		rs.ProjectID == project && rs.TaskID == task && rs.Cursor >= 0 && rs.Version >= 0 && rs.LatestSequence >= rs.Cursor && rs.UnreadCount >= 0 {
		page.read = &rs
	}
	const limit = 200
	query.Set("limit", strconv.Itoa(limit))
	var after int64
	if page.read != nil {
		// Keep a little read history without crowding out the first unread row.
		// Sequence values are global and may be sparse within the room.
		history := int64(limit)
		if rs.UnreadCount > 0 {
			history = limit / 4
		}
		after = max(0, rs.Cursor-history)
		if after > 0 {
			query.Set("after", strconv.FormatInt(after, 10))
		}
	}
	raw, status, err = a.callUpstream(ctx, p, http.MethodGet, base+"/messages?"+query.Encode(), nil, "")
	if err != nil || status < 200 || status >= 300 {
		return page
	}
	var msgs []cc.Message
	if json.Unmarshal(scrubJSON(raw), &msgs) != nil || msgs == nil || len(msgs) > limit {
		return page
	}
	last := after
	for _, m := range msgs {
		if m.ProjectID != project || (task != "" && m.TaskID != task) || m.Sequence <= last {
			return page
		}
		last = m.Sequence
	}
	page.messages = msgs
	if len(msgs) > 0 {
		page.through = last
	}
	return page
}

func mergeChatPages(project, task chatPage) []cc.Message {
	if len(task.messages) == 0 {
		return project.messages
	}
	messages := append(task.messages, project.messages...)
	slices.SortStableFunc(messages, func(a, b cc.Message) int {
		return cmp.Compare(a.Sequence, b.Sequence)
	})
	// Prefer the later, task-scoped fetch when a redaction landed between reads.
	return slices.CompactFunc(messages, func(a, b cc.Message) bool { return a.Sequence == b.Sequence })
}

func (a *desktopApp) handleADEBootstrap(w http.ResponseWriter, r *http.Request) {
	p, err := a.currentProfile()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	secret, _ := a.resolveAuth(p)
	scrubJSON := func(raw []byte) json.RawMessage {
		if len(bytes.TrimSpace(raw)) == 0 {
			return nil
		}
		clean := RedactSensitivePatterns(string(raw), secret)
		if !json.Valid([]byte(clean)) {
			return nil
		}
		return json.RawMessage(clean)
	}

	projectsRaw, pStatus, err := a.callUpstream(r.Context(), p, http.MethodGet, "/v1/projects", nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	if pStatus < 200 || pStatus >= 300 {
		writeError(w, pStatus, fmt.Sprintf("failed to load projects (%d)", pStatus))
		return
	}
	projectsJSON := scrubJSON(projectsRaw)

	projectID := strings.TrimSpace(r.URL.Query().Get("project"))
	if projectID == "" {
		a.mu.Lock()
		projectID = a.watchedProjectID
		a.mu.Unlock()
	}
	if projectID == "" {
		projectID = p.DefaultProjectID
	}
	if projectID == "" {
		var list []struct {
			ID          string `json:"id"`
			WorkspaceID string `json:"workspace_id"`
		}
		if json.Unmarshal(projectsRaw, &list) == nil {
			for _, item := range list {
				if item.WorkspaceID == "" || item.WorkspaceID == p.WorkspaceID {
					projectID = item.ID
					break
				}
			}
			if projectID == "" && len(list) > 0 {
				projectID = list[0].ID
			}
		}
	}
	if projectID != "" && !validIDPattern.MatchString(projectID) {
		writeError(w, http.StatusBadRequest, "invalid project id")
		return
	}

	taskID := strings.TrimSpace(r.URL.Query().Get("task"))
	if taskID != "" && (projectID == "" || !validIDPattern.MatchString(taskID)) {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}

	var budgetJSON, ideJSON, attentionJSON, factsJSON, deliverablesJSON json.RawMessage
	var workspaceAgentsJSON json.RawMessage
	var projectPage, taskPage chatPage
	if raw, st, bErr := a.callUpstream(r.Context(), p, http.MethodGet, "/v1/workspaces/"+url.PathEscape(p.WorkspaceID)+"/budget", nil, ""); bErr == nil && st >= 200 && st < 300 {
		budgetJSON = scrubJSON(raw)
	}
	if raw, st, agErr := a.callUpstream(r.Context(), p, http.MethodGet, "/v1/workspaces/"+url.PathEscape(p.WorkspaceID)+"/agents", nil, ""); agErr == nil && st >= 200 && st < 300 {
		data := bytes.TrimSpace(scrubJSON(raw))
		var agents []cc.AgentIdentity
		if len(data) > 0 && data[0] == '[' && json.Unmarshal(data, &agents) == nil {
			valid := true
			for _, ag := range agents {
				if ag.ID == "" || (ag.WorkspaceID != "" && ag.WorkspaceID != p.WorkspaceID) {
					valid = false
					break
				}
			}
			if valid {
				workspaceAgentsJSON = data
			}
		}
	}

	if projectID != "" {
		// Never publish a task ID alongside an unscoped or partially loaded IDE.
		// Decode the same redacted response that the renderer will receive.
		load := func(path string, dst any) (json.RawMessage, bool) {
			raw, status, err := a.callUpstream(r.Context(), p, http.MethodGet, path, nil, "")
			if err != nil || status < 200 || status >= 300 {
				writeError(w, http.StatusBadGateway, "cannot load the selected task context")
				return nil, false
			}
			data := bytes.TrimSpace(scrubJSON(raw))
			if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, dst) != nil {
				writeError(w, http.StatusBadGateway, "invalid task context response")
				return nil, false
			}
			return data, true
		}
		base := "/v1/projects/" + url.PathEscape(projectID)
		var selected cc.Task
		for {
			path := base + "/ide-workspace"
			if taskID != "" {
				path += "?task=" + url.QueryEscape(taskID)
			}
			var ide cc.IDEWorkspaceView
			var ok bool
			ideJSON, ok = load(path, &ide)
			if !ok {
				return
			}
			if !matchesADEProject(ide, projectID, taskID) {
				writeError(w, http.StatusBadGateway, "inconsistent IDE workspace")
				return
			}
			if taskID == "" && len(ide.Graph.Tasks) > 0 {
				taskID = ide.Graph.Tasks[0].ID
				continue // Resolve the default task once, then fetch its scoped IDE.
			}
			for _, task := range ide.Graph.Tasks {
				if task.ID == taskID {
					selected = task
					break
				}
			}
			break
		}
		if taskID != "" {
			if selected.ID != taskID {
				writeError(w, http.StatusBadGateway, "selected task missing from IDE workspace")
				return
			}
			baseTask := base + "/tasks/" + url.PathEscape(taskID)
			var facts cc.TaskFactModel
			var ok bool
			factsJSON, ok = load(baseTask+"/facts", &facts)
			if !ok {
				return
			}
			if facts.SideEffects || facts.ProjectID != projectID || facts.TaskID != taskID || facts.TaskVersion != selected.Version {
				writeError(w, http.StatusConflict, "task facts changed or belong to another task")
				return
			}
			var deliverables cc.Deliverables
			deliverablesJSON, ok = load(baseTask+"/deliverables", &deliverables)
			if !ok {
				return
			}
			if !matchesADEArtifact(selected, deliverables.Artifacts) {
				writeError(w, http.StatusConflict, "task deliverables changed or belong to another task")
				return
			}
		}
		if raw, st, aErr := a.callUpstream(r.Context(), p, http.MethodGet, base+"/attention?limit=25", nil, ""); aErr == nil && st >= 200 && st < 300 {
			attentionJSON = scrubJSON(raw)
		}
		projectPage = a.loadChatPage(r.Context(), p, base, projectID, "", scrubJSON)
		if taskID != "" {
			taskPage = a.loadChatPage(r.Context(), p, base, projectID, taskID, scrubJSON)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":               true,
		"project_id":               projectID,
		"task_id":                  taskID,
		"projects":                 projectsJSON,
		"budget":                   budgetJSON,
		"ide_workspace":            ideJSON,
		"attention":                attentionJSON,
		"task_facts":               factsJSON,
		"deliverables":             deliverablesJSON,
		"project_messages":         mergeChatPages(projectPage, taskPage),
		"project_messages_through": projectPage.through,
		"task_messages_through":    taskPage.through,
		"workspace_agents":         workspaceAgentsJSON,
		"project_read_state":       projectPage.read,
		"task_read_state":          taskPage.read,
		"chat_policy": map[string]string{
			"context_isolation": "isolated_discussion_only",
			"agent_scope":       "project_registered_agents",
		},
	})
}

func (a *desktopApp) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	p, err := a.currentProfile()
	if err != nil {
		writeJSON(w, http.StatusOK, LocalGitSnapshot{
			Configured:          false,
			Worktrees:           []GitWorktreeItem{},
			Changes:             []GitFileChange{},
			DiagnosticAuthority: "diagnostic_only_non_authoritative",
		})
		return
	}
	secret, _ := a.resolveAuth(p)
	snap, err := InspectLocalGitWorkspace(r.Context(), p.LocalWorkspaceRoot, r.URL.Query().Get("worktree"), secret)
	if err != nil {
		writeError(w, http.StatusBadRequest, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (a *desktopApp) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	staged := r.URL.Query().Get("staged") == "1" || strings.EqualFold(r.URL.Query().Get("staged"), "true")
	secret, _ := a.resolveAuth(p)
	diff, err := ReadLocalGitDiff(r.Context(), p.LocalWorkspaceRoot, r.URL.Query().Get("worktree"), r.URL.Query().Get("file"), staged, secret)
	if err != nil {
		writeError(w, http.StatusBadRequest, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

func (a *desktopApp) handleStreamSelect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProjectID string `json:"project_id"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) {
		writeError(w, http.StatusBadRequest, "invalid project_id")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.startStreamWatcherForProject(p, in.ProjectID)
	writeJSON(w, http.StatusOK, map[string]any{"watched_project_id": in.ProjectID, "stream_status": "connecting"})
}

func (a *desktopApp) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProjectID      string          `json:"project_id"`
		TaskID         string          `json:"task_id"`
		MessageType    string          `json:"message_type"`
		CausationID    string          `json:"causation_id"`
		Text           string          `json:"text"`
		Payload        json.RawMessage `json:"payload"`
		IdempotencyKey string          `json:"idempotency_key"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) || strings.TrimSpace(in.IdempotencyKey) == "" {
		writeError(w, http.StatusBadRequest, "project_id and idempotency_key are required")
		return
	}
	if in.TaskID != "" && !validIDPattern.MatchString(in.TaskID) {
		writeError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	if in.CausationID != "" && !validIDPattern.MatchString(in.CausationID) {
		writeError(w, http.StatusBadRequest, "invalid causation_id")
		return
	}
	msgType := strings.TrimSpace(in.MessageType)
	if msgType == "" {
		msgType = string(cc.MessageSend)
	}
	if !allowedMessageTypes[msgType] {
		writeError(w, http.StatusBadRequest, "unsupported message_type")
		return
	}
	trimmedPayload := bytes.TrimSpace(in.Payload)
	hasPayload := len(trimmedPayload) > 0 && !bytes.Equal(trimmedPayload, []byte("null"))
	if msgType == string(cc.MessageSend) {
		if hasPayload || strings.TrimSpace(in.Text) == "" {
			writeError(w, http.StatusBadRequest, "message.send requires text and no payload")
			return
		}
	} else {
		if strings.TrimSpace(in.Text) != "" || !hasPayload || trimmedPayload[0] != '{' {
			writeError(w, http.StatusBadRequest, "structured message requires a JSON object payload and empty text")
			return
		}
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	payload := cc.NewMessage{
		Type:        cc.MessageType(msgType),
		TaskID:      in.TaskID,
		CausationID: in.CausationID,
		Text:        in.Text,
	}
	if hasPayload {
		payload.Payload = json.RawMessage(trimmedPayload)
	}
	raw, status, err := a.callUpstream(r.Context(), p, http.MethodPost, "/v1/projects/"+url.PathEscape(in.ProjectID)+"/messages", payload, in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleMarkChatRead(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProjectID      string `json:"project_id"`
		TaskID         string `json:"task_id"`
		Cursor         *int64 `json:"cursor"`
		Version        *int64 `json:"version"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) || strings.TrimSpace(in.IdempotencyKey) == "" {
		writeError(w, http.StatusBadRequest, "project_id and idempotency_key are required")
		return
	}
	if in.TaskID != "" && !validIDPattern.MatchString(in.TaskID) {
		writeError(w, http.StatusBadRequest, "invalid task_id")
		return
	}
	if in.Cursor == nil || in.Version == nil || *in.Cursor <= 0 || *in.Version < 0 {
		writeError(w, http.StatusBadRequest, "cursor (>0) and version (>=0) are required")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body := cc.MarkMessagesRead{
		TaskID:  in.TaskID,
		Cursor:  *in.Cursor,
		Version: *in.Version,
	}
	raw, status, err := a.callUpstream(r.Context(), p, http.MethodPost, "/v1/projects/"+url.PathEscape(in.ProjectID)+"/messages/read-state", body, in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProjectID      string          `json:"project_id"`
		IdempotencyKey string          `json:"idempotency_key"`
		Task           json.RawMessage `json:"task"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) || strings.TrimSpace(in.IdempotencyKey) == "" || len(bytes.TrimSpace(in.Task)) == 0 {
		writeError(w, http.StatusBadRequest, "project_id, idempotency_key, and task are required")
		return
	}
	var task struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(in.Task, &task) != nil || !cc.ValidTaskID(task.ID) {
		writeError(w, http.StatusBadRequest, "task.id must contain 1-100 letters (A-Z, a-z), digits, dots, underscores or hyphens and cannot be . or ..")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, status, err := a.callUpstreamRaw(r.Context(), p, http.MethodPost, "/v1/projects/"+url.PathEscape(in.ProjectID)+"/tasks", in.Task, in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleLocalWorkspace(w http.ResponseWriter, r *http.Request) {
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.LocalWorkspaceRoot == "" {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []LocalEntry{}})
		return
	}
	entries, err := ListLocalWorkspaceEntries(p.LocalWorkspaceRoot, r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": p.LocalWorkspaceRoot, "entries": entries})
}

func (a *desktopApp) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Profile json.RawMessage `json:"profile"`
		Secret  string          `json:"secret"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := DecodeStrictProfile(in.Profile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A failed registration must not swap the active profile or overwrite a
	// credential reference that the previous workspace is still using.
	a.profileSaveMu.Lock()
	defer a.profileSaveMu.Unlock()

	existing, err := a.profiles.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load profiles")
		return
	}
	var prevProfile *Profile
	for i := range existing {
		if existing[i].ID == p.ID {
			cp := existing[i]
			prevProfile = &cp
		} else if existing[i].CredentialRef == p.CredentialRef &&
			(existing[i].BaseURL != p.BaseURL || existing[i].AuthMode != p.AuthMode) {
			writeError(w, http.StatusBadRequest, "credentialRef is already bound to a different server origin or authMode")
			return
		}
	}

	secret := strings.TrimSpace(in.Secret)
	if secret == "" {
		if prevProfile == nil ||
			prevProfile.BaseURL != p.BaseURL ||
			prevProfile.AuthMode != p.AuthMode ||
			prevProfile.CredentialRef != p.CredentialRef {
			writeError(w, http.StatusBadRequest, "secret is required when adding a profile or changing baseUrl/authMode/credentialRef")
			return
		}
		secret, err = a.resolveAuth(p)
		if err != nil {
			writeError(w, http.StatusBadRequest, "profile credential unavailable")
			return
		}
	}
	regBody, err := json.Marshal(cc.RegisterDevice{ID: p.DeviceID, Label: p.DeviceLabel, Platform: cc.PlatformDesktop})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid device registration")
		return
	}
	respBytes, status, err := a.sendUpstream(r.Context(), p, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(p.WorkspaceID)+"/devices", regBody, "desk-reg-"+randomHex(12), secret)
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSecrets(err.Error(), secret))
		return
	}
	if status < 200 || status >= 300 {
		writeError(w, status, fmt.Sprintf("device registration rejected (%d)", status))
		return
	}
	if strings.TrimSpace(in.Secret) != "" {
		if err := a.vault.Set(p.CredentialRef, secret); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	updatedList, err := a.profiles.Upsert(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.profiles.SaveActiveID(p.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if prevProfile != nil && prevProfile.CredentialRef != p.CredentialRef {
		stillUsed := false
		for _, item := range updatedList {
			if item.CredentialRef == prevProfile.CredentialRef {
				stillUsed = true
				break
			}
		}
		if !stillUsed {
			_ = a.vault.Delete(prevProfile.CredentialRef)
		}
	}

	a.mu.Lock()
	cp := p
	a.activeProfile = &cp
	a.streamCursor = 0
	a.deliveries = nil
	a.seenDeliveries = map[string]bool{}
	a.deliveryRevision++
	a.mu.Unlock()

	// An empty default project also clears the previous profile's watcher.
	a.startStreamWatcher(p)

	var dev cc.Device
	_ = json.Unmarshal(respBytes, &dev)
	writeJSON(w, http.StatusOK, map[string]any{"profile": p, "profiles": updatedList, "device": dev})
}

func (a *desktopApp) handleSelectProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	targetID := strings.TrimSpace(in.ID)
	if !validIDPattern.MatchString(targetID) {
		writeError(w, http.StatusBadRequest, "invalid profile id")
		return
	}
	a.profileSaveMu.Lock()
	defer a.profileSaveMu.Unlock()

	loaded, err := a.profiles.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load profiles")
		return
	}
	var target *Profile
	for i := range loaded {
		if loaded[i].ID == targetID {
			cp := loaded[i]
			target = &cp
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	secret, err := a.resolveAuth(*target)
	if err != nil {
		writeError(w, http.StatusBadRequest, "profile credential unavailable")
		return
	}
	regBody, err := json.Marshal(cc.RegisterDevice{ID: target.DeviceID, Label: target.DeviceLabel, Platform: cc.PlatformDesktop})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid device registration")
		return
	}
	respBytes, status, err := a.sendUpstream(r.Context(), *target, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(target.WorkspaceID)+"/devices", regBody, "desk-reg-"+randomHex(12), secret)
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSecrets(err.Error(), secret))
		return
	}
	if status < 200 || status >= 300 {
		writeError(w, status, fmt.Sprintf("device registration rejected (%d)", status))
		return
	}
	if err := a.profiles.SaveActiveID(target.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	a.mu.Lock()
	cp := *target
	a.activeProfile = &cp
	a.streamCursor = 0
	a.deliveries = nil
	a.seenDeliveries = map[string]bool{}
	a.deliveryRevision++
	a.mu.Unlock()

	a.startStreamWatcher(*target)

	var dev cc.Device
	_ = json.Unmarshal(respBytes, &dev)
	writeJSON(w, http.StatusOK, map[string]any{"profile": *target, "profiles": loaded, "device": dev})
}

func (a *desktopApp) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID             string `json:"id"`
		RevokeDevice   bool   `json:"revoke_device"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	targetID := strings.TrimSpace(in.ID)
	if !validIDPattern.MatchString(targetID) {
		writeError(w, http.StatusBadRequest, "invalid profile id")
		return
	}
	if in.RevokeDevice && strings.TrimSpace(in.IdempotencyKey) == "" {
		writeError(w, http.StatusBadRequest, "idempotency_key is required when revoke_device is true")
		return
	}

	a.profileSaveMu.Lock()
	defer a.profileSaveMu.Unlock()

	loaded, err := a.profiles.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load profiles")
		return
	}
	var target *Profile
	for i := range loaded {
		if loaded[i].ID == targetID {
			cp := loaded[i]
			target = &cp
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}

	deviceRevoked := false
	if in.RevokeDevice {
		secret, err := a.resolveAuth(*target)
		if err != nil {
			writeError(w, http.StatusBadRequest, "profile credential unavailable for device revocation")
			return
		}
		path := fmt.Sprintf("/v1/workspaces/%s/devices/%s/revoke",
			url.PathEscape(target.WorkspaceID), url.PathEscape(target.DeviceID))
		_, status, err := a.sendUpstream(r.Context(), *target, http.MethodPost, path, []byte("{}"), in.IdempotencyKey, secret)
		if err != nil {
			writeError(w, http.StatusBadGateway, RedactSecrets(err.Error(), secret))
			return
		}
		if status < 200 || status >= 300 {
			writeError(w, status, fmt.Sprintf("device revocation rejected (%d)", status))
			return
		}
		deviceRevoked = true
	}

	removed, remaining, deleted, err := a.profiles.Delete(targetID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "profile not found")
		return
	}
	if remaining == nil {
		remaining = []Profile{}
	}

	refStillUsed := false
	for _, item := range remaining {
		if item.CredentialRef == removed.CredentialRef {
			refStillUsed = true
			break
		}
	}
	vaultDeleted := false
	if !refStillUsed {
		if err := a.vault.Delete(removed.CredentialRef); err == nil {
			vaultDeleted = true
		}
	}

	a.mu.Lock()
	wasActive := a.activeProfile != nil && a.activeProfile.ID == removed.ID
	var nextActive *Profile
	if wasActive {
		if len(remaining) > 0 {
			cp := remaining[0]
			a.activeProfile = &cp
			nextActive = &cp
		} else {
			a.activeProfile = nil
		}
		a.streamCursor = 0
		a.deliveries = nil
		a.seenDeliveries = map[string]bool{}
		a.deliveryRevision++
	} else if a.activeProfile != nil {
		cp := *a.activeProfile
		nextActive = &cp
	}
	a.mu.Unlock()

	if wasActive {
		if nextActive != nil {
			_ = a.profiles.SaveActiveID(nextActive.ID)
			a.startStreamWatcher(*nextActive)
		} else {
			_ = a.profiles.SaveActiveID("")
			a.startStreamWatcher(Profile{})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted_id":     removed.ID,
		"device_revoked": deviceRevoked,
		"vault_deleted":  vaultDeleted,
		"active_profile": nextActive,
		"profiles":       remaining,
	})
}

func (a *desktopApp) handlePollDeliveries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Limit int `json:"limit"`
	}
	_ = decodeStrictJSON(w, r, &in)
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 20
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	deliveries, status, err := a.pollDeliveriesFor(r.Context(), p, in.Limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if status < 200 || status >= 300 {
		writeError(w, status, fmt.Sprintf("delivery poll failed (%d)", status))
		return
	}
	writeJSON(w, http.StatusOK, deliveries)
}

func (a *desktopApp) pollDeliveriesFor(ctx context.Context, p Profile, limit int) (cc.DeviceDeliveries, int, error) {
	// A watcher can select a different project within the active profile.
	// Deliveries are scoped to the workspace and device, not that project.
	a.mu.Lock()
	active, revision := a.activeProfile, a.deliveryRevision
	a.mu.Unlock()
	if active == nil {
		return cc.DeviceDeliveries{}, http.StatusConflict, nil
	}
	p.DefaultProjectID = active.DefaultProjectID
	if *active != p {
		return cc.DeviceDeliveries{}, http.StatusConflict, nil
	}
	path := fmt.Sprintf("/v1/workspaces/%s/devices/%s/deliveries?limit=%d",
		url.PathEscape(p.WorkspaceID), url.PathEscape(p.DeviceID), limit)
	raw, status, err := a.callUpstream(ctx, p, http.MethodGet, path, nil, "")
	if err != nil || status < 200 || status >= 300 {
		return cc.DeviceDeliveries{}, status, err
	}
	var out cc.DeviceDeliveries
	if err := json.Unmarshal(raw, &out); err != nil {
		return cc.DeviceDeliveries{}, http.StatusBadGateway, err
	}
	if out.DeviceID != p.DeviceID || out.WorkspaceID != p.WorkspaceID || out.SideEffects {
		return cc.DeviceDeliveries{}, http.StatusBadGateway, errors.New("delivery scope mismatch")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// A page requested before an ACK or profile switch is no longer current.
	if revision != a.deliveryRevision || active != a.activeProfile {
		return cc.DeviceDeliveries{}, http.StatusConflict, nil
	}
	for _, item := range out.Items {
		if a.seenDeliveries[item.ID] {
			continue
		}
		a.seenDeliveries[item.ID] = true
		a.deliveries = append(a.deliveries, item)
		if len(a.deliveries) > maxNotifiedDeliveries {
			delete(a.seenDeliveries, a.deliveries[0].ID)
			a.deliveries = a.deliveries[1:]
		}
	}
	return out, status, nil
}

func (a *desktopApp) handleAckDeliveries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs            []string `json:"ids"`
		IdempotencyKey string   `json:"idempotency_key"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(in.IDs) == 0 || strings.TrimSpace(in.IdempotencyKey) == "" {
		writeError(w, http.StatusBadRequest, "ids and idempotency_key are required")
		return
	}
	a.mu.Lock()
	active := a.activeProfile
	a.mu.Unlock()
	if active == nil {
		writeError(w, http.StatusBadRequest, "no active profile configured")
		return
	}
	p := *active
	path := fmt.Sprintf("/v1/workspaces/%s/devices/%s/deliveries/ack",
		url.PathEscape(p.WorkspaceID), url.PathEscape(p.DeviceID))
	raw, status, err := a.callUpstream(r.Context(), p, http.MethodPost, path, cc.AcknowledgeDeliveries{IDs: in.IDs}, in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 200 && status < 300 {
		var ack struct {
			DeviceID string `json:"device_id"`
			Count    *int64 `json:"acknowledged"`
		}
		if json.Unmarshal(raw, &ack) != nil || ack.DeviceID != p.DeviceID || ack.Count == nil || *ack.Count < 0 || *ack.Count > int64(len(in.IDs)) {
			writeError(w, http.StatusBadGateway, "invalid device acknowledgement")
			return
		}
		// The count includes only new inserts. A successful retry with zero
		// inserts still acknowledges every requested ID on this device.
		ids := make(map[string]bool, len(in.IDs))
		for _, id := range in.IDs {
			ids[id] = true
		}
		a.mu.Lock()
		if active == a.activeProfile {
			a.deliveryRevision++
			for id := range ids {
				delete(a.seenDeliveries, id)
			}
			a.deliveries = slices.DeleteFunc(a.deliveries, func(d cc.Delivery) bool { return ids[d.ID] })
		}
		a.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleOpenWorkbench(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target string `json:"target"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target := in.Target
	if strings.TrimSpace(target) == "" {
		target = "/command-center"
	}
	safeURL, err := ValidateWorkbenchNavigation(p.BaseURL, target)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	launched := false
	if !a.noLaunch {
		if err := launchAppWindow(safeURL, a.configDir); err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		launched = true
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": safeURL, "launched": launched})
}

func (a *desktopApp) handleTriage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action         string          `json:"action"`
		ProjectID      string          `json:"project_id"`
		TaskID         string          `json:"task_id"`
		IdempotencyKey string          `json:"idempotency_key"`
		Body           json.RawMessage `json:"body"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	suffix, ok := allowedTriageActions[in.Action]
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported triage action")
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) || !cc.ValidTaskID(in.TaskID) || strings.TrimSpace(in.IdempotencyKey) == "" || len(bytes.TrimSpace(in.Body)) == 0 {
		writeError(w, http.StatusBadRequest, "project_id, task_id, idempotency_key, and body are required")
		return
	}
	if in.Action == "harness-handoff" {
		var hi cc.HarnessHandoffInput
		dec := json.NewDecoder(bytes.NewReader(in.Body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&hi); err != nil {
			writeError(w, http.StatusBadRequest, "invalid harness-handoff payload")
			return
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			writeError(w, http.StatusBadRequest, "unexpected trailing JSON in harness-handoff payload")
			return
		}
		if hi.Version < 1 || !validIDPattern.MatchString(hi.TargetActor) || !validIDPattern.MatchString(hi.TargetAdapterID) || strings.TrimSpace(hi.Reason) == "" {
			writeError(w, http.StatusBadRequest, "version, target_actor, target_adapter_id, and reason are required")
			return
		}
		if strings.TrimSpace(hi.ContextText) != "" || len(hi.FileSnapshot) > 0 || hi.AgentClaimInObjective {
			writeError(w, http.StatusBadRequest, "harness-handoff rejects context_text, file_snapshot, and agent_claim_in_objective")
			return
		}
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	secret, _ := a.resolveAuth(p)
	path := fmt.Sprintf("/v1/projects/%s/tasks/%s/%s",
		url.PathEscape(in.ProjectID), url.PathEscape(in.TaskID), suffix)
	raw, status, err := a.callUpstreamRaw(r.Context(), p, http.MethodPost, path, in.Body, in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	clean := RedactSensitivePatterns(string(raw), secret)
	if json.Valid([]byte(clean)) {
		raw = []byte(clean)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleCancelExecution(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProjectID      string `json:"project_id"`
		TaskID         string `json:"task_id"`
		ExecutionID    string `json:"execution_id"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validIDPattern.MatchString(in.ProjectID) || !cc.ValidTaskID(in.TaskID) || !validIDPattern.MatchString(in.ExecutionID) || strings.TrimSpace(in.IdempotencyKey) == "" {
		writeError(w, http.StatusBadRequest, "project_id, task_id, execution_id, and idempotency_key are required")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	secret, _ := a.resolveAuth(p)
	path := fmt.Sprintf("/v1/projects/%s/tasks/%s/executions/%s/cancel",
		url.PathEscape(in.ProjectID), url.PathEscape(in.TaskID), url.PathEscape(in.ExecutionID))
	raw, status, err := a.callUpstreamRaw(r.Context(), p, http.MethodPost, path, []byte("{}"), in.IdempotencyKey)
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	if status == http.StatusNotFound && p.AuthMode == "session" {
		writeError(w, http.StatusNotFound, "session 模式未开放执行控制路由（HostRoutes 排除 /executions），请改用 bearer 令牌或运行 ccctl execution-cancel")
		return
	}
	clean := RedactSensitivePatterns(string(raw), secret)
	if json.Valid([]byte(clean)) {
		raw = []byte(clean)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *desktopApp) handleArtifactContent(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q["project"]) != 1 || len(q["task"]) != 1 || len(q["version"]) != 1 {
		writeError(w, http.StatusBadRequest, "project, task, and version query parameters are required")
		return
	}
	project := strings.TrimSpace(q.Get("project"))
	task := strings.TrimSpace(q.Get("task"))
	version, err := strconv.ParseInt(strings.TrimSpace(q.Get("version")), 10, 64)
	if !validIDPattern.MatchString(project) || !cc.ValidTaskID(task) || err != nil || version < 1 || version > cc.MaxArtifactVersions {
		writeError(w, http.StatusBadRequest, "invalid project, task, or artifact version")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	secret, _ := a.resolveAuth(p)
	path := fmt.Sprintf("/v1/projects/%s/tasks/%s/artifacts/%d/content",
		url.PathEscape(project), url.PathEscape(task), version)
	raw, status, err := a.callUpstream(r.Context(), p, http.MethodGet, path, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, RedactSensitivePatterns(err.Error(), secret))
		return
	}
	if status < 200 || status >= 300 {
		clean := RedactSensitivePatterns(string(raw), secret)
		if json.Valid([]byte(clean)) {
			raw = []byte(clean)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	var ac cc.ArtifactContent
	if err := json.Unmarshal(raw, &ac); err != nil {
		writeError(w, http.StatusBadGateway, "invalid artifact content response")
		return
	}
	if !ac.Verified || ac.Version != version || ac.Size < 0 || ac.Size > cc.MaxArtifactContentBytes ||
		int64(len(ac.Content)) != ac.Size || ac.ContentType != "application/octet-stream" {
		writeError(w, http.StatusBadGateway, "artifact content verification metadata mismatch")
		return
	}
	sum := sha256.Sum256(ac.Content)
	if hex.EncodeToString(sum[:]) != ac.Hash {
		writeError(w, http.StatusBadGateway, "artifact content SHA-256 verification failed")
		return
	}
	isBinary := bytes.IndexByte(ac.Content, 0) >= 0 || !utf8.Valid(ac.Content)
	cleanText := ""
	if !isBinary {
		cleanText = RedactSensitivePatterns(string(ac.Content), secret)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id":   project,
		"task_id":      task,
		"version":      ac.Version,
		"hash":         ac.Hash,
		"size":         ac.Size,
		"content_type": ac.ContentType,
		"created_at":   ac.CreatedAt,
		"verified":     true,
		"binary":       isBinary,
		"truncated":    false,
		"text":         cleanText,
	})
}

func (a *desktopApp) handleCcctl(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Command   string `json:"command"`
		ProjectID string `json:"project_id"`
		TaskID    string `json:"task_id"`
	}
	if err := decodeStrictJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	mode, ok := allowedCcctlCommands[in.Command]
	if !ok {
		writeError(w, http.StatusBadRequest, "disallowed ccctl command")
		return
	}
	p, err := a.currentProfile()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID == "" {
		projectID = p.DefaultProjectID
	}
	args := []string{"--url", p.BaseURL, in.Command}
	switch mode {
	case "none":
	case "project":
		if !validIDPattern.MatchString(projectID) {
			writeError(w, http.StatusBadRequest, "project_id is required")
			return
		}
		args = append(args, "--project", projectID)
	case "project-opt-task":
		if !validIDPattern.MatchString(projectID) {
			writeError(w, http.StatusBadRequest, "project_id is required")
			return
		}
		args = append(args, "--project", projectID)
		if strings.TrimSpace(in.TaskID) != "" {
			if !validIDPattern.MatchString(in.TaskID) {
				writeError(w, http.StatusBadRequest, "invalid task_id")
				return
			}
			args = append(args, "--task", in.TaskID)
		}
	case "project-task":
		if !validIDPattern.MatchString(projectID) || !validIDPattern.MatchString(in.TaskID) {
			writeError(w, http.StatusBadRequest, "project_id and task_id are required")
			return
		}
		args = append(args, "--project", projectID, "--task", in.TaskID)
	}

	secret, err := a.resolveAuth(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing credential in OS vault")
		return
	}
	var stdout, stderr bytes.Buffer
	getenv := func(name string) string {
		switch name {
		case "CC_BASE_URL":
			return p.BaseURL
		case "CC_TOKEN":
			return secret
		default:
			return ""
		}
	}
	exitCode := cc.RunCLI(r.Context(), args, getenv, &stdout, &stderr, a.httpClient)
	writeJSON(w, http.StatusOK, map[string]any{
		"exit_code": exitCode,
		"stdout":    RedactSecrets(stdout.String(), secret),
		"stderr":    RedactSecrets(stderr.String(), secret),
	})
}

func (a *desktopApp) callUpstream(ctx context.Context, p Profile, method, path string, body any, idemKey string) ([]byte, int, error) {
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
	}
	return a.callUpstreamRaw(ctx, p, method, path, rawBody, idemKey)
}

func (a *desktopApp) callUpstreamRaw(ctx context.Context, p Profile, method, path string, rawBody []byte, idemKey string) ([]byte, int, error) {
	secret, err := a.resolveAuth(p)
	if err != nil {
		return nil, 0, err
	}
	return a.sendUpstream(ctx, p, method, path, rawBody, idemKey, secret)
}

func (a *desktopApp) sendUpstream(ctx context.Context, p Profile, method, path string, rawBody []byte, idemKey, secret string) ([]byte, int, error) {
	var reader io.Reader
	if len(rawBody) > 0 {
		reader = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.BaseURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if p.AuthMode == "bearer" {
		req.Header.Set("Authorization", "Bearer "+secret)
	} else {
		req.Header.Set("Cookie", secret)
		if method == http.MethodPost && p.Origin != "" {
			req.Header.Set("Origin", p.Origin)
		}
	}
	if p.OrganizationID != "" {
		req.Header.Set("X-Command-Center-Organization", p.OrganizationID)
	}
	if len(rawBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, 0, errors.New(RedactSecrets(err.Error(), secret))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxUpstreamBytes {
		return nil, resp.StatusCode, errors.New("upstream response exceeds 4 MiB limit")
	}
	return data, resp.StatusCode, nil
}

func (a *desktopApp) setStreamStatus(status string) {
	a.mu.Lock()
	a.streamStatus = status
	a.mu.Unlock()
}

func (a *desktopApp) startStreamWatcher(p Profile) {
	a.startStreamWatcherForProject(p, p.DefaultProjectID)
}

func (a *desktopApp) startStreamWatcherForProject(p Profile, projectID string) {
	a.mu.Lock()
	if a.streamCancel != nil {
		a.streamCancel()
		a.streamCancel = nil
	}
	a.watchedProjectID = projectID
	a.streamCursor = 0
	a.recentStreamEvents = nil
	if strings.TrimSpace(projectID) == "" {
		a.streamStatus = "idle"
		a.mu.Unlock()
		return
	}
	p.DefaultProjectID = projectID
	ctx, cancel := context.WithCancel(context.Background())
	a.streamCancel = cancel
	a.streamStatus = "connecting"
	a.mu.Unlock()

	a.streamWG.Add(1)
	go func() {
		defer a.streamWG.Done()
		a.runStreamLoop(ctx, p)
	}()
}

func buildStreamWSURL(p Profile, after int64) (string, error) {
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/projects/" + url.PathEscape(p.DefaultProjectID) + "/stream"
	q := u.Query()
	q.Set("after", strconv.FormatInt(after, 10))
	if p.AuthMode == "session" && p.OrganizationID != "" {
		q.Set("organization", p.OrganizationID)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (a *desktopApp) runStreamLoop(ctx context.Context, p Profile) {
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	for {
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		cursor := a.streamCursor
		a.mu.Unlock()

		secret, err := a.resolveAuth(p)
		if err != nil {
			a.setStreamStatus("revoked")
			return
		}
		wsURL, err := buildStreamWSURL(p, cursor)
		if err != nil {
			a.setStreamStatus("revoked")
			return
		}
		headers := http.Header{}
		if p.AuthMode == "bearer" {
			headers.Set("Authorization", "Bearer "+secret)
		} else {
			headers.Set("Cookie", secret)
			if p.Origin != "" {
				headers.Set("Origin", p.Origin)
			}
		}

		conn, _, err := dialer.DialContext(ctx, wsURL, headers)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.setStreamStatus("reconnecting")
			if !sleepCtx(ctx, defaultStreamRetryDelay) {
				return
			}
			continue
		}

		closeDone := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.Close()
			case <-closeDone:
			}
		}()

		revoked := false
		for {
			_, payload, readErr := conn.ReadMessage()
			if readErr != nil {
				var closeErr *websocket.CloseError
				if errors.As(readErr, &closeErr) && closeErr.Code == websocket.ClosePolicyViolation {
					revoked = true
				}
				break
			}
			var frame struct {
				Type            string `json:"type"`
				ProtocolVersion string `json:"protocol_version"`
				Event           *struct {
					Sequence int64 `json:"sequence"`
				} `json:"event"`
			}
			if json.Unmarshal(payload, &frame) != nil {
				continue
			}
			if frame.ProtocolVersion != "" && frame.ProtocolVersion != cc.ProtocolVersion {
				revoked = true
				break
			}
			switch frame.Type {
			case "ready":
				a.setStreamStatus("ready")
				_, _, _ = a.pollDeliveriesFor(ctx, p, 20)
			case "event":
				scrubbed := json.RawMessage(RedactSensitivePatterns(string(payload), secret))
				a.mu.Lock()
				if frame.Event != nil && frame.Event.Sequence > a.streamCursor {
					a.streamCursor = frame.Event.Sequence
				}
				if json.Valid(scrubbed) {
					a.recentStreamEvents = append(a.recentStreamEvents, scrubbed)
					if len(a.recentStreamEvents) > maxRecentStreamEvents {
						a.recentStreamEvents = a.recentStreamEvents[len(a.recentStreamEvents)-maxRecentStreamEvents:]
					}
				}
				a.mu.Unlock()
				_, _, _ = a.pollDeliveriesFor(ctx, p, 20)
			}
		}
		close(closeDone)
		_ = conn.Close()

		if revoked {
			a.setStreamStatus("revoked")
			return
		}
		if ctx.Err() != nil {
			return
		}
		a.setStreamStatus("reconnecting")
		if !sleepCtx(ctx, defaultStreamRetryDelay) {
			return
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func defaultConfigDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "openagent-desktop")
	}
	return filepath.Join(".", ".openagent-desktop")
}

func (a *desktopApp) authorizeInstanceCaller(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "browser-originated instance control rejected")
		return false
	}
	if !hexToken64Pattern.MatchString(a.wakeupToken) ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Desktop-Instance-Token")), []byte(a.wakeupToken)) != 1 {
		writeError(w, http.StatusForbidden, "invalid instance token")
		return false
	}
	return true
}

func (a *desktopApp) handleInstanceStatus(w http.ResponseWriter, r *http.Request) {
	if !a.authorizeInstanceCaller(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"pid":        os.Getpid(),
		"host":       a.host,
		"started_at": a.startedAt,
	})
}

func (a *desktopApp) handleInstanceShutdown(w http.ResponseWriter, r *http.Request) {
	if !a.authorizeInstanceCaller(w, r) {
		return
	}
	if a.shutdownFn == nil {
		writeError(w, http.StatusConflict, "instance shutdown handler unavailable")
		return
	}
	fn := a.shutdownFn
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"shutting_down": true,
	})
	go fn()
}

func runDoctor(configDir string, stdout io.Writer) int {
	vault, err := NewSecretVault(configDir)
	vaultBackend := ""
	vaultErr := ""
	if err != nil {
		vaultErr = err.Error()
	} else {
		vaultBackend = vault.Backend()
	}
	profileStore := NewProfileStore(configDir)
	profiles, pErr := profileStore.Load()
	activeID, _ := profileStore.LoadActiveID()
	browserBin, bErr := DetectBrowserBinary()
	defaultInstallDir, _ := DefaultInstallDir()
	var runningReport *PublicInstanceReport
	if live, lErr := ProbeRunningInstance(context.Background(), configDir); lErr == nil && live != nil {
		runningReport = &PublicInstanceReport{
			PID:       live.PID,
			Host:      live.Host,
			StartedAt: live.StartedAt,
		}
	}
	report := map[string]any{
		"config_dir":          configDir,
		"vault_backend":       vaultBackend,
		"vault_error":         vaultErr,
		"profile_count":       len(profiles),
		"active_profile_id":   activeID,
		"browser_binary":      browserBin,
		"browser_missing":     bErr != nil,
		"default_install_dir": defaultInstallDir,
		"running_instance":    runningReport,
	}
	if pErr != nil {
		report["profile_error"] = pErr.Error()
	}
	_ = json.NewEncoder(stdout).Encode(report)
	if err != nil || pErr != nil {
		return 1
	}
	return 0
}

func runServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listenAddr := fs.String("listen", "127.0.0.1:0", "Literal loopback listen address")
	configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
	noLaunch := fs.Bool("no-launch", false, "Do not launch browser window automatically")
	projectID := fs.String("project", "", "Optional initial project deep-link ID")
	taskID := fs.String("task", "", "Optional initial task deep-link ID")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if _, err := BuildDesktopOpenURL("127.0.0.1:1", *projectID, *taskID); err != nil {
		fmt.Fprintf(stderr, "invalid deep-link flags: %v\n", err)
		return 2
	}
	safeAddr, err := ValidateLoopbackListenAddr(*listenAddr)
	if err != nil {
		fmt.Fprintf(stderr, "refusing to listen: %v\n", err)
		return 1
	}

	if live, pErr := ProbeRunningInstance(context.Background(), *configDir); pErr == nil && live != nil {
		appURL, uErr := BuildDesktopOpenURL(live.Host, *projectID, *taskID)
		if uErr != nil {
			fmt.Fprintf(stderr, "invalid deep-link URL: %v\n", uErr)
			return 2
		}
		fmt.Fprintf(stdout, "OpenAgent Desktop Companion already running at %s (pid=%d)\n", appURL, live.PID)
		if !*noLaunch {
			if err := windowLauncherFunc(appURL, *configDir); err != nil {
				fmt.Fprintf(stderr, "window launch skipped: %v\n", err)
			}
		}
		return 0
	} else if pErr != nil {
		fmt.Fprintf(stderr, "refusing to start with invalid instance.json: %v\n", pErr)
		return 1
	}

	ln, err := net.Listen("tcp", safeAddr)
	if err != nil {
		fmt.Fprintf(stderr, "listen %s: %v\n", safeAddr, err)
		return 1
	}
	host := ln.Addr().String()
	app, err := newDesktopApp(host, *configDir, *noLaunch, nil)
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "init desktop companion: %v\n", err)
		return 1
	}
	defer app.Close()

	srv := &http.Server{Handler: app}
	var shutdownOnce sync.Once
	app.shutdownFn = func() {
		shutdownOnce.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		})
	}
	if err := SaveInstanceInfo(*configDir, InstanceInfo{
		PID:         os.Getpid(),
		Host:        host,
		WakeupToken: app.wakeupToken,
		StartedAt:   app.startedAt,
	}); err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "save instance info: %v\n", err)
		return 1
	}
	defer RemoveInstanceIfOwned(*configDir, app.wakeupToken)

	appURL, err := BuildDesktopOpenURL(host, *projectID, *taskID)
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "build app url: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "OpenAgent Desktop Companion listening at %s (vault=%s)\n", appURL, app.vault.Backend())
	if !*noLaunch {
		if err := windowLauncherFunc(appURL, *configDir); err != nil {
			fmt.Fprintf(stderr, "window launch skipped: %v\n", err)
		}
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-sigCh:
			app.shutdownFn()
		case <-doneCh:
		}
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "serve: %v\n", err)
		return 1
	}
	return 0
}

func runOpen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
	listenAddr := fs.String("listen", "127.0.0.1:0", "Literal loopback listen address if cold-starting")
	projectID := fs.String("project", "", "Optional project deep-link ID")
	taskID := fs.String("task", "", "Optional task deep-link ID")
	noLaunch := fs.Bool("no-launch", false, "Do not launch browser window automatically")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if _, err := BuildDesktopOpenURL("127.0.0.1:1", *projectID, *taskID); err != nil {
		fmt.Fprintf(stderr, "invalid deep-link flags: %v\n", err)
		return 2
	}
	safeAddr, err := ValidateLoopbackListenAddr(*listenAddr)
	if err != nil {
		fmt.Fprintf(stderr, "invalid listen address: %v\n", err)
		return 2
	}

	ctx := context.Background()
	live, err := ProbeRunningInstance(ctx, *configDir)
	if err != nil {
		fmt.Fprintf(stderr, "probe running instance: %v\n", err)
		return 1
	}
	reused := live != nil
	if live == nil {
		if err := backgroundStarterFunc(*configDir, safeAddr); err != nil {
			fmt.Fprintf(stderr, "start desktop companion: %v\n", err)
			return 1
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			live, err = ProbeRunningInstance(ctx, *configDir)
			if err != nil {
				fmt.Fprintf(stderr, "probe started instance: %v\n", err)
				return 1
			}
			if live != nil {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		if live == nil {
			fmt.Fprintf(stderr, "desktop companion did not become ready within 3s\n")
			return 1
		}
	}
	targetURL, err := BuildDesktopOpenURL(live.Host, *projectID, *taskID)
	if err != nil {
		fmt.Fprintf(stderr, "build open url: %v\n", err)
		return 2
	}
	if !*noLaunch {
		if err := windowLauncherFunc(targetURL, *configDir); err != nil {
			fmt.Fprintf(stderr, "window launch failed: %v\n", err)
			return 1
		}
	}
	_ = json.NewEncoder(stdout).Encode(map[string]any{
		"ok":     true,
		"reused": reused,
		"pid":    live.PID,
		"host":   live.Host,
		"url":    targetURL,
	})
	return 0
}

func runStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	stopped, err := RequestInstanceShutdown(context.Background(), *configDir)
	if err != nil {
		fmt.Fprintf(stderr, "stop failed: %v\n", err)
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(map[string]any{
		"ok":      true,
		"stopped": stopped,
	})
	return 0
}

func runInstall(args []string, stdout, stderr io.Writer) int {
	defaultDir, _ := DefaultInstallDir()
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
	installDir := fs.String("install-dir", defaultDir, "Target user installation directory")
	binDir := fs.String("bin-dir", "", "Optional directory for cc-desktop CLI alias binary")
	source := fs.String("source", "", "Source binary path (defaults to current executable)")
	stopRunning := fs.Bool("stop-running", false, "Gracefully stop a running instance before installing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	manifest, err := InstallDesktopBinary(context.Background(), InstallOptions{
		ConfigDir:    *configDir,
		InstallDir:   *installDir,
		BinDir:       *binDir,
		SourceBinary: *source,
		StopRunning:  *stopRunning,
	})
	if err != nil {
		fmt.Fprintf(stderr, "install failed: %v\n", err)
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(manifest)
	return 0
}

func runUninstall(args []string, stdout, stderr io.Writer) int {
	defaultDir, _ := DefaultInstallDir()
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
	installDir := fs.String("install-dir", defaultDir, "Target user installation directory")
	binDir := fs.String("bin-dir", "", "Optional directory containing cc-desktop CLI alias binary")
	purgeConfig := fs.Bool("purge-config", false, "Also remove known desktop config and vault files")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	report, err := UninstallDesktopBinary(context.Background(), *configDir, *installDir, *binDir, *purgeConfig)
	if err != nil {
		fmt.Fprintf(stderr, "uninstall failed: %v\n", err)
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(report)
	return 0
}

func parsePackageTargets(spec string) ([]PackageTarget, error) {
	items := strings.Split(spec, ",")
	out := make([]PackageTarget, 0, len(items))
	for _, raw := range items {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		slash := strings.IndexByte(part, '/')
		if eq <= 0 || slash <= 0 || slash >= eq {
			return nil, fmt.Errorf("invalid target spec %q (expected goos/goarch=path)", part)
		}
		out = append(out, PackageTarget{
			GOOS:       part[:slash],
			GOARCH:     part[slash+1 : eq],
			BinaryPath: part[eq+1:],
		})
	}
	return out, nil
}

func runPackage(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outDir := fs.String("out-dir", "", "Output directory for release archives and SHA256SUMS")
	version := fs.String("version", "dev", "Release version label")
	commit := fs.String("commit", "", "Git commit SHA (defaults to build info vcs.revision)")
	source := fs.String("source", "", "Single binary path for current GOOS/GOARCH")
	targetsSpec := fs.String("targets", "", "Comma-separated goos/goarch=path specs")
	readmePath := fs.String("readme", "", "Optional README.md path to embed")
	licensePath := fs.String("license", "", "Optional LICENSE path to embed")
	verifyOnly := fs.Bool("verify-only", false, "Only verify SHA256SUMS inside -out-dir")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*outDir) == "" {
		fmt.Fprintf(stderr, "-out-dir is required\n")
		return 2
	}
	if *verifyOnly {
		entries, err := VerifyReleaseChecksums(*outDir)
		if err != nil {
			fmt.Fprintf(stderr, "verify checksums failed: %v\n", err)
			return 1
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"ok":       true,
			"out_dir":  *outDir,
			"archives": entries,
		})
		return 0
	}
	var targets []PackageTarget
	if strings.TrimSpace(*targetsSpec) != "" {
		var err error
		targets, err = parsePackageTargets(*targetsSpec)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 2
		}
	} else {
		src := strings.TrimSpace(*source)
		if src == "" {
			exe, err := os.Executable()
			if err != nil {
				fmt.Fprintf(stderr, "locate executable: %v\n", err)
				return 1
			}
			src = exe
		}
		targets = []PackageTarget{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, BinaryPath: src}}
	}
	rev := strings.TrimSpace(*commit)
	if rev == "" {
		rev = detectBuildCommit()
	}
	report, err := BuildReleaseBundle(*outDir, *version, rev, *readmePath, *licensePath, targets)
	if err != nil {
		fmt.Fprintf(stderr, "package failed: %v\n", err)
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(report)
	return 0
}

func runCLI(argv []string, stdout, stderr io.Writer) int {
	args := argv
	sub := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	switch sub {
	case "doctor":
		fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
		fs.SetOutput(stderr)
		configDir := fs.String("config-dir", defaultConfigDir(), "Desktop config directory")
		if err := fs.Parse(args); err != nil {
			return 2
		}
		return runDoctor(*configDir, stdout)
	case "serve":
		return runServe(args, stdout, stderr)
	case "open":
		return runOpen(args, stdout, stderr)
	case "stop":
		return runStop(args, stdout, stderr)
	case "install":
		return runInstall(args, stdout, stderr)
	case "uninstall":
		return runUninstall(args, stdout, stderr)
	case "package":
		return runPackage(args, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "usage: cc-desktop [serve|open|stop|doctor|install|uninstall|package] [flags]\n")
		return 2
	}
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

const (
	A2APrefix          = HostPrefix + "/a2a"
	A2AProtocolVersion = "a2a-draft/1.0"
)

// AgentCard describes one workspace team as a governed composite agent for
// external A2A-compatible discovery. It never exposes credentials, local paths,
// or member identities.
type AgentCard struct {
	Protocol       string                `json:"protocol"`
	Version        string                `json:"version"`
	Name           string                `json:"name"`
	OrganizationID string                `json:"organization_id"`
	WorkspaceID    string                `json:"workspace_id"`
	Capabilities   AgentCardCapabilities `json:"capabilities"`
	Authentication AgentCardAuth         `json:"authentication"`
	Skills         []AgentCardSkill      `json:"skills"`
	Endpoints      AgentCardEndpoints    `json:"endpoints"`
}

type AgentCardCapabilities struct {
	MCP                 bool `json:"mcp"`
	Webhooks            bool `json:"webhooks"`
	AsyncTasks          bool `json:"async_tasks"`
	HumanReviewRequired bool `json:"human_review_required"`
}

type AgentCardAuth struct {
	Schemes     []string `json:"schemes"`
	TokenPrefix string   `json:"token_prefix"`
}

type AgentCardSkill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type AgentCardEndpoints struct {
	MCP       string `json:"mcp"`
	Tasks     string `json:"tasks"`
	AgentCard string `json:"agent_card"`
}

type CompositeTaskStatus struct {
	Protocol     string       `json:"protocol"`
	Version      string       `json:"version"`
	WorkspaceID  string       `json:"workspace_id"`
	ProjectID    string       `json:"project_id"`
	Task         Task         `json:"task"`
	Deliverables Deliverables `json:"deliverables"`
}

type CompositeTaskCreated struct {
	Protocol    string `json:"protocol"`
	Version     string `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Task        Task   `json:"task"`
}

func (s *Store) AgentCard(ctx context.Context, p Principal, workspaceID string) (AgentCard, error) {
	if err := authorize(p, Human); err != nil {
		return AgentCard{}, err
	}
	if !validID(workspaceID) {
		return AgentCard{}, ErrInvalid
	}
	workspaces, err := s.Workspaces(ctx, p)
	if err != nil {
		return AgentCard{}, err
	}
	var workspaceName string
	for _, ws := range workspaces {
		if ws.ID == workspaceID {
			workspaceName = ws.Name
			break
		}
	}
	if workspaceName == "" {
		return AgentCard{}, ErrDenied
	}
	projects, err := s.Projects(ctx, p)
	if err != nil {
		return AgentCard{}, err
	}
	agents, err := s.Agents(ctx, p, workspaceID)
	if err != nil {
		return AgentCard{}, err
	}
	skills := make([]AgentCardSkill, 0)
	for _, project := range projects {
		if project.WorkspaceID == workspaceID {
			skills = append(skills, AgentCardSkill{ID: project.ID, Name: project.Name, Kind: "project"})
		}
	}
	for _, agent := range agents {
		if agent.Active {
			skills = append(skills, AgentCardSkill{ID: agent.ID, Name: agent.Name, Kind: "agent"})
		}
	}
	return AgentCard{
		Protocol:       A2AProtocolVersion,
		Version:        ProtocolVersion,
		Name:           "Composite Team: " + workspaceName,
		OrganizationID: p.TenantID,
		WorkspaceID:    workspaceID,
		Capabilities: AgentCardCapabilities{
			MCP:                 true,
			Webhooks:            true,
			AsyncTasks:          true,
			HumanReviewRequired: true,
		},
		Authentication: AgentCardAuth{
			Schemes:     []string{"bearer"},
			TokenPrefix: AccessTokenPrefix,
		},
		Skills: skills,
		Endpoints: AgentCardEndpoints{
			MCP:       MCPPath,
			Tasks:     A2APrefix + "/tasks",
			AgentCard: A2APrefix + "/agent-card",
		},
	}, nil
}

type A2AHandler struct {
	store   *Store
	limiter *mcpRateLimiter
}

func NewA2AHandler(store *Store) *A2AHandler {
	return &A2AHandler{store: store, limiter: &mcpRateLimiter{store: store, prefix: "a2a:"}}
}

func (h *A2AHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h == nil || h.store == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	route := strings.TrimPrefix(r.URL.Path, A2APrefix)
	if route == r.URL.Path {
		route = strings.TrimPrefix(r.URL.Path, "/v1/a2a")
	}
	// Replay is the only A2A route with a query string: cursors are read-only
	// selectors, never credentials or authority. Every other route keeps the
	// strict no-query rule.
	replayProject, isReplay := a2aProjectRoute(route, "replay")
	tracesProject, isTraces := a2aProjectRoute(route, "traces")
	metricsProject, isMetrics := a2aProjectRoute(route, "metrics")
	attentionProject, isAttention := a2aProjectRoute(route, "attention")
	if r.URL.RawQuery != "" && !(r.Method == http.MethodGet && (isReplay || isTraces || isAttention)) {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	secret, ok := bearerToken(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication_required")
		return
	}
	p, token, err := h.store.AuthenticateAccessToken(r.Context(), secret)
	if err != nil {
		if errors.Is(err, ErrDenied) {
			writeError(w, http.StatusUnauthorized, "authentication_required")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if !h.limiter.allow(r.Context(), p.TenantID, token.ID, h.store.now().Unix()) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limit")
		return
	}
	switch {
	case r.Method == http.MethodGet && isReplay:
		h.serveReplay(w, r, p, token, replayProject)
	case r.Method == http.MethodGet && isTraces:
		h.serveTraces(w, r, p, token, tracesProject)
	case r.Method == http.MethodGet && isMetrics:
		h.serveMetrics(w, r, p, token, metricsProject)
	case r.Method == http.MethodGet && isAttention:
		h.serveAttention(w, r, p, token, attentionProject)
	case r.Method == http.MethodGet && route == "/agent-card":
		h.serveAgentCard(w, r, p, token)
	case r.Method == http.MethodPost && route == "/tasks":
		h.serveCreateTask(w, r, p, token)
	case r.Method == http.MethodGet && strings.HasPrefix(route, "/tasks/"):
		rest := strings.TrimPrefix(route, "/tasks/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || !validID(parts[0]) || !validID(parts[1]) {
			writeError(w, http.StatusBadRequest, "validation")
			return
		}
		h.serveGetTask(w, r, p, token, parts[0], parts[1])
	default:
		writeError(w, http.StatusNotFound, "not_found")
	}
}

func (h *A2AHandler) serveAgentCard(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken) {
	seq, err := h.store.beginMCPCall(r.Context(), p, token, "a2a.agent_card", "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if !token.HasScope(ScopeRead) {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "authorization")
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	card, err := h.store.AgentCard(r.Context(), p, token.WorkspaceID)
	if err != nil {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "")
	_ = json.NewEncoder(w).Encode(card)
}

func (h *A2AHandler) serveCreateTask(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content_type")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxHostBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	if int64(len(body)) > MaxHostBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large")
		return
	}
	var in struct {
		Project         string           `json:"project"`
		ID              string           `json:"id,omitempty"`
		Title           string           `json:"title"`
		Objective       string           `json:"objective"`
		Acceptance      string           `json:"acceptance"`
		Dependencies    []string         `json:"dependencies,omitempty"`
		DependencyGates []DependencyGate `json:"dependency_gates,omitempty"`
		Budget          int64            `json:"budget"`
		MaxRounds       int              `json:"max_rounds,omitempty"`
		Draft           bool             `json:"draft,omitempty"`
		IdempotencyKey  string           `json:"idempotency_key,omitempty"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if headerKey != "" && in.IdempotencyKey != "" && headerKey != in.IdempotencyKey {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	idemKey := headerKey
	if idemKey == "" {
		idemKey = strings.TrimSpace(in.IdempotencyKey)
	}
	if !validText(idemKey, 200) {
		h.auditRejectedTaskCreate(r.Context(), p, token, "validation")
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	// Validate the project before writing the audit row: a token must not be
	// able to persist an arbitrary or unauthorized project id in cc_mcp_call.
	// Rejected attempts are still audited, but with an empty project.
	if err := h.projectInTokenWorkspace(r, p, token, in.Project); err != nil {
		h.auditRejectedTaskCreate(r.Context(), p, token, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	seq, err := h.store.beginMCPCall(r.Context(), p, token, "a2a.task.create", in.Project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if !token.HasScope(ScopeTaskCreate) {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "authorization")
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	taskID := in.ID
	if taskID == "" {
		taskID = derivedA2ATaskID(p, in.Project, idemKey)
	}
	task, err := h.store.CreateTask(r.Context(), p, "a2a:"+idemKey, in.Project, NewTask{
		ID:              taskID,
		Title:           in.Title,
		Objective:       in.Objective,
		Acceptance:      in.Acceptance,
		Dependencies:    in.Dependencies,
		DependencyGates: in.DependencyGates,
		Budget:          in.Budget,
		MaxRounds:       in.MaxRounds,
		Draft:           in.Draft,
	})
	if err != nil {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "")
	_ = json.NewEncoder(w).Encode(CompositeTaskCreated{
		Protocol:    A2AProtocolVersion,
		Version:     ProtocolVersion,
		WorkspaceID: token.WorkspaceID,
		ProjectID:   in.Project,
		Task:        task,
	})
}

// auditRejectedTaskCreate records a rejected A2A task-create attempt without
// trusting its project field. The audit row is deliberately scoped to the
// token's workspace and carries an empty project id.
func (h *A2AHandler) auditRejectedTaskCreate(ctx context.Context, p Principal, token AccessToken, code string) {
	sequence, err := h.store.beginMCPCall(ctx, p, token, "a2a.task.create", "")
	if err != nil {
		return
	}
	_ = h.store.finishMCPCall(ctx, p.TenantID, sequence, code)
}

func derivedA2ATaskID(p Principal, project, key string) string {
	input := "a2a:" + p.TenantID + "\x00" + p.ActorID + "\x00" + string(p.Kind) + "\x00" + project + "\x00" + key
	sum := sha256.Sum256([]byte(input))
	return "a2a-" + hex.EncodeToString(sum[:])
}

// CompositeReplay wraps the same bounded reconstruction returned by the host
// replay route with the A2A envelope. It carries no authority and starts no
// work; the embedded side_effects flag remains false.
type CompositeReplay struct {
	Protocol    string `json:"protocol"`
	Version     string `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Replay
}

// CompositeAttention wraps the shared attention projection with the A2A
// envelope. It carries no authority: every action string names an existing
// REST verb that is still authorized on its own route.
type CompositeAttention struct {
	Protocol    string `json:"protocol"`
	Version     string `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	Attention
}

func attentionLimit(r *http.Request) (int, error) {
	in, err := attentionRequest(r)
	if err != nil {
		return 0, err
	}
	return in.Limit, nil
}

func a2aProjectRoute(route, action string) (string, bool) {
	if !strings.HasPrefix(route, "/projects/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(route, "/projects/"), "/")
	if len(parts) != 2 || parts[1] != action || !validID(parts[0]) {
		return "", false
	}
	return parts[0], true
}

func a2aReplayRequest(r *http.Request) (ReplayRequest, error) {
	allowed := map[string]bool{"task": true, "after": true, "through": true, "state_after": true, "message_after": true, "message_through": true, "limit": true}
	for name := range r.URL.Query() {
		if !allowed[name] {
			return ReplayRequest{}, ErrInvalid
		}
	}
	return replayRequest(r)
}

func (h *A2AHandler) serveReplay(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project string) {
	seq, err := h.store.beginMCPCall(r.Context(), p, token, "a2a.replay.get", project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	finish := func(code string) {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, code)
	}
	if !token.HasScope(ScopeRead) {
		finish("authorization")
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	if err := h.projectInTokenWorkspace(r, p, token, project); err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	in, err := a2aReplayRequest(r)
	if err != nil {
		finish("validation")
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	result, err := h.store.Replay(r.Context(), p, project, in)
	if err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	finish("")
	_ = json.NewEncoder(w).Encode(CompositeReplay{
		Protocol:    A2AProtocolVersion,
		Version:     ProtocolVersion,
		WorkspaceID: token.WorkspaceID,
		ProjectID:   project,
		Replay:      result,
	})
}

// CompositeTraceExport and CompositeMetricExport follow the same envelope rule
// as replay: the OTLP payload stays nested so it can be forwarded unchanged.
type CompositeTraceExport struct {
	Protocol    string `json:"protocol"`
	Version     string `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	TraceExport
}

type CompositeMetricExport struct {
	Protocol    string `json:"protocol"`
	Version     string `json:"version"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	MetricExport
}

func (h *A2AHandler) beginObservabilityRead(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project, tool string) (func(string), bool) {
	seq, err := h.store.beginMCPCall(r.Context(), p, token, tool, project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return nil, false
	}
	finish := func(code string) { _ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, code) }
	if !token.HasScope(ScopeRead) {
		finish("authorization")
		writeError(w, http.StatusForbidden, "authorization")
		return nil, false
	}
	if err := h.projectInTokenWorkspace(r, p, token, project); err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return nil, false
	}
	return finish, true
}

func (h *A2AHandler) serveTraces(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project string) {
	finish, ok := h.beginObservabilityRead(w, r, p, token, project, "a2a.traces.get")
	if !ok {
		return
	}
	for name := range r.URL.Query() {
		if name != "after" && name != "after_id" && name != "limit" {
			finish("validation")
			writeError(w, http.StatusBadRequest, "validation")
			return
		}
	}
	in, err := traceRequest(r)
	if err != nil {
		finish("validation")
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	export, err := h.store.Traces(r.Context(), p, project, in)
	if err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	finish("")
	_ = json.NewEncoder(w).Encode(CompositeTraceExport{
		Protocol: A2AProtocolVersion, Version: ProtocolVersion,
		WorkspaceID: token.WorkspaceID, ProjectID: project, TraceExport: export,
	})
}

func (h *A2AHandler) serveMetrics(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project string) {
	finish, ok := h.beginObservabilityRead(w, r, p, token, project, "a2a.metrics.get")
	if !ok {
		return
	}
	export, err := h.store.Metrics(r.Context(), p, project)
	if err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	finish("")
	_ = json.NewEncoder(w).Encode(CompositeMetricExport{
		Protocol: A2AProtocolVersion, Version: ProtocolVersion,
		WorkspaceID: token.WorkspaceID, ProjectID: project, MetricExport: export,
	})
}

// serveAttention returns the same projection the host and MCP surfaces return,
// wrapped in the A2A envelope. Only the page size is accepted as a selector.
func (h *A2AHandler) serveAttention(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project string) {
	finish, ok := h.beginObservabilityRead(w, r, p, token, project, "a2a.attention.get")
	if !ok {
		return
	}
	for name := range r.URL.Query() {
		if name != "limit" {
			finish("validation")
			writeError(w, http.StatusBadRequest, "validation")
			return
		}
	}
	limit, err := attentionLimit(r)
	if err != nil {
		finish("validation")
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	feed, err := h.store.Attention(r.Context(), p, project, AttentionRequest{Limit: limit})
	if err != nil {
		finish(webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	finish("")
	_ = json.NewEncoder(w).Encode(CompositeAttention{
		Protocol: A2AProtocolVersion, Version: ProtocolVersion,
		WorkspaceID: token.WorkspaceID, Attention: feed,
	})
}

func (h *A2AHandler) serveGetTask(w http.ResponseWriter, r *http.Request, p Principal, token AccessToken, project, taskID string) {
	seq, err := h.store.beginMCPCall(r.Context(), p, token, "a2a.task.get", project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if !token.HasScope(ScopeRead) {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "authorization")
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	if err := h.projectInTokenWorkspace(r, p, token, project); err != nil {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	task, err := h.store.GetTask(r.Context(), p, project, taskID)
	if err != nil {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	deliverables, err := h.store.TaskDeliverables(r.Context(), p, project, taskID)
	if err != nil {
		_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, webhookErrorCode(err))
		writeStoreError(w, err)
		return
	}
	_ = h.store.finishMCPCall(r.Context(), p.TenantID, seq, "")
	_ = json.NewEncoder(w).Encode(CompositeTaskStatus{
		Protocol:     A2AProtocolVersion,
		Version:      ProtocolVersion,
		WorkspaceID:  token.WorkspaceID,
		ProjectID:    project,
		Task:         task,
		Deliverables: deliverables,
	})
}

func (h *A2AHandler) projectInTokenWorkspace(r *http.Request, p Principal, token AccessToken, project string) error {
	if !validID(project) {
		return ErrInvalid
	}
	projects, err := h.store.Projects(r.Context(), p)
	if err != nil {
		return err
	}
	for _, item := range projects {
		if item.ID == project && item.WorkspaceID == token.WorkspaceID {
			return nil
		}
	}
	return ErrNotFound
}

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

package routers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beego/beego"
	"github.com/beego/beego/session"
	"github.com/gorilla/websocket"
	"github.com/the-open-agent/openagent/authz"
	"github.com/the-open-agent/openagent/controllers"
	"github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/object"
)

// Exercise the real Beego routes, password sign-in/session cookies, and
// Command Center membership checks. Both databases and all accounts are
// synthetic and isolated; no host listener or external provider is needed.
func TestCommandCenterHostSessionIntegration(t *testing.T) {
	t.Setenv("driverName", "sqlite3")
	t.Setenv("dataSourceName", "file:commandcenter-host-integration-"+strconv.FormatInt(time.Now().UnixNano(), 10)+"?mode=memory&cache=shared")
	t.Setenv("dbName", "commandcenter-host-integration")
	t.Setenv("parentDbName", "")
	t.Setenv("issuer", "")
	t.Setenv("casdoorEndpoint", "")
	t.Setenv("isDemoMode", "false")
	t.Setenv("commandCenterEnabled", "true")
	t.Setenv("commandCenterDatabasePath", filepath.Join(t.TempDir(), "commandcenter.db"))
	t.Setenv("commandCenterPublicOrigin", "")
	t.Setenv("commandCenterSecretsDir", "")
	object.InitAdapter()
	object.CreateTables()
	const password = "integration-fixture-password"
	for _, name := range []string{"fixture-owner", "fixture-viewer"} {
		created, err := object.AddUser(&object.User{Name: name, DisplayName: name}, password)
		if err != nil || !created {
			t.Fatalf("create fixture account: %v", err)
		}
	}
	if err := controllers.InitCommandCenter(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := controllers.CloseCommandCenter(); err != nil {
			t.Error(err)
		}
	}()
	authz.InitEnforcer()
	if !authz.IsAllowed("user", http.MethodGet, commandcenter.HostPrefix+"/v1/projects") || !authz.IsAllowed("user", http.MethodPost, commandcenter.HostPrefix+"/v1/projects") || authz.IsAllowed("anonymous", http.MethodGet, commandcenter.HostPrefix+"/v1/projects") || authz.IsAllowed("user", http.MethodPut, commandcenter.HostPrefix+"/v1/projects") {
		t.Fatal("unexpected host authorization policy")
	}
	if !authz.IsAllowed("anonymous", http.MethodPost, commandcenter.MCPPath) || authz.IsAllowed("anonymous", http.MethodGet, commandcenter.MCPPath) {
		t.Fatal("unexpected MCP authorization policy")
	}
	const cookieName = "cc_integration_session"
	manager, err := session.NewManager("memory", &session.ManagerConfig{
		CookieName: cookieName, EnableSetCookie: true, Gclifetime: 3600, CookieSameSite: http.SameSiteLaxMode,
	})
	if err != nil {
		t.Fatal(err)
	}
	beego.GlobalSessions = manager
	beego.BConfig.CopyRequestBody = true
	beego.BConfig.WebConfig.Session.SessionOn = true
	beego.BConfig.WebConfig.Session.SessionName = cookieName
	beego.InsertFilter("*", beego.BeforeStatic, BodyLimitFilter)
	beego.InsertFilter("*", beego.BeforeRouter, CorsFilter)
	beego.InsertFilter("*", beego.BeforeRouter, AutoSigninFilter)
	beego.InsertFilter("*", beego.BeforeRouter, AuthzFilter)

	const origin = "http://localhost:14000"
	serve := func(method, uri string, cookie *http.Cookie, org, key, body, requestOrigin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, origin+uri, strings.NewReader(body))
		r.Header.Set("User-Agent", "commandcenter-integration-browser")
		if method == http.MethodPost {
			r.Header.Set("Content-Type", "application/json")
		}
		if requestOrigin != "" {
			r.Header.Set("Origin", requestOrigin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if org != "" {
			r.Header.Set(commandcenter.OrganizationHeader, org)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		beego.BeeApp.Handlers.ServeHTTP(w, r)
		return w
	}
	assert := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status {
			t.Fatalf("status=%d want=%d body=%s", w.Code, status, w.Body.String())
		}
	}
	login := func(name string) *http.Cookie {
		t.Helper()
		body, err := json.Marshal(map[string]string{"username": name, "password": password})
		if err != nil {
			t.Fatal(err)
		}
		w := serve("POST", "/api/signin", nil, "", "", string(body), origin)
		assert(w, 200)
		var envelope struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Status != "ok" {
			t.Fatalf("fixture sign-in failed: status=%s err=%v body=%s", envelope.Status, err, w.Body.String())
		}
		var cookie *http.Cookie
		for _, candidate := range w.Result().Cookies() {
			if candidate.Name == cookieName && candidate.Value != "" && candidate.MaxAge >= 0 {
				cookie = candidate
			}
		}
		if cookie == nil {
			t.Fatal("sign-in did not establish a session cookie")
		}
		return cookie
	}
	mcpCall := func(method string, params any, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		request := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
		if params != nil {
			request["params"] = params
		}
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, origin+commandcenter.MCPPath, bytes.NewReader(body))
		r.Header.Set("User-Agent", "commandcenter-integration-browser")
		r.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		beego.BeeApp.Handlers.ServeHTTP(w, r)
		return w
	}
	base := commandcenter.HostPrefix + "/v1"
	ownerCookie := login("fixture-owner")
	viewerCookie := login("fixture-viewer")
	me := serve("GET", base+"/me", viewerCookie, "", "", "", "")
	assert(me, 200)
	var viewer map[string]string
	if err := json.Unmarshal(me.Body.Bytes(), &viewer); err != nil || viewer["actor_id"] == "" {
		t.Fatalf("viewer identity unavailable: %v", err)
	}
	anonCaps := serve("GET", base+"/capabilities", nil, "", "", "", "")
	if strings.Contains(anonCaps.Body.String(), `"secret_store"`) || !strings.Contains(anonCaps.Body.String(), `"error"`) {
		t.Fatalf("anonymous capabilities should be rejected: %s", anonCaps.Body.String())
	}
	capsResponse := serve("GET", base+"/capabilities", ownerCookie, "", "", "", "")
	assert(capsResponse, 200)
	var caps commandcenter.HostCapabilities
	if err := json.Unmarshal(capsResponse.Body.Bytes(), &caps); err != nil || caps.SecretStore {
		t.Fatalf("capabilities=%+v err=%v", caps, err)
	}
	created := serve("POST", base+"/organizations", ownerCookie, "", "create-org", `{"name":"Fixture organization"}`, origin)
	assert(created, 200)
	var organization commandcenter.Organization
	if err := json.Unmarshal(created.Body.Bytes(), &organization); err != nil || organization.ID == "" {
		t.Fatalf("organization=%+v err=%v", organization, err)
	}
	assert(serve("POST", base+"/projects", ownerCookie, organization.ID, "create-project", `{"id":"sample","name":"Sample project"}`, origin), 200)
	assert(serve("POST", base+"/projects/sample/tasks", ownerCookie, organization.ID, "create-task", `{"id":"notes","title":"Notes","objective":"Organize notes","acceptance":"Readable","budget":5}`, origin), 200)
	graphResponse := serve("GET", base+"/projects/sample/graph", ownerCookie, organization.ID, "", "", "")
	assert(graphResponse, 200)
	var graph commandcenter.Graph
	if err := json.Unmarshal(graphResponse.Body.Bytes(), &graph); err != nil || len(graph.Tasks) != 1 || graph.Tasks[0].ID != "notes" {
		t.Fatalf("graph=%+v err=%v", graph, err)
	}
	assert(serve("GET", base+"/projects/sample/graph", viewerCookie, organization.ID, "", "", ""), 403)
	grant, err := json.Marshal(commandcenter.WorkspaceMember{ActorID: viewer["actor_id"], Role: commandcenter.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	assert(serve("POST", base+"/workspaces/default/members", ownerCookie, organization.ID, "grant", string(grant), origin), 200)
	assert(serve("GET", base+"/projects/sample/graph", viewerCookie, organization.ID, "", "", ""), 200)
	assert(serve("POST", base+"/projects/sample/tasks", viewerCookie, organization.ID, "denied-create", `{"id":"denied","title":"Denied","objective":"Read only","acceptance":"None","budget":1}`, origin), 403)
	const fixtureMessage = `{"message_type":"message.send","text":"Fixture collaboration note"}`
	messageResponse := serve("POST", base+"/projects/sample/messages", ownerCookie, organization.ID, "message", fixtureMessage, origin)
	assert(messageResponse, 200)
	var fixtureRecord commandcenter.Message
	if err := json.Unmarshal(messageResponse.Body.Bytes(), &fixtureRecord); err != nil || fixtureRecord.ID == "" {
		t.Fatalf("invalid message fixture: %s", messageResponse.Body.String())
	}
	assert(serve("GET", base+"/projects/sample/messages", ownerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", base+"/projects/sample/messages", viewerCookie, organization.ID, "", "", ""), 200)
	assert(serve("POST", base+"/projects/sample/messages", viewerCookie, organization.ID, "viewer-message", `{"message_type":"message.send","text":"Viewer cannot write"}`, origin), 403)
	replayPath := base + "/projects/sample/replay"
	replayResponse := serve("GET", replayPath, ownerCookie, organization.ID, "", "", "")
	assert(replayResponse, 200)
	var replay commandcenter.Replay
	if err := json.Unmarshal(replayResponse.Body.Bytes(), &replay); err != nil {
		t.Fatalf("replay decode: %v body=%s", err, replayResponse.Body.String())
	}
	if replay.SideEffects || replay.ProjectID != "sample" || replay.Through != replay.Latest || len(replay.Frames) == 0 ||
		len(replay.States) != 1 || replay.States[0].TaskID != "notes" || replay.States[0].State != commandcenter.Ready {
		t.Fatalf("unexpected replay: %s", replayResponse.Body.String())
	}
	if !strings.Contains(replayResponse.Body.String(), `"side_effects":false`) {
		t.Fatalf("side_effects must be explicit: %s", replayResponse.Body.String())
	}
	assert(serve("GET", replayPath, viewerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", replayPath+"?task=notes", ownerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", replayPath+"?task=missing", ownerCookie, organization.ID, "", "", ""), 404)
	assert(serve("GET", replayPath+"?through=1&through=2", ownerCookie, organization.ID, "", "", ""), 400)
	assert(serve("GET", replayPath+"?limit=abc", ownerCookie, organization.ID, "", "", ""), 400)
	// The host authz filter rejects anonymous callers with its error envelope
	// rather than a bare status code, so assert the envelope, not the code.
	anonymous := serve("GET", replayPath, nil, organization.ID, "", "", "")
	var denied struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(anonymous.Body.Bytes(), &denied); err != nil || denied.Status != "error" {
		t.Fatalf("anonymous replay was not rejected: %s", anonymous.Body.String())
	}
	tracesPath := base + "/projects/sample/traces"
	tracesResponse := serve("GET", tracesPath, ownerCookie, organization.ID, "", "", "")
	assert(tracesResponse, 200)
	var traces commandcenter.TraceExport
	if err := json.Unmarshal(tracesResponse.Body.Bytes(), &traces); err != nil {
		t.Fatalf("traces decode: %v body=%s", err, tracesResponse.Body.String())
	}
	if traces.SideEffects || traces.ProjectID != "sample" || len(traces.OTLP.ResourceSpans) != 1 ||
		len(traces.OTLP.ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("unexpected trace export: %s", tracesResponse.Body.String())
	}
	assert(serve("GET", tracesPath, viewerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", tracesPath+"?after=1&after=2", ownerCookie, organization.ID, "", "", ""), 400)
	assert(serve("GET", tracesPath+"?limit=9999", ownerCookie, organization.ID, "", "", ""), 400)
	metricsPath := base + "/projects/sample/metrics"
	metricsResponse := serve("GET", metricsPath, ownerCookie, organization.ID, "", "", "")
	assert(metricsResponse, 200)
	var metrics commandcenter.MetricExport
	if err := json.Unmarshal(metricsResponse.Body.Bytes(), &metrics); err != nil {
		t.Fatalf("metrics decode: %v body=%s", err, metricsResponse.Body.String())
	}
	if metrics.SideEffects || metrics.GeneratedAt == 0 || len(metrics.OTLP.ResourceMetrics) != 1 {
		t.Fatalf("unexpected metric export: %s", metricsResponse.Body.String())
	}
	assert(serve("GET", metricsPath, viewerCookie, organization.ID, "", "", ""), 200)
	anonymousMetrics := serve("GET", metricsPath, nil, organization.ID, "", "", "")
	var metricsDenied struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(anonymousMetrics.Body.Bytes(), &metricsDenied); err != nil || metricsDenied.Status != "error" {
		t.Fatalf("anonymous metrics was not rejected: %s", anonymousMetrics.Body.String())
	}
	attentionPath := base + "/projects/sample/attention"
	attentionResponse := serve("GET", attentionPath, ownerCookie, organization.ID, "", "", "")
	assert(attentionResponse, 200)
	var attention commandcenter.Attention
	if err := json.Unmarshal(attentionResponse.Body.Bytes(), &attention); err != nil {
		t.Fatalf("attention decode: %v body=%s", err, attentionResponse.Body.String())
	}
	if attention.SideEffects || attention.ProjectID != "sample" || attention.GeneratedAt == 0 ||
		attention.ProtocolVersion != commandcenter.ProtocolVersion || attention.Items == nil {
		t.Fatalf("unexpected attention feed: %s", attentionResponse.Body.String())
	}
	if !attention.Truncated && len(attention.Items) != attention.Counts.Total {
		t.Fatalf("attention counts disagree with items: %s", attentionResponse.Body.String())
	}
	for _, item := range attention.Items {
		if item.ID == "" || item.TaskID == "" || item.Kind == "" || item.Actions == nil {
			t.Fatalf("incomplete attention item: %+v", item)
		}
	}
	assert(serve("GET", attentionPath, viewerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", attentionPath+"?limit=1&limit=2", ownerCookie, organization.ID, "", "", ""), 400)
	assert(serve("GET", attentionPath+"?limit=9999", ownerCookie, organization.ID, "", "", ""), 400)
	anonymousAttention := serve("GET", attentionPath, nil, organization.ID, "", "", "")
	var attentionDenied struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(anonymousAttention.Body.Bytes(), &attentionDenied); err != nil || attentionDenied.Status != "error" {
		t.Fatalf("anonymous attention was not rejected: %s", anonymousAttention.Body.String())
	}
	readPath := base + "/projects/sample/messages/read-state"
	readResponse := serve("GET", readPath, viewerCookie, organization.ID, "", "", "")
	assert(readResponse, 200)
	var readState commandcenter.MessageReadState
	if err := json.Unmarshal(readResponse.Body.Bytes(), &readState); err != nil || readState.Cursor != 0 || readState.UnreadCount != 1 {
		t.Fatalf("invalid initial message read state: %s", readResponse.Body.String())
	}
	ackBody, err := json.Marshal(commandcenter.MarkMessagesRead{Cursor: readState.LatestSequence, Version: readState.Version})
	if err != nil {
		t.Fatal(err)
	}
	ackResponse := serve("POST", readPath, viewerCookie, organization.ID, "viewer-read-ack", string(ackBody), origin)
	assert(ackResponse, 200)
	if err := json.Unmarshal(ackResponse.Body.Bytes(), &readState); err != nil || readState.Version != 1 || readState.UnreadCount != 0 {
		t.Fatalf("invalid acknowledged read state: %s", ackResponse.Body.String())
	}
	ownerRead := serve("GET", readPath, ownerCookie, organization.ID, "", "", "")
	assert(ownerRead, 200)
	if err := json.Unmarshal(ownerRead.Body.Bytes(), &readState); err != nil || readState.Cursor != 0 || readState.UnreadCount != 1 {
		t.Fatalf("viewer acknowledgement affected owner: %s", ownerRead.Body.String())
	}
	preferencePath := base + "/projects/sample/notification-preference"
	const muteBody = `{"mode":"muted","version":0}`
	assert(serve("POST", preferencePath, viewerCookie, organization.ID, "viewer-mute", muteBody, origin), 200)
	notificationsPath := base + "/workspaces/default/notifications"
	notifications := serve("GET", notificationsPath, viewerCookie, organization.ID, "", "", "")
	assert(notifications, 200)
	var notificationPage commandcenter.WorkspaceNotifications
	if err := json.Unmarshal(notifications.Body.Bytes(), &notificationPage); err != nil || len(notificationPage.Items) != 1 || notificationPage.Items[0].ProjectID != "sample" || notificationPage.Items[0].Mode != commandcenter.NotifyMuted || notificationPage.Items[0].UnreadCount != 0 || notificationPage.Items[0].NotificationCount != 0 {
		t.Fatalf("unexpected viewer notification page: %s", notifications.Body.String())
	}
	ownerNotifications := serve("GET", notificationsPath, ownerCookie, organization.ID, "", "", "")
	assert(ownerNotifications, 200)
	if err := json.Unmarshal(ownerNotifications.Body.Bytes(), &notificationPage); err != nil || len(notificationPage.Items) != 1 || notificationPage.Items[0].Mode != commandcenter.NotifyAll || notificationPage.Items[0].UnreadCount != 1 || notificationPage.Items[0].NotificationCount != 0 {
		t.Fatalf("unexpected owner notification page: %s", ownerNotifications.Body.String())
	}
	retentionPath := base + "/projects/sample/message-retention"
	assert(serve("GET", retentionPath, viewerCookie, organization.ID, "", "", ""), 403)
	assert(serve("GET", retentionPath, ownerCookie, organization.ID, "", "", ""), 200)
	assert(serve("POST", retentionPath, ownerCookie, organization.ID, "policy", `{"retention_days":30,"version":0}`, origin), 200)
	assert(serve("GET", retentionPath+"/candidates", ownerCookie, organization.ID, "", "", ""), 200)
	redactPath := base + "/projects/sample/messages/" + fixtureRecord.ID + "/redact"
	assert(serve("POST", redactPath, viewerCookie, organization.ID, "fixture-redact", `{"reason":"privacy"}`, origin), 403)
	assert(serve("POST", redactPath, ownerCookie, organization.ID, "fixture-redact", `{"reason":"privacy"}`, origin), 200)
	replayMessage := serve("POST", base+"/projects/sample/messages", ownerCookie, organization.ID, "message", fixtureMessage, origin)
	assert(replayMessage, 200)
	var replayRecord commandcenter.Message
	if err := json.Unmarshal(replayMessage.Body.Bytes(), &replayRecord); err != nil || replayRecord.ID != fixtureRecord.ID || replayRecord.RedactedAt == 0 || replayRecord.Text != "" {
		t.Fatalf("redacted replay was not sanitized: %s", replayMessage.Body.String())
	}
	readMessages := serve("GET", base+"/projects/sample/messages", viewerCookie, organization.ID, "", "", "")
	assert(readMessages, 200)
	if strings.Contains(readMessages.Body.String(), "Fixture collaboration note") {
		t.Fatal("redacted content leaked to viewer")
	}

	tokenResponse := serve("POST", base+"/workspaces/default/tokens", ownerCookie, organization.ID, "create-mcp-token", `{"name":"mcp","scopes":["read","task.create","message.send"],"expires_in_days":7}`, origin)
	assert(tokenResponse, 200)
	var ownerToken commandcenter.CreatedAccessToken
	if err := json.Unmarshal(tokenResponse.Body.Bytes(), &ownerToken); err != nil || ownerToken.Secret == "" {
		t.Fatalf("owner MCP token=%+v err=%v", ownerToken, err)
	}
	initialized := mcpCall("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "beego-test", "version": "1"}}, ownerToken.Secret)
	assert(initialized, 200)
	var initializedEnvelope struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(initialized.Body.Bytes(), &initializedEnvelope); err != nil || initializedEnvelope.Result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize=%s err=%v", initialized.Body.String(), err)
	}
	toolCall := func(bearer, name string, arguments any) map[string]any {
		t.Helper()
		response := mcpCall("tools/call", map[string]any{"name": name, "arguments": arguments}, bearer)
		assert(response, 200)
		var envelope struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("tool response=%s err=%v", response.Body.String(), err)
		}
		return envelope.Result
	}
	toolData := func(result map[string]any) map[string]any {
		t.Helper()
		if result["isError"] == true {
			t.Fatalf("tool failed: %+v", result)
		}
		return result["structuredContent"].(map[string]any)
	}
	projects := toolData(toolCall(ownerToken.Secret, "project.list", map[string]any{}))["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("MCP projects=%+v", projects)
	}
	createdByMCP := toolData(toolCall(ownerToken.Secret, "task.create", map[string]any{
		"idempotency_key": "host-mcp-task", "project": "sample", "id": "mcp-host",
		"title": "MCP host task", "objective": "Create through the Beego MCP route",
		"acceptance": "Visible in the graph", "budget": 2,
	}))
	if createdByMCP["id"] != "mcp-host" {
		t.Fatalf("MCP task=%+v", createdByMCP)
	}
	graphResponse = serve("GET", base+"/projects/sample/graph", ownerCookie, organization.ID, "", "", "")
	assert(graphResponse, 200)
	if err := json.Unmarshal(graphResponse.Body.Bytes(), &graph); err != nil || len(graph.Tasks) != 2 {
		t.Fatalf("graph after MCP=%+v err=%v", graph, err)
	}
	viewerTokenResponse := serve("POST", base+"/workspaces/default/tokens", viewerCookie, organization.ID, "create-viewer-token", `{"name":"viewer","scopes":["read","task.create"],"expires_in_days":7}`, origin)
	assert(viewerTokenResponse, 200)
	var viewerToken commandcenter.CreatedAccessToken
	if err := json.Unmarshal(viewerTokenResponse.Body.Bytes(), &viewerToken); err != nil || viewerToken.Secret == "" {
		t.Fatalf("viewer MCP token=%+v err=%v", viewerToken, err)
	}
	if result := toolCall(viewerToken.Secret, "task.create", map[string]any{
		"idempotency_key": "viewer-mcp-task", "project": "sample", "title": "Denied", "objective": "Denied", "acceptance": "Denied", "budget": 1,
	}); result["isError"] != true {
		t.Fatalf("viewer MCP write was not denied: %+v", result)
	}

	// The real Beego route must upgrade through the framework response writer.
	// A missing Started marker would let Beego append an HTTP body to the
	// hijacked connection and break the first frame.
	streamServer := httptest.NewServer(beego.BeeApp.Handlers)
	defer streamServer.Close()
	streamHeader := http.Header{}
	streamHeader.Set("Cookie", viewerCookie.Name+"="+viewerCookie.Value)
	streamHeader.Set("User-Agent", "commandcenter-integration-browser")
	streamEndpoint := "ws" + strings.TrimPrefix(streamServer.URL, "http") + base + "/projects/sample/stream?organization=" + url.QueryEscape(organization.ID) + "&after=0"
	stream, response, err := websocket.DefaultDialer.Dial(streamEndpoint, streamHeader)
	if err != nil {
		body := ""
		if response != nil {
			data, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			body = string(data)
		}
		t.Fatalf("open host stream: %v status=%v body=%s", err, response, body)
	}
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var ready struct {
		Type            string `json:"type"`
		ProtocolVersion string `json:"protocol_version"`
		Cursor          int64  `json:"cursor"`
	}
	if err := stream.ReadJSON(&ready); err != nil || ready.Type != "ready" || ready.ProtocolVersion != commandcenter.ProtocolVersion || ready.Cursor != 0 {
		t.Fatalf("stream ready=%+v err=%v", ready, err)
	}
	assert(serve("POST", base+"/projects/sample/tasks", ownerCookie, organization.ID, "create-live-task", `{"id":"live","title":"Live","objective":"Stream event","acceptance":"Visible","budget":1}`, origin), 200)
	delivered := false
	for index := 0; index < 50 && !delivered; index++ {
		var message struct {
			Type  string `json:"type"`
			Event commandcenter.Event
		}
		if err := stream.ReadJSON(&message); err != nil {
			t.Fatalf("read stream event: %v", err)
		}
		delivered = message.Type == "event" && message.Event.TaskID == "live" && message.Event.Type == "task.created"
	}
	if !delivered {
		t.Fatal("live task event was not streamed through the Beego host route")
	}
	assert(serve("POST", base+"/projects/sample/messages", ownerCookie, organization.ID, "stream-message", `{"message_type":"message.send","text":"Stream this note"}`, origin), 200)
	delivered = false
	for index := 0; index < 50 && !delivered; index++ {
		var message struct {
			Type  string `json:"type"`
			Event commandcenter.Event
		}
		if err := stream.ReadJSON(&message); err != nil {
			t.Fatalf("read stream message event: %v", err)
		}
		delivered = message.Type == "event" && message.Event.Type == "message.sent"
	}
	if !delivered {
		t.Fatal("message event was not streamed through the Beego host route")
	}

	// The token stores the host account incarnation that minted it. Disabling
	// that account must invalidate the token immediately, while membership is
	// still intact, and re-enabling it must restore access: the check re-reads
	// the account instead of trusting a cached session or workspace grant.
	hostDB, err := sql.Open("sqlite3", os.Getenv("dataSourceName"))
	if err != nil {
		t.Fatalf("open host account database: %v", err)
	}
	setForbidden := func(name string, forbidden int) {
		t.Helper()
		if _, err := hostDB.Exec(`UPDATE "user" SET is_forbidden=? WHERE name=?`, forbidden, name); err != nil {
			t.Fatalf("update host account %s: %v", name, err)
		}
	}
	setForbidden("fixture-viewer", 1)
	assert(mcpCall("ping", nil, viewerToken.Secret), 401)
	setForbidden("fixture-viewer", 0)
	assert(mcpCall("ping", nil, viewerToken.Secret), 200)
	if err := hostDB.Close(); err != nil {
		t.Fatal(err)
	}
	revoke, err := json.Marshal(commandcenter.WorkspaceMember{ActorID: viewer["actor_id"], Role: commandcenter.RoleNone})
	if err != nil {
		t.Fatal(err)
	}
	assert(serve("GET", base+"/workspaces/default/mcp-calls/archive?limit=10", ownerCookie, organization.ID, "", "", ""), 200)
	assert(serve("GET", base+"/workspaces/default/mcp-calls/archive?limit=10", viewerCookie, organization.ID, "", "", ""), 403)
	assert(serve("POST", base+"/workspaces/default/members", ownerCookie, organization.ID, "revoke", string(revoke), origin), 200)
	assert(serve("POST", readPath, viewerCookie, organization.ID, "viewer-read-ack", string(ackBody), origin), 403)
	assert(serve("GET", notificationsPath, viewerCookie, organization.ID, "", "", ""), 403)
	assert(serve("POST", preferencePath, viewerCookie, organization.ID, "viewer-mute", muteBody, origin), 403)
	_ = stream.SetReadDeadline(time.Now().Add(6 * time.Second))
	for {
		if _, _, err := stream.ReadMessage(); err != nil {
			var closeErr *websocket.CloseError
			if !errors.As(err, &closeErr) || closeErr.Code != websocket.ClosePolicyViolation {
				t.Fatalf("stream close=%v, want policy violation", err)
			}
			break
		}
	}
	assert(serve("GET", base+"/projects/sample/graph", viewerCookie, organization.ID, "", "", ""), 403)
	assert(mcpCall("ping", nil, viewerToken.Secret), 401)
	// Host-managed inbound webhook + A2A composite endpoints over the real Beego router.
	whResp := serve("POST", base+"/projects/sample/webhooks", ownerCookie, organization.ID, "create-wh", `{"id":"beego-wh","name":"Beego Hook","auth_mode":"bearer_token","allowed_actions":["task.create","message.send"],"max_task_budget":50}`, origin)
	assert(whResp, 200)
	var createdWH commandcenter.CreatedWebhook
	if err := json.Unmarshal(whResp.Body.Bytes(), &createdWH); err != nil || createdWH.Secret == "" {
		t.Fatalf("webhook=%+v err=%v", createdWH, err)
	}
	whReq := httptest.NewRequest(http.MethodPost, origin+commandcenter.WebhookPrefix+"/beego-wh", strings.NewReader(`{"action":"opened","repository":{"full_name":"openagent/host"},"issue":{"number":9,"title":"Host issue","body":"Triggered via Beego","html_url":"https://github.com/openagent/host/issues/9","user":{"login":"alice"}}}`))
	whReq.Header.Set("Content-Type", "application/json")
	whReq.Header.Set("Authorization", "Bearer "+createdWH.Secret)
	whReq.Header.Set("X-GitHub-Event", "issues")
	whReq.Header.Set("X-GitHub-Delivery", "beego-gh-9")
	whRecorder := httptest.NewRecorder()
	beego.BeeApp.Handlers.ServeHTTP(whRecorder, whReq)
	assert(whRecorder, 200)
	var webhookDelivery struct {
		TargetID string `json:"target_id"`
	}
	if err := json.Unmarshal(whRecorder.Body.Bytes(), &webhookDelivery); err != nil || webhookDelivery.TargetID == "" {
		t.Fatalf("webhook delivery body=%s err=%v", whRecorder.Body.String(), err)
	}
	assert(serve("GET", base+"/projects/sample/webhooks/deliveries", ownerCookie, organization.ID, "", "", ""), 200)
	a2aCardReq := httptest.NewRequest(http.MethodGet, origin+commandcenter.A2APrefix+"/agent-card", nil)
	a2aCardReq.Header.Set("Authorization", "Bearer "+ownerToken.Secret)
	a2aCardRecorder := httptest.NewRecorder()
	beego.BeeApp.Handlers.ServeHTTP(a2aCardRecorder, a2aCardReq)
	assert(a2aCardRecorder, 200)
	if !strings.Contains(a2aCardRecorder.Body.String(), `"a2a-draft/1.0"`) {
		t.Fatalf("a2a card=%s", a2aCardRecorder.Body.String())
	}
	a2aTaskReq := httptest.NewRequest(http.MethodGet, origin+commandcenter.A2APrefix+"/tasks/sample/"+webhookDelivery.TargetID, nil)
	a2aTaskReq.Header.Set("Authorization", "Bearer "+ownerToken.Secret)
	a2aTaskRecorder := httptest.NewRecorder()
	beego.BeeApp.Handlers.ServeHTTP(a2aTaskRecorder, a2aTaskReq)
	assert(a2aTaskRecorder, 200)
	if !strings.Contains(a2aTaskRecorder.Body.String(), webhookDelivery.TargetID) {
		t.Fatalf("a2a task=%s", a2aTaskRecorder.Body.String())
	}
	// The attention projection must be reachable over the composite surface too,
	// otherwise a phone or an external agent sees a different "needs a human".
	a2aAttentionReq := httptest.NewRequest(http.MethodGet, origin+commandcenter.A2APrefix+"/projects/sample/attention?limit=20", nil)
	a2aAttentionReq.Header.Set("Authorization", "Bearer "+ownerToken.Secret)
	a2aAttentionRecorder := httptest.NewRecorder()
	beego.BeeApp.Handlers.ServeHTTP(a2aAttentionRecorder, a2aAttentionReq)
	assert(a2aAttentionRecorder, 200)
	if !strings.Contains(a2aAttentionRecorder.Body.String(), `"a2a-draft/1.0"`) || !strings.Contains(a2aAttentionRecorder.Body.String(), `"counts"`) || !strings.Contains(a2aAttentionRecorder.Body.String(), `"side_effects":false`) {
		t.Fatalf("a2a attention=%s", a2aAttentionRecorder.Body.String())
	}
	a2aAttentionBadReq := httptest.NewRequest(http.MethodGet, origin+commandcenter.A2APrefix+"/projects/sample/attention?task=x", nil)
	a2aAttentionBadReq.Header.Set("Authorization", "Bearer "+ownerToken.Secret)
	a2aAttentionBadRecorder := httptest.NewRecorder()
	beego.BeeApp.Handlers.ServeHTTP(a2aAttentionBadRecorder, a2aAttentionBadReq)
	assert(a2aAttentionBadRecorder, 400)
	// Cross-device delivery must be reachable through the same host session as
	// every other mobile surface, and it must stay a pointer feed owned by the
	// human who registered the device.
	device := serve("POST", base+"/workspaces/default/devices", ownerCookie, organization.ID, "register-phone", `{"id":"integration-phone","label":"Integration phone","platform":"mobile"}`, origin)
	assert(device, 200)
	if !strings.Contains(device.Body.String(), `"platform":"mobile"`) || !strings.Contains(device.Body.String(), `"actor_id"`) {
		t.Fatalf("registered device=%s", device.Body.String())
	}
	assert(serve("GET", base+"/workspaces/default/devices", ownerCookie, organization.ID, "", "", ""), 200)
	deliveries := serve("GET", base+"/workspaces/default/devices/integration-phone/deliveries?limit=10", ownerCookie, organization.ID, "", "", "")
	assert(deliveries, 200)
	var feed commandcenter.DeviceDeliveries
	if err := json.Unmarshal(deliveries.Body.Bytes(), &feed); err != nil {
		t.Fatalf("deliveries decode: %v body=%s", err, deliveries.Body.String())
	}
	if feed.SideEffects || feed.DeviceID != "integration-phone" || feed.WorkspaceID != commandcenter.DefaultWorkspace || feed.Items == nil {
		t.Fatalf("deliveries=%s", deliveries.Body.String())
	}
	if len(feed.Items) != feed.Counts.Total {
		t.Fatalf("delivery counts disagree with items: %s", deliveries.Body.String())
	}
	for _, item := range feed.Items {
		if item.Path == "" || item.TaskID == "" || item.Version < 1 {
			t.Fatalf("incomplete delivery=%+v", item)
		}
	}
	assert(serve("GET", base+"/workspaces/default/devices/integration-phone/deliveries?after=1", ownerCookie, organization.ID, "", "", ""), 400)
	assert(serve("GET", base+"/workspaces/default/devices/integration-phone/deliveries", viewerCookie, organization.ID, "", "", ""), 403)
	assert(serve("POST", base+"/workspaces/default/devices/integration-phone/deliveries/ack", ownerCookie, organization.ID, "ack-empty", `{"ids":[]}`, origin), 400)
	assert(serve("POST", base+"/workspaces/default/devices/integration-phone/revoke", ownerCookie, organization.ID, "revoke-phone", `{}`, origin), 200)
	assert(serve("GET", base+"/workspaces/default/devices/integration-phone/deliveries", ownerCookie, organization.ID, "", "", ""), 403)
	assert(serve("POST", base+"/workspaces/default/devices", ownerCookie, organization.ID, "revive-phone", `{"id":"integration-phone","label":"Integration phone","platform":"mobile"}`, origin), 400)
	assert(serve("POST", base+"/projects/sample/webhooks/beego-wh/disable", ownerCookie, organization.ID, "disable-wh", `{}`, origin), 200)
	rotation := serve("POST", base+"/workspaces/default/tokens/"+ownerToken.Token.ID+"/rotate", ownerCookie, organization.ID, "rotate-mcp-token", `{"expires_in_days":7,"grace_seconds":0}`, origin)
	assert(rotation, 200)
	var rotated commandcenter.CreatedAccessToken
	if err := json.Unmarshal(rotation.Body.Bytes(), &rotated); err != nil || rotated.Secret == "" || rotated.Token.ID == ownerToken.Token.ID {
		t.Fatalf("rotated MCP token=%+v err=%v", rotated, err)
	}
	assert(mcpCall("ping", nil, rotated.Secret), 200)
	audit := serve("GET", base+"/workspaces/default/mcp-calls?outcome=ok&limit=10", ownerCookie, organization.ID, "", "", "")
	assert(audit, 200)
	if !strings.Contains(audit.Body.String(), `"tool":"task.create"`) {
		t.Fatalf("MCP audit export missing tool call: %s", audit.Body.String())
	}
	assert(serve("GET", base+"/workspaces/default/mcp-calls", viewerCookie, organization.ID, "", "", ""), 403)
	assert(serve("GET", base+"/workspaces/default/mcp-calls?outcome=drop+table", ownerCookie, organization.ID, "", "", ""), 400)
	revokedToken := serve("POST", base+"/workspaces/default/tokens/"+ownerToken.Token.ID+"/revoke", ownerCookie, organization.ID, "revoke-mcp-token", `{}`, origin)
	assert(revokedToken, 200)
	assert(mcpCall("ping", nil, ownerToken.Secret), 401)
	assert(serve("POST", base+"/projects", ownerCookie, organization.ID, "cross-origin", `{"id":"denied","name":"Denied"}`, "https://unrelated.example"), 403)
	assert(serve("POST", base+"/projects", ownerCookie, organization.ID, "oversized", `{"id":"denied","name":"Denied"}`+strings.Repeat(" ", int(commandcenter.MaxHostBodyBytes)), origin), 413)
	assert(serve("POST", base+"/projects/sample/tasks/notes/claim", ownerCookie, organization.ID, "no-execution", `{}`, origin), 404)
	// The owner's versioned budget command must survive host routing and
	// receipt replay. Neither a revoked viewer nor another origin may use it.
	budgetPath := base + "/projects/sample/tasks/notes/increase-budget"
	const increment = `{"version":1,"delta":2}`
	assert(serve("POST", budgetPath, viewerCookie, organization.ID, "notes-grant", increment, origin), 403)
	assert(serve("POST", budgetPath, ownerCookie, organization.ID, "notes-grant", increment, "https://unrelated.example"), 403)
	// "grant" already authorized a membership change. Reusing it for a
	// different command must conflict even though both are owner actions.
	assert(serve("POST", budgetPath, ownerCookie, organization.ID, "grant", increment, origin), 409)
	for range 2 {
		granted := serve("POST", budgetPath, ownerCookie, organization.ID, "notes-grant", increment, origin)
		assert(granted, 200)
		var task commandcenter.Task
		if err := json.Unmarshal(granted.Body.Bytes(), &task); err != nil || task.ID != "notes" || task.Version != 2 || task.Budget != 7 || task.State != commandcenter.Ready {
			t.Fatalf("budget receipt=%s err=%v", granted.Body.String(), err)
		}
	}
	assert(serve("POST", budgetPath, ownerCookie, organization.ID, "other-grant", increment, origin), 409)
	// Lifecycle commands must be reachable through the real Beego router and
	// session authorization, not only the in-process host handler. Cancelling
	// the fixture project also proves that every non-terminal task is cascaded
	// to cancelled while reads remain available.
	projectCancelled := serve("POST", base+"/projects/sample/cancel", ownerCookie, organization.ID, "cancel-sample", `{"version":1}`, origin)
	assert(projectCancelled, 200)
	var cancelledProject commandcenter.Project
	if err := json.Unmarshal(projectCancelled.Body.Bytes(), &cancelledProject); err != nil || cancelledProject.State != commandcenter.LifecycleCancelled || cancelledProject.Version != 2 {
		t.Fatalf("cancelled project=%s err=%v", projectCancelled.Body.String(), err)
	}
	assert(serve("POST", budgetPath, ownerCookie, organization.ID, "notes-grant", increment, origin), 409)
	assert(serve("POST", base+"/projects/sample/messages", ownerCookie, organization.ID, "cancelled-message", `{"message_type":"message.send","text":"closed"}`, origin), 409)
	assert(serve("POST", base+"/projects/sample/resume", ownerCookie, organization.ID, "resume-cancelled", `{"version":2}`, origin), 409)
	graphResponse = serve("GET", base+"/projects/sample/graph", ownerCookie, organization.ID, "", "", "")
	assert(graphResponse, 200)
	if err := json.Unmarshal(graphResponse.Body.Bytes(), &graph); err != nil {
		t.Fatalf("graph after cancel=%v", err)
	}
	for _, task := range graph.Tasks {
		if task.State != commandcenter.Cancelled {
			t.Fatalf("task %s survived project cancel as %s", task.ID, task.State)
		}
	}
	workspaceCancelled := serve("POST", base+"/workspaces/default/cancel", ownerCookie, organization.ID, "cancel-workspace", `{"version":1}`, origin)
	assert(workspaceCancelled, 200)
	var cancelledWorkspace commandcenter.Workspace
	if err := json.Unmarshal(workspaceCancelled.Body.Bytes(), &cancelledWorkspace); err != nil || cancelledWorkspace.State != commandcenter.LifecycleCancelled || cancelledWorkspace.Version != 2 {
		t.Fatalf("cancelled workspace=%s err=%v", workspaceCancelled.Body.String(), err)
	}
	assert(serve("POST", base+"/projects", ownerCookie, organization.ID, "after-cancel", `{"id":"after","name":"After"}`, origin), 409)
	assert(serve("POST", "/api/signout", viewerCookie, "", "", "{}", origin), 200)
	signedOut := serve("GET", base+"/me", viewerCookie, "", "", "", "")
	if strings.Contains(signedOut.Body.String(), `"actor_id"`) {
		t.Fatal("signed-out session retained Command Center access")
	}
}

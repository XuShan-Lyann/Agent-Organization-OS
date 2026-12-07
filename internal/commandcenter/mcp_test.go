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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mcpPost(t *testing.T, url, secret, body string) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return response, data
}

func mcpRPC(t *testing.T, url, secret, method string, params any) map[string]any {
	t.Helper()
	request := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		request["params"] = params
	}
	body, _ := json.Marshal(request)
	response, data := mcpPost(t, url, secret, string(body))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.StatusCode, data)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	if _, failed := decoded["error"]; failed {
		t.Fatalf("rpc error: %s", data)
	}
	result, ok := decoded["result"].(map[string]any)
	if !ok {
		t.Fatalf("result is not an object: %s", data)
	}
	return result
}

func mcpToolCall(t *testing.T, url, secret, name string, args any) map[string]any {
	t.Helper()
	return mcpRPC(t, url, secret, "tools/call", map[string]any{"name": name, "arguments": args})
}

func mcpToolError(t *testing.T, result map[string]any) string {
	t.Helper()
	if result["isError"] != true {
		t.Fatalf("expected tool error: %+v", result)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("bad content: %+v", result)
	}
	text := content[0].(map[string]any)["text"].(string)
	var body map[string]string
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatal(err)
	}
	return body["error"]
}

func mcpToolData(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	if result["isError"] == true {
		t.Fatalf("tool failed: %+v", result)
	}
	data, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("missing structured content: %+v", result)
	}
	return data
}

func newMCPFixture(t *testing.T) (*Store, *httptest.Server, string) {
	t.Helper()
	s := setup(t)
	created := createToken(t, s, operator, "mcp-token", NewAccessToken{
		Name: "mcp", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate, ScopeMessageSend}, ExpiresInDays: 7,
	})
	server := httptest.NewServer(NewMCPHandler(s))
	t.Cleanup(server.Close)
	return s, server, created.Secret
}

func TestMCPProtocolAndToolList(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	initialized := mcpRPC(t, server.URL, secret, "initialize", map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "1"},
	})
	if initialized["protocolVersion"] != "2025-03-26" {
		t.Fatalf("version=%v", initialized["protocolVersion"])
	}
	info, _ := initialized["serverInfo"].(map[string]any)
	if info["name"] != MCPServerName {
		t.Fatalf("serverInfo=%+v", info)
	}
	if result := mcpRPC(t, server.URL, secret, "ping", nil); len(result) != 0 {
		t.Fatalf("ping=%+v", result)
	}
	tools := mcpRPC(t, server.URL, secret, "tools/list", nil)["tools"].([]any)
	if len(tools) != 21 {
		t.Fatalf("tools=%d", len(tools))
	}

	readOnly := createToken(t, s, operator, "mcp-read", NewAccessToken{
		Name: "read", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	tools = mcpRPC(t, server.URL, readOnly.Secret, "tools/list", nil)["tools"].([]any)
	if len(tools) != 19 {
		t.Fatalf("read-only tools=%d", len(tools))
	}

	response, data := mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if response.StatusCode != http.StatusAccepted || len(data) != 0 {
		t.Fatalf("notification status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `[]`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32700`) {
		t.Fatalf("batch status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `null`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32700`) {
		t.Fatalf("null status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0","id":1,"method":"notifications/initialized"}`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32601`) {
		t.Fatalf("notifications with id status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32600`) {
		t.Fatalf("fractional id status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0","id":1,"method":"unknown"}`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32601`) {
		t.Fatalf("unknown status=%d body=%s", response.StatusCode, data)
	}
	response, _ = mcpPost(t, server.URL, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d", response.StatusCode)
	}
	response, _ = mcpPost(t, server.URL, "ccpat_bad", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status=%d", response.StatusCode)
	}
	response, _ = mcpPost(t, server.URL+"?token="+secret, secret, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("query token status=%d", response.StatusCode)
	}
}

func TestMCPToolsReadAndWorkspaceBoundary(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	task := create(t, s, "mcp-read")
	if _, err := s.CreateWorkspace(ctx, operator, "other", "other", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "other-project", "other", "other-project", "Other project"); err != nil {
		t.Fatal(err)
	}

	if projects := mcpToolData(t, mcpToolCall(t, server.URL, secret, "project.list", map[string]any{}))["projects"].([]any); len(projects) != 1 {
		t.Fatalf("projects=%+v", projects)
	}
	workspace := mcpToolData(t, mcpToolCall(t, server.URL, secret, "workspace.get", map[string]any{}))["workspace"].(map[string]any)
	if workspace["id"] != DefaultWorkspace {
		t.Fatalf("workspace=%+v", workspace)
	}
	graph := mcpToolData(t, mcpToolCall(t, server.URL, secret, "project.graph", map[string]any{"project": "demo"}))
	if len(graph["tasks"].([]any)) != 1 {
		t.Fatalf("graph=%+v", graph)
	}
	read := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.get", map[string]any{"project": "demo", "task": task.ID}))
	if read["id"] != task.ID {
		t.Fatalf("task=%+v", read)
	}
	deliverables := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.deliverables", map[string]any{"project": "demo", "task": task.ID}))
	if _, ok := deliverables["artifacts"].([]any); !ok {
		t.Fatalf("deliverables=%+v", deliverables)
	}
	events := mcpToolData(t, mcpToolCall(t, server.URL, secret, "events.list", map[string]any{"project": "demo", "limit": 10}))["events"].([]any)
	if len(events) == 0 {
		t.Fatal("no events")
	}
	messages := mcpToolData(t, mcpToolCall(t, server.URL, secret, "messages.list", map[string]any{"project": "demo"}))["messages"].([]any)
	if len(messages) != 0 {
		t.Fatalf("messages=%+v", messages)
	}
	if _, err := s.SendMessage(ctx, operator, "mcp-replay-message", "demo", NewMessage{
		Type: "message.send", TaskID: task.ID, Text: "replay probe",
	}); err != nil {
		t.Fatal(err)
	}
	replay := mcpToolData(t, mcpToolCall(t, server.URL, secret, "replay.get", map[string]any{
		"project": "demo", "task": task.ID, "limit": 5,
	}))
	if replay["side_effects"] != false || len(replay["frames"].([]any)) == 0 || len(replay["states"].([]any)) != 1 {
		t.Fatalf("replay=%+v", replay)
	}
	if _, ok := replay["messages"].([]any); !ok {
		t.Fatalf("replay transcript missing: %+v", replay)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "replay.get", map[string]any{"project": "demo", "after": -1})); code != "validation" {
		t.Fatalf("replay cursor code=%s", code)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "replay.get", map[string]any{"project": "demo", "limit": MaxReplayFrames + 1})); code != "validation" {
		t.Fatalf("replay limit code=%s", code)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "replay.get", map[string]any{"project": "other-project"})); code != "not_found" {
		t.Fatalf("replay cross-workspace code=%s", code)
	}
	traces := mcpToolData(t, mcpToolCall(t, server.URL, secret, "traces.get", map[string]any{"project": "demo", "limit": 5}))
	if traces["side_effects"] != false {
		t.Fatalf("traces=%+v", traces)
	}
	metrics := mcpToolData(t, mcpToolCall(t, server.URL, secret, "metrics.get", map[string]any{"project": "demo"}))
	if metrics["side_effects"] != false {
		t.Fatalf("metrics=%+v", metrics)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "traces.get", map[string]any{"project": "demo", "limit": MaxExportSpans + 1})); code != "validation" {
		t.Fatalf("trace limit code=%s", code)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "project.graph", map[string]any{"project": "other-project"})); code != "not_found" {
		t.Fatalf("cross-workspace code=%s", code)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "task.get", map[string]any{"project": "demo", "task": task.ID, "extra": true})); code != "validation" {
		t.Fatalf("unknown arg code=%s", code)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "not.a.tool", map[string]any{})); code != "unknown_tool" {
		t.Fatalf("unknown tool code=%s", code)
	}
}

func TestMCPToolWritesScopesAndAudit(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	taskArgs := map[string]any{
		"idempotency_key": "mcp-create-1",
		"project":         "demo",
		"id":              "mcp-task",
		"title":           "MCP task",
		"objective":       "Create through MCP",
		"acceptance":      "MCP response matches",
		"budget":          10,
	}
	created := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.create", taskArgs))
	if created["id"] != "mcp-task" {
		t.Fatalf("created=%+v", created)
	}
	replay := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.create", taskArgs))
	if replay["id"] != created["id"] {
		t.Fatalf("replay=%+v", replay)
	}
	changed := make(map[string]any, len(taskArgs))
	for key, value := range taskArgs {
		changed[key] = value
	}
	changed["title"] = "different"
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "task.create", changed)); code != "conflict" {
		t.Fatalf("changed payload code=%s", code)
	}

	messageArgs := map[string]any{
		"idempotency_key": "mcp-message-1",
		"project":         "demo",
		"message_type":    "message.send",
		"text":            "hello from MCP",
	}
	sent := mcpToolData(t, mcpToolCall(t, server.URL, secret, "message.send", messageArgs))
	if sent["message_id"] == "" {
		t.Fatalf("message=%+v", sent)
	}
	if replay := mcpToolData(t, mcpToolCall(t, server.URL, secret, "message.send", messageArgs)); replay["message_id"] != sent["message_id"] {
		t.Fatalf("message replay=%+v", replay)
	}

	readOnly := createToken(t, s, operator, "mcp-read-write", NewAccessToken{
		Name: "read", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	if code := mcpToolError(t, mcpToolCall(t, server.URL, readOnly.Secret, "task.create", map[string]any{
		"idempotency_key": "readonly-create", "project": "demo", "title": "x", "objective": "x", "acceptance": "x", "budget": 1,
	})); code != "authorization" {
		t.Fatalf("scope code=%s", code)
	}

	viewer := secondHuman(t, s, "mcp-viewer", RoleViewer)
	viewerToken := createToken(t, s, viewer, "mcp-viewer-token", NewAccessToken{
		Name: "viewer", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate}, ExpiresInDays: 7,
	})
	if code := mcpToolError(t, mcpToolCall(t, server.URL, viewerToken.Secret, "task.create", map[string]any{
		"idempotency_key": "viewer-create", "project": "demo", "title": "x", "objective": "x", "acceptance": "x", "budget": 1,
	})); code != "authorization" {
		t.Fatalf("viewer write code=%s", code)
	}

	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) < 6 {
		t.Fatalf("calls=%d err=%v", len(calls), err)
	}
	var ok, failed int
	for _, call := range calls {
		if call.Outcome == "ok" {
			ok++
		}
		if call.Outcome == "error" && call.ErrorCode == "authorization" {
			failed++
		}
	}
	if ok < 4 || failed < 2 {
		t.Fatalf("audit ok=%d denied=%d calls=%+v", ok, failed, calls)
	}
}

func TestMCPAuditUsesOnlyAuthorizedProject(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	if _, err := s.CreateWorkspace(ctx, operator, "audit-other", "audit-other", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "audit-project", "audit-other", "audit-project", "Other project"); err != nil {
		t.Fatal(err)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "project.graph", map[string]any{"project": "audit-project"})); code != "not_found" {
		t.Fatalf("cross-workspace code=%s", code)
	}
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) == 0 || calls[0].ProjectID != "" || calls[0].Tool != "project.graph" || calls[0].ErrorCode != "not_found" {
		t.Fatalf("unauthorized project leaked into audit: %+v err=%v", calls, err)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "not.a.tool", map[string]any{})); code != "unknown_tool" {
		t.Fatalf("unknown tool code=%s", code)
	}
	calls, err = s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) == 0 || calls[0].Tool != "unknown_tool" || calls[0].Outcome != "error" {
		t.Fatalf("unknown tool not audited: %+v err=%v", calls, err)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "project.graph", map[string]any{"project": map[string]any{"$ne": "demo"}})); code != "validation" {
		t.Fatalf("malformed project code=%s", code)
	}
	calls, err = s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) == 0 || calls[0].ProjectID != "" || calls[0].Tool != "project.graph" {
		t.Fatalf("malformed project audit=%+v err=%v", calls, err)
	}
}

func TestMCPDerivedTaskIDIsActorScoped(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	other := secondHuman(t, s, "mcp-actor", RoleOperator)
	otherToken := createToken(t, s, other, "mcp-actor-token", NewAccessToken{
		Name: "other", Scopes: []AccessTokenScope{ScopeRead, ScopeTaskCreate}, ExpiresInDays: 7,
	})
	args := map[string]any{
		"idempotency_key": "same-key", "project": "demo",
		"title": "same", "objective": "same", "acceptance": "same", "budget": 1,
	}
	first := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.create", args))
	second := mcpToolData(t, mcpToolCall(t, server.URL, otherToken.Secret, "task.create", args))
	if first["id"] == "" || second["id"] == "" || first["id"] == second["id"] {
		t.Fatalf("derived ids collided: first=%+v second=%+v", first, second)
	}
}

func TestMCPRateLimit(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	fixed := time.Now()
	s.now = func() time.Time { return fixed }
	for i := 0; i < MCPRateLimit; i++ {
		mcpRPC(t, server.URL, secret, "ping", nil)
	}
	response, data := mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d body=%s", response.StatusCode, data)
	}
	if response.Header.Get("Retry-After") != "60" {
		t.Fatalf("retry-after=%q", response.Header.Get("Retry-After"))
	}
}

func TestMCPTransportBoundaries(t *testing.T) {
	_, server, secret := newMCPFixture(t)
	request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("get status=%v err=%v", response.StatusCode, err)
	}
	_ = response.Body.Close()

	request, _ = http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("Content-Type", "text/plain")
	response, err = http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("content type status=%v err=%v", response.StatusCode, err)
	}
	_ = response.Body.Close()

	large := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":%q}}`, strings.Repeat("a", int(MaxHostBodyBytes)))
	response, data := mcpPost(t, server.URL, secret, large)
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("large status=%d body=%s", response.StatusCode, data)
	}
	response, data = mcpPost(t, server.URL, secret, `{"jsonrpc":"2.0"`)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(data), `"code":-32700`) {
		t.Fatalf("bad json status=%d body=%s", response.StatusCode, data)
	}
}

func TestMCPTaskCreateDependencyGates(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	root := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.create", map[string]any{
		"idempotency_key": "mcp-gate-root",
		"project":         "demo",
		"id":              "mcp-gate-root",
		"title":           "Gate Root",
		"objective":       "Run primary branch",
		"acceptance":      "Finished or cancelled",
		"budget":          10,
	}))
	fallback := mcpToolData(t, mcpToolCall(t, server.URL, secret, "task.create", map[string]any{
		"idempotency_key": "mcp-gate-fallback",
		"project":         "demo",
		"id":              "mcp-gate-fallback",
		"title":           "Gate Fallback",
		"objective":       "Handle cancelled primary",
		"acceptance":      "Activated on cancellation",
		"budget":          10,
		"max_rounds":      4,
		"dependency_gates": []map[string]any{
			{"depends_on": "mcp-gate-root", "condition": "on_cancelled"},
		},
	}))
	if fallback["state"] != string(Blocked) {
		t.Fatalf("fallback initial state=%v, want %s", fallback["state"], Blocked)
	}
	if int(fallback["max_rounds"].(float64)) != 4 {
		t.Fatalf("fallback max_rounds=%v, want 4", fallback["max_rounds"])
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "task.create", map[string]any{
		"idempotency_key": "mcp-gate-invalid",
		"project":         "demo",
		"id":              "mcp-gate-invalid",
		"title":           "Bad Gate",
		"objective":       "Reject unknown condition",
		"acceptance":      "Rejected",
		"budget":          5,
		"dependency_gates": []map[string]any{
			{"depends_on": "mcp-gate-root", "condition": "on_bogus"},
		},
	})); code != "validation" {
		t.Fatalf("invalid condition error code=%q, want validation", code)
	}
	rootVersion := int64(root["version"].(float64))
	if _, err := s.Cancel(ctx, operator, "mcp-gate-root-cancel", "demo", "mcp-gate-root", Versioned{Version: rootVersion}); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.GetTask(ctx, operator, "demo", "mcp-gate-fallback")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.State != Ready {
		t.Fatalf("fallback state after root cancel=%s, want %s", loaded.State, Ready)
	}
}

func TestMCPReadOnlyDiagnosticsToolsAndCLI(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "mcp-diag-create", "demo", NewTask{
		ID:         "mcp-diag-task",
		Title:      "MCP Diagnostics Task",
		Objective:  "Verify read-only MCP diagnostics parity",
		Acceptance: "Objective evidence only",
		Budget:     12,
		Verifier: &VerifierSpec{
			RequireArtifactContent: true,
			MinArtifactBytes:       4,
			RequiredEvidenceTerms:  []string{"checks:green"},
		},
	}))
	running := start(t, s, created)
	payload := []byte("mcp-diagnostic-artifact")
	submitted := submitCustomResult(t, s, "mcp-diag-submit", running, payload, "checks:green")
	_ = mustReceipt(t)(s.AttachArtifactContent(ctx, mock, "mcp-diag-attach", "demo", submitted.ID, submitted.ArtifactVersion, ArtifactContentUpload{
		Hash:    submitted.ArtifactHash,
		Content: payload,
	}))
	ver, err := s.VerifyTask(ctx, operator, "mcp-diag-verify", "demo", submitted.ID, VerifyTaskInput{
		Version:         submitted.Version,
		ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash:    submitted.ArtifactHash,
	})
	if err != nil || !ver.Passed {
		t.Fatalf("VerifyTask=%+v err=%v", ver, err)
	}

	readOnly := createToken(t, s, operator, "mcp-diag-read", NewAccessToken{
		Name: "diag-read", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	beforeEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	beforeEvents = must(t, beforeEvents, err)

	facts := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "task.facts", map[string]any{
		"project": "demo",
		"task":    submitted.ID,
	}))
	if facts["project_id"] != "demo" || facts["task_id"] != submitted.ID || facts["side_effects"] != false {
		t.Fatalf("unexpected task.facts=%+v", facts)
	}
	if _, ok := facts["agent_claims"].(map[string]any); !ok {
		t.Fatalf("task.facts missing agent_claims tier: %+v", facts)
	}
	if _, ok := facts["harness_events"].(map[string]any); !ok {
		t.Fatalf("task.facts missing harness_events tier: %+v", facts)
	}
	if _, ok := facts["objective_evidence"].(map[string]any); !ok {
		t.Fatalf("task.facts missing objective_evidence tier: %+v", facts)
	}

	stats := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "capability_stats.get", map[string]any{
		"project": "demo",
	}))
	if stats["project_id"] != "demo" || stats["side_effects"] != false || stats["authority"] != "diagnostic_only_non_authoritative" || stats["untrusted_claims_excluded"] != true {
		t.Fatalf("unexpected capability_stats.get=%+v", stats)
	}

	recovery := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "recovery_evidence.get", map[string]any{
		"project": "demo",
		"task":    submitted.ID,
	}))
	if recovery["task_state"] != string(submitted.State) || recovery["verified"] != true || recovery["artifact_hash"] != submitted.ArtifactHash {
		t.Fatalf("unexpected recovery_evidence.get=%+v", recovery)
	}
	for _, forbidden := range []string{"context_text", "file_snapshot", "agent_claim_in_objective"} {
		if _, leaked := recovery[forbidden]; leaked {
			t.Fatalf("recovery_evidence.get leaked %q: %+v", forbidden, recovery)
		}
	}

	// Extra arguments must fail validation before hitting the store.
	if code := mcpToolError(t, mcpToolCall(t, server.URL, readOnly.Secret, "task.facts", map[string]any{
		"project": "demo",
		"task":    submitted.ID,
		"extra":   true,
	})); code != "validation" {
		t.Fatalf("unknown field code=%q, want validation", code)
	}

	// Cross-workspace project lookup must return not_found and keep audited project empty.
	if _, err := s.CreateWorkspace(ctx, operator, "diag-other-ws", "diag-other-ws", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "diag-other-proj", "diag-other-ws", "diag-other-proj", "Other project"); err != nil {
		t.Fatal(err)
	}
	if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, "capability_stats.get", map[string]any{"project": "diag-other-proj"})); code != "not_found" {
		t.Fatalf("cross-workspace capability_stats.get code=%q, want not_found", code)
	}
	calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
	if err != nil || len(calls) == 0 || calls[0].ProjectID != "" || calls[0].Tool != "capability_stats.get" {
		t.Fatalf("unauthorized capability_stats.get leaked into audit: %+v err=%v", calls, err)
	}

	afterEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	afterEvents = must(t, afterEvents, err)
	if len(afterEvents) != len(beforeEvents) {
		t.Fatalf("read-only MCP diagnostic tools mutated event log: before=%d after=%d", len(beforeEvents), len(afterEvents))
	}

	// Verify ccctl CLI read-only diagnostic subcommands delegate cleanly to MCP.
	getenv := func(key string) string {
		switch key {
		case "CC_BASE_URL":
			return server.URL
		case "CC_TOKEN":
			return readOnly.Secret
		default:
			return ""
		}
	}
	var stdout, stderr strings.Builder
	if code := RunCLI(ctx, []string{"facts", "--project", "demo", "--task", submitted.ID}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli facts failed (%d): %s", code, stderr.String())
	}
	var cliFacts TaskFactModel
	if err := json.Unmarshal([]byte(stdout.String()), &cliFacts); err != nil || cliFacts.TaskID != submitted.ID || cliFacts.SideEffects {
		t.Fatalf("cli facts=%s err=%v", stdout.String(), err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"capability-stats", "--project", "demo"}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli capability-stats failed (%d): %s", code, stderr.String())
	}
	var cliStats ProjectCapabilityReport
	if err := json.Unmarshal([]byte(stdout.String()), &cliStats); err != nil || cliStats.Authority != "diagnostic_only_non_authoritative" || cliStats.SideEffects {
		t.Fatalf("cli capability-stats=%s err=%v", stdout.String(), err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"recovery-evidence", "--project", "demo", "--task", submitted.ID}, getenv, &stdout, &stderr, server.Client()); code != 0 {
		t.Fatalf("cli recovery-evidence failed (%d): %s", code, stderr.String())
	}
	var cliRecovery RecoveryEvidencePoint
	if err := json.Unmarshal([]byte(stdout.String()), &cliRecovery); err != nil || !cliRecovery.Verified || cliRecovery.ArtifactHash != submitted.ArtifactHash {
		t.Fatalf("cli recovery-evidence=%s err=%v", stdout.String(), err)
	}
}

func TestCCCTLReadMCPParity(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	created := mustTask(t)(s.CreateTask(ctx, operator, "ccctl-parity-create", "demo", NewTask{
		ID:         "ccctl-parity-task",
		Title:      "CCCTL Read Parity",
		Objective:  "Verify remaining MCP read subcommands",
		Acceptance: "Zero side effects across CLI read commands",
		Budget:     10,
	}))
	if _, err := s.SendMessage(ctx, operator, "ccctl-parity-msg", "demo", NewMessage{
		TaskID: created.ID,
		Type:   MessageSend,
		Text:   "Parity check note",
	}); err != nil {
		t.Fatal(err)
	}

	readOnly := createToken(t, s, operator, "ccctl-parity-read", NewAccessToken{
		Name: "parity-read", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	getenv := func(key string) string {
		switch key {
		case "CC_BASE_URL":
			return server.URL
		case "CC_TOKEN":
			if secret != "" {
				return readOnly.Secret
			}
			return ""
		default:
			return ""
		}
	}

	var stdout, stderr strings.Builder
	runJSON := func(args ...string) map[string]any {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := RunCLI(ctx, args, getenv, &stdout, &stderr, server.Client()); code != 0 {
			t.Fatalf("RunCLI(%v) failed (%d): %s", args, code, stderr.String())
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
			t.Fatalf("RunCLI(%v) bad json=%s err=%v", args, stdout.String(), err)
		}
		return out
	}

	deliv := runJSON("deliverables", "--project", "demo", "--task", created.ID)
	if _, ok := deliv["artifacts"].([]any); !ok {
		t.Fatalf("deliverables=%+v", deliv)
	}
	msgs := runJSON("messages", "--project", "demo", "--task", created.ID, "--limit", "10")
	if items, ok := msgs["messages"].([]any); !ok || len(items) == 0 {
		t.Fatalf("messages=%+v", msgs)
	}
	replay := runJSON("replay", "--project", "demo", "--task", created.ID, "--limit", "10")
	if replay["side_effects"] != false {
		t.Fatalf("replay=%+v", replay)
	}
	traces := runJSON("traces", "--project", "demo", "--limit", "10")
	if traces["side_effects"] != false {
		t.Fatalf("traces=%+v", traces)
	}
	metrics := runJSON("metrics", "--project", "demo")
	if metrics["side_effects"] != false {
		t.Fatalf("metrics=%+v", metrics)
	}
	attention := runJSON("attention", "--project", "demo", "--limit", "10")
	if attention["side_effects"] != false {
		t.Fatalf("attention=%+v", attention)
	}
}

func TestMCPPhase7ReadOnlyToolsAndCLI(t *testing.T) {
	s, server, secret := newMCPFixture(t)
	if _, err := s.CreateAgent(ctx, operator, "p7-agent-2", DefaultWorkspace, "mock-2", "Secondary harness"); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	if err := s.RegisterMock(ctx, operator, "p7-reg-mock-2", "demo", "mock-2"); err != nil {
		t.Fatalf("RegisterMock: %v", err)
	}
	adapterA, _ := registerNamedLocalAdapter(t, s, "p7-adapter-a")
	adapterB, _ := registerNamedLocalAdapter(t, s, "p7-adapter-b")
	if _, err := s.db.Exec(
		`UPDATE cc_adapter SET credential_ref=? WHERE tenant_id=? AND workspace_id=? AND id=?`,
		"secret-ref-do-not-leak", operator.TenantID, DefaultWorkspace, adapterA.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindAgentRuntime(ctx, operator, "p7-bind-1", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		ActiveAdapterID: adapterA.ID, AllowedAdapters: []string{adapterA.ID},
	}); err != nil {
		t.Fatalf("BindAgentRuntime 1: %v", err)
	}
	if _, err := s.BindAgentRuntime(ctx, operator, "p7-bind-2", DefaultWorkspace, "mock-2", BindAgentRuntimeInput{
		ActiveAdapterID: adapterB.ID, AllowedAdapters: []string{adapterB.ID},
	}); err != nil {
		t.Fatalf("BindAgentRuntime 2: %v", err)
	}

	task := start(t, s, create(t, s, "p7-mcp-task"))
	if _, err := s.HandoffExecution(ctx, operator, "p7-handoff", "demo", task.ID, HarnessHandoffInput{
		Version:         task.Version,
		TargetActor:     "mock-2",
		TargetAdapterID: adapterB.ID,
		Reason:          "Verify MCP read-only handoff projection",
	}); err != nil {
		t.Fatalf("HandoffExecution: %v", err)
	}

	if _, err := s.UpsertTenantPolicy(ctx, operator, "p7-pol-1", NewTenantPolicy{
		ID: "pol-p7", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate,
		Effect: PolicyEffectAllow, MaxBudgetCents: 500, Priority: 100,
	}); err != nil {
		t.Fatalf("UpsertTenantPolicy: %v", err)
	}
	if _, err := s.CreateOrgProposal(ctx, operator, "p7-prop-1", DefaultWorkspace, NewOrgProposal{
		ID: "prop-p7", Kind: OrgProposalKindTenantPolicy, ProjectID: "demo",
		AdvisoryCode: "high_rework_rate", StatisticsVersion: CapabilityStatisticsVersion,
		TargetID: "pol-p7-next", Summary: "Cap task creation budget",
		Policy: &NewTenantPolicy{
			ID: "pol-p7-next", WorkspaceID: DefaultWorkspace, Action: PolicyActionTaskCreate,
			Effect: PolicyEffectAllow, MaxBudgetCents: 250,
		},
	}); err != nil {
		t.Fatalf("CreateOrgProposal: %v", err)
	}
	role := okVal[AgentRole](t)(s.CreateRole(ctx, operator, "p7-role-1", DefaultWorkspace, NewAgentRole{
		ID: "p7-planner", Name: "Planner", Objective: "Planning fixture", MaxBudget: 200,
	}))
	team := okVal[Team](t)(s.CreateTeam(ctx, operator, "p7-team-1", DefaultWorkspace, NewTeam{
		ID: "team-p7", Name: "Phase 7 Team",
	}))
	active := true
	if _, err := s.SetTeamAssignment(ctx, operator, "p7-assign-1", DefaultWorkspace, team.ID, SetTeamAssignmentInput{
		ProjectID: "demo", AgentID: mock.ActorID, RoleID: role.ID, Active: &active,
	}); err != nil {
		t.Fatalf("SetTeamAssignment: %v", err)
	}

	readOnly := createToken(t, s, operator, "mcp-p7-read", NewAccessToken{
		Name: "p7-read", Scopes: []AccessTokenScope{ScopeRead}, ExpiresInDays: 7,
	})
	beforeEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	beforeEvents = must(t, beforeEvents, err)

	ideAll := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "ide_workspace.get", map[string]any{
		"project": "demo",
	}))
	if ideAll["side_effects"] != false || ideAll["workspace_id"] != DefaultWorkspace {
		t.Fatalf("unexpected ide_workspace.get header=%+v", ideAll)
	}
	if proj, ok := ideAll["project"].(map[string]any); !ok || proj["id"] != "demo" {
		t.Fatalf("unexpected ide_workspace.get project=%+v", ideAll["project"])
	}
	ideTask := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "ide_workspace.get", map[string]any{
		"project": "demo",
		"task":    task.ID,
	}))
	if ideTask["task_id"] != task.ID || ideTask["side_effects"] != false {
		t.Fatalf("unexpected filtered ide_workspace.get=%+v", ideTask)
	}
	for _, key := range []string{"graph", "scoped_artifacts", "transcripts", "adapters", "executions", "harness_handoffs"} {
		if _, ok := ideTask[key]; !ok {
			t.Fatalf("ide_workspace.get missing %q: %+v", key, ideTask)
		}
	}
	adapters, _ := ideTask["adapters"].([]any)
	if len(adapters) == 0 {
		t.Fatalf("expected adapters in ide_workspace.get")
	}
	for _, item := range adapters {
		adp, _ := item.(map[string]any)
		if ref, _ := adp["credential_ref"].(string); ref != "" {
			t.Fatalf("ide_workspace.get leaked credential_ref: %+v", adp)
		}
	}

	matrix := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "team_matrix.get", map[string]any{}))
	if matrix["side_effects"] != false || matrix["authority"] != TeamMatrixAuthority || matrix["workspace_id"] != DefaultWorkspace {
		t.Fatalf("unexpected team_matrix.get=%+v", matrix)
	}
	if teams, _ := matrix["teams"].([]any); len(teams) != 1 {
		t.Fatalf("unexpected teams=%+v", matrix["teams"])
	}
	if assigns, _ := matrix["assignments"].([]any); len(assigns) != 1 {
		t.Fatalf("unexpected assignments=%+v", matrix["assignments"])
	}

	pols := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "policies.list", map[string]any{}))
	if pols["side_effects"] != false || pols["workspace_id"] != DefaultWorkspace {
		t.Fatalf("unexpected policies.list=%+v", pols)
	}
	if items, _ := pols["policies"].([]any); len(items) != 1 {
		t.Fatalf("unexpected policies=%+v", pols["policies"])
	}

	props := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "org_proposals.list", map[string]any{}))
	if props["side_effects"] != false || props["workspace_id"] != DefaultWorkspace {
		t.Fatalf("unexpected org_proposals.list=%+v", props)
	}
	if items, _ := props["proposals"].([]any); len(items) != 1 {
		t.Fatalf("unexpected proposals=%+v", props["proposals"])
	}

	handoffs := mcpToolData(t, mcpToolCall(t, server.URL, readOnly.Secret, "harness_handoffs.list", map[string]any{
		"project": "demo",
		"task":    task.ID,
	}))
	if handoffs["side_effects"] != false || handoffs["project_id"] != "demo" || handoffs["task_id"] != task.ID {
		t.Fatalf("unexpected harness_handoffs.list=%+v", handoffs)
	}
	hoffItems, _ := handoffs["handoffs"].([]any)
	if len(hoffItems) != 1 {
		t.Fatalf("expected 1 handoff, got %+v", handoffs["handoffs"])
	}
	firstHoff, _ := hoffItems[0].(map[string]any)
	checkpoint, _ := firstHoff["checkpoint"].(map[string]any)
	for _, forbidden := range []string{"context_text", "file_snapshot", "agent_claim_in_objective", "execution_lease_id", "control_lease_id", "lease_id"} {
		if _, leaked := checkpoint[forbidden]; leaked {
			t.Fatalf("harness_handoffs.list leaked %q in checkpoint: %+v", forbidden, checkpoint)
		}
	}

	// Negative validation checks: unknown fields and invalid task IDs fail closed.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"ide_workspace.get", map[string]any{"project": "demo", "extra": true}},
		{"ide_workspace.get", map[string]any{"project": "demo", "task": "bad id"}},
		{"team_matrix.get", map[string]any{"extra": true}},
		{"policies.list", map[string]any{"extra": true}},
		{"org_proposals.list", map[string]any{"extra": true}},
		{"harness_handoffs.list", map[string]any{"project": "demo", "task": task.ID, "extra": true}},
	} {
		if code := mcpToolError(t, mcpToolCall(t, server.URL, readOnly.Secret, tc.tool, tc.args)); code != "validation" {
			t.Fatalf("%s(%+v) code=%q, want validation", tc.tool, tc.args, code)
		}
	}

	// Cross-workspace project reads return not_found and keep audited project empty.
	if _, err := s.CreateWorkspace(ctx, operator, "p7-other-ws", "p7-other-ws", "Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectInWorkspace(ctx, operator, "p7-other-proj", "p7-other-ws", "p7-other-proj", "Other project"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"ide_workspace.get", map[string]any{"project": "p7-other-proj"}},
		{"harness_handoffs.list", map[string]any{"project": "p7-other-proj", "task": task.ID}},
	} {
		if code := mcpToolError(t, mcpToolCall(t, server.URL, secret, tc.tool, tc.args)); code != "not_found" {
			t.Fatalf("cross-workspace %s code=%q, want not_found", tc.tool, code)
		}
		calls, err := s.MCPCalls(ctx, operator, DefaultWorkspace)
		if err != nil || len(calls) == 0 || calls[0].ProjectID != "" || calls[0].Tool != tc.tool {
			t.Fatalf("unauthorized %s leaked into audit: %+v err=%v", tc.tool, calls, err)
		}
	}

	afterEvents, err := s.Events(ctx, operator, "demo", 0, 200)
	afterEvents = must(t, afterEvents, err)
	if len(afterEvents) != len(beforeEvents) {
		t.Fatalf("read-only Phase 7 MCP tools mutated event log: before=%d after=%d", len(beforeEvents), len(afterEvents))
	}

	// Verify ccctl CLI subcommands delegate cleanly to MCP.
	getenv := func(key string) string {
		switch key {
		case "CC_BASE_URL":
			return server.URL
		case "CC_TOKEN":
			return readOnly.Secret
		default:
			return ""
		}
	}
	var stdout, stderr strings.Builder
	runJSON := func(args ...string) map[string]any {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := RunCLI(ctx, args, getenv, &stdout, &stderr, server.Client()); code != 0 {
			t.Fatalf("RunCLI(%v) failed (%d): %s", args, code, stderr.String())
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
			t.Fatalf("RunCLI(%v) bad json=%s err=%v", args, stdout.String(), err)
		}
		return out
	}

	if got := runJSON("ide-workspace", "--project", "demo", "--task", task.ID); got["side_effects"] != false || got["task_id"] != task.ID {
		t.Fatalf("cli ide-workspace=%+v", got)
	}
	if got := runJSON("ide-workspace", "--project", "demo"); got["side_effects"] != false {
		t.Fatalf("cli ide-workspace unfiltered=%+v", got)
	}
	if got := runJSON("team-matrix"); got["side_effects"] != false || got["authority"] != TeamMatrixAuthority {
		t.Fatalf("cli team-matrix=%+v", got)
	}
	if got := runJSON("policies"); got["side_effects"] != false || got["workspace_id"] != DefaultWorkspace {
		t.Fatalf("cli policies=%+v", got)
	}
	if got := runJSON("org-proposals"); got["side_effects"] != false || got["workspace_id"] != DefaultWorkspace {
		t.Fatalf("cli org-proposals=%+v", got)
	}
	if got := runJSON("harness-handoffs", "--project", "demo", "--task", task.ID); got["side_effects"] != false || got["task_id"] != task.ID {
		t.Fatalf("cli harness-handoffs=%+v", got)
	}
}

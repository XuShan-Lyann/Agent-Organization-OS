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
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Client is a lightweight API client for the Command Center MCP and A2A
// composite team endpoints using a workspace-scoped ccpat_ bearer token.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// MaxClientResponseBytes bounds HTTP responses read by Client so oversized
// replies fail explicitly instead of silently truncating JSON.
const MaxClientResponseBytes = 4 << 20

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

func (c *Client) baseURL() (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("invalid base URL: %q", c.BaseURL)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("base URL must not contain userinfo")
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", fmt.Errorf("non-loopback base URL must use https")
	}
	return trimmed, nil
}

func (c *Client) CallMCP(ctx context.Context, tool string, args any) (json.RawMessage, error) {
	base, err := c.baseURL()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	})
	if err != nil {
		return nil, err
	}
	raw, status, err := c.do(ctx, http.MethodPost, base+MCPPath, body, "")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("mcp http %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var rpc struct {
		Result struct {
			StructuredContent json.RawMessage `json:"structuredContent"`
			Content           []mcpContent    `json:"content"`
			IsError           bool            `json:"isError"`
		} `json:"result"`
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return nil, err
	}
	if rpc.Error != nil {
		return nil, fmt.Errorf("rpc error %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	if rpc.Result.IsError {
		if len(rpc.Result.Content) > 0 {
			return nil, fmt.Errorf("tool error: %s", rpc.Result.Content[0].Text)
		}
		return nil, fmt.Errorf("tool error")
	}
	return rpc.Result.StructuredContent, nil
}

func (c *Client) GetAgentCard(ctx context.Context) (AgentCard, error) {
	base, err := c.baseURL()
	if err != nil {
		return AgentCard{}, err
	}
	raw, status, err := c.do(ctx, http.MethodGet, base+A2APrefix+"/agent-card", nil, "")
	if err != nil {
		return AgentCard{}, err
	}
	if status != http.StatusOK {
		return AgentCard{}, fmt.Errorf("a2a http %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var card AgentCard
	return card, json.Unmarshal(raw, &card)
}

func (c *Client) CreateCompositeTask(ctx context.Context, project, key string, in NewTask) (CompositeTaskCreated, error) {
	base, err := c.baseURL()
	if err != nil {
		return CompositeTaskCreated{}, err
	}
	payload := map[string]any{
		"project":      project,
		"title":        in.Title,
		"objective":    in.Objective,
		"acceptance":   in.Acceptance,
		"dependencies": in.Dependencies,
		"budget":       in.Budget,
	}
	if in.ID != "" {
		payload["id"] = in.ID
	}
	if len(in.DependencyGates) > 0 {
		payload["dependency_gates"] = in.DependencyGates
	}
	if in.MaxRounds != 0 {
		payload["max_rounds"] = in.MaxRounds
	}
	if in.Draft {
		payload["draft"] = true
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return CompositeTaskCreated{}, err
	}
	raw, status, err := c.do(ctx, http.MethodPost, base+A2APrefix+"/tasks", body, key)
	if err != nil {
		return CompositeTaskCreated{}, err
	}
	if status != http.StatusOK {
		return CompositeTaskCreated{}, fmt.Errorf("a2a http %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out CompositeTaskCreated
	return out, json.Unmarshal(raw, &out)
}

func (c *Client) GetCompositeTask(ctx context.Context, project, task string) (CompositeTaskStatus, error) {
	base, err := c.baseURL()
	if err != nil {
		return CompositeTaskStatus{}, err
	}
	if !validID(project) || !validID(task) {
		return CompositeTaskStatus{}, ErrInvalid
	}
	raw, status, err := c.do(ctx, http.MethodGet, base+A2APrefix+"/tasks/"+url.PathEscape(project)+"/"+url.PathEscape(task), nil, "")
	if err != nil {
		return CompositeTaskStatus{}, err
	}
	if status != http.StatusOK {
		return CompositeTaskStatus{}, fmt.Errorf("a2a http %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out CompositeTaskStatus
	return out, json.Unmarshal(raw, &out)
}

// GetCompositeReplay reads a bounded A2A replay window. It is a GET with no
// idempotency key and never starts work or moves a durable cursor.
func (c *Client) GetCompositeReplay(ctx context.Context, project string, in ReplayRequest) (CompositeReplay, error) {
	base, err := c.baseURL()
	if err != nil {
		return CompositeReplay{}, err
	}
	if !validID(project) || in.After < 0 || in.Through < 0 || in.MessageAfter < 0 || in.MessageThrough < 0 ||
		in.Task != "" && !validID(in.Task) || in.Limit < 0 || in.Limit > MaxReplayFrames {
		return CompositeReplay{}, ErrInvalid
	}
	query := url.Values{}
	if in.Task != "" {
		query.Set("task", in.Task)
	}
	for _, field := range []struct {
		name  string
		value int64
	}{{"after", in.After}, {"through", in.Through}, {"message_after", in.MessageAfter}, {"message_through", in.MessageThrough}} {
		if field.value > 0 {
			query.Set(field.name, strconv.FormatInt(field.value, 10))
		}
	}
	if in.Limit > 0 {
		query.Set("limit", strconv.Itoa(in.Limit))
	}
	target := base + A2APrefix + "/projects/" + url.PathEscape(project) + "/replay"
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	raw, status, err := c.do(ctx, http.MethodGet, target, nil, "")
	if err != nil {
		return CompositeReplay{}, err
	}
	if status != http.StatusOK {
		return CompositeReplay{}, fmt.Errorf("a2a http %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out CompositeReplay
	return out, json.Unmarshal(raw, &out)
}

func (c *Client) do(ctx context.Context, method, target string, body []byte, idempotencyKey string) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxClientResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(data) > MaxClientResponseBytes {
		return nil, resp.StatusCode, fmt.Errorf("response body exceeds %d bytes", MaxClientResponseBytes)
	}
	return data, resp.StatusCode, nil
}

// RunCLI executes the ccctl command-line entrypoint against the MCP/A2A HTTP API.
func RunCLI(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, httpClient *http.Client) int {
	fs := flag.NewFlagSet("ccctl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", getenv("CC_BASE_URL"), "Command Center base URL (or CC_BASE_URL)")
	token := fs.String("token", getenv("CC_TOKEN"), "Workspace access token ccpat_... (or CC_TOKEN)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "usage: ccctl [--url URL] [--token TOKEN] <agent-card|workspace|projects|graph|task-create|task-get|deliverables|message-send|messages|events|replay|traces|metrics|attention|facts|capability-stats|recovery-evidence|ide-workspace|team-matrix|policies|org-proposals|harness-handoffs|objections|task-context|knowledge|audit-archive-export|audit-archive-purge|execution-cancel> [flags]")
		return 2
	}
	switch rest[0] {
	case "audit-archive-export":
		return runArchiveExportCLI(ctx, rest[1:], stdout, stderr)
	case "audit-archive-purge":
		return runArchivePurgeCLI(ctx, rest[1:], stdout, stderr)
	case "execution-cancel":
		return runExecutionCancelCLI(ctx, rest[1:], stdout, stderr)
	}
	client := &Client{BaseURL: *baseURL, Token: *token, HTTPClient: httpClient}
	if strings.TrimSpace(client.BaseURL) == "" || strings.TrimSpace(client.Token) == "" {
		fmt.Fprintln(stderr, "error: --url (CC_BASE_URL) and --token (CC_TOKEN) are required")
		return 2
	}
	var (
		out any
		err error
	)
	switch rest[0] {
	case "agent-card":
		out, err = client.GetAgentCard(ctx)
	case "workspace":
		out, err = client.CallMCP(ctx, "workspace.get", map[string]any{})
	case "projects":
		out, err = client.CallMCP(ctx, "project.list", map[string]any{})
	case "graph":
		sub := flag.NewFlagSet("graph", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		out, err = client.CallMCP(ctx, "project.graph", map[string]any{"project": *project})
	case "task-create":
		sub := flag.NewFlagSet("task-create", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		id := sub.String("id", "", "Optional task id")
		title := sub.String("title", "", "Task title")
		objective := sub.String("objective", "", "Task objective")
		acceptance := sub.String("acceptance", "", "Acceptance criteria")
		budget := sub.Int64("budget", 100, "Synthetic budget")
		draft := sub.Bool("draft", false, "Save an unpublished task specification")
		deps := sub.String("deps", "", "Comma-separated dependency task ids")
		key := sub.String("key", "", "Idempotency key")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var depList []string
		for _, item := range strings.Split(*deps, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				depList = append(depList, trimmed)
			}
		}
		out, err = client.CreateCompositeTask(ctx, *project, *key, NewTask{
			ID: *id, Title: *title, Objective: *objective, Acceptance: *acceptance, Dependencies: depList, Budget: *budget, Draft: *draft,
		})
	case "task-get":
		sub := flag.NewFlagSet("task-get", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		task := sub.String("task", "", "Task id")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		out, err = client.GetCompositeTask(ctx, *project, *task)
	case "message-send":
		sub := flag.NewFlagSet("message-send", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		task := sub.String("task", "", "Optional task id")
		msgType := sub.String("type", "message.send", "Message type")
		text := sub.String("text", "", "Natural-language text")
		payloadJSON := sub.String("payload", "", "Structured JSON payload")
		key := sub.String("key", "", "Idempotency key")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		argsMap := map[string]any{
			"project":         *project,
			"idempotency_key": *key,
			"message_type":    *msgType,
		}
		if *task != "" {
			argsMap["task_id"] = *task
		}
		if *text != "" {
			argsMap["text"] = *text
		}
		if *payloadJSON != "" {
			var parsed map[string]any
			if jerr := json.Unmarshal([]byte(*payloadJSON), &parsed); jerr != nil {
				fmt.Fprintf(stderr, "invalid payload JSON: %v\n", jerr)
				return 2
			}
			argsMap["payload"] = parsed
		}
		out, err = client.CallMCP(ctx, "message.send", argsMap)
	case "events":
		sub := flag.NewFlagSet("events", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		after := sub.String("after", "0", "Event cursor")
		limit := sub.Int("limit", 50, "Page size")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		afterNum, perr := strconv.ParseInt(*after, 10, 64)
		if perr != nil {
			fmt.Fprintf(stderr, "invalid after cursor: %v\n", perr)
			return 2
		}
		out, err = client.CallMCP(ctx, "events.list", map[string]any{"project": *project, "after": afterNum, "limit": *limit})
	case "facts":
		project, task, ok := parseProjectTaskFlags("facts", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "task.facts", map[string]any{"project": project, "task": task})
	case "capability-stats":
		project, ok := parseProjectOnlyFlag("capability-stats", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "capability_stats.get", map[string]any{"project": project})
	case "recovery-evidence":
		project, task, ok := parseProjectTaskFlags("recovery-evidence", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "recovery_evidence.get", map[string]any{"project": project, "task": task})
	case "deliverables":
		project, task, ok := parseProjectTaskFlags("deliverables", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "task.deliverables", map[string]any{"project": project, "task": task})
	case "messages":
		sub := flag.NewFlagSet("messages", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		task := sub.String("task", "", "Optional task id")
		after := sub.Int64("after", 0, "Message sequence cursor")
		limit := sub.Int("limit", 50, "Page size")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		argsMap := map[string]any{"project": *project, "after": *after, "limit": *limit}
		if *task != "" {
			argsMap["task"] = *task
		}
		out, err = client.CallMCP(ctx, "messages.list", argsMap)
	case "replay":
		sub := flag.NewFlagSet("replay", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		task := sub.String("task", "", "Optional task id")
		after := sub.Int64("after", 0, "Event sequence lower bound")
		through := sub.Int64("through", 0, "Event sequence upper bound")
		msgAfter := sub.Int64("message-after", 0, "Message sequence lower bound")
		msgThrough := sub.Int64("message-through", 0, "Message sequence upper bound")
		limit := sub.Int("limit", 50, "Frame page size")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		argsMap := map[string]any{
			"project": *project, "after": *after, "through": *through,
			"message_after": *msgAfter, "message_through": *msgThrough, "limit": *limit,
		}
		if *task != "" {
			argsMap["task"] = *task
		}
		out, err = client.CallMCP(ctx, "replay.get", argsMap)
	case "traces":
		sub := flag.NewFlagSet("traces", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		after := sub.Int64("after", 0, "Trace start timestamp cursor")
		afterID := sub.String("after-id", "", "Keyset execution id cursor")
		limit := sub.Int("limit", 50, "Span page size")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		argsMap := map[string]any{"project": *project, "after": *after, "limit": *limit}
		if *afterID != "" {
			argsMap["after_id"] = *afterID
		}
		out, err = client.CallMCP(ctx, "traces.get", argsMap)
	case "metrics":
		project, ok := parseProjectOnlyFlag("metrics", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "metrics.get", map[string]any{"project": project})
	case "attention":
		sub := flag.NewFlagSet("attention", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		limit := sub.Int("limit", 50, "Page size")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		out, err = client.CallMCP(ctx, "attention.get", map[string]any{"project": *project, "limit": *limit})
	case "ide-workspace":
		sub := flag.NewFlagSet("ide-workspace", flag.ContinueOnError)
		sub.SetOutput(stderr)
		project := sub.String("project", "", "Project id")
		task := sub.String("task", "", "Optional task id")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		argsMap := map[string]any{"project": *project}
		if *task != "" {
			argsMap["task"] = *task
		}
		out, err = client.CallMCP(ctx, "ide_workspace.get", argsMap)
	case "team-matrix":
		if !parseNoExtraArgs("team-matrix", rest[1:], stderr) {
			return 2
		}
		out, err = client.CallMCP(ctx, "team_matrix.get", map[string]any{})
	case "policies":
		if !parseNoExtraArgs("policies", rest[1:], stderr) {
			return 2
		}
		out, err = client.CallMCP(ctx, "policies.list", map[string]any{})
	case "org-proposals":
		if !parseNoExtraArgs("org-proposals", rest[1:], stderr) {
			return 2
		}
		out, err = client.CallMCP(ctx, "org_proposals.list", map[string]any{})
	case "harness-handoffs":
		project, task, ok := parseProjectTaskFlags("harness-handoffs", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "harness_handoffs.list", map[string]any{"project": project, "task": task})
	case "objections":
		project, task, ok := parseProjectTaskFlags("objections", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "objections.list", map[string]any{"project": project, "task": task})
	case "task-context":
		project, task, ok := parseProjectTaskFlags("task-context", rest[1:], stderr)
		if !ok {
			return 2
		}
		out, err = client.CallMCP(ctx, "task_context.list", map[string]any{"project": project, "task": task})
	case "knowledge":
		if !parseNoExtraArgs("knowledge", rest[1:], stderr) {
			return 2
		}
		out, err = client.CallMCP(ctx, "knowledge.list", map[string]any{})
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", rest[0])
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func parseProjectOnlyFlag(name string, args []string, stderr io.Writer) (string, bool) {
	sub := flag.NewFlagSet(name, flag.ContinueOnError)
	sub.SetOutput(stderr)
	project := sub.String("project", "", "Project id")
	if err := sub.Parse(args); err != nil {
		return "", false
	}
	return *project, true
}

func parseNoExtraArgs(name string, args []string, stderr io.Writer) bool {
	sub := flag.NewFlagSet(name, flag.ContinueOnError)
	sub.SetOutput(stderr)
	if err := sub.Parse(args); err != nil {
		return false
	}
	if sub.NArg() != 0 {
		fmt.Fprintf(stderr, "%s takes no positional arguments\n", name)
		return false
	}
	return true
}

func parseProjectTaskFlags(name string, args []string, stderr io.Writer) (string, string, bool) {
	sub := flag.NewFlagSet(name, flag.ContinueOnError)
	sub.SetOutput(stderr)
	project := sub.String("project", "", "Project id")
	task := sub.String("task", "", "Task id")
	if err := sub.Parse(args); err != nil {
		return "", "", false
	}
	return *project, *task, true
}

type auditArchiveExportManifest struct {
	WorkspaceID     string `json:"workspace_id"`
	After           int64  `json:"after"`
	ThroughSequence int64  `json:"through_sequence"`
	ExportedCount   int64  `json:"exported_count"`
	ExportDigest    string `json:"export_digest,omitempty"`
	OutputFile      string `json:"output_file"`
}

func runArchiveExportCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := flag.NewFlagSet("audit-archive-export", flag.ContinueOnError)
	sub.SetOutput(stderr)
	dbPath := sub.String("db", "", "Command Center SQLite database path")
	tenant := sub.String("tenant", "", "Organization/tenant id")
	workspace := sub.String("workspace", DefaultWorkspace, "Workspace id")
	actor := sub.String("actor", "", "Workspace owner actor id")
	outPath := sub.String("out", "", "Output NDJSON cold-storage file path (must not exist)")
	after := sub.Int64("after", 0, "Export archived rows strictly after this sequence")
	through := sub.Int64("through", 0, "Export archived rows up to this sequence (0 for all)")
	batch := sub.Int("batch", MaxMCPAuditArchiveRows, "Batch size (1-1000)")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dbPath) == "" || strings.TrimSpace(*tenant) == "" || strings.TrimSpace(*actor) == "" || strings.TrimSpace(*outPath) == "" {
		fmt.Fprintln(stderr, "error: --db, --tenant, --actor and --out are required")
		return 2
	}
	if *batch < 1 || *batch > MaxMCPAuditArchiveRows || *after < 0 || *through < 0 || (*through > 0 && *through < *after) {
		fmt.Fprintln(stderr, "error: invalid cursor or batch size")
		return 2
	}
	store, err := Open(*dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer store.Close()

	file, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	removeOnError := true
	defer func() {
		_ = file.Close()
		if removeOnError {
			_ = os.Remove(*outPath)
		}
	}()

	p := Principal{TenantID: *tenant, ActorID: *actor, Kind: Human}
	hasher := sha256.New()
	cursor := *after
	var total int64
	var maxSeq int64
	for {
		page, err := store.MCPCallArchive(ctx, p, *workspace, MCPCallArchiveFilter{After: cursor, Through: *through, Limit: *batch})
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		for _, call := range page.Calls {
			line, err := json.Marshal(call)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
			line = append(line, '\n')
			if _, err := file.Write(line); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
			hasher.Write(line)
			total++
			maxSeq = call.Sequence
		}
		if !page.Truncated || page.NextAfter <= cursor {
			break
		}
		cursor = page.NextAfter
	}
	if err := file.Sync(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := file.Close(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	removeOnError = false

	manifest := auditArchiveExportManifest{
		WorkspaceID:     *workspace,
		After:           *after,
		ThroughSequence: maxSeq,
		ExportedCount:   total,
		OutputFile:      *outPath,
	}
	if total > 0 {
		manifest.ExportDigest = hex.EncodeToString(hasher.Sum(nil))
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(manifest); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func runArchivePurgeCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := flag.NewFlagSet("audit-archive-purge", flag.ContinueOnError)
	sub.SetOutput(stderr)
	dbPath := sub.String("db", "", "Command Center SQLite database path")
	tenant := sub.String("tenant", "", "Organization/tenant id")
	workspace := sub.String("workspace", DefaultWorkspace, "Workspace id")
	actor := sub.String("actor", "", "Workspace owner actor id")
	through := sub.Int64("through", 0, "Confirmed exported through sequence")
	count := sub.Int64("count", 0, "Expected exported row count")
	digest := sub.String("digest", "", "Expected SHA-256 export digest")
	key := sub.String("key", "", "Idempotency key")
	verifyFile := sub.String("verify-file", "", "Optional exported NDJSON file to verify before purging")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dbPath) == "" || strings.TrimSpace(*tenant) == "" || strings.TrimSpace(*actor) == "" || strings.TrimSpace(*key) == "" || *through <= 0 || *count <= 0 || !validHash(*digest) {
		fmt.Fprintln(stderr, "error: --db, --tenant, --actor, --key, --through, --count and valid --digest are required")
		return 2
	}
	if strings.TrimSpace(*verifyFile) != "" {
		if err := verifyArchiveExportFile(*verifyFile, *workspace, *through, *count, *digest); err != nil {
			fmt.Fprintf(stderr, "error: verify-file failed: %v\n", err)
			return 1
		}
	}
	store, err := Open(*dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer store.Close()

	p := Principal{TenantID: *tenant, ActorID: *actor, Kind: Human}
	result, err := store.PurgeMCPCallArchive(ctx, p, *key, *workspace, PurgeMCPCallArchiveInput{
		ThroughSequence: *through,
		ExpectedCount:   *count,
		ExportDigest:    *digest,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func verifyArchiveExportFile(path, workspace string, through, expectedCount int64, expectedDigest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	hasher := sha256.New()
	reader := bufio.NewReader(io.TeeReader(file, hasher))
	var count, prevSeq int64
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				return fmt.Errorf("blank line in archive export")
			}
			var call ArchivedMCPCall
			if uerr := json.Unmarshal(trimmed, &call); uerr != nil {
				return uerr
			}
			if call.WorkspaceID != workspace || call.Sequence <= prevSeq || call.Sequence > through {
				return fmt.Errorf("row sequence %d workspace %q out of confirmed bounds", call.Sequence, call.WorkspaceID)
			}
			prevSeq = call.Sequence
			count++
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if count != expectedCount {
		return fmt.Errorf("exported row count %d != expected %d", count, expectedCount)
	}
	actualDigest := hex.EncodeToString(hasher.Sum(nil))
	if actualDigest != expectedDigest {
		return fmt.Errorf("file digest %s != expected %s", actualDigest, expectedDigest)
	}
	return nil
}

func runExecutionCancelCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := flag.NewFlagSet("execution-cancel", flag.ContinueOnError)
	sub.SetOutput(stderr)
	dbPath := sub.String("db", "", "Command Center SQLite database path")
	tenant := sub.String("tenant", "", "Organization/tenant id")
	actor := sub.String("actor", "", "Operator or workspace owner actor id")
	project := sub.String("project", "", "Project id")
	task := sub.String("task", "", "Task id")
	executionID := sub.String("execution", "", "Execution id")
	key := sub.String("key", "", "Idempotency key")
	secretsDir := sub.String("secrets-dir", "", "Optional host secret store directory for SSH/remote termination reconfirmation")
	containerRuntime := sub.String("container-runtime", "", "Optional absolute path to docker/podman binary for container termination reconfirmation")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dbPath) == "" || strings.TrimSpace(*tenant) == "" || strings.TrimSpace(*actor) == "" ||
		strings.TrimSpace(*project) == "" || strings.TrimSpace(*task) == "" || strings.TrimSpace(*executionID) == "" ||
		strings.TrimSpace(*key) == "" {
		fmt.Fprintln(stderr, "error: --db, --tenant, --actor, --project, --task, --execution and --key are required")
		return 2
	}
	var secrets SecretResolver
	if strings.TrimSpace(*secretsDir) != "" {
		resolver, err := NewDirectorySecretResolver(*secretsDir)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		secrets = resolver
	}
	store, err := OpenWithSecrets(*dbPath, secrets)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer store.Close()
	if strings.TrimSpace(*containerRuntime) != "" {
		if err := store.SetContainerRuntime(ContainerRuntimeConfig{Binary: *containerRuntime}); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	result, err := store.CancelExecution(
		ctx,
		Principal{TenantID: *tenant, ActorID: *actor, Kind: Human},
		*key,
		*project,
		*task,
		*executionID,
		CancelExecution{},
	)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if result.TerminationUnconfirmed {
		fmt.Fprintln(stderr, "Termination is unconfirmed. Before handoff, recheck with a new --key and wait for confirmed exit. Then refresh the task version and control lease.")
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

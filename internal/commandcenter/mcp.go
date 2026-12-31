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
	"fmt"
	"io"
	"strings"
)

// MCP is the external tool surface for governed team operations. It is a
// deliberately small JSON-RPC 2.0 subset: one request per HTTP POST, five
// protocol methods, and sixteen governed tools. Every tool runs through the
// same Store permissions, budgets, idempotency receipts and task state machine
// as REST; MCP adds no parallel authority.
const (
	MCPServerName    = "openagent-command-center"
	MCPServerVersion = "1.0.0"
	MCPDefaultLimit  = 50
	MCPMaxLimit      = 200
)

var MCPProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

func supportedMCPVersion(version string) bool {
	for _, candidate := range MCPProtocolVersions {
		if version == candidate {
			return true
		}
	}
	return false
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content           []mcpContent `json:"content"`
	StructuredContent any          `json:"structuredContent,omitempty"`
	IsError           bool         `json:"isError,omitempty"`
}

type mcpToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpTool struct {
	definition mcpToolDefinition
	scope      AccessTokenScope
	// projectScoped marks tools whose arguments contain a project. Only a
	// project that passes projectGuard is copied into the audit row; a raw,
	// caller-supplied value must never become trusted audit data.
	projectScoped bool
	run           func(context.Context, Principal, AccessToken, json.RawMessage) (any, error)
}

func schemaObject(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func schemaString(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func schemaInteger(description string, minimum int64) map[string]any {
	return map[string]any{"type": "integer", "description": description, "minimum": minimum}
}

func idempotencyProperty() map[string]any {
	return schemaString("Caller-generated idempotency key. Reusing it with a different payload is a conflict; replay returns the original result.")
}

func commonProperties() map[string]any {
	return map[string]any{
		"project":         schemaString("Project id."),
		"idempotency_key": idempotencyProperty(),
	}
}

func mergeProperties(base map[string]any, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range extra {
		out[key] = value
	}
	return out
}

// tools is the complete external surface. Read tools require "read"; task
// creation and message append require their own scopes and an explicit
// idempotency key. No tool changes budgets, permissions or approval state.
func (h *MCPHandler) tools() []mcpTool {
	return []mcpTool{
		{
			definition: mcpToolDefinition{
				Name:        "workspace.get",
				Description: "Read the token's workspace and its current budget. Use this first to discover the workspace id.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runWorkspaceGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "project.list",
				Description: "List projects in the token's workspace. Projects in other workspaces are never returned.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runProjectList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "project.graph",
				Description: "Read the task graph (tasks and dependency edges) for one project in the token's workspace.",
				InputSchema: schemaObject(map[string]any{"project": schemaString("Project id.")}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runProjectGraph,
		},
		{
			definition: mcpToolDefinition{
				Name:        "task.get",
				Description: "Read one task, including state, version, budget usage and acceptance criteria.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runTaskGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "task.deliverables",
				Description: "Read submitted artifact versions, review decisions and revision history for one task.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runTaskDeliverables,
		},
		{
			definition: mcpToolDefinition{
				Name:        "events.list",
				Description: "Read project events after a sequence cursor. Events are the durable audit stream; this is not a live subscription.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"after":   schemaInteger("Return events with sequence greater than this cursor.", 0),
					"limit":   schemaInteger("Page size, 1-200. Defaults to 50.", 1),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runEventsList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "messages.list",
				Description: "Read project collaboration messages after a sequence cursor, optionally filtered by task.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Optional task id filter."),
					"after":   schemaInteger("Return messages with sequence greater than this cursor.", 0),
					"limit":   schemaInteger("Page size, 1-200. Defaults to 50.", 1),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runMessagesList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "replay.get",
				Description: "Reconstruct a bounded historical window of project events and task states at an event cursor. Read-only: replay never re-runs work, moves budget or changes permissions.",
				InputSchema: schemaObject(map[string]any{
					"project":         schemaString("Project id."),
					"task":            schemaString("Optional task id; adds that task's message transcript."),
					"after":           schemaInteger("Return events with sequence greater than this cursor.", 0),
					"through":         schemaInteger("Inclusive event cursor; zero resolves to the latest committed sequence.", 0),
					"message_after":   schemaInteger("Return task messages with sequence greater than this cursor.", 0),
					"message_through": schemaInteger("Inclusive message cursor; zero resolves to the latest committed sequence.", 0),
					"limit":           schemaInteger("Page size for each log, 1-500. Defaults to 200.", 1),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runReplay,
		},
		{
			definition: mcpToolDefinition{
				Name:        "traces.get",
				Description: "Export a bounded OTLP trace window for a project. Read-only: execution output and error text are never included.",
				InputSchema: schemaObject(map[string]any{
					"project":  schemaString("Project id."),
					"after":    schemaInteger("Return trace rows after this sequence cursor.", 0),
					"after_id": schemaString("Optional execution id keyset cursor."),
					"limit":    schemaInteger("Page size, 1-100. Defaults to server bound.", 1),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runTracesGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "metrics.get",
				Description: "Export point-in-time OTLP cost and resource gauges for a project. Read-only and unfiltered by execution output.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runMetricsGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "attention.get",
				Description: "Read the project's attention projection: approvals, takeovers and alerts that need a human now, with whole-set counts and the REST actions the caller may use. Read-only; it never changes state or starts work.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"limit":   schemaInteger("Page size, 1-200. Defaults to 50.", 1),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runAttentionGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "task.facts",
				Description: "Read the three-tier fact model for a task, separating untrusted agent claims from platform harness events and verified objective evidence. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runTaskFactsGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "capability_stats.get",
				Description: "Read non-authoritative per-agent and project capability statistics built exclusively from objective persisted facts (untrusted claims excluded). Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runCapabilityStatsGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "recovery_evidence.get",
				Description: "Read portable objective recovery references for a task (state, version, artifact digest, verification/review status and audit IDs only; no context or file snapshots). Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runRecoveryEvidenceGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "ide_workspace.get",
				Description: "Read the read-only, secret-free IDE multi-panel projection for a project (and optional task) in the token's workspace. Zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Optional task id filter."),
				}, "project"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runIDEWorkspaceGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "team_matrix.get",
				Description: "Read the non-authoritative human planning team matrix for the token's workspace. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runTeamMatrixGet,
		},
		{
			definition: mcpToolDefinition{
				Name:        "policies.list",
				Description: "List active and inactive tenant governance policies applicable to the token's workspace. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runPoliciesList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "org_proposals.list",
				Description: "List organizational learning proposals for the token's workspace. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runOrgProposalsList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "harness_handoffs.list",
				Description: "List recorded cross-harness handoff checkpoints for a task (objective references only; no context or file snapshots). Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runHarnessHandoffsList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "objections.list",
				Description: "List structured objections raised against recorded task decisions, with their human disposition status. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
					"after":   schemaInteger("Return objections with message sequence greater than this cursor.", 0),
					"limit":   schemaInteger("Page size, 1-100. Defaults to 50.", 1),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runObjectionsList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "task_context.list",
				Description: "List immutable task context notes that a human operator or owner explicitly promoted from task chat. Chat messages are never included automatically. Read-only; zero side effects.",
				InputSchema: schemaObject(map[string]any{
					"project": schemaString("Project id."),
					"task":    schemaString("Task id."),
				}, "project", "task"),
			},
			scope:         ScopeRead,
			projectScoped: true,
			run:           h.runTaskContextList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "knowledge.list",
				Description: "List workspace knowledge entries (draft, published, rejected, deprecated or revoked) for the token's workspace. Read-only; entries are never injected into prompts.",
				InputSchema: schemaObject(map[string]any{}),
			},
			scope: ScopeRead,
			run:   h.runKnowledgeList,
		},
		{
			definition: mcpToolDefinition{
				Name:        "task.create",
				Description: "Create a task in a project. Requires the task.create scope and an idempotency key. Budget is charged by the existing accounting rules; this tool cannot raise a budget.",
				InputSchema: schemaObject(mergeProperties(commonProperties(), map[string]any{
					"id":           schemaString("Optional caller-supplied task id."),
					"title":        schemaString("Short task title."),
					"objective":    schemaString("What must be achieved."),
					"acceptance":   schemaString("Acceptance criteria."),
					"dependencies": map[string]any{"type": "array", "items": schemaString("Task id this task depends on.")},
					"dependency_gates": map[string]any{
						"type":        "array",
						"description": "Optional conditional dependency gates (e.g. on_completed, on_failed_terminal, on_cancelled, on_any_terminal).",
						"items": schemaObject(map[string]any{
							"depends_on": schemaString("Upstream task id."),
							"condition": map[string]any{
								"type":        "string",
								"enum":        []string{string(DependencyOnCompleted), string(DependencyOnFailedTerminal), string(DependencyOnCancelled), string(DependencyOnAnyTerminal)},
								"description": "Upstream terminal condition that satisfies this dependency gate.",
							},
						}, "depends_on", "condition"),
					},
					"budget":     schemaInteger("Budget units reserved for this task.", 1),
					"max_rounds": schemaInteger("Optional collaboration message round cap (1-100; defaults to 100).", 1),
					"draft":      map[string]any{"type": "boolean", "description": "Save an unpublished task specification. Budget is reserved only by human publication through the control plane."},
				}), "project", "idempotency_key", "title", "objective", "acceptance", "budget"),
			},
			scope:         ScopeTaskCreate,
			projectScoped: true,
			run:           h.runTaskCreate,
		},
		{
			definition: mcpToolDefinition{
				Name:        "message.send",
				Description: "Append a collaboration message to a project. Requires the message.send scope and an idempotency key. A message never changes task state, budget or permissions.",
				InputSchema: schemaObject(mergeProperties(commonProperties(), map[string]any{
					"message_id":   schemaString("Optional caller-supplied message id."),
					"message_type": map[string]any{"type": "string", "enum": []string{"message.send", "request.help", "request.tool", "proposal.replan", "observation", "evidence.submit", "approval.request", "objection.raise"}},
					"task_id":      schemaString("Optional related task id."),
					"trace_id":     schemaString("Optional trace id."),
					"causation_id": schemaString("Optional event or message id that caused this message."),
					"text":         schemaString("Natural-language text, up to 4000 bytes."),
					"payload":      map[string]any{"type": "object", "description": "Structured payload for the selected message type."},
				}), "project", "idempotency_key", "message_type"),
			},
			scope:         ScopeMessageSend,
			projectScoped: true,
			run:           h.runMessageSend,
		},
	}
}

func (h *MCPHandler) toolByName(name string) (mcpTool, bool) {
	for _, tool := range h.tools() {
		if tool.definition.Name == name {
			return tool, true
		}
	}
	return mcpTool{}, false
}

func decodeToolArgs(raw json.RawMessage, target any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return ErrInvalid
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

func toolResult(value any) mcpToolResult {
	encoded, err := json.Marshal(value)
	if err != nil {
		return toolFailure("internal")
	}
	return mcpToolResult{
		Content:           []mcpContent{{Type: "text", Text: string(encoded)}},
		StructuredContent: value,
	}
}

func toolFailure(code string) mcpToolResult {
	body, _ := json.Marshal(map[string]string{"error": code})
	return mcpToolResult{
		Content: []mcpContent{{Type: "text", Text: string(body)}},
		IsError: true,
	}
}

// toolErrorCode maps domain errors onto the stable MCP tool error vocabulary.
// Internal errors deliberately lose their detail before reaching an external
// client; the audit row keeps the code, not the message.
func toolErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "validation"
	case errors.Is(err, ErrDenied):
		return "authorization"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrQuota):
		return "budget_exhausted"
	case errors.Is(err, ErrConflict), errors.Is(err, ErrExpired):
		return "conflict"
	case errors.Is(err, ErrTokenLimit):
		return "token_limit"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	default:
		return "internal"
	}
}

func readLimit(limit int) int {
	if limit == 0 {
		return MCPDefaultLimit
	}
	return limit
}

// projectGuard enforces the token's workspace before any store call. A project
// in another workspace is reported as not found so the token cannot probe the
// wider organization.
func (h *MCPHandler) projectGuard(ctx context.Context, p Principal, token AccessToken, project string) error {
	if !validID(project) {
		return ErrInvalid
	}
	tx, err := h.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if workspace != token.WorkspaceID {
		return ErrNotFound
	}
	return requireWorkspace(ctx, tx, p, workspace, readPermission)
}

func (h *MCPHandler) runWorkspaceGet(ctx context.Context, p Principal, token AccessToken, _ json.RawMessage) (any, error) {
	workspaces, err := h.store.Workspaces(ctx, p)
	if err != nil {
		return nil, err
	}
	for _, workspace := range workspaces {
		if workspace.ID != token.WorkspaceID {
			continue
		}
		budget, err := h.store.WorkspaceBudget(ctx, p, workspace.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"workspace": workspace, "budget": budget}, nil
	}
	return nil, ErrNotFound
}

func (h *MCPHandler) runProjectList(ctx context.Context, p Principal, token AccessToken, _ json.RawMessage) (any, error) {
	projects, err := h.store.Projects(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(projects))
	for _, project := range projects {
		if project.WorkspaceID == token.WorkspaceID {
			out = append(out, project)
		}
	}
	return map[string]any{"projects": out}, nil
}

func (h *MCPHandler) runProjectGraph(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.TaskGraph(ctx, p, in.Project)
}

func (h *MCPHandler) runTaskGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.GetTask(ctx, p, in.Project, in.Task)
}

func (h *MCPHandler) runTaskDeliverables(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.TaskDeliverables(ctx, p, in.Project, in.Task)
}

func (h *MCPHandler) runEventsList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		After   int64  `json:"after"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.After < 0 || in.Limit < 0 || in.Limit > MCPMaxLimit {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	events, err := h.store.Events(ctx, p, in.Project, in.After, readLimit(in.Limit))
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []Event{}
	}
	return map[string]any{"events": events}, nil
}

func (h *MCPHandler) runReplay(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project        string `json:"project"`
		Task           string `json:"task"`
		After          int64  `json:"after"`
		Through        int64  `json:"through"`
		MessageAfter   int64  `json:"message_after"`
		MessageThrough int64  `json:"message_through"`
		Limit          int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.After < 0 || in.Through < 0 || in.MessageAfter < 0 || in.MessageThrough < 0 ||
		in.Limit < 0 || in.Limit > MaxReplayFrames {
		return nil, ErrInvalid
	}
	if in.Task != "" && !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.Replay(ctx, p, in.Project, ReplayRequest{
		Task:           in.Task,
		After:          in.After,
		Through:        in.Through,
		MessageAfter:   in.MessageAfter,
		MessageThrough: in.MessageThrough,
		Limit:          in.Limit,
	})
}

func (h *MCPHandler) runTracesGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		After   int64  `json:"after"`
		AfterID string `json:"after_id"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.After < 0 || in.Limit < 0 || in.Limit > MaxExportSpans {
		return nil, ErrInvalid
	}
	if in.AfterID != "" && !validID(in.AfterID) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.Traces(ctx, p, in.Project, TraceRequest{After: in.After, AfterID: in.AfterID, Limit: in.Limit})
}

func (h *MCPHandler) runMetricsGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.Metrics(ctx, p, in.Project)
}

// runAttentionGet reuses the same Store projection as the host route. The
// action names in each item are the REST verbs the caller may already invoke,
// so a mobile client never re-implements a transition.
func (h *MCPHandler) runAttentionGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.Limit < 0 || in.Limit > MaxAttentionItems {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.Attention(ctx, p, in.Project, AttentionRequest{Limit: in.Limit})
}

func (h *MCPHandler) runTaskScopedRead(
	ctx context.Context,
	p Principal,
	token AccessToken,
	raw json.RawMessage,
	fn func(ctx context.Context, p Principal, project, task string) (any, error),
) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return fn(ctx, p, in.Project, in.Task)
}

func (h *MCPHandler) runTaskFactsGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	return h.runTaskScopedRead(ctx, p, token, raw, func(ctx context.Context, p Principal, project, task string) (any, error) {
		return h.store.TaskFacts(ctx, p, project, task)
	})
}

func (h *MCPHandler) runCapabilityStatsGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.ProjectCapabilityStats(ctx, p, in.Project)
}

func (h *MCPHandler) runRecoveryEvidenceGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	return h.runTaskScopedRead(ctx, p, token, raw, func(ctx context.Context, p Principal, project, task string) (any, error) {
		return h.store.TaskRecoveryEvidence(ctx, p, project, task)
	})
}

func (h *MCPHandler) runIDEWorkspaceGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.Task != "" && !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.IDEWorkspace(ctx, p, in.Project, in.Task)
}

func (h *MCPHandler) runTeamMatrixGet(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	if err := decodeToolArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	return h.store.TeamMatrix(ctx, p, token.WorkspaceID)
}

func (h *MCPHandler) runPoliciesList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	if err := decodeToolArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	items, err := h.store.ListTenantPolicies(ctx, p, token.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []TenantPolicy{}
	}
	return map[string]any{
		"workspace_id": token.WorkspaceID,
		"side_effects": false,
		"policies":     items,
	}, nil
}

func (h *MCPHandler) runOrgProposalsList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	if err := decodeToolArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	items, err := h.store.OrgProposals(ctx, p, token.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []OrgProposal{}
	}
	return map[string]any{
		"workspace_id": token.WorkspaceID,
		"side_effects": false,
		"proposals":    items,
	}, nil
}

func (h *MCPHandler) runHarnessHandoffsList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	return h.runTaskScopedRead(ctx, p, token, raw, func(ctx context.Context, p Principal, project, task string) (any, error) {
		items, err := h.store.ListHarnessHandoffs(ctx, p, project, task)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []HarnessHandoffRecord{}
		}
		return map[string]any{
			"project_id":   project,
			"task_id":      task,
			"side_effects": false,
			"handoffs":     items,
		}, nil
	})
}

func (h *MCPHandler) runMessagesList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
		After   int64  `json:"after"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.After < 0 || in.Limit < 0 || in.Limit > MCPMaxLimit || in.Task != "" && !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	messages, err := h.store.Messages(ctx, p, in.Project, in.After, readLimit(in.Limit), in.Task)
	if err != nil {
		return nil, err
	}
	if messages == nil {
		messages = []Message{}
	}
	return map[string]any{"messages": messages}, nil
}

func (h *MCPHandler) runObjectionsList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		Project string `json:"project"`
		Task    string `json:"task"`
		After   int64  `json:"after"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if in.After < 0 || in.Limit < 0 || in.Limit > MCPMaxLimit || !validID(in.Task) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	limit := readLimit(in.Limit)
	if limit > MaxObjectionPage {
		limit = MaxObjectionPage
	}
	items, err := h.store.ListObjections(ctx, p, in.Project, in.Task, in.After, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"project_id":   in.Project,
		"task_id":      in.Task,
		"side_effects": false,
		"objections":   items,
	}, nil
}

func (h *MCPHandler) runTaskContextList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	return h.runTaskScopedRead(ctx, p, token, raw, func(ctx context.Context, p Principal, project, task string) (any, error) {
		items, err := h.store.TaskContextNotes(ctx, p, project, task)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"project_id":   project,
			"task_id":      task,
			"side_effects": false,
			"notes":        items,
		}, nil
	})
}

func (h *MCPHandler) runKnowledgeList(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	if err := decodeToolArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	items, err := h.store.KnowledgeEntries(ctx, p, token.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"workspace_id": token.WorkspaceID,
		"side_effects": false,
		"entries":      items,
	}, nil
}

func (h *MCPHandler) runTaskCreate(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		IdempotencyKey  string           `json:"idempotency_key"`
		Project         string           `json:"project"`
		ID              string           `json:"id"`
		Title           string           `json:"title"`
		Objective       string           `json:"objective"`
		Acceptance      string           `json:"acceptance"`
		Dependencies    []string         `json:"dependencies"`
		DependencyGates []DependencyGate `json:"dependency_gates"`
		Budget          int64            `json:"budget"`
		MaxRounds       int              `json:"max_rounds"`
		Draft           bool             `json:"draft"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if !validText(in.IdempotencyKey, 200) || in.Budget < 1 || in.Budget > 1_000_000 {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	id := in.ID
	if id == "" {
		// The store requires a caller-visible task id. Include tenant, project
		// and actor so equal idempotency keys from different actors cannot
		// collide on the same derived task id.
		sum := sha256.Sum256([]byte(p.TenantID + "\x00" + in.Project + "\x00" + p.ActorID + "\x00" + in.IdempotencyKey))
		id = "mcp-" + hex.EncodeToString(sum[:8])
	}
	return h.store.CreateTask(ctx, p, in.IdempotencyKey, in.Project, NewTask{
		ID: id, Title: in.Title, Objective: in.Objective,
		Acceptance: in.Acceptance, Dependencies: in.Dependencies, DependencyGates: in.DependencyGates,
		Budget: in.Budget, MaxRounds: in.MaxRounds, Draft: in.Draft,
	})
}

func (h *MCPHandler) runMessageSend(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) (any, error) {
	var in struct {
		IdempotencyKey string          `json:"idempotency_key"`
		Project        string          `json:"project"`
		MessageID      string          `json:"message_id"`
		Type           MessageType     `json:"message_type"`
		TaskID         string          `json:"task_id"`
		TraceID        string          `json:"trace_id"`
		CausationID    string          `json:"causation_id"`
		Text           string          `json:"text"`
		Payload        json.RawMessage `json:"payload"`
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, err
	}
	if !validText(in.IdempotencyKey, 200) {
		return nil, ErrInvalid
	}
	if err := h.projectGuard(ctx, p, token, in.Project); err != nil {
		return nil, err
	}
	return h.store.SendMessage(ctx, p, in.IdempotencyKey, in.Project, NewMessage{
		MessageID: in.MessageID, Type: in.Type, TaskID: in.TaskID,
		TraceID: in.TraceID, CausationID: in.CausationID, Text: in.Text, Payload: in.Payload,
	})
}

func mcpInitializeResult(version string) map[string]any {
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": MCPServerName, "version": MCPServerVersion},
		"instructions":    "This server exposes governed Command Center tools. Every call re-checks current workspace membership, role, project scope, budget and task state. A message never changes state or permissions.",
	}
}

func mcpProtocolVersion(raw json.RawMessage) string {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &params) == nil && supportedMCPVersion(params.ProtocolVersion) {
		return params.ProtocolVersion
	}
	return MCPProtocolVersions[0]
}

func rpcErrorResponse(id json.RawMessage, code int, message string) rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

func (h *MCPHandler) toolsCall(ctx context.Context, p Principal, token AccessToken, raw json.RawMessage) mcpToolResult {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decodeToolArgs(raw, &params); err != nil || !validText(params.Name, 100) {
		name := params.Name
		if !validText(name, 100) {
			name = "invalid"
		}
		return h.auditedToolFailure(ctx, p, token, name, "", "validation")
	}
	tool, ok := h.toolByName(params.Name)
	if !ok {
		return h.auditedToolFailure(ctx, p, token, "unknown_tool", "", "unknown_tool")
	}
	project := ""
	if tool.projectScoped {
		requested := toolProjectID(params.Arguments)
		if requested != "" {
			if err := h.projectGuard(ctx, p, token, requested); err != nil {
				// Do not persist a project the token is not authorized to read.
				// The attempt is still audited, but with an empty project.
				return h.auditedToolFailure(ctx, p, token, tool.definition.Name, "", toolErrorCode(err))
			}
			project = requested
		}
	}
	sequence, err := h.store.beginMCPCall(ctx, p, token, tool.definition.Name, project)
	if err != nil {
		return toolFailure("internal")
	}
	fail := func(code string) mcpToolResult {
		if err := h.store.finishMCPCall(ctx, p.TenantID, sequence, code); err != nil {
			return toolFailure("internal")
		}
		return toolFailure(code)
	}
	if !token.HasScope(tool.scope) {
		return fail("authorization")
	}
	value, err := tool.run(ctx, p, token, params.Arguments)
	if err != nil {
		return fail(toolErrorCode(err))
	}
	if err := h.store.finishMCPCall(ctx, p.TenantID, sequence, ""); err != nil {
		return toolFailure("internal")
	}
	return toolResult(value)
}

// auditedToolFailure records a rejected call that never reached a tool
// implementation, including unknown tools and malformed arguments. Keeping the
// attempt in cc_mcp_call makes probing visible without trusting its payload.
func (h *MCPHandler) auditedToolFailure(ctx context.Context, p Principal, token AccessToken, tool, project, code string) mcpToolResult {
	sequence, err := h.store.beginMCPCall(ctx, p, token, tool, project)
	if err != nil {
		return toolFailure("internal")
	}
	if err := h.store.finishMCPCall(ctx, p.TenantID, sequence, code); err != nil {
		return toolFailure("internal")
	}
	return toolFailure(code)
}

func toolProjectID(raw json.RawMessage) string {
	var in struct {
		Project string `json:"project"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil || !validID(in.Project) {
		return ""
	}
	return in.Project
}

func (h *MCPHandler) listTools(token AccessToken) map[string]any {
	tools := make([]mcpToolDefinition, 0, len(h.tools()))
	for _, tool := range h.tools() {
		if token.HasScope(tool.scope) {
			tools = append(tools, tool.definition)
		}
	}
	return map[string]any{"tools": tools}
}

// handleRPC returns (response, notification). Errors at the JSON-RPC layer are
// still HTTP 200; authentication and transport failures are handled earlier.
func (h *MCPHandler) handleRPC(ctx context.Context, p Principal, token AccessToken, request rpcRequest) (rpcResponse, bool) {
	notification := len(request.ID) == 0 || string(request.ID) == "null"
	if request.JSONRPC != "2.0" || !validText(request.Method, 100) {
		if notification {
			return rpcResponse{}, true
		}
		return rpcErrorResponse(request.ID, -32600, "invalid request"), false
	}
	if strings.HasPrefix(request.Method, "notifications/") {
		if notification {
			return rpcResponse{}, true
		}
		// A request with an id is not a notification, even when its method name
		// starts with "notifications/". Treat it as an unknown method instead of
		// silently accepting it with 202.
		return rpcErrorResponse(request.ID, -32601, "method not found"), false
	}
	if notification {
		return rpcResponse{}, true
	}
	switch request.Method {
	case "initialize":
		return rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: mcpInitializeResult(mcpProtocolVersion(request.Params))}, false
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: map[string]any{}}, false
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: h.listTools(token)}, false
	case "tools/call":
		return rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: h.toolsCall(ctx, p, token, request.Params)}, false
	default:
		return rpcErrorResponse(request.ID, -32601, "method not found"), false
	}
}

func mcpInternalError(id json.RawMessage) rpcResponse {
	return rpcErrorResponse(id, -32603, "internal error")
}

func mcpParseError() rpcResponse {
	return rpcErrorResponse(json.RawMessage("null"), -32700, "parse error")
}

var errMCPBatch = fmt.Errorf("batch requests are not supported")

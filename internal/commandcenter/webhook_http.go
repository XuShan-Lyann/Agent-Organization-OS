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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
)

type WebhookHandler struct {
	store   *Store
	limiter *mcpRateLimiter
}

func NewWebhookHandler(store *Store) *WebhookHandler {
	return &WebhookHandler{store: store, limiter: &mcpRateLimiter{store: store, prefix: "webhook:"}}
}

type webhookDeliveryResponse struct {
	Protocol   string   `json:"protocol"`
	Version    string   `json:"version"`
	OK         bool     `json:"ok"`
	WebhookID  string   `json:"webhook_id"`
	ProjectID  string   `json:"project_id"`
	DeliveryID string   `json:"delivery_id"`
	EventType  string   `json:"event_type"`
	Action     string   `json:"action"`
	TargetID   string   `json:"target_id,omitempty"`
	Task       *Task    `json:"task,omitempty"`
	Message    *Message `json:"message,omitempty"`
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h == nil || h.store == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content_type")
		return
	}
	webhookID := webhookIDFromRequest(r)
	if !validID(webhookID) {
		writeError(w, http.StatusUnauthorized, "authentication_required")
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
	bearer := webhookBearer(r)
	sig := webhookSignature(r)
	// GitHub signs only the body, but a protocol delivery with an explicit
	// delivery header must bind that header into the MAC. Otherwise an attacker
	// can keep a valid signature and swap X-Command-Center-Delivery for a new
	// value, bypassing the delivery-id idempotency check.
	p, hook, err := h.store.authenticateWebhook(r.Context(), webhookID, bearer, sig, webhookSignedPayload(r, body))
	if err != nil {
		switch {
		case errors.Is(err, errWebhookSecretUnavailable):
			writeError(w, http.StatusServiceUnavailable, "unavailable")
		case errors.Is(err, ErrDenied):
			writeError(w, http.StatusUnauthorized, "authentication_required")
		default:
			writeError(w, http.StatusInternalServerError, "internal_error")
		}
		return
	}
	if !h.limiter.allow(r.Context(), p.TenantID, hook.ID, h.store.now().Unix()) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limit")
		return
	}
	plan, err := parseWebhookPayload(r, hook, body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if plan.action != "ping" && !hook.Allows(WebhookAction(plan.action)) {
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	if plan.action == string(WebhookActionTaskCreate) && plan.task.Budget > hook.MaxTaskBudget {
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	seq, replayed, err := h.store.beginWebhookDelivery(r.Context(), p.TenantID, hook, plan.deliveryID, plan.eventType, sha256Hex(body))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if replayed != nil {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(replayed)
		return
	}
	resp := webhookDeliveryResponse{
		Protocol:   "harness-collab",
		Version:    ProtocolVersion,
		OK:         true,
		WebhookID:  hook.ID,
		ProjectID:  hook.ProjectID,
		DeliveryID: plan.deliveryID,
		EventType:  plan.eventType,
		Action:     plan.action,
	}
	idempotencyKey := "wh:" + hook.ID + ":" + plan.deliveryID
	var actionErr error
	switch plan.action {
	case "ping":
	case string(WebhookActionTaskCreate):
		var task Task
		task, actionErr = h.store.CreateTask(r.Context(), p, idempotencyKey, hook.ProjectID, plan.task)
		if actionErr == nil {
			resp.TargetID = task.ID
			resp.Task = &task
		}
	case string(WebhookActionMessageSend):
		var msg Message
		msg, actionErr = h.store.SendMessage(r.Context(), p, idempotencyKey, hook.ProjectID, plan.message)
		if actionErr == nil {
			resp.TargetID = msg.ID
			resp.Message = &msg
		}
	default:
		actionErr = ErrInvalid
	}
	if actionErr != nil {
		_ = h.store.finishWebhookDelivery(r.Context(), p.TenantID, seq, plan.action, "", webhookErrorCode(actionErr), "")
		writeStoreError(w, actionErr)
		return
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		_ = h.store.finishWebhookDelivery(r.Context(), p.TenantID, seq, plan.action, resp.TargetID, "internal_error", "")
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if err := h.store.finishWebhookDelivery(r.Context(), p.TenantID, seq, plan.action, resp.TargetID, "", string(encoded)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
}

func webhookIDFromRequest(r *http.Request) string {
	if id := r.PathValue("webhook"); id != "" {
		return id
	}
	for _, prefix := range []string{WebhookPrefix + "/", "/v1/webhooks/"} {
		if strings.HasPrefix(r.URL.Path, prefix) {
			rest := strings.TrimPrefix(r.URL.Path, prefix)
			if rest != "" && !strings.Contains(rest, "/") {
				return rest
			}
		}
	}
	return ""
}

func webhookBearer(r *http.Request) string {
	if token, ok := bearerToken(r); ok {
		return token
	}
	values := r.Header.Values("X-Command-Center-Webhook-Token")
	if len(values) == 1 {
		return strings.TrimSpace(values[0])
	}
	return ""
}

func webhookSignature(r *http.Request) string {
	for _, header := range []string{"X-Command-Center-Signature", "X-Hub-Signature-256"} {
		values := r.Header.Values(header)
		if len(values) == 1 && strings.TrimSpace(values[0]) != "" {
			return strings.TrimSpace(values[0])
		}
	}
	return ""
}

// webhookSignedPayload returns the exact bytes covered by an HMAC. GitHub
// requires a body-only X-Hub-Signature-256, so its events keep that contract;
// the delivery-id replay defense for GitHub comes from the body-hash dedup in
// beginWebhookDelivery. A harness-collab delivery that supplies a delivery
// header must sign that header as well.
func webhookSignedPayload(r *http.Request, body []byte) []byte {
	if strings.TrimSpace(r.Header.Get("X-GitHub-Event")) != "" {
		return body
	}
	deliveryID := headerDeliveryID(r)
	if deliveryID == "" {
		return body
	}
	signed := make([]byte, 0, len("command-center-v2\n")+len(deliveryID)+1+len(body))
	signed = append(signed, "command-center-v2\n"...)
	signed = append(signed, deliveryID...)
	signed = append(signed, '\n')
	signed = append(signed, body...)
	return signed
}

type webhookPlan struct {
	deliveryID string
	eventType  string
	action     string
	task       NewTask
	message    NewMessage
}

func parseWebhookPayload(r *http.Request, hook Webhook, body []byte) (webhookPlan, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return webhookPlan{}, ErrInvalid
	}
	ghEvent := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if ghEvent != "" {
		if !allowedGitHubEvent(ghEvent) {
			return webhookPlan{}, ErrInvalid
		}
		return parseGitHubWebhook(r, hook, ghEvent, trimmed)
	}
	return parseProtocolWebhook(r, hook, trimmed)
}

// allowedGitHubEvent is the closed set of GitHub events this receiver
// understands. The header is unauthenticated metadata for the body-only
// GitHub signature, so reject unknown values before any parsing or audit.
func allowedGitHubEvent(event string) bool {
	switch event {
	case "ping", "issues", "workflow_run", "check_run":
		return true
	default:
		return false
	}
}

func headerDeliveryID(r *http.Request) string {
	for _, header := range []string{"X-Command-Center-Delivery", "X-GitHub-Delivery"} {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			return v
		}
	}
	return ""
}

type webhookProtocolEnvelope struct {
	Protocol       string          `json:"protocol"`
	Version        string          `json:"version"`
	MessageID      string          `json:"message_id"`
	MessageType    string          `json:"message_type"`
	TraceID        string          `json:"trace_id"`
	CausationID    string          `json:"causation_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        json.RawMessage `json:"payload"`
}

func parseProtocolWebhook(r *http.Request, hook Webhook, body []byte) (webhookPlan, error) {
	var env webhookProtocolEnvelope
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return webhookPlan{}, ErrInvalid
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return webhookPlan{}, ErrInvalid
	}
	if env.Protocol != "harness-collab" || env.Version != ProtocolVersion {
		return webhookPlan{}, ErrInvalid
	}
	deliveryID := headerDeliveryID(r)
	if deliveryID != "" && env.IdempotencyKey != "" && deliveryID != env.IdempotencyKey {
		return webhookPlan{}, ErrInvalid
	}
	if deliveryID == "" {
		deliveryID = strings.TrimSpace(env.IdempotencyKey)
	}
	if !validText(deliveryID, 200) {
		return webhookPlan{}, ErrInvalid
	}
	switch env.MessageType {
	case "ping":
		return webhookPlan{deliveryID: deliveryID, eventType: "harness.ping", action: "ping"}, nil
	case string(WebhookActionTaskCreate):
		var in NewTask
		pdec := json.NewDecoder(bytes.NewReader(env.Payload))
		pdec.DisallowUnknownFields()
		if err := pdec.Decode(&in); err != nil {
			return webhookPlan{}, ErrInvalid
		}
		if err := pdec.Decode(new(any)); err != io.EOF {
			return webhookPlan{}, ErrInvalid
		}
		if in.ID == "" {
			in.ID = derivedWebhookTaskID(hook.ID, deliveryID)
		}
		return webhookPlan{
			deliveryID: deliveryID,
			eventType:  "harness.task.create",
			action:     string(WebhookActionTaskCreate),
			task:       in,
		}, nil
	case string(WebhookActionMessageSend), string(MessageObservation), string(MessageHelp), string(MessageTool), string(MessageReplan), string(MessageEvidence), string(MessageApproval):
		var payload struct {
			MessageID string          `json:"message_id,omitempty"`
			TaskID    string          `json:"task_id,omitempty"`
			Text      string          `json:"text,omitempty"`
			Payload   json.RawMessage `json:"payload,omitempty"`
		}
		pdec := json.NewDecoder(bytes.NewReader(env.Payload))
		pdec.DisallowUnknownFields()
		if err := pdec.Decode(&payload); err != nil {
			return webhookPlan{}, ErrInvalid
		}
		if err := pdec.Decode(new(any)); err != io.EOF {
			return webhookPlan{}, ErrInvalid
		}
		msgID := payload.MessageID
		if msgID == "" {
			msgID = env.MessageID
		}
		if msgID == "" {
			msgID = derivedWebhookMessageID(hook.ID, deliveryID)
		}
		return webhookPlan{
			deliveryID: deliveryID,
			eventType:  "harness." + env.MessageType,
			action:     string(WebhookActionMessageSend),
			message: NewMessage{
				MessageID:   msgID,
				TaskID:      payload.TaskID,
				Type:        MessageType(env.MessageType),
				TraceID:     env.TraceID,
				CausationID: env.CausationID,
				Text:        payload.Text,
				Payload:     payload.Payload,
			},
		}, nil
	default:
		return webhookPlan{}, ErrInvalid
	}
}

func parseGitHubWebhook(r *http.Request, hook Webhook, ghEvent string, body []byte) (webhookPlan, error) {
	deliveryID := headerDeliveryID(r)
	if !validText(deliveryID, 200) {
		return webhookPlan{}, ErrInvalid
	}
	switch ghEvent {
	case "ping":
		return webhookPlan{deliveryID: deliveryID, eventType: "github.ping", action: "ping"}, nil
	case "issues":
		var payload struct {
			Action string `json:"action"`
			Issue  struct {
				Number  int64  `json:"number"`
				Title   string `json:"title"`
				Body    string `json:"body"`
				HTMLURL string `json:"html_url"`
				User    struct {
					Login string `json:"login"`
				} `json:"user"`
			} `json:"issue"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return webhookPlan{}, ErrInvalid
		}
		if payload.Issue.Number <= 0 || strings.TrimSpace(payload.Issue.Title) == "" {
			return webhookPlan{}, ErrInvalid
		}
		repo := sanitizeUntrusted(payload.Repository.FullName, 120)
		repoScope := repo
		if repo == "" {
			repo = "external-repo"
			repoScope = "webhook:" + hook.ID
		}
		actor := sanitizeUntrusted(payload.Issue.User.Login, 80)
		if actor == "" {
			actor = "external-user"
		}
		issueURL := sanitizeHTTPURL(payload.Issue.HTMLURL)
		if payload.Action == "opened" || payload.Action == "reopened" {
			title := sanitizeUntrusted(fmt.Sprintf("[GitHub #%d] %s", payload.Issue.Number, payload.Issue.Title), 200)
			summaryBody := sanitizeUntrusted(payload.Issue.Body, 500)
			objective := sanitizeUntrusted(fmt.Sprintf("Untrusted external GitHub issue from %s by %s (%s). %s", repo, actor, issueURL, summaryBody), 1000)
			acceptance := fmt.Sprintf("Verify fix and submit reviewed deliverables for GitHub issue #%d", payload.Issue.Number)
			taskID := githubScopedTaskID("gh-issue", repoScope, payload.Issue.Number)
			if payload.Action == "reopened" {
				taskID = derivedWebhookTaskID(hook.ID, deliveryID)
			}
			return webhookPlan{
				deliveryID: deliveryID,
				eventType:  "github.issues." + sanitizeUntrusted(payload.Action, 40),
				action:     string(WebhookActionTaskCreate),
				task: NewTask{
					ID:         taskID,
					Title:      title,
					Objective:  objective,
					Acceptance: acceptance,
					Budget:     hook.MaxTaskBudget,
				},
			}, nil
		}
		summary := sanitizeUntrusted(fmt.Sprintf("GitHub issue #%d (%s): %s", payload.Issue.Number, payload.Action, payload.Issue.Title), 300)
		evidence := sanitizeUntrusted(fmt.Sprintf("%s %s", repo, issueURL), 300)
		obsPayload, _ := json.Marshal(map[string]string{"summary": summary, "evidence": evidence})
		return webhookPlan{
			deliveryID: deliveryID,
			eventType:  "github.issues",
			action:     string(WebhookActionMessageSend),
			message: NewMessage{
				MessageID: derivedWebhookMessageID(hook.ID, deliveryID),
				Type:      MessageObservation,
				Payload:   obsPayload,
			},
		}, nil
	case "workflow_run", "check_run":
		var payload struct {
			Action      string `json:"action"`
			WorkflowRun *struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
				HeadSHA    string `json:"head_sha"`
			} `json:"workflow_run"`
			CheckRun *struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
				HeadSHA    string `json:"head_sha"`
			} `json:"check_run"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return webhookPlan{}, ErrInvalid
		}
		var runID int64
		var name, status, conclusion, rawURL, sha string
		if ghEvent == "workflow_run" && payload.WorkflowRun != nil {
			runID, name, status, conclusion, rawURL, sha = payload.WorkflowRun.ID, payload.WorkflowRun.Name, payload.WorkflowRun.Status, payload.WorkflowRun.Conclusion, payload.WorkflowRun.HTMLURL, payload.WorkflowRun.HeadSHA
		} else if ghEvent == "check_run" && payload.CheckRun != nil {
			runID, name, status, conclusion, rawURL, sha = payload.CheckRun.ID, payload.CheckRun.Name, payload.CheckRun.Status, payload.CheckRun.Conclusion, payload.CheckRun.HTMLURL, payload.CheckRun.HeadSHA
		} else {
			return webhookPlan{}, ErrInvalid
		}
		if runID <= 0 || strings.TrimSpace(name) == "" {
			return webhookPlan{}, ErrInvalid
		}
		repo := sanitizeUntrusted(payload.Repository.FullName, 120)
		repoScope := repo
		if repo == "" {
			repo = "external-repo"
			repoScope = "webhook:" + hook.ID
		}
		runURL := sanitizeHTTPURL(rawURL)
		cleanName := sanitizeUntrusted(name, 120)
		cleanConclusion := sanitizeUntrusted(conclusion, 40)
		cleanStatus := sanitizeUntrusted(status, 40)
		cleanSHA := sanitizeUntrusted(sha, 40)
		if (cleanConclusion == "failure" || cleanConclusion == "timed_out") && hook.Allows(WebhookActionTaskCreate) {
			return webhookPlan{
				deliveryID: deliveryID,
				eventType:  "github." + ghEvent,
				action:     string(WebhookActionTaskCreate),
				task: NewTask{
					ID:         githubScopedTaskID("ci-run", repoScope, runID),
					Title:      sanitizeUntrusted(fmt.Sprintf("[CI %s] %s", cleanConclusion, cleanName), 200),
					Objective:  sanitizeUntrusted(fmt.Sprintf("Investigate CI %s for %s (%s) at commit %s %s", cleanConclusion, repo, cleanName, cleanSHA, runURL), 1000),
					Acceptance: fmt.Sprintf("Diagnose CI run #%d and submit verified remediation", runID),
					Budget:     hook.MaxTaskBudget,
				},
			}, nil
		}
		summary := sanitizeUntrusted(fmt.Sprintf("CI %s (%s): %s [%s/%s]", ghEvent, repo, cleanName, cleanStatus, cleanConclusion), 300)
		evidence := sanitizeUntrusted(fmt.Sprintf("run=%d sha=%s %s", runID, cleanSHA, runURL), 300)
		obsPayload, _ := json.Marshal(map[string]string{"summary": summary, "evidence": evidence})
		return webhookPlan{
			deliveryID: deliveryID,
			eventType:  "github." + ghEvent,
			action:     string(WebhookActionMessageSend),
			message: NewMessage{
				MessageID: derivedWebhookMessageID(hook.ID, deliveryID),
				Type:      MessageObservation,
				Payload:   obsPayload,
			},
		}, nil
	default:
		return webhookPlan{}, ErrInvalid
	}
}

func derivedWebhookTaskID(webhookID, deliveryID string) string {
	return "wh-" + sha256Hex([]byte("task:" + webhookID + ":" + deliveryID))[:16]
}

// githubScopedTaskID distinguishes the same GitHub issue/run number across
// repositories and webhooks in one project. The numeric suffix stays readable;
// the short hash scopes it without exceeding the 100-byte id limit.
func githubScopedTaskID(prefix, repoScope string, number int64) string {
	return fmt.Sprintf("%s-%s-%d", prefix, sha256Hex([]byte("repo:" + repoScope))[:8], number)
}

func derivedWebhookMessageID(webhookID, deliveryID string) string {
	return "whm-" + sha256Hex([]byte("msg:" + webhookID + ":" + deliveryID))[:16]
}

func sanitizeUntrusted(raw string, maxBytes int) string {
	clean := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(len(clean))
	for _, r := range clean {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(b.String())
	if len(trimmed) <= maxBytes {
		return trimmed
	}
	out := trimmed[:maxBytes]
	for len(out) > 0 && !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return strings.TrimSpace(out)
}

func sanitizeHTTPURL(raw string) string {
	trimmed := sanitizeUntrusted(raw, 300)
	if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
		return trimmed
	}
	return ""
}

func webhookErrorCode(err error) string {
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
	default:
		return "internal_error"
	}
}

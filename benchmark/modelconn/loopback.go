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

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

const (
	loopbackAPIKey       = "openagent-modelconn-loopback"
	loopbackPromptTokens = 32
	loopbackOutputTokens = 1
	maxRequestBodyBytes  = 1 << 20
)

// loopbackServer implements the three wire protocols used by the benchmark. It
// is intentionally strict about authentication and paths: if an SDK skips its
// normal signing or URL construction, the benchmark fails instead of silently
// measuring a hand-written HTTP request.
type loopbackServer struct {
	server  *httptest.Server
	answers map[string]string
}

func startLoopbackServer(corpus []benchCase) (*loopbackServer, error) {
	if len(corpus) == 0 {
		return nil, fmt.Errorf("loopback corpus is empty")
	}
	answers := make(map[string]string, len(corpus))
	for _, item := range corpus {
		answers[strings.TrimSpace(item.Prompt)] = strings.TrimSpace(item.Expected)
	}
	loopback := &loopbackServer{answers: answers}
	loopback.server = httptest.NewServer(http.HandlerFunc(loopback.handle))
	return loopback, nil
}

func (s *loopbackServer) URL() string {
	if s == nil || s.server == nil {
		return ""
	}
	return s.server.URL
}

func (s *loopbackServer) Close() {
	if s != nil && s.server != nil {
		s.server.Close()
	}
}

func (s *loopbackServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProtocolError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/chat/completions" || path == "/v1/chat/completions":
		s.handleOpenAI(w, r)
	case path == "/v1/messages" || path == "/messages":
		s.handleAnthropic(w, r)
	case strings.HasPrefix(path, "/model/") && strings.HasSuffix(path, "/converse"):
		s.handleBedrock(w, r)
	default:
		writeProtocolError(w, http.StatusNotFound, "unknown benchmark endpoint")
	}
}

func (s *loopbackServer) handleOpenAI(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+loopbackAPIKey {
		writeProtocolError(w, http.StatusUnauthorized, "missing OpenAI bearer token")
		return
	}
	var request struct {
		Model    string        `json:"model"`
		Messages []wireMessage `json:"messages"`
	}
	if err := decodeRequestBody(r, &request); err != nil {
		writeProtocolError(w, http.StatusBadRequest, err.Error())
		return
	}
	answer, ok := s.answerFor(lastUserMessage(request.Messages))
	if !ok {
		writeProtocolError(w, http.StatusBadRequest, "prompt is not in the benchmark corpus")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      "chatcmpl-openagent-bench",
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   request.Model,
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": answer,
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     loopbackPromptTokens,
			"completion_tokens": loopbackOutputTokens,
			"total_tokens":      loopbackPromptTokens + loopbackOutputTokens,
		},
	})
}

func (s *loopbackServer) handleAnthropic(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Api-Key") != loopbackAPIKey {
		writeProtocolError(w, http.StatusUnauthorized, "missing Anthropic API key")
		return
	}
	if r.Header.Get("Anthropic-Version") == "" {
		writeProtocolError(w, http.StatusBadRequest, "missing Anthropic-Version header")
		return
	}
	var request struct {
		Model    string        `json:"model"`
		Messages []wireMessage `json:"messages"`
	}
	if err := decodeRequestBody(r, &request); err != nil {
		writeProtocolError(w, http.StatusBadRequest, err.Error())
		return
	}
	answer, ok := s.answerFor(lastUserMessage(request.Messages))
	if !ok {
		writeProtocolError(w, http.StatusBadRequest, "prompt is not in the benchmark corpus")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":            "msg_openagent_bench",
		"type":          "message",
		"role":          "assistant",
		"model":         request.Model,
		"content":       []any{map[string]any{"type": "text", "text": answer}},
		"stop_reason":   "end_turn",
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  loopbackPromptTokens,
			"output_tokens": loopbackOutputTokens,
		},
	})
}

func (s *loopbackServer) handleBedrock(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		writeProtocolError(w, http.StatusUnauthorized, "missing Bedrock SigV4 authorization")
		return
	}
	if r.Header.Get("X-Amz-Date") == "" {
		writeProtocolError(w, http.StatusBadRequest, "missing X-Amz-Date header")
		return
	}
	var request struct {
		ModelID  string        `json:"modelId"`
		Messages []wireMessage `json:"messages"`
	}
	if err := decodeRequestBody(r, &request); err != nil {
		writeProtocolError(w, http.StatusBadRequest, err.Error())
		return
	}
	answer, ok := s.answerFor(lastUserMessage(request.Messages))
	if !ok {
		writeProtocolError(w, http.StatusBadRequest, "prompt is not in the benchmark corpus")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"output": map[string]any{
			"message": map[string]any{
				"role":    "assistant",
				"content": []any{map[string]any{"text": answer}},
			},
		},
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":  loopbackPromptTokens,
			"outputTokens": loopbackOutputTokens,
			"totalTokens":  loopbackPromptTokens + loopbackOutputTokens,
		},
		"metrics": map[string]any{"latencyMs": 0},
	})
}

func (s *loopbackServer) answerFor(prompt string) (string, bool) {
	answer, ok := s.answers[strings.TrimSpace(prompt)]
	return answer, ok
}

type wireMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func lastUserMessage(messages []wireMessage) string {
	for index := len(messages) - 1; index >= 0; index-- {
		if strings.EqualFold(strings.TrimSpace(messages[index].Role), "user") {
			return contentText(messages[index].Content)
		}
	}
	return ""
}

func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		parts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			if strings.TrimSpace(block.Text) != "" {
				parts = append(parts, block.Text)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

func decodeRequestBody(r *http.Request, target any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is empty")
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxRequestBodyBytes))
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode request body: %w", err)
	}
	return nil
}

func writeProtocolError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    "benchmark_protocol_error",
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

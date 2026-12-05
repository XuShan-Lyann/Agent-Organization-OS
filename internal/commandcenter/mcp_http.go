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
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"sync"
)

// MCPRateLimit is a fixed one-minute window per access token. It is a coarse
// abuse bound, not a billing or fairness mechanism; the durable audit row is
// the authority for what actually ran.
const MCPRateLimit = 60

type mcpRateLimiter struct {
	mu     sync.Mutex
	store  *Store
	prefix string
	window int64
	counts map[string]int
}

func (l *mcpRateLimiter) allow(ctx context.Context, tenantID, key string, now int64) bool {
	if l.store != nil {
		allowed, _, _, err := l.store.consumeSharedRateQuotaAt(ctx, tenantID, l.prefix+key, MCPRateLimit, 60, now)
		if err != nil {
			return false
		}
		return allowed
	}
	window := now / 60
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.window != window || l.counts == nil {
		l.window = window
		l.counts = make(map[string]int)
	}
	if l.counts[key] >= MCPRateLimit {
		return false
	}
	l.counts[key]++
	return true
}

type MCPHandler struct {
	store   *Store
	limiter *mcpRateLimiter
}

func NewMCPHandler(store *Store) *MCPHandler {
	return &MCPHandler{store: store, limiter: &mcpRateLimiter{store: store, prefix: "mcp:"}}
}

func (h *MCPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	// Tokens travel only in the Authorization header. Rejecting query strings
	// keeps credentials out of proxy logs and browser history.
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content_type")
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
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxHostBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	if int64(len(body)) > MaxHostBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large")
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] == '[' {
		writeRPC(w, http.StatusOK, mcpParseError())
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	var request rpcRequest
	if err := decoder.Decode(&request); err != nil {
		writeRPC(w, http.StatusOK, mcpParseError())
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeRPC(w, http.StatusOK, mcpParseError())
		return
	}
	if !validRPCID(request.ID) {
		writeRPC(w, http.StatusOK, rpcErrorResponse(nil, -32600, "invalid request"))
		return
	}
	response, notification := h.handleRPC(r.Context(), p, token, request)
	if notification {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPC(w, http.StatusOK, response)
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	fields := strings.Fields(values[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return "", false
	}
	return fields[1], true
}

func validRPCID(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	switch id := value.(type) {
	case nil, string:
		return true
	case float64:
		// JSON-RPC ids are strings or numbers. Reject NaN, infinities and
		// fractional values: encoding/json cannot produce NaN/Inf, but the
		// integer check keeps a decimal id from being treated as valid.
		return !math.IsNaN(id) && !math.IsInf(id, 0) && math.Trunc(id) == id
	default:
		return false
	}
}

func writeRPC(w http.ResponseWriter, status int, response rpcResponse) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

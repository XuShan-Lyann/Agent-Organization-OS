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

// Package adapter is the server-side SDK for a third-party OpenAgent remote
// connector. A connector implements Executor and serves Handler over HTTPS with
// a certificate whose SPKI hash is registered in the control plane.
//
// The protocol is deliberately narrow and synchronous per execution:
//
//	GET    /v1/capabilities
//	POST   /v1/executions
//	GET    /v1/executions/{id}
//	DELETE /v1/executions/{id}
//
// Every request carries X-CC-Timestamp, X-CC-Nonce and X-CC-Signature; every
// response echoes the timestamp and nonce and signs the response body. The
// package does not terminate TLS, store credentials or decide whether a program
// is safe. Those remain deployment responsibilities.
package adapter

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	ProtocolVersion = "1.0"

	HeaderTimestamp      = "X-CC-Timestamp"
	HeaderNonce          = "X-CC-Nonce"
	HeaderSignature      = "X-CC-Signature"
	HeaderIdempotencyKey = "Idempotency-Key"

	timestampWindow  = 60 * time.Second
	maxRequestBytes  = 64 << 10
	maxResponseBytes = 512 << 10
	maxExecutionID   = 128
)

var (
	executionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	noncePattern       = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// Capabilities is the manifest shape the control plane registers and compares.
// Every field must match exactly during health negotiation.
type Capabilities struct {
	Streaming      bool   `json:"streaming"`
	ForceCancel    bool   `json:"force_cancel"`
	Resumable      bool   `json:"resumable"`
	MaxConcurrency int    `json:"max_concurrency"`
	QueueDepth     int    `json:"queue_depth"`
	Network        bool   `json:"network"`
	FileSystem     string `json:"file_system"`
}

// Manifest is returned by GET /v1/capabilities.
type Manifest struct {
	ProtocolVersion string       `json:"protocol_version"`
	AdapterVersion  string       `json:"adapter_version"`
	Capabilities    Capabilities `json:"capabilities"`
	Programs        []string     `json:"programs"`
}

// ExecutionRequest is one idempotent execution. ExecutionID is also the
// idempotency key: the same ID must return the same terminal record.
type ExecutionRequest struct {
	ExecutionID    string   `json:"execution_id"`
	Argv           []string `json:"argv"`
	MaxOutputBytes int64    `json:"max_output_bytes"`
}

// ExecutionResult is the terminal record. State must be succeeded, failed,
// cancelled or timed_out.
type ExecutionResult struct {
	State           string `json:"state"`
	ExitCode        int    `json:"exit_code"`
	Output          string `json:"output"`
	OutputTruncated bool   `json:"output_truncated"`
	DurationMS      int64  `json:"duration_ms"`
	Error           string `json:"error"`
}

// Executor runs one already-authorized argv. Implementations must respect ctx
// cancellation and must not assume the process tree is a shell.
type Executor interface {
	Execute(ctx context.Context, request ExecutionRequest) ExecutionResult
}

// ExecutorFunc adapts a function to Executor.
type ExecutorFunc func(context.Context, ExecutionRequest) ExecutionResult

func (f ExecutorFunc) Execute(ctx context.Context, request ExecutionRequest) ExecutionResult {
	return f(ctx, request)
}

// Config configures a Handler. Token and Executor are required.
type Config struct {
	Token            []byte
	AdapterVersion   string
	Capabilities     Capabilities
	Programs         []string
	Executor         Executor
	PublicURL        string
	ExecutionTimeout time.Duration
	MaxConcurrent    int
	MaxRecords       int
	Now              func() time.Time
}

// Handler serves the connector protocol.
type Handler struct {
	config    Config
	publicURL string
	now       func() time.Time
	slots     chan struct{}
	nonces    *nonceCache

	mu         sync.Mutex
	executions map[string]*execution
}

type execution struct {
	cancel   context.CancelFunc
	done     chan struct{}
	result   ExecutionResult
	finished time.Time
}

type auth struct {
	timestamp string
	nonce     string
}

// NewHandler validates the configuration and returns a handler. It never starts
// a listener or loads a TLS certificate.
func NewHandler(config Config) (*Handler, error) {
	if len(config.Token) < 16 {
		return nil, errors.New("adapter: token must be at least 16 bytes")
	}
	if strings.TrimSpace(config.AdapterVersion) == "" {
		return nil, errors.New("adapter: adapter version is required")
	}
	if config.Executor == nil {
		return nil, errors.New("adapter: executor is required")
	}
	if len(config.Programs) == 0 {
		return nil, errors.New("adapter: at least one program is required")
	}
	programs := make([]string, 0, len(config.Programs))
	seen := make(map[string]bool, len(config.Programs))
	for _, program := range config.Programs {
		if !validProgram(program) {
			return nil, fmt.Errorf("adapter: program %q must be an absolute POSIX path", program)
		}
		if seen[program] {
			return nil, fmt.Errorf("adapter: duplicate program %q", program)
		}
		seen[program] = true
		programs = append(programs, program)
	}
	publicURL := strings.TrimRight(strings.TrimSpace(config.PublicURL), "/")
	if publicURL != "" {
		parsed, err := url.Parse(publicURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
			return nil, errors.New("adapter: public URL must be absolute without userinfo, query or fragment")
		}
	}
	if config.ExecutionTimeout <= 0 {
		config.ExecutionTimeout = 5 * time.Minute
	}
	if config.ExecutionTimeout > time.Hour {
		return nil, errors.New("adapter: execution timeout must not exceed one hour")
	}
	if config.MaxConcurrent == 0 && config.Capabilities.MaxConcurrency > 0 {
		config.MaxConcurrent = config.Capabilities.MaxConcurrency
	}
	if config.MaxConcurrent <= 0 {
		config.MaxConcurrent = 4
	}
	if config.MaxConcurrent > 8 {
		return nil, errors.New("adapter: max concurrency must not exceed 8")
	}
	if config.Capabilities.MaxConcurrency == 0 {
		config.Capabilities.MaxConcurrency = config.MaxConcurrent
	}
	if config.Capabilities.MaxConcurrency != config.MaxConcurrent {
		return nil, errors.New("adapter: capabilities.max_concurrency must equal max concurrency")
	}
	if config.Capabilities.Streaming || config.Capabilities.Resumable {
		return nil, errors.New("adapter: streaming and resumable capabilities are not supported")
	}
	if config.Capabilities.FileSystem == "" {
		config.Capabilities.FileSystem = "workspace"
	}
	if config.Capabilities.FileSystem != "workspace" {
		return nil, errors.New("adapter: file_system must be workspace")
	}
	if config.Capabilities.QueueDepth < 0 || config.Capabilities.QueueDepth > 8 {
		return nil, errors.New("adapter: queue_depth must be between 0 and 8")
	}
	if config.MaxRecords <= 0 {
		config.MaxRecords = 1024
	}
	if config.MaxRecords < 16 || config.MaxRecords > 100000 {
		return nil, errors.New("adapter: max records must be between 16 and 100000")
	}
	config.Programs = programs
	now := config.Now
	if now == nil {
		now = time.Now
	}
	return &Handler{
		config:     config,
		publicURL:  publicURL,
		now:        now,
		slots:      make(chan struct{}, config.MaxConcurrent),
		nonces:     newNonceCache(4096),
		executions: make(map[string]*execution),
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestAuth, body, status, message := h.authenticate(r)
	if status != 0 {
		writeUnauthorized(w, status, message)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
		h.writeJSON(w, requestAuth, http.StatusOK, Manifest{
			ProtocolVersion: ProtocolVersion,
			AdapterVersion:  h.config.AdapterVersion,
			Capabilities:    h.config.Capabilities,
			Programs:        append([]string(nil), h.config.Programs...),
		})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/executions":
		h.start(w, r, requestAuth, body)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/executions/"):
		h.get(w, requestAuth, strings.TrimPrefix(r.URL.Path, "/v1/executions/"))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/executions/"):
		h.cancel(w, requestAuth, strings.TrimPrefix(r.URL.Path, "/v1/executions/"))
	default:
		h.writeError(w, requestAuth, http.StatusNotFound, "unknown connector route")
	}
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request, requestAuth auth, body []byte) {
	var request ExecutionRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		h.writeError(w, requestAuth, http.StatusBadRequest, "invalid execution request")
		return
	}
	if !executionIDPattern.MatchString(request.ExecutionID) {
		h.writeError(w, requestAuth, http.StatusBadRequest, "invalid execution id")
		return
	}
	if len(request.Argv) == 0 || !h.allowed(request.Argv[0]) {
		h.writeError(w, requestAuth, http.StatusForbidden, "program is not in the connector allowlist")
		return
	}
	if request.MaxOutputBytes < 0 || request.MaxOutputBytes > maxResponseBytes {
		h.writeError(w, requestAuth, http.StatusBadRequest, "max_output_bytes is outside the supported bound")
		return
	}
	h.mu.Lock()
	if existing, ok := h.executions[request.ExecutionID]; ok {
		h.mu.Unlock()
		select {
		case <-existing.done:
			h.writeJSON(w, requestAuth, http.StatusOK, existing.result)
		case <-r.Context().Done():
			h.writeError(w, requestAuth, http.StatusConflict, "an execution with this id is still running")
		}
		return
	}
	h.mu.Unlock()

	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		h.writeError(w, requestAuth, http.StatusTooManyRequests, "connector is at its concurrency limit")
		return
	}

	h.mu.Lock()
	if existing, ok := h.executions[request.ExecutionID]; ok {
		h.mu.Unlock()
		select {
		case <-existing.done:
			h.writeJSON(w, requestAuth, http.StatusOK, existing.result)
		case <-r.Context().Done():
			h.writeError(w, requestAuth, http.StatusConflict, "an execution with this id is still running")
		}
		return
	}
	h.pruneLocked()
	if len(h.executions) >= h.config.MaxRecords {
		h.mu.Unlock()
		h.writeError(w, requestAuth, http.StatusTooManyRequests, "connector execution record limit reached")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.config.ExecutionTimeout)
	entry := &execution{cancel: cancel, done: make(chan struct{})}
	h.executions[request.ExecutionID] = entry
	h.mu.Unlock()
	defer cancel()

	result := h.config.Executor.Execute(ctx, request)
	result = normalizeResult(result, request.MaxOutputBytes)
	h.mu.Lock()
	entry.result = result
	entry.finished = h.now()
	close(entry.done)
	h.mu.Unlock()
	h.writeJSON(w, requestAuth, http.StatusOK, result)
}

func (h *Handler) pruneLocked() {
	for len(h.executions) >= h.config.MaxRecords {
		var oldestID string
		var oldest time.Time
		for id, entry := range h.executions {
			select {
			case <-entry.done:
				if oldestID == "" || entry.finished.Before(oldest) {
					oldestID, oldest = id, entry.finished
				}
			default:
			}
		}
		if oldestID == "" {
			return
		}
		delete(h.executions, oldestID)
	}
}

func (h *Handler) get(w http.ResponseWriter, requestAuth auth, id string) {
	if !validExecutionID(id) {
		h.writeError(w, requestAuth, http.StatusNotFound, "unknown execution")
		return
	}
	h.mu.Lock()
	entry, ok := h.executions[id]
	h.mu.Unlock()
	if !ok {
		h.writeError(w, requestAuth, http.StatusNotFound, "unknown execution")
		return
	}
	select {
	case <-entry.done:
		h.writeJSON(w, requestAuth, http.StatusOK, entry.result)
	default:
		h.writeError(w, requestAuth, http.StatusConflict, "execution is still running")
	}
}

func (h *Handler) cancel(w http.ResponseWriter, requestAuth auth, id string) {
	if !validExecutionID(id) {
		h.writeError(w, requestAuth, http.StatusNotFound, "unknown execution")
		return
	}
	h.mu.Lock()
	entry, ok := h.executions[id]
	if ok && entry.cancel != nil {
		entry.cancel()
	}
	h.mu.Unlock()
	if !ok {
		h.writeError(w, requestAuth, http.StatusNotFound, "unknown execution")
		return
	}
	select {
	case <-entry.done:
		h.writeJSON(w, requestAuth, http.StatusOK, map[string]bool{"cancelled": false})
	default:
		h.writeJSON(w, requestAuth, http.StatusOK, map[string]bool{"cancelled": true})
	}
}

func (h *Handler) allowed(program string) bool {
	for _, candidate := range h.config.Programs {
		if candidate == program {
			return true
		}
	}
	return false
}

func (h *Handler) authenticate(r *http.Request) (auth, []byte, int, string) {
	timestamp := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	nonce := strings.TrimSpace(r.Header.Get(HeaderNonce))
	signature := strings.TrimPrefix(strings.TrimSpace(r.Header.Get(HeaderSignature)), "sha256=")
	if timestamp == "" || !noncePattern.MatchString(nonce) || len(signature) != 64 {
		return auth{}, nil, http.StatusUnauthorized, "missing connector authentication headers"
	}
	seconds, err := parseInt64(timestamp)
	if err != nil {
		return auth{}, nil, http.StatusUnauthorized, "invalid connector timestamp"
	}
	signedAt := time.Unix(seconds, 0)
	now := h.now()
	if signedAt.Before(now.Add(-timestampWindow)) || signedAt.After(now.Add(timestampWindow)) {
		return auth{}, nil, http.StatusUnauthorized, "connector timestamp is outside the freshness window"
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil || len(body) > maxRequestBytes {
		return auth{}, nil, http.StatusRequestEntityTooLarge, "connector request is too large"
	}
	want := RequestSignature(h.config.Token, r.Method, h.requestURI(r), timestamp, nonce, BodyHash(body))
	if !hmac.Equal([]byte(strings.ToLower(signature)), []byte(want)) {
		return auth{}, nil, http.StatusUnauthorized, "connector request signature is invalid"
	}
	if !h.nonces.accept(nonce, now) {
		return auth{}, nil, http.StatusUnauthorized, "connector nonce was already used"
	}
	return auth{timestamp: timestamp, nonce: nonce}, body, 0, ""
}

func (h *Handler) requestURI(r *http.Request) string {
	if h.publicURL != "" {
		return h.publicURL + r.URL.RequestURI()
	}
	return "https://" + r.Host + r.URL.RequestURI()
}

func (h *Handler) writeJSON(w http.ResponseWriter, requestAuth auth, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "adapter: encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderTimestamp, requestAuth.timestamp)
	w.Header().Set(HeaderNonce, requestAuth.nonce)
	w.Header().Set(HeaderSignature, "sha256="+ResponseSignature(h.config.Token, requestAuth.timestamp, requestAuth.nonce, BodyHash(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (h *Handler) writeError(w http.ResponseWriter, requestAuth auth, status int, message string) {
	h.writeJSON(w, requestAuth, status, map[string]string{"error": message})
}

func writeUnauthorized(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// RequestSignature signs METHOD, the absolute request URI, timestamp, nonce and
// the SHA-256 of the body.
func RequestSignature(token []byte, method, uri, timestamp, nonce, bodyHash string) string {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte(method + "\n" + uri + "\n" + timestamp + "\n" + nonce + "\n" + bodyHash))
	return hex.EncodeToString(mac.Sum(nil))
}

// ResponseSignature signs the response marker, echoed timestamp, nonce and body
// hash.
func ResponseSignature(token []byte, timestamp, nonce, bodyHash string) string {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte("response\n" + timestamp + "\n" + nonce + "\n" + bodyHash))
	return hex.EncodeToString(mac.Sum(nil))
}

// BodyHash returns the lowercase SHA-256 hex digest used by the protocol.
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func normalizeResult(result ExecutionResult, maxOutput int64) ExecutionResult {
	switch result.State {
	case "succeeded", "failed", "cancelled", "timed_out":
	default:
		result.State = "failed"
		if result.Error == "" {
			result.Error = "executor returned an invalid state"
		}
	}
	if result.DurationMS < 0 {
		result.DurationMS = 0
	}
	if maxOutput < 0 {
		maxOutput = 0
	}
	if int64(len(result.Output)) > maxOutput {
		result.Output = result.Output[:maxOutput]
		result.OutputTruncated = true
	}
	if len(result.Output) > maxResponseBytes {
		result.Output = result.Output[:maxResponseBytes]
		result.OutputTruncated = true
	}
	return result
}

func validProgram(value string) bool {
	if value == "" || strings.ContainsRune(value, 0) || !path.IsAbs(value) {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func validExecutionID(value string) bool {
	return executionIDPattern.MatchString(value) && len(value) <= maxExecutionID
}

func parseInt64(value string) (int64, error) {
	var result int64
	if value == "" {
		return 0, errors.New("empty integer")
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 0, errors.New("invalid integer")
		}
		if result > (1<<63-1-int64(digit-'0'))/10 {
			return 0, errors.New("integer overflow")
		}
		result = result*10 + int64(digit-'0')
	}
	return result, nil
}

type nonceCache struct {
	mu   sync.Mutex
	seen map[string]time.Time
	max  int
}

func newNonceCache(max int) *nonceCache {
	return &nonceCache{seen: make(map[string]time.Time), max: max}
}

func (c *nonceCache) accept(nonce string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if expiry, ok := c.seen[nonce]; ok && now.Before(expiry) {
		return false
	}
	if len(c.seen) >= c.max {
		var oldestKey string
		var oldestExpiry time.Time
		for key, expiry := range c.seen {
			if !now.Before(expiry) {
				delete(c.seen, key)
				continue
			}
			if oldestKey == "" || expiry.Before(oldestExpiry) {
				oldestKey, oldestExpiry = key, expiry
			}
		}
		if len(c.seen) >= c.max && oldestKey != "" {
			// Bounded memory wins over perfect replay memory: an evicted nonce can
			// only be reused inside the timestamp window, and writes are still
			// protected by their idempotency key.
			delete(c.seen, oldestKey)
		}
	}
	c.seen[nonce] = now.Add(timestampWindow)
	return true
}

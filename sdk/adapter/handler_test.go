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

package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testConnector struct {
	t       *testing.T
	token   []byte
	baseURL string
	client  *http.Client
	counter int64
}

func newTestConnector(t *testing.T, executor Executor, programs ...string) (*testConnector, *Handler) {
	t.Helper()
	if len(programs) == 0 {
		programs = []string{"/bin/true"}
	}
	handler, err := NewHandler(Config{
		Token:          []byte("0123456789abcdef"),
		AdapterVersion: "test-1.0.0",
		Capabilities: Capabilities{
			Streaming: false, ForceCancel: true, Resumable: false,
			MaxConcurrency: 2, QueueDepth: 4, Network: false, FileSystem: "workspace",
		},
		Programs:  programs,
		Executor:  executor,
		PublicURL: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	handler.publicURL = server.URL
	return &testConnector{t: t, token: []byte("0123456789abcdef"), baseURL: server.URL, client: server.Client()}, handler
}

func (c *testConnector) nonce() string {
	value := atomic.AddInt64(&c.counter, 1)
	return fmt.Sprintf("%032x", value)
}

func (c *testConnector) do(method, path string, body []byte) (int, []byte) {
	c.t.Helper()
	return c.doWithHeaders(method, path, body, fmt.Sprintf("%d", time.Now().Unix()), c.nonce(), "")
}

func (c *testConnector) doWithHeaders(method, path string, body []byte, timestamp, nonce, override string) (int, []byte) {
	c.t.Helper()
	uri := c.baseURL + path
	request, err := http.NewRequest(method, uri, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	signature := RequestSignature(c.token, method, uri, timestamp, nonce, BodyHash(body))
	if override != "" {
		signature = override
	}
	request.Header.Set(HeaderTimestamp, timestamp)
	request.Header.Set(HeaderNonce, nonce)
	request.Header.Set(HeaderSignature, "sha256="+signature)
	if method == http.MethodPost {
		request.Header.Set(HeaderIdempotencyKey, executionIDFromBody(body))
	}
	response, err := c.client.Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	got := strings.TrimPrefix(response.Header.Get(HeaderSignature), "sha256=")
	if got != "" {
		if response.Header.Get(HeaderNonce) != nonce || response.Header.Get(HeaderTimestamp) != timestamp {
			c.t.Fatalf("response did not echo request auth: %v", response.Header)
		}
		want := ResponseSignature(c.token, timestamp, nonce, BodyHash(data))
		if got != want {
			c.t.Fatalf("response signature mismatch")
		}
	}
	return response.StatusCode, data
}

func executionIDFromBody(body []byte) string {
	var probe struct {
		ExecutionID string `json:"execution_id"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return ""
	}
	return probe.ExecutionID
}

func TestNewHandlerRejectsUnsafeConfig(t *testing.T) {
	executor := ExecutorFunc(func(context.Context, ExecutionRequest) ExecutionResult { return ExecutionResult{State: "succeeded"} })
	cases := []Config{
		{Token: []byte("short"), AdapterVersion: "v", Programs: []string{"/bin/true"}, Executor: executor},
		{Token: []byte("0123456789abcdef"), Programs: []string{"/bin/true"}, Executor: executor},
		{Token: []byte("0123456789abcdef"), AdapterVersion: "v", Executor: executor},
		{Token: []byte("0123456789abcdef"), AdapterVersion: "v", Programs: []string{"bin/true"}, Executor: executor},
		{Token: []byte("0123456789abcdef"), AdapterVersion: "v", Programs: []string{"/bin/../bin/true"}, Executor: executor},
	}
	for _, config := range cases {
		if _, err := NewHandler(config); err == nil {
			t.Fatalf("config was accepted: %+v", config)
		}
	}
}

func TestManifest(t *testing.T) {
	connector, _ := newTestConnector(t, ExecutorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{State: "succeeded"}
	}))
	status, body := connector.do(http.MethodGet, "/v1/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, body)
	}
	var manifest Manifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ProtocolVersion != ProtocolVersion || manifest.AdapterVersion != "test-1.0.0" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Capabilities.ForceCancel != true || manifest.Capabilities.MaxConcurrency != 2 {
		t.Fatalf("capabilities = %+v", manifest.Capabilities)
	}
	if len(manifest.Programs) != 1 || manifest.Programs[0] != "/bin/true" {
		t.Fatalf("programs = %v", manifest.Programs)
	}
}

func TestExecutionIsIdempotentAndTruncates(t *testing.T) {
	var calls int64
	connector, _ := newTestConnector(t, ExecutorFunc(func(ctx context.Context, request ExecutionRequest) ExecutionResult {
		atomic.AddInt64(&calls, 1)
		return ExecutionResult{State: "succeeded", ExitCode: 0, Output: "abcdef", DurationMS: 7}
	}))
	body, _ := json.Marshal(ExecutionRequest{ExecutionID: "exec-1", Argv: []string{"/bin/true"}, MaxOutputBytes: 3})
	status, data := connector.do(http.MethodPost, "/v1/executions", body)
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, data)
	}
	var first ExecutionResult
	if err := json.Unmarshal(data, &first); err != nil {
		t.Fatal(err)
	}
	if first.Output != "abc" || !first.OutputTruncated || first.State != "succeeded" {
		t.Fatalf("first = %+v", first)
	}
	status, second := connector.do(http.MethodPost, "/v1/executions", body)
	if status != http.StatusOK {
		t.Fatalf("second status %d: %s", status, second)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("executor ran %d times", calls)
	}
	status, recovered := connector.do(http.MethodGet, "/v1/executions/exec-1", nil)
	if status != http.StatusOK {
		t.Fatalf("get status %d: %s", status, recovered)
	}
	var record ExecutionResult
	if err := json.Unmarshal(recovered, &record); err != nil {
		t.Fatal(err)
	}
	if record.Output != first.Output || record.OutputTruncated != first.OutputTruncated {
		t.Fatalf("recovered = %+v", record)
	}
}

func TestRejectsUnknownProgramAndReplay(t *testing.T) {
	connector, _ := newTestConnector(t, ExecutorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{State: "succeeded"}
	}), "/bin/true")
	body, _ := json.Marshal(ExecutionRequest{ExecutionID: "exec-2", Argv: []string{"/bin/false"}, MaxOutputBytes: 16})
	status, _ := connector.do(http.MethodPost, "/v1/executions", body)
	if status != http.StatusForbidden {
		t.Fatalf("unknown program status = %d", status)
	}
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	nonce := connector.nonce()
	status, _ = connector.doWithHeaders(http.MethodGet, "/v1/capabilities", nil, timestamp, nonce, "")
	if status != http.StatusOK {
		t.Fatalf("first status = %d", status)
	}
	status, _ = connector.doWithHeaders(http.MethodGet, "/v1/capabilities", nil, timestamp, nonce, "")
	if status != http.StatusUnauthorized {
		t.Fatalf("replay status = %d", status)
	}
}

func TestInvalidSignatureAndTimestamp(t *testing.T) {
	connector, _ := newTestConnector(t, ExecutorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		return ExecutionResult{State: "succeeded"}
	}))
	status, _ := connector.doWithHeaders(http.MethodGet, "/v1/capabilities", nil, fmt.Sprintf("%d", time.Now().Unix()), connector.nonce(), strings.Repeat("0", 64))
	if status != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d", status)
	}
	status, _ = connector.doWithHeaders(http.MethodGet, "/v1/capabilities", nil, "1", connector.nonce(), "")
	if status != http.StatusUnauthorized {
		t.Fatalf("stale timestamp status = %d", status)
	}
}

func TestCancel(t *testing.T) {
	started := make(chan struct{})
	connector, _ := newTestConnector(t, ExecutorFunc(func(ctx context.Context, request ExecutionRequest) ExecutionResult {
		close(started)
		<-ctx.Done()
		return ExecutionResult{State: "cancelled", ExitCode: -1, Error: "cancelled by operator"}
	}))
	body, _ := json.Marshal(ExecutionRequest{ExecutionID: "exec-cancel", Argv: []string{"/bin/true"}, MaxOutputBytes: 16})
	done := make(chan int, 1)
	go func() {
		status, _ := connector.do(http.MethodPost, "/v1/executions", body)
		done <- status
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not start")
	}
	status, data := connector.do(http.MethodDelete, "/v1/executions/exec-cancel", nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"cancelled":true`) {
		t.Fatalf("cancel = %d %s", status, data)
	}
	select {
	case status := <-done:
		if status != http.StatusOK {
			t.Fatalf("post status = %d", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("execution did not return")
	}
	status, data = connector.do(http.MethodGet, "/v1/executions/exec-cancel", nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"cancelled"`) {
		t.Fatalf("get = %d %s", status, data)
	}
}

func TestGetRunningConflict(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	connector, _ := newTestConnector(t, ExecutorFunc(func(context.Context, ExecutionRequest) ExecutionResult {
		close(started)
		<-release
		return ExecutionResult{State: "succeeded"}
	}))
	body, _ := json.Marshal(ExecutionRequest{ExecutionID: "exec-running", Argv: []string{"/bin/true"}, MaxOutputBytes: 16})
	done := make(chan int, 1)
	go func() {
		status, _ := connector.do(http.MethodPost, "/v1/executions", body)
		done <- status
	}()
	<-started
	status, _ := connector.do(http.MethodGet, "/v1/executions/exec-running", nil)
	if status != http.StatusConflict {
		t.Fatalf("running get status = %d", status)
	}
	close(release)
	if status := <-done; status != http.StatusOK {
		t.Fatalf("post status = %d", status)
	}
}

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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestObservabilityForwarderDeliversReadOnlyExports(t *testing.T) {
	fixture := newLocalFixture(t)
	if _, err := fixture.store.Execute(ctx, mock, "exec-forward", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "forwarded")); err != nil {
		t.Fatal(err)
	}

	type received struct {
		signal  string
		project string
		auth    string
		spans   int
		metrics int
	}
	var (
		mu       sync.Mutex
		got      []received
		response = http.StatusOK
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		status := response
		mu.Unlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		var document map[string]any
		if err := json.NewDecoder(r.Body).Decode(&document); err != nil {
			t.Errorf("collector decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		entry := received{
			signal:  r.Header.Get("X-Command-Center-Signal"),
			project: r.Header.Get("X-Command-Center-Project"),
			auth:    r.Header.Get("Authorization"),
		}
		switch entry.signal {
		case "traces":
			spans, _ := document["resourceSpans"].([]any)
			entry.spans = len(spans)
		case "metrics":
			metrics, _ := document["resourceMetrics"].([]any)
			entry.metrics = len(metrics)
		default:
			t.Errorf("unexpected signal %q", entry.signal)
		}
		got = append(got, entry)
	}))
	defer server.Close()

	forwarder, err := NewObservabilityForwarder(fixture.store, operator, server.URL, "collector-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := forwarder.ForwardOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if delivered != 2 {
		t.Fatalf("delivered=%d", delivered)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("received=%+v", got)
	}
	for _, entry := range got {
		if entry.auth != "Bearer collector-token" {
			t.Fatalf("auth=%q", entry.auth)
		}
		if entry.project != "demo" {
			t.Fatalf("project=%q", entry.project)
		}
	}
	if got[0].signal != "traces" || got[0].spans < 1 || got[1].signal != "metrics" || got[1].metrics < 1 {
		t.Fatalf("signals=%+v", got)
	}
	forwarded, lastRun, lastError := forwarder.Status()
	if forwarded != 2 || lastRun.IsZero() || lastError != "" {
		t.Fatalf("status=%d %v %q", forwarded, lastRun, lastError)
	}
}

func TestObservabilityForwarderRecordsCollectorFailures(t *testing.T) {
	fixture := newLocalFixture(t)
	var status = 500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	defer server.Close()
	forwarder, err := NewObservabilityForwarder(fixture.store, operator, server.URL, "collector-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forwarder.ForwardOnce(ctx); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("err=%v", err)
	}
	_, _, lastError := forwarder.Status()
	if !strings.Contains(lastError, "status 500") {
		t.Fatalf("lastError=%q", lastError)
	}
	// A recovered collector is picked up on the next tick.
	status = 200
	delivered, err := forwarder.ForwardOnce(ctx)
	if err != nil || delivered != 2 {
		t.Fatalf("delivered=%d err=%v", delivered, err)
	}
}

func TestObservabilityForwarderEndpointPolicy(t *testing.T) {
	fixture := newLocalFixture(t)
	cases := []struct {
		endpoint string
		ok       bool
	}{
		{"http://127.0.0.1:4318/v1/traces", true},
		{"http://localhost:4318", true},
		{"https://collector.example.com/v1/traces", true},
		{"http://collector.example.com/v1/traces", false},
		{"", false},
		{"not-a-url", false},
		{"http://user:pass@127.0.0.1:4318", false},
		{"/relative/path", false},
	}
	for _, tc := range cases {
		_, err := NewObservabilityForwarder(fixture.store, operator, tc.endpoint, "token", nil)
		if tc.ok && err != nil {
			t.Fatalf("endpoint %q rejected: %v", tc.endpoint, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("endpoint %q accepted", tc.endpoint)
		}
	}
	if _, err := NewObservabilityForwarder(fixture.store, mock, "https://collector.example.com", "token", nil); err == nil {
		t.Fatal("non-human principal accepted")
	}
}

func TestObservabilityForwarderRunStopsOnCancelledContext(t *testing.T) {
	fixture := newLocalFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	forwarder, err := NewObservabilityForwarder(fixture.store, operator, server.URL, "token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); forwarder.Run(runCtx, 10*time.Millisecond) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop on cancelled context")
	}
}

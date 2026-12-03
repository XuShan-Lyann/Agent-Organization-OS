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
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ObservabilityForwarder pushes the same read-only OTLP documents the governed
// API exports to an OTLP/HTTP-compatible collector. It never mutates store
// state: every read goes through the existing human-authorized Traces and
// Metrics paths, so a misconfigured collector cannot widen any permission.
//
// Delivery is best-effort and single-attempt per document; scheduling and
// retries belong to the operator (Run wraps ForwardOnce on a fixed interval).
// The collector credential is supplied out of band and is never persisted.
type ObservabilityForwarder struct {
	store     *Store
	principal Principal
	endpoint  string
	token     string
	client    *http.Client

	mu           sync.Mutex
	lastError    string
	lastRun      time.Time
	forwarded    uint64
	traceCursors map[string]traceCursor
}

type traceCursor struct {
	after   int64
	afterID string
}

func NewObservabilityForwarder(store *Store, principal Principal, endpoint, token string, client *http.Client) (*ObservabilityForwarder, error) {
	if store == nil {
		return nil, errors.New("store is required")
	}
	if err := authorize(principal, Human); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, errors.New("collector endpoint must be an absolute URL")
	}
	if parsed.User != nil {
		return nil, errors.New("collector endpoint must not carry credentials")
	}
	if parsed.Scheme == "http" {
		// Plaintext is only acceptable to loopback collectors, which is how the
		// in-process tests and local otelcol deployments are exercised.
		host := parsed.Hostname()
		ip := net.ParseIP(host)
		loopback := ip != nil && ip.IsLoopback() || host == "localhost" || strings.HasSuffix(host, ".localhost")
		if !loopback {
			return nil, errors.New("plaintext collector endpoint is only allowed on loopback")
		}
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &ObservabilityForwarder{
		store: store, principal: principal,
		endpoint: parsed.String(), token: token, client: client,
		traceCursors: make(map[string]traceCursor),
	}, nil
}

// ForwardOnce exports and delivers the current trace and metric documents for
// every project the principal can read. It returns the number of documents
// delivered (two per project on a healthy collector).
func (f *ObservabilityForwarder) ForwardOnce(ctx context.Context) (int, error) {
	projects, err := f.store.Projects(ctx, f.principal)
	if err != nil {
		f.record(err)
		return 0, err
	}
	delivered := 0
	for _, project := range projects {
		f.mu.Lock()
		cursor := f.traceCursors[project.ID]
		f.mu.Unlock()
		// Metrics are a point-in-time snapshot; traces are an append-only
		// sequence, so only new frames are forwarded after the first tick.
		trace, err := f.store.Traces(ctx, f.principal, project.ID, TraceRequest{After: cursor.after, AfterID: cursor.afterID})
		if err != nil {
			f.record(err)
			return delivered, err
		}
		metric, err := f.store.Metrics(ctx, f.principal, project.ID)
		if err != nil {
			f.record(err)
			return delivered, err
		}
		if err := f.deliver(ctx, "traces", project.ID, trace.OTLP); err != nil {
			f.record(err)
			return delivered, err
		}
		if trace.NextAfter > cursor.after || trace.NextAfterID != cursor.afterID {
			f.mu.Lock()
			f.traceCursors[project.ID] = traceCursor{after: trace.NextAfter, afterID: trace.NextAfterID}
			f.mu.Unlock()
		}
		delivered++
		if err := f.deliver(ctx, "metrics", project.ID, metric.OTLP); err != nil {
			f.record(err)
			return delivered, err
		}
		delivered++
	}
	f.mu.Lock()
	f.lastError = ""
	f.lastRun = time.Now()
	f.forwarded += uint64(delivered)
	f.mu.Unlock()
	return delivered, nil
}

func (f *ObservabilityForwarder) deliver(ctx context.Context, signal, project string, document any) error {
	body, err := json.Marshal(document)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if f.token != "" {
		request.Header.Set("Authorization", "Bearer "+f.token)
	}
	request.Header.Set("X-Command-Center-Signal", signal)
	request.Header.Set("X-Command-Center-Project", project)
	response, err := f.client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _, _ = io.Copy(io.Discard, response.Body); _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("collector rejected %s export for %s with status %d", signal, project, response.StatusCode)
	}
	return nil
}

// Run forwards on a fixed interval until the context is cancelled. A failure
// on one tick does not stop the loop; the error is recorded for Status.
func (f *ObservabilityForwarder) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// The loop context keeps running past an individual tick failure.
			_, _ = f.ForwardOnce(ctx)
		}
	}
}

// Status reports the forwarder's own bookkeeping. It never reads secrets.
func (f *ObservabilityForwarder) Status() (forwarded uint64, lastRun time.Time, lastError string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forwarded, f.lastRun, f.lastError
}

func (f *ObservabilityForwarder) record(err error) {
	f.mu.Lock()
	f.lastError = err.Error()
	f.lastRun = time.Now()
	f.mu.Unlock()
}

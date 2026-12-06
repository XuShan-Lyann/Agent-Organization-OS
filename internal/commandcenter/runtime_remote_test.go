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
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type remoteFixture struct {
	server   *httptest.Server
	token    []byte
	programs []string
	caps     AdapterCapabilities
	version  string
	manifest *remoteManifest
	mode     atomic.Value // "success", "drop", "unsigned"
	posts    atomic.Int64
	gets     atomic.Int64
	deletes  atomic.Int64
}

func newRemoteFixture(t *testing.T, version string, caps AdapterCapabilities, programs []string) *remoteFixture {
	t.Helper()
	fixture := &remoteFixture{token: []byte("remote-test-token-0123456789"), programs: programs, caps: caps, version: version}
	fixture.manifest = &remoteManifest{ProtocolVersion: ProtocolVersion, AdapterVersion: version, Capabilities: caps, Programs: programs}
	fixture.mode.Store("success")
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := verifyRemoteRequest(r, fixture.token); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
			if fixture.mode.Load().(string) == "unsigned" {
				body, _ := json.Marshal(fixture.manifest)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
				return
			}
			writeRemoteJSON(w, r, fixture.token, http.StatusOK, fixture.manifest)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/executions":
			fixture.posts.Add(1)
			body, _ := io.ReadAll(r.Body)
			var request remoteExecuteRequest
			if json.Unmarshal(body, &request) != nil || request.ExecutionID == "" {
				http.Error(w, "invalid execution", http.StatusBadRequest)
				return
			}
			switch fixture.mode.Load().(string) {
			case "hold-unconfirmed":
				<-r.Context().Done()
			case "drop":
				// Simulate a lost response: the connector accepted the work but the
				// client never sees the terminal record on this connection.
				if hijacker, ok := w.(http.Hijacker); ok {
					if conn, _, err := hijacker.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				http.Error(w, "drop", http.StatusBadGateway)
			case "unsigned":
				body, _ := json.Marshal(remoteExecution{State: ExecutionSucceeded, ExitCode: 0, Output: "unsigned"})
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			default:
				writeRemoteJSON(w, r, fixture.token, http.StatusOK, remoteExecution{
					State: ExecutionSucceeded, ExitCode: 0, Output: "hello from connector", DurationMS: 12,
				})
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/executions/"):
			fixture.gets.Add(1)
			if fixture.mode.Load().(string) == "hold-unconfirmed" {
				writeRemoteJSON(w, r, fixture.token, http.StatusOK, remoteExecution{State: ExecutionRunning})
				return
			}
			if fixture.mode.Load().(string) == "unsigned" {
				body, _ := json.Marshal(remoteExecution{State: ExecutionSucceeded, Output: "recovered"})
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
				return
			}
			writeRemoteJSON(w, r, fixture.token, http.StatusOK, remoteExecution{
				State: ExecutionSucceeded, ExitCode: 0, Output: "recovered", DurationMS: 25,
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/executions/"):
			fixture.deletes.Add(1)
			writeRemoteJSON(w, r, fixture.token, http.StatusOK, remoteCancelResponse{Cancelled: true})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *remoteFixture) pin() string {
	sum := sha256.Sum256(f.server.Certificate().RawSubjectPublicKeyInfo)
	return base64.RawStdEncoding.EncodeToString(sum[:])
}

func verifyRemoteRequest(r *http.Request, token []byte) error {
	timestamp := r.Header.Get("X-CC-Timestamp")
	nonce := r.Header.Get("X-CC-Nonce")
	signature := strings.TrimPrefix(r.Header.Get("X-CC-Signature"), "sha256=")
	if timestamp == "" || nonce == "" || signature == "" {
		return errors.New("missing signature headers")
	}
	issued, err := time.ParseDuration(timestamp + "s")
	if err != nil {
		return errors.New("bad timestamp")
	}
	if delta := time.Since(time.Unix(int64(issued.Seconds()), 0)); delta > remoteTimestampWindow || delta < -remoteTimestampWindow {
		return errors.New("stale timestamp")
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	want := remoteRequestSignature(token, r.Method, "https://"+r.Host+r.URL.RequestURI(), timestamp, nonce, remoteRequestBody(body))
	if signature != want {
		return errors.New("bad signature")
	}
	return nil
}

func writeRemoteJSON(w http.ResponseWriter, r *http.Request, token []byte, status int, value any) {
	body, _ := json.Marshal(value)
	timestamp := r.Header.Get("X-CC-Timestamp")
	nonce := r.Header.Get("X-CC-Nonce")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-CC-Timestamp", timestamp)
	w.Header().Set("X-CC-Nonce", nonce)
	w.Header().Set("X-CC-Signature", "sha256="+remoteResponseSignature(token, timestamp, nonce, remoteRequestBody(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func registerRemoteAdapter(t *testing.T, s *Store, fixture *remoteFixture, id string) Adapter {
	t.Helper()
	adapter, err := s.RegisterAdapter(ctx, operator, "register-"+id, DefaultWorkspace, NewAdapter{
		ID: id, Kind: AdapterRemote, Version: fixture.version, Capabilities: fixture.caps, CredentialRef: "remote-ref",
		Remote: &RemoteAdapterConfig{Endpoint: fixture.server.URL, TLSSPKISHA256: fixture.pin(), Programs: fixture.programs},
	})
	return must(t, adapter, err)
}

func mustHealth(t *testing.T, s *Store, key string, adapter Adapter) Adapter {
	t.Helper()
	checked, err := s.CheckAdapterHealth(ctx, operator, key, DefaultWorkspace, adapter.ID)
	return must(t, checked, err)
}

func mustAdapters(t *testing.T, s *Store) []Adapter {
	t.Helper()
	adapters, err := s.Adapters(ctx, operator, DefaultWorkspace)
	return must(t, adapters, err)
}

func TestRemoteAdapterRegistrationValidation(t *testing.T) {
	fixture := newRemoteFixture(t, "1.0.0", AdapterCapabilities{MaxConcurrency: 1, Network: true, FileSystem: "workspace"}, []string{"/usr/bin/echo"})
	s := setup(t)
	base := NewAdapter{
		ID: "remote", Kind: AdapterRemote, Version: "1.0.0",
		Capabilities:  AdapterCapabilities{MaxConcurrency: 1, Network: true, FileSystem: "workspace"},
		CredentialRef: "remote-ref",
		Remote:        &RemoteAdapterConfig{Endpoint: fixture.server.URL, TLSSPKISHA256: fixture.pin(), Programs: []string{"/usr/bin/echo"}},
	}
	cases := []struct {
		name   string
		mutate func(*NewAdapter)
	}{
		{"http endpoint", func(in *NewAdapter) { in.Remote.Endpoint = "http://connector.example" }},
		{"userinfo endpoint", func(in *NewAdapter) { in.Remote.Endpoint = "https://user:pass@connector.example" }},
		{"query endpoint", func(in *NewAdapter) { in.Remote.Endpoint = "https://connector.example?x=1" }},
		{"missing credential", func(in *NewAdapter) { in.CredentialRef = "" }},
		{"network disabled", func(in *NewAdapter) { in.Capabilities.Network = false }},
		{"bad pin", func(in *NewAdapter) { in.Remote.TLSSPKISHA256 = "not-a-pin" }},
		{"relative program", func(in *NewAdapter) { in.Remote.Programs = []string{"echo"} }},
		{"local config", func(in *NewAdapter) { in.Local = &LocalAdapterConfig{Root: t.TempDir()} }},
		{"missing remote", func(in *NewAdapter) { in.Remote = nil }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			input := base
			remote := *base.Remote
			input.Remote = &remote
			test.mutate(&input)
			_, err := s.RegisterAdapter(ctx, operator, "invalid-"+test.name, DefaultWorkspace, input)
			requireError(t, err, ErrInvalid)
		})
	}
	adapter := registerRemoteAdapter(t, s, fixture, "remote")
	if adapter.Kind != AdapterRemote || adapter.Remote == nil || adapter.Remote.Endpoint != fixture.server.URL {
		t.Fatalf("adapter=%+v", adapter)
	}
	stored := mustAdapters(t, s)
	if len(stored) != 1 || stored[0].Remote == nil || stored[0].Remote.TLSSPKISHA256 != fixture.pin() {
		t.Fatalf("stored=%+v", stored)
	}
}

func TestRemoteAdapterHealthNegotiation(t *testing.T) {
	caps := AdapterCapabilities{ForceCancel: true, MaxConcurrency: 2, Network: true, FileSystem: "workspace"}
	fixture := newRemoteFixture(t, "2.1.0", caps, []string{"/usr/bin/echo", "/usr/bin/true"})
	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{"remote-ref": {RemoteToken: fixture.token}}}
	adapter := registerRemoteAdapter(t, s, fixture, "remote")
	healthy := mustHealth(t, s, "health", adapter)
	if healthy.Health != HealthHealthy || healthy.HealthDetail == "" {
		t.Fatalf("healthy=%+v", healthy)
	}

	fixture.manifest = &remoteManifest{ProtocolVersion: ProtocolVersion, AdapterVersion: "9.9.9", Capabilities: caps, Programs: fixture.programs}
	stale := mustHealth(t, s, "health-version", adapter)
	if stale.Health != HealthUnhealthy || !strings.Contains(stale.HealthDetail, "version") {
		t.Fatalf("stale=%+v", stale)
	}

	fixture.manifest = &remoteManifest{ProtocolVersion: ProtocolVersion, AdapterVersion: fixture.version, Capabilities: caps, Programs: []string{"/usr/bin/other"}}
	mismatch := mustHealth(t, s, "health-programs", adapter)
	if mismatch.Health != HealthUnhealthy || !strings.Contains(mismatch.HealthDetail, "allowlist") {
		t.Fatalf("mismatch=%+v", mismatch)
	}

	fixture.manifest = &remoteManifest{ProtocolVersion: ProtocolVersion, AdapterVersion: fixture.version, Capabilities: caps, Programs: fixture.programs}
	fixture.mode.Store("unsigned")
	unsigned := mustHealth(t, s, "health-unsigned", adapter)
	if unsigned.Health != HealthUnhealthy {
		t.Fatalf("unsigned=%+v", unsigned)
	}
}

func TestRemoteExecutionSuccessIdempotencyAndRecovery(t *testing.T) {
	caps := AdapterCapabilities{ForceCancel: true, MaxConcurrency: 1, Network: true, FileSystem: "workspace"}
	fixture := newRemoteFixture(t, "1.0.0", caps, []string{"/usr/bin/echo"})
	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{"remote-ref": {RemoteToken: fixture.token}}}
	adapter := registerRemoteAdapter(t, s, fixture, "remote")
	mustHealth(t, s, "health-before-exec", adapter)
	task := create(t, s, "remote-task")
	running := start(t, s, task)

	first, err := s.Execute(ctx, mock, "remote-exec", "demo", task.ID, executionRequest(running, adapter, "/usr/bin/echo", "hello"))
	first = must(t, first, err)
	if first.State != ExecutionSucceeded || first.Output != "hello from connector" || first.DurationMS < 0 {
		t.Fatalf("execution=%+v", first)
	}
	if fixture.posts.Load() != 1 {
		t.Fatalf("posts=%d", fixture.posts.Load())
	}
	replay, err := s.Execute(ctx, mock, "remote-exec", "demo", task.ID, executionRequest(running, adapter, "/usr/bin/echo", "hello"))
	replay = must(t, replay, err)
	if replay.ID != first.ID || fixture.posts.Load() != 1 {
		t.Fatalf("replay=%+v posts=%d", replay, fixture.posts.Load())
	}

	// A dropped response must be recovered by execution id rather than declared a
	// failure, and the POST must still happen only once per execution.
	fixture.mode.Store("drop")
	task2 := create(t, s, "remote-recover")
	start2 := start(t, s, task2)
	recovered, err := s.Execute(ctx, mock, "remote-recover", "demo", task2.ID, executionRequest(start2, adapter, "/usr/bin/echo", "recover"))
	recovered = must(t, recovered, err)
	if recovered.State != ExecutionSucceeded || recovered.Output != "recovered" || recovered.DurationMS < 0 {
		t.Fatalf("recovered=%+v", recovered)
	}
	if fixture.gets.Load() < 1 || fixture.posts.Load() != 2 {
		t.Fatalf("gets=%d posts=%d", fixture.gets.Load(), fixture.posts.Load())
	}
}

func TestRemoteExecutionRejectsUnsignedOutcome(t *testing.T) {
	caps := AdapterCapabilities{MaxConcurrency: 1, Network: true, FileSystem: "workspace"}
	fixture := newRemoteFixture(t, "1.0.0", caps, []string{"/usr/bin/echo"})
	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{"remote-ref": {RemoteToken: fixture.token}}}
	adapter := registerRemoteAdapter(t, s, fixture, "remote")
	mustHealth(t, s, "health-unsigned-exec", adapter)
	task := create(t, s, "unsigned-task")
	running := start(t, s, task)
	fixture.mode.Store("unsigned")
	failed, err := s.Execute(ctx, mock, "remote-unsigned", "demo", task.ID, executionRequest(running, adapter, "/usr/bin/echo", "hi"))
	failed = must(t, failed, err)
	if failed.State != ExecutionFailed || failed.Error == "" {
		t.Fatalf("unsigned outcome was trusted: %+v", failed)
	}
}

func TestRemoteCancellationAcknowledgmentDoesNotReleaseExecution(t *testing.T) {
	caps := AdapterCapabilities{ForceCancel: true, MaxConcurrency: 1, Network: true, FileSystem: "workspace"}
	fixture := newRemoteFixture(t, "1.0.0", caps, []string{"/usr/bin/echo"})
	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{"remote-ref": {RemoteToken: fixture.token}}}
	adapter := registerRemoteAdapter(t, s, fixture, "remote")
	mustHealth(t, s, "health-before-timeout", adapter)
	task := start(t, s, create(t, s, "unconfirmed-remote"))

	fixture.mode.Store("hold-unconfirmed")
	request := executionRequest(task, adapter, "/usr/bin/echo", "fixture")
	request.TimeoutSeconds = 1
	execution := okVal[Execution](t)(s.Execute(ctx, mock, "remote-unconfirmed", "demo", task.ID, request))
	if execution.State != ExecutionTimedOut || !execution.TerminationUnconfirmed || fixture.deletes.Load() != 1 || fixture.gets.Load() == 0 {
		t.Fatalf("execution=%+v deletes=%d gets=%d", execution, fixture.deletes.Load(), fixture.gets.Load())
	}
	_, err := s.Execute(ctx, mock, "remote-second", "demo", task.ID, request)
	requireError(t, err, ErrBusy)

	fixture.mode.Store("success")
	confirmed := okVal[Execution](t)(s.CancelExecution(ctx, operator, "check-terminated", "demo", task.ID, execution.ID, CancelExecution{}))
	if confirmed.TerminationUnconfirmed || fixture.posts.Load() != 1 {
		t.Fatalf("confirmation=%+v posts=%d", confirmed, fixture.posts.Load())
	}
	okVal[Execution](t)(s.Execute(ctx, mock, "remote-next", "demo", task.ID, request))
}

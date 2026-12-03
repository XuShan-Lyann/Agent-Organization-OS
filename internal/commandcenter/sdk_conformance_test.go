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
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	sdkadapter "github.com/the-open-agent/openagent/sdk/adapter"
)

// TestAdapterSDKInteroperatesWithRemoteClient runs the public server-side SDK
// against the real remote client, including pinned TLS, request signatures,
// response signatures, manifest negotiation and one execution. This is a
// conformance test, not a mock of the connector protocol.
func TestAdapterSDKInteroperatesWithRemoteClient(t *testing.T) {
	token := []byte("sdk-conformance-token-0123456789")
	caps := AdapterCapabilities{
		Streaming: false, ForceCancel: true, Resumable: false,
		MaxConcurrency: 2, QueueDepth: 4, Network: true, FileSystem: "workspace",
	}
	handler, err := sdkadapter.NewHandler(sdkadapter.Config{
		Token:          token,
		AdapterVersion: "1.0.0",
		Capabilities: sdkadapter.Capabilities{
			Streaming: false, ForceCancel: true, Resumable: false,
			MaxConcurrency: 2, QueueDepth: 4, Network: true, FileSystem: "workspace",
		},
		Programs: []string{"/usr/bin/echo"},
		Executor: sdkadapter.ExecutorFunc(func(ctx context.Context, request sdkadapter.ExecutionRequest) sdkadapter.ExecutionResult {
			if len(request.Argv) != 2 || request.Argv[0] != "/usr/bin/echo" {
				return sdkadapter.ExecutionResult{State: "failed", ExitCode: -1, Error: "unexpected argv"}
			}
			return sdkadapter.ExecutionResult{State: "succeeded", ExitCode: 0, Output: "sdk:" + request.Argv[1], DurationMS: 3}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	sum := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	pin := base64.RawStdEncoding.EncodeToString(sum[:])

	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{"sdk-ref": {RemoteToken: token}}}
	record, err := s.RegisterAdapter(ctx, operator, "sdk-register", DefaultWorkspace, NewAdapter{
		ID: "sdk", Kind: AdapterRemote, Version: "1.0.0", Capabilities: caps, CredentialRef: "sdk-ref",
		Remote: &RemoteAdapterConfig{Endpoint: server.URL, TLSSPKISHA256: pin, Programs: []string{"/usr/bin/echo"}},
	})
	record = must(t, record, err)
	healthy := mustHealth(t, s, "sdk-health", record)
	if healthy.Health != HealthHealthy {
		t.Fatalf("health = %+v", healthy)
	}
	task := create(t, s, "sdk-task")
	running := start(t, s, task)
	result, err := s.Execute(ctx, mock, "sdk-exec", "demo", task.ID, executionRequest(running, record, "/usr/bin/echo", "hello"))
	result = must(t, result, err)
	if result.State != ExecutionSucceeded || !strings.Contains(result.Output, "sdk:hello") {
		t.Fatalf("execution = %+v", result)
	}
}

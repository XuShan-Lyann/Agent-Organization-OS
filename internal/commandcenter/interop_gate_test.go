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
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildStandaloneBinary(t *testing.T, sourceOrPkg, name string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name+executableSuffix())
	cmd := exec.Command("go", "build", "-o", bin, sourceOrPkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s failed: %v\n%s", sourceOrPkg, err, string(out))
	}
	return bin
}

func startProcessAndReadReadyLine(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	lineCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(stdout)
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil {
			errCh <- readErr
			return
		}
		lineCh <- line
	}()

	select {
	case line := <-lineCh:
		return line
	case err := <-errCh:
		t.Fatalf("process exited before ready line: %v (stderr=%s)", err, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for process ready line (stderr=%s)", stderr.String())
	}
	return nil
}

func TestOutOfProcessRemoteConnectorInterop(t *testing.T) {
	bin := buildStandaloneBinary(t, "../../sdk/adapter/cmd/cc-connector", "cc-connector")
	token := []byte("external-connector-token-0123456789")
	cmd := exec.Command(bin, "-listen", "127.0.0.1:0", "-programs", "/usr/bin/echo")
	cmd.Env = append(os.Environ(), "CC_CONNECTOR_TOKEN="+string(token))

	readyLine := startProcessAndReadReadyLine(t, cmd)
	var endpoint struct {
		URL        string `json:"url"`
		SPKISHA256 string `json:"spki_sha256"`
	}
	if err := json.Unmarshal(readyLine, &endpoint); err != nil || endpoint.URL == "" || endpoint.SPKISHA256 == "" {
		t.Fatalf("invalid connector ready payload: %q err=%v", string(readyLine), err)
	}

	s := setup(t)
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{
		"ext-connector": {RemoteToken: token},
	}}
	caps := AdapterCapabilities{
		Streaming: false, ForceCancel: true, Resumable: false,
		MaxConcurrency: 2, QueueDepth: 4, Network: true, FileSystem: "workspace",
	}

	// Wrong SPKI pin against the real external TLS listener must fail health negotiation.
	wrongPin := base64.RawStdEncoding.EncodeToString(sha256.New().Sum(nil))
	badAdapter, err := s.RegisterAdapter(ctx, operator, "reg-bad-pin", DefaultWorkspace, NewAdapter{
		ID: "ext-bad-pin", Kind: AdapterRemote, Version: "1.0.0", Capabilities: caps, CredentialRef: "ext-connector",
		Remote: &RemoteAdapterConfig{Endpoint: endpoint.URL, TLSSPKISHA256: wrongPin, Programs: []string{"/usr/bin/echo"}},
	})
	badAdapter = must(t, badAdapter, err)
	badHealth := mustHealth(t, s, "health-bad-pin", badAdapter)
	if badHealth.Health != HealthUnhealthy {
		t.Fatalf("expected unhealthy for wrong SPKI pin, got %+v", badHealth)
	}

	// Matching SPKI pin against the real external process passes health negotiation and runs executions.
	extAdapter, err := s.RegisterAdapter(ctx, operator, "reg-ext", DefaultWorkspace, NewAdapter{
		ID: "ext-remote", Kind: AdapterRemote, Version: "1.0.0", Capabilities: caps, CredentialRef: "ext-connector",
		Remote: &RemoteAdapterConfig{Endpoint: endpoint.URL, TLSSPKISHA256: endpoint.SPKISHA256, Programs: []string{"/usr/bin/echo"}},
	})
	extAdapter = must(t, extAdapter, err)
	healthy := mustHealth(t, s, "health-ext", extAdapter)
	if healthy.Health != HealthHealthy {
		t.Fatalf("health = %+v", healthy)
	}

	task := mustTask(t)(s.CreateTask(ctx, operator, "create-ext-task", "demo", NewTask{
		ID: "ext-interop-task", Title: "External remote connector task", Objective: "Run across OS process boundary",
		Acceptance: "Verified via remote connector", Budget: 10,
		Verifier: &VerifierSpec{
			AdapterCheck: &VerifierAdapterCheck{
				AdapterID:           extAdapter.ID,
				Argv:                []string{"/usr/bin/echo", "verify-ext"},
				ExpectedExitCode:    0,
				RequiredOutputTerms: []string{"remote:verify-ext"},
			},
		},
	}))
	running := start(t, s, task)

	execRec, err := s.Execute(ctx, mock, "exec-ext-1", "demo", task.ID, executionRequest(running, extAdapter, "/usr/bin/echo", "secret"))
	execRec = must(t, execRec, err)
	if execRec.State != ExecutionSucceeded || !strings.Contains(execRec.Output, "remote-ok") {
		t.Fatalf("execRec = %+v", execRec)
	}
	if strings.Contains(execRec.Output, "ccpat_external_secret_12345678") {
		t.Fatalf("secret leaked from external connector: %q", execRec.Output)
	}
	replayedExec, err := s.Execute(ctx, mock, "exec-ext-1", "demo", task.ID, executionRequest(running, extAdapter, "/usr/bin/echo", "secret"))
	replayedExec = must(t, replayedExec, err)
	if replayedExec.ID != execRec.ID {
		t.Fatalf("replayed = %+v, want %+v", replayedExec, execRec)
	}

	payload := []byte("done")
	submitted := submitCustomResult(t, s, "submit-ext", running, payload, "external complete")
	ver := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-ext", "demo", task.ID, VerifyTaskInput{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash,
	}))
	if !ver.Passed || !strings.Contains(ver.Output, "remote:verify-ext") {
		t.Fatalf("verification = %+v", ver)
	}
	completed := mustTask(t)(s.Review(ctx, operator, "approve-ext", "demo", task.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "external verified",
	}))
	if completed.State != Completed {
		t.Fatalf("state = %s", completed.State)
	}
}

const otlpCollectorSource = `package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

func main() {
	outPath := flag.String("out", "", "ndjson output file")
	expectedAuth := flag.String("auth", "", "expected Authorization header")
	flag.Parse()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/otlp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != *expectedAuth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var doc any
		if err := json.Unmarshal(body, &doc); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		record, _ := json.Marshal(struct {
			Signal  string ` + "`json:\"signal\"`" + `
			Project string ` + "`json:\"project\"`" + `
			Body    any    ` + "`json:\"body\"`" + `
		}{
			Signal:  r.Header.Get("X-Command-Center-Signal"),
			Project: r.Header.Get("X-Command-Center-Project"),
			Body:    doc,
		})
		mu.Lock()
		f, openErr := os.OpenFile(*outPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if openErr == nil {
			_, _ = f.Write(append(record, '\n'))
			_ = f.Close()
		}
		mu.Unlock()
		if openErr != nil {
			http.Error(w, openErr.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Handler: mux}
	fmt.Printf("{\"url\":\"http://%s/v1/otlp\"}\n", ln.Addr().String())
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

func TestOutOfProcessOTLPCollectorInterop(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(otlpCollectorSource), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := buildStandaloneBinary(t, src, "otlp-collector")
	outFile := filepath.Join(dir, "collected.ndjson")
	token := "otlp-bearer-secret-012345"

	cmd := exec.Command(bin, "-out", outFile, "-auth", "Bearer "+token)
	readyLine := startProcessAndReadReadyLine(t, cmd)
	var info struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(readyLine, &info); err != nil || info.URL == "" {
		t.Fatalf("invalid collector ready payload: %q err=%v", string(readyLine), err)
	}

	fixture := newLocalFixture(t)
	if _, err := fixture.store.Execute(ctx, mock, "exec-otlp-interop", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "sensitive-execution-output")); err != nil {
		t.Fatal(err)
	}

	forwarder, err := NewObservabilityForwarder(fixture.store, operator, info.URL, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := forwarder.ForwardOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if delivered != 2 {
		t.Fatalf("delivered = %d, want 2", delivered)
	}
	forwarded, lastRun, lastErr := forwarder.Status()
	if lastErr != "" || lastRun.IsZero() || forwarded != 2 {
		t.Fatalf("status forwarded=%d lastRun=%v lastErr=%q", forwarded, lastRun, lastErr)
	}

	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if strings.Contains(content, "sensitive-execution-output") {
		t.Fatalf("collector payload leaked execution stdout: %s", content)
	}
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) != 2 {
		t.Fatalf("collected %d lines, want 2: %s", len(lines), content)
	}
	signals := map[string]bool{}
	for _, line := range lines {
		var entry struct {
			Signal  string         `json:"signal"`
			Project string         `json:"project"`
			Body    map[string]any `json:"body"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Project != "demo" {
			t.Fatalf("unexpected project %q", entry.Project)
		}
		signals[entry.Signal] = true
		switch entry.Signal {
		case "traces":
			if _, ok := entry.Body["resourceSpans"]; !ok {
				t.Fatalf("missing resourceSpans in traces payload: %v", entry.Body)
			}
		case "metrics":
			if _, ok := entry.Body["resourceMetrics"]; !ok {
				t.Fatalf("missing resourceMetrics in metrics payload: %v", entry.Body)
			}
		default:
			t.Fatalf("unexpected signal %q", entry.Signal)
		}
	}
	if !signals["traces"] || !signals["metrics"] {
		t.Fatalf("missing expected signals: %+v", signals)
	}
}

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
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const cliFixtureHelperSource = `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "inspect-env":
		for _, k := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "GEMINI_CLI_HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA", "TMPDIR", "HOST_AUTH_LEAK"} {
			fmt.Printf("%s=%s\n", k, os.Getenv(k))
		}
		_, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".codex", "auth.json"))
		fmt.Printf("HOST_CODEX_PRESENT=%t\n", err == nil)
	case "emit-file":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		data, err := os.ReadFile(os.Args[2])
		if err != nil {
			fmt.Println("read error:", err)
			os.Exit(3)
		}
		fmt.Print(string(data))
	case "login-probe":
		home := os.Getenv("HOME")
		sessionFile := filepath.Join(home, ".runtime-session.json")
		if _, err := os.Stat(sessionFile); err == nil {
			fmt.Println(` + "`" + `{"protocol_version":"cc-cli-v1","cli_version":"1.4.2","status":"ok","usage":{"calls":1,"rounds":1,"duration_ms":25,"estimated":false},"summary":"authenticated runtime session"}` + "`" + `)
			return
		}
		fmt.Println(` + "`" + `{"protocol_version":"cc-cli-v1","cli_version":"1.4.2","status":"auth_required","error_class":"auth_required","summary":"runtime session missing; human login required"}` + "`" + `)
	case "sleep-ok":
		ms := 300
		if len(os.Args) >= 3 {
			if parsed, err := strconv.Atoi(os.Args[2]); err == nil && parsed >= 0 {
				ms = parsed
			}
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		fmt.Println(` + "`" + `{"protocol_version":"cc-cli-v1","cli_version":"1.4.2","status":"ok","usage":{"calls":1,"rounds":1,"duration_ms":` + "`" + ` + strconv.Itoa(ms) + ` + "`" + `,"estimated":false}}` + "`" + `)
	default:
		os.Exit(2)
	}
}
`

var (
	cliHelperOnce sync.Once
	cliHelperPath string
	cliHelperErr  error
	cliHelperDir  string
)

func cliFixtureBinary(t *testing.T) string {
	t.Helper()
	cliHelperOnce.Do(func() {
		cliHelperDir, cliHelperErr = os.MkdirTemp("", "cc-cli-fixture-*")
		if cliHelperErr != nil {
			return
		}
		src := filepath.Join(cliHelperDir, "main.go")
		if cliHelperErr = os.WriteFile(src, []byte(cliFixtureHelperSource), 0o600); cliHelperErr != nil {
			return
		}
		cliHelperPath = filepath.Join(cliHelperDir, "cli-fixture"+executableSuffix())
		cmd := exec.Command("go", "build", "-o", cliHelperPath, src)
		_, cliHelperErr = cmd.CombinedOutput()
	})
	if cliHelperErr != nil {
		t.Fatalf("build cli fixture binary: %v", cliHelperErr)
	}
	return cliHelperPath
}

func okVal[T any](t *testing.T) func(T, error) T {
	t.Helper()
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func registerAndProbeLocalCLI(t *testing.T, s *Store, id, root, runtimeHome, subID string, subMaxConcurrency int, contract *CLIAdapterContract) (Adapter, string) {
	t.Helper()
	program := filepath.Join(root, "cli-harness"+executableSuffix())
	copyFile(t, cliFixtureBinary(t), program)
	caps := localCapabilities()
	if subMaxConcurrency > 0 {
		caps.MaxConcurrency = subMaxConcurrency
	}
	reg := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-"+id, DefaultWorkspace, NewAdapter{
		ID:                         id,
		Kind:                       AdapterLocal,
		Version:                    "1.4.2",
		Capabilities:               caps,
		SubscriptionID:             subID,
		SubscriptionMaxConcurrency: subMaxConcurrency,
		Local:                      &LocalAdapterConfig{Root: root, Programs: []string{program}, RuntimeHome: runtimeHome},
		CLI:                        contract,
	}))
	probed := okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "probe-"+id, DefaultWorkspace, reg.ID))
	return probed, program
}

func TestAdapterCredentialHomeIsolation(t *testing.T) {
	simulatedHostHome := filepath.Join(t.TempDir(), "host-home")
	if err := os.MkdirAll(filepath.Join(simulatedHostHome, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(simulatedHostHome, ".codex", "auth.json"), []byte(`{"token":"synthetic-host-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOST_AUTH_LEAK", "synthetic-secret-env")
	t.Setenv("HOME", simulatedHostHome)
	t.Setenv("USERPROFILE", simulatedHostHome)

	s := setup(t)
	root := filepath.Join(t.TempDir(), "workspace")
	runtimeHome := filepath.Join(t.TempDir(), "isolated-runtime-home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	adapter, program := registerAndProbeLocalCLI(t, s, "cli-isolated", root, runtimeHome, "", 0, nil)
	if adapter.Health != HealthHealthy {
		t.Fatalf("health = %q detail=%q", adapter.Health, adapter.HealthDetail)
	}
	task := start(t, s, create(t, s, "iso-task"))

	execRes := okVal[Execution](t)(s.Execute(ctx, mock, "exec-iso", "demo", task.ID, ExecutionRequest{
		Version:        task.Version,
		LeaseID:        task.LeaseID,
		AdapterID:      adapter.ID,
		Argv:           []string{program, "inspect-env"},
		TimeoutSeconds: 10,
		MaxOutputBytes: 16 << 10,
	}))
	if execRes.State != ExecutionSucceeded {
		t.Fatalf("exec = %+v", execRes)
	}
	resolvedRuntimeHome, _ := filepath.EvalSymlinks(runtimeHome)
	if !strings.Contains(execRes.Output, "HOME="+resolvedRuntimeHome) {
		t.Fatalf("expected isolated HOME=%s in output:\n%s", resolvedRuntimeHome, execRes.Output)
	}
	if !strings.Contains(execRes.Output, "USERPROFILE="+resolvedRuntimeHome) {
		t.Fatalf("expected isolated USERPROFILE=%s in output:\n%s", resolvedRuntimeHome, execRes.Output)
	}
	if !strings.Contains(execRes.Output, "CODEX_HOME="+filepath.Join(resolvedRuntimeHome, ".codex-isolated")) {
		t.Fatalf("expected isolated CODEX_HOME inside runtime home:\n%s", execRes.Output)
	}
	if !strings.Contains(execRes.Output, "HOST_AUTH_LEAK=\n") {
		t.Fatalf("host env leaked into subprocess:\n%s", execRes.Output)
	}
	if !strings.Contains(execRes.Output, "HOST_CODEX_PRESENT=false") {
		t.Fatalf("host .codex/auth.json became visible inside subprocess:\n%s", execRes.Output)
	}
}

func TestWorkspaceAllowlistExcludesCredentialDirectories(t *testing.T) {
	secretsDir := filepath.Join(t.TempDir(), "secrets-store")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	resolver, err := NewDirectorySecretResolver(secretsDir)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "denylist.db")
	s, err := OpenWithSecrets(dbPath, resolver)
	s = must(t, s, err)
	defer s.Close()
	okVal[Organization](t)(s.CreateOrganization(ctx, operator, "org", "Personal"))
	okVal[Project](t)(s.CreateProject(ctx, operator, "proj-deny", "demo", "Demo"))
	okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "agent-deny", DefaultWorkspace, mock.ActorID, "Mock"))
	if err := s.RegisterMock(ctx, operator, "mock-deny", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	for _, badSubdir := range []string{".codex", ".ssh", ".aws", ".gnupg", filepath.Join(".config", "gh"), filepath.Join("Chrome", "User Data")} {
		badRoot := filepath.Join(base, badSubdir)
		if err := os.MkdirAll(badRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		badProg := filepath.Join(badRoot, "tool"+executableSuffix())
		copyFile(t, cliFixtureBinary(t), badProg)
		_, err := s.RegisterAdapter(ctx, operator, "reg-bad-"+badSubdir, DefaultWorkspace, NewAdapter{
			ID:           "bad-" + strings.NewReplacer(".", "", "/", "-", `\`, "-", " ", "-").Replace(badSubdir),
			Kind:         AdapterLocal,
			Version:      "1.0",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: badRoot, Programs: []string{badProg}},
		})
		requireError(t, err, ErrInvalid)
	}

	secretProg := filepath.Join(secretsDir, "tool"+executableSuffix())
	copyFile(t, cliFixtureBinary(t), secretProg)
	_, err = s.RegisterAdapter(ctx, operator, "reg-secret-root", DefaultWorkspace, NewAdapter{
		ID:           "bad-secret-root",
		Kind:         AdapterLocal,
		Version:      "1.0",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: secretsDir, Programs: []string{secretProg}},
	})
	requireError(t, err, ErrInvalid)

	workRoot := filepath.Join(base, "clean-work")
	insideHome := filepath.Join(workRoot, "runtime-home")
	if err := os.MkdirAll(insideHome, 0o755); err != nil {
		t.Fatal(err)
	}
	cleanProg := filepath.Join(workRoot, "cli"+executableSuffix())
	copyFile(t, cliFixtureBinary(t), cleanProg)
	_, err = s.RegisterAdapter(ctx, operator, "reg-overlap-home", DefaultWorkspace, NewAdapter{
		ID:           "bad-overlap",
		Kind:         AdapterLocal,
		Version:      "1.0",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: workRoot, Programs: []string{cleanProg}, RuntimeHome: insideHome},
	})
	requireError(t, err, ErrInvalid)

	if hostHome, herr := os.UserHomeDir(); herr == nil && hostHome != "" {
		_, err = s.RegisterAdapter(ctx, operator, "reg-host-home", DefaultWorkspace, NewAdapter{
			ID:           "bad-host-home",
			Kind:         AdapterLocal,
			Version:      "1.0",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: hostHome, Programs: []string{filepath.Join(hostHome, "dummy"+executableSuffix())}},
		})
		requireError(t, err, ErrInvalid)
	}

	isolatedHome := filepath.Join(base, "ok-home")
	if err := os.MkdirAll(isolatedHome, 0o700); err != nil {
		t.Fatal(err)
	}
	adapter := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-ok", DefaultWorkspace, NewAdapter{
		ID:           "clean-cli",
		Kind:         AdapterLocal,
		Version:      "1.0",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: workRoot, Programs: []string{cleanProg}, RuntimeHome: isolatedHome},
	}))
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "probe-ok", DefaultWorkspace, adapter.ID))
	task := start(t, s, create(t, s, "deny-argv-task"))
	_, err = s.Execute(ctx, mock, "exec-argv-codex", "demo", task.ID, ExecutionRequest{
		Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID,
		Argv: []string{cleanProg, "emit-file", filepath.Join(base, ".codex", "auth.json")},
	})
	requireError(t, err, ErrDenied)
	_, err = s.Execute(ctx, mock, "exec-argv-secret", "demo", task.ID, ExecutionRequest{
		Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID,
		Argv: []string{cleanProg, "emit-file", filepath.Join(secretsDir, "token.json")},
	})
	requireError(t, err, ErrDenied)
}

func TestQuotaExhaustedIsNotTaskFailure(t *testing.T) {
	s := setup(t)
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }

	root := filepath.Join(t.TempDir(), "work")
	runtimeHome := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	quotaFixture := filepath.Join(root, "quota.json")
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), quotaFixture)

	adapter, program := registerAndProbeLocalCLI(t, s, "cli-quota", root, runtimeHome, "sub-pro", 2, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})
	t1 := mustTask(t)(s.CreateTask(ctx, operator, "create-q", "demo", NewTask{
		ID: "quota-task", Title: "Quota Defer", Objective: "Must not count failure", Acceptance: "Done",
		Budget: 10, MaxAttempts: 2, Idempotent: true,
	}))
	running := start(t, s, t1)

	execRes := okVal[Execution](t)(s.Execute(ctx, mock, "exec-quota", "demo", running.ID, ExecutionRequest{
		Version: running.Version, LeaseID: running.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", quotaFixture},
	}))
	if execRes.State != ExecutionQuotaExhausted || execRes.ErrorClass != "rate_limit" || execRes.RetryAfter == 0 {
		t.Fatalf("expected quota_exhausted execution, got %+v", execRes)
	}
	if execRes.Usage == nil || !execRes.Usage.Estimated || execRes.Usage.Calls != 1 {
		t.Fatalf("expected usage telemetry, got %+v", execRes.Usage)
	}

	// FailTask must refuse to classify quota or auth conditions as task failures.
	_, err := s.FailTask(ctx, mock, "fail-misused-quota", "demo", running.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		Reason:       "upstream 429",
		ErrorClass:   "rate_limit",
		Retryable:    true,
	})
	requireError(t, err, ErrInvalid)

	deferred := mustTask(t)(s.DeferTaskOnQuota(ctx, mock, "defer-q", "demo", running.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		AdapterID:    adapter.ID,
		ErrorClass:   execRes.ErrorClass,
		RetryAfter:   execRes.RetryAfter,
	}))
	if deferred.State != Ready || deferred.AttemptNo != running.AttemptNo || deferred.FailureReason != "" || !deferred.QuotaDeferred || deferred.DeferredUntil != execRes.RetryAfter {
		t.Fatalf("quota deferral should keep attempt_no=%d and ready state, got %+v", running.AttemptNo, deferred)
	}
	deliv := okVal[Deliverables](t)(s.TaskDeliverables(ctx, operator, "demo", running.ID))
	if len(deliv.Artifacts) != 0 {
		t.Fatalf("quota exhaustion must not create failed artifacts: %+v", deliv.Artifacts)
	}
	att := okVal[Attention](t)(s.Attention(ctx, operator, "demo", AttentionRequest{Limit: 20}))
	var foundQuotaAlert bool
	for _, item := range att.Items {
		if item.Kind == AttentionAlert && item.TaskID == running.ID {
			if item.Reason == ReasonExecutionFailed {
				t.Fatalf("quota exhaustion misclassified as execution_failed: %+v", item)
			}
			if item.Reason == ReasonAdapterQuotaExhausted {
				foundQuotaAlert = true
			}
		}
	}
	if !foundQuotaAlert {
		t.Fatalf("expected adapter_quota_exhausted alert in attention feed: %+v", att.Items)
	}

	// Unassigned Claim before retry_after is blocked; advancing past cooldown resumes without incrementing AttemptNo.
	_, err = s.Claim(ctx, mock, "claim-before-cooldown", "demo", deferred.ID, Claim{Version: deferred.Version, LeaseSeconds: 60})
	requireError(t, err, ErrQuotaExhausted)

	now = now.Add(125 * time.Second)
	resumedClaim := mustTask(t)(s.Claim(ctx, mock, "claim-resumed-after-defer", "demo", deferred.ID, Claim{Version: deferred.Version, LeaseSeconds: 60}))
	resumed := mustTask(t)(s.Start(ctx, mock, "start-resumed-after-defer", "demo", resumedClaim.ID, LeaseCommand{Version: resumedClaim.Version, LeaseID: resumedClaim.LeaseID}))
	if resumed.AttemptNo != running.AttemptNo || resumed.QuotaDeferred {
		t.Fatalf("resumed claim must preserve attempt_no=%d (got %d) and clear quota_deferred: %+v", running.AttemptNo, resumed.AttemptNo, resumed)
	}

	// Now a real failure on this resumed attempt still uses the preserved retry allowance (1 < 2 -> failed_retryable).
	realFail := mustTask(t)(s.FailTask(ctx, mock, "fail-real-after-defer", "demo", resumed.ID, FailureReport{
		LeaseCommand: LeaseCommand{Version: resumed.Version, LeaseID: resumed.LeaseID},
		Reason:       "genuine compilation error",
		Retryable:    true,
	}))
	if realFail.State != FailedRetryable || realFail.AttemptNo != 1 {
		t.Fatalf("expected failed_retryable with attempt_no=1, got %+v", realFail)
	}
}

func TestAdapterHealthAuthRequiredAndQuotaRecovery(t *testing.T) {
	s := setup(t)
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }

	root := filepath.Join(t.TempDir(), "work")
	runtimeHome := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	authFixture := filepath.Join(root, "auth.json.fixture")
	quotaFixture := filepath.Join(root, "quota.json")
	okFixture := filepath.Join(root, "ok.json")
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "auth_required.json"), authFixture)
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), quotaFixture)
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "success.json"), okFixture)

	adapter, program := registerAndProbeLocalCLI(t, s, "cli-health", root, runtimeHome, "sub-health", 1, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})
	task := start(t, s, create(t, s, "health-rec-task"))

	qExec := okVal[Execution](t)(s.Execute(ctx, mock, "exec-q", "demo", task.ID, ExecutionRequest{
		Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", quotaFixture},
	}))
	if qExec.State != ExecutionQuotaExhausted || qExec.RetryAfter != now.Unix()+120 {
		t.Fatalf("qExec = %+v", qExec)
	}
	_, err := s.Execute(ctx, mock, "exec-blocked-q", "demo", task.ID, ExecutionRequest{
		Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", okFixture},
	})
	requireError(t, err, ErrQuotaExhausted)

	now = now.Add(125 * time.Second)
	task2 := start(t, s, create(t, s, "health-rec-task-2"))
	// Even after the recovery timestamp passes, admission remains blocked until
	// an explicit health check confirms recovery.
	_, err = s.Execute(ctx, mock, "exec-still-blocked-until-probe", "demo", task2.ID, ExecutionRequest{
		Version: task2.Version, LeaseID: task2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", okFixture},
	})
	requireError(t, err, ErrQuotaExhausted)

	recovered := okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "probe-recover", DefaultWorkspace, adapter.ID))
	if recovered.Health != HealthHealthy || recovered.HealthRetryAfter != 0 || recovered.HealthErrorClass != "" {
		t.Fatalf("expected healthy after recovery probe, got %+v", recovered)
	}

	aExec := okVal[Execution](t)(s.Execute(ctx, mock, "exec-auth", "demo", task2.ID, ExecutionRequest{
		Version: task2.Version, LeaseID: task2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", authFixture},
	}))
	if aExec.State != ExecutionAuthRequired {
		t.Fatalf("aExec = %+v", aExec)
	}
	_, err = s.Execute(ctx, mock, "exec-blocked-auth", "demo", task2.ID, ExecutionRequest{
		Version: task2.Version, LeaseID: task2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", okFixture},
	})
	requireError(t, err, ErrAuthRequired)
}

func TestSubscriptionConcurrencyLimit(t *testing.T) {
	s := setup(t)
	rootA := filepath.Join(t.TempDir(), "work-a")
	rootB := filepath.Join(t.TempDir(), "work-b")
	if err := os.MkdirAll(rootA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootB, 0o755); err != nil {
		t.Fatal(err)
	}
	okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "set-sub", DefaultWorkspace, "shared-sub", NewSubscriptionQuota{
		MaxConcurrency: 1,
	}))

	adapterA, progA := registerAndProbeLocalCLI(t, s, "cli-a", rootA, "", "shared-sub", 0, nil)
	progB := filepath.Join(rootB, "cli-b"+executableSuffix())
	copyFile(t, cliFixtureBinary(t), progB)
	capsB := localCapabilities()
	capsB.MaxConcurrency = 4
	adapterB := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-cli-b", DefaultWorkspace, NewAdapter{
		ID: "cli-b", Kind: AdapterLocal, Version: "1.4.2", Capabilities: capsB,
		SubscriptionID: "shared-sub",
		Local:          &LocalAdapterConfig{Root: rootB, Programs: []string{progB}},
	}))
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "probe-cli-b", DefaultWorkspace, adapterB.ID))

	_, err := s.RegisterAdapter(ctx, operator, "reg-cli-esc", DefaultWorkspace, NewAdapter{
		ID: "cli-esc", Kind: AdapterLocal, Version: "1.4.2", Capabilities: capsB,
		SubscriptionID: "shared-sub", SubscriptionMaxConcurrency: 4,
		Local: &LocalAdapterConfig{Root: rootB, Programs: []string{progB}},
	})
	requireError(t, err, ErrConflict)

	t1 := start(t, s, create(t, s, "sub-task-1"))
	t2 := start(t, s, create(t, s, "sub-task-2"))

	done := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, mock, "exec-sub-1", "demo", t1.ID, ExecutionRequest{
			Version: t1.Version, LeaseID: t1.LeaseID, AdapterID: adapterA.ID,
			Argv: []string{progA, "sleep-ok", "800"},
		})
		done <- err
	}()

	subKey := operator.TenantID + ":" + DefaultWorkspace + ":shared-sub"
	deadline := time.Now().Add(4 * time.Second)
	for {
		s.mu.Lock()
		held := s.subRunning[subKey]
		s.mu.Unlock()
		if held == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first subscription slot never acquired")
		}
		time.Sleep(10 * time.Millisecond)
	}

	_, err = s.Execute(ctx, mock, "exec-sub-2", "demo", t2.ID, ExecutionRequest{
		Version: t2.Version, LeaseID: t2.LeaseID, AdapterID: adapterB.ID,
		Argv: []string{progB, "sleep-ok", "50"},
	})
	requireError(t, err, ErrBusy)
	if err := <-done; err != nil {
		t.Fatalf("first execution failed: %v", err)
	}

	after := okVal[Execution](t)(s.Execute(ctx, mock, "exec-sub-2-after", "demo", t2.ID, ExecutionRequest{
		Version: t2.Version, LeaseID: t2.LeaseID, AdapterID: adapterB.ID,
		Argv: []string{progB, "sleep-ok", "10"},
	}))
	if after.State != ExecutionSucceeded {
		t.Fatalf("expected execution after slot release to succeed: %+v", after)
	}
}

func TestHumanLoginRecoveryDoesNotAutomateLogin(t *testing.T) {
	hostHome := filepath.Join(t.TempDir(), "host-home")
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"token":"do-not-copy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", hostHome)
	t.Setenv("USERPROFILE", hostHome)

	s := setup(t)
	root := filepath.Join(t.TempDir(), "work")
	runtimeHome := filepath.Join(t.TempDir(), "isolated-home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}

	adapter, program := registerAndProbeLocalCLI(t, s, "cli-login", root, runtimeHome, "sub-login", 1, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
		VersionArgs:             []string{"login-probe"},
	})
	if adapter.Health != HealthAuthRequired || adapter.HealthErrorClass != "auth_required" {
		t.Fatalf("expected auth_required before human login, got %+v", adapter)
	}
	_, err := s.CheckAdapterHealth(ctx, mock, "mock-probe", DefaultWorkspace, adapter.ID)
	requireError(t, err, ErrDenied)

	if _, statErr := os.Stat(filepath.Join(runtimeHome, ".runtime-session.json")); !os.IsNotExist(statErr) {
		t.Fatalf("platform unexpectedly created session file in runtime home")
	}

	if err := os.WriteFile(filepath.Join(runtimeHome, ".runtime-session.json"), []byte(`{"logged_in":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	healthy := okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "human-reprobe", DefaultWorkspace, adapter.ID))
	if healthy.Health != HealthHealthy || healthy.HealthErrorClass != "" {
		t.Fatalf("expected healthy after out-of-band human terminal login, got %+v", healthy)
	}

	task := start(t, s, create(t, s, "login-task"))
	res := okVal[Execution](t)(s.Execute(ctx, mock, "exec-after-login", "demo", task.ID, ExecutionRequest{
		Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "login-probe"},
	}))
	if res.State != ExecutionSucceeded {
		t.Fatalf("expected execution success after human re-login: %+v", res)
	}
}

func TestAdapterCLIVersionContractFixtures(t *testing.T) {
	s := setup(t)
	root := filepath.Join(t.TempDir(), "work")
	runtimeHome := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runtimeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"success.json", "auth_required.json", "quota_exhausted.json", "version_drift.json", "format_drift.txt"} {
		copyFile(t, filepath.Join("testdata", "cli_fixtures", name), filepath.Join(root, name))
	}

	contract := &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
		VersionArgs:             []string{"emit-file", filepath.Join(root, "success.json")},
	}
	adapter, program := registerAndProbeLocalCLI(t, s, "cli-contract", root, runtimeHome, "sub-contract", 1, contract)
	if adapter.Health != HealthHealthy {
		t.Fatalf("initial probe failed: %+v", adapter)
	}

	tSuccess := start(t, s, create(t, s, "contract-ok"))
	resOK := okVal[Execution](t)(s.Execute(ctx, mock, "exec-c-ok", "demo", tSuccess.ID, ExecutionRequest{
		Version: tSuccess.Version, LeaseID: tSuccess.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	}))
	if resOK.State != ExecutionSucceeded || resOK.Usage == nil || resOK.Usage.Estimated || resOK.Usage.Tokens != 420 {
		t.Fatalf("success contract mismatch: %+v", resOK)
	}

	tDrift := start(t, s, create(t, s, "contract-vdrift"))
	resDrift := okVal[Execution](t)(s.Execute(ctx, mock, "exec-c-vdrift", "demo", tDrift.ID, ExecutionRequest{
		Version: tDrift.Version, LeaseID: tDrift.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "version_drift.json")},
	}))
	if resDrift.State != ExecutionFailed || resDrift.ErrorClass != "version_drift" {
		t.Fatalf("version drift did not fail closed: %+v", resDrift)
	}
	_, err := s.Execute(ctx, mock, "exec-blocked-after-vdrift", "demo", tDrift.ID, ExecutionRequest{
		Version: tDrift.Version, LeaseID: tDrift.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	})
	requireError(t, err, ErrUnhealthy)

	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "reprobe-c-1", DefaultWorkspace, adapter.ID))

	tFmt := start(t, s, create(t, s, "contract-fdrift"))
	resFmt := okVal[Execution](t)(s.Execute(ctx, mock, "exec-c-fdrift", "demo", tFmt.ID, ExecutionRequest{
		Version: tFmt.Version, LeaseID: tFmt.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "format_drift.txt")},
	}))
	if resFmt.State != ExecutionFailed || resFmt.ErrorClass != "format_drift" {
		t.Fatalf("format drift did not fail closed: %+v", resFmt)
	}

	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "reprobe-c-2", DefaultWorkspace, adapter.ID))
	tAuth := start(t, s, create(t, s, "contract-auth"))
	resAuth := okVal[Execution](t)(s.Execute(ctx, mock, "exec-c-auth", "demo", tAuth.ID, ExecutionRequest{
		Version: tAuth.Version, LeaseID: tAuth.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "auth_required.json")},
	}))
	if resAuth.State != ExecutionAuthRequired || resAuth.ErrorClass != "auth_required" {
		t.Fatalf("auth contract mismatch: %+v", resAuth)
	}

	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "reprobe-c-3", DefaultWorkspace, adapter.ID))
	tQuota := start(t, s, create(t, s, "contract-quota"))
	resQuota := okVal[Execution](t)(s.Execute(ctx, mock, "exec-c-quota", "demo", tQuota.ID, ExecutionRequest{
		Version: tQuota.Version, LeaseID: tQuota.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "quota_exhausted.json")},
	}))
	if resQuota.State != ExecutionQuotaExhausted || resQuota.ErrorClass != "rate_limit" {
		t.Fatalf("quota contract mismatch: %+v", resQuota)
	}
}

func TestSubscriptionAdmissionLedgerUsesDailyPartitions(t *testing.T) {
	s := setup(t)
	day1 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	now := day1
	s.now = func() time.Time { return now }
	const subscription = "ledger-fixture"
	_ = okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "ledger-quota", DefaultWorkspace, subscription, NewSubscriptionQuota{
		MaxConcurrency: 2, MaxCallsPerDay: 2, MaxDurationMSPerDay: 1000, MaxTasksPerDay: 2,
	}))
	task := create(t, s, "ledger-task")
	adapter := Adapter{SubscriptionID: subscription, Capabilities: AdapterCapabilities{MaxConcurrency: 2}}
	reserve := func(source, op string) time.Duration {
		t.Helper()
		tx := okVal[*sql.Tx](t)(s.db.BeginTx(ctx, nil))
		defer tx.Rollback()
		_, timeout, err := reserveSubscriptionAdmissionInTx(ctx, tx, operator.TenantID, DefaultWorkspace, "demo", task.ID, adapter, source, op, 600*time.Millisecond, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return timeout
	}
	assertUsage := func(calls, duration, tasks int64) {
		t.Helper()
		quotas := okVal[[]SubscriptionQuota](t)(s.SubscriptionQuotas(ctx, operator, DefaultWorkspace))
		if len(quotas) != 1 || quotas[0].CallsToday != calls || quotas[0].DurationMSToday != duration || quotas[0].TasksToday != tasks {
			t.Fatalf("ledger usage=%+v; want calls=%d duration=%d tasks=%d", quotas, calls, duration, tasks)
		}
	}
	if timeout := reserve("execution", "first"); timeout != 600*time.Millisecond {
		t.Fatalf("first reservation=%v", timeout)
	}
	if timeout := reserve("verification", "second"); timeout != 400*time.Millisecond {
		t.Fatalf("second reservation=%v", timeout)
	}
	assertUsage(2, 1000, 1)
	now = day1.Add(24 * time.Hour)
	if timeout := reserve("execution", "third"); timeout != 600*time.Millisecond {
		t.Fatalf("next-day reservation=%v", timeout)
	}
	assertUsage(1, 600, 1)
	// Settlement changes the original row exactly once, independent of the
	// clock when bookkeeping completes.
	for _, elapsed := range []int64{200, 300} {
		tx := okVal[*sql.Tx](t)(s.db.BeginTx(ctx, nil))
		if err := settleSubscriptionAdmissionInTx(ctx, tx, operator.TenantID, DefaultWorkspace, subscription, "execution", "first", nil, elapsed, false); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	assertUsage(1, 600, 1)
	now = day1
	assertUsage(2, 600, 1)
}

func TestSubscriptionDailyAndRoundQuotasAndHTTPContract(t *testing.T) {
	s := setup(t)
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }

	root := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "success.json"), filepath.Join(root, "success.json"))
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), filepath.Join(root, "quota_exhausted.json"))
	adapter, program := registerAndProbeLocalCLI(t, s, "cli-daily", root, "", "sub-daily", 1, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})

	okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "set-daily", DefaultWorkspace, "sub-daily", NewSubscriptionQuota{
		MaxConcurrency:   1,
		MaxCallsPerDay:   1,
		MaxRoundsPerTask: 1,
		MaxTasksPerDay:   2,
		Version:          1,
	}))
	quotas := okVal[[]SubscriptionQuota](t)(s.SubscriptionQuotas(ctx, operator, DefaultWorkspace))
	if len(quotas) != 1 || quotas[0].MaxCallsPerDay != 1 {
		t.Fatalf("quotas=%+v", quotas)
	}

	t1 := start(t, s, create(t, s, "dq-task-1"))
	first := okVal[Execution](t)(s.Execute(ctx, mock, "exec-dq-1", "demo", t1.ID, ExecutionRequest{
		Version: t1.Version, LeaseID: t1.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	}))
	if first.State != ExecutionSucceeded {
		t.Fatalf("first = %+v", first)
	}

	_, err := s.Execute(ctx, mock, "exec-dq-2", "demo", t1.ID, ExecutionRequest{
		Version: t1.Version, LeaseID: t1.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	})
	requireError(t, err, ErrQuotaExhausted)

	now = now.Add(24 * time.Hour)
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "reprobe-next-day", DefaultWorkspace, adapter.ID))
	t2 := start(t, s, create(t, s, "dq-task-2"))
	// A real quota failure on this task is the evidence required for deferral.
	qEx := okVal[Execution](t)(s.Execute(ctx, mock, "exec-dq-evidence", "demo", t2.ID, ExecutionRequest{
		Version: t2.Version, LeaseID: t2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "quota_exhausted.json")},
	}))
	if qEx.State != ExecutionQuotaExhausted {
		t.Fatalf("quota evidence execution = %+v", qEx)
	}
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "reprobe-after-evidence", DefaultWorkspace, adapter.ID))
	okVal[Message](t)(s.SendMessage(ctx, operator, "msg-round-1", "demo", NewMessage{
		TaskID: t2.ID, Type: MessageSend, Text: "Round 1 message",
	}))
	_, err = s.Execute(ctx, mock, "exec-dq-round-blocked", "demo", t2.ID, ExecutionRequest{
		Version: t2.Version, LeaseID: t2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	})
	requireError(t, err, ErrQuotaExhausted)

	deferred := mustTask(t)(s.DeferTaskOnQuota(ctx, operator, "defer-human", "demo", t2.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: t2.Version},
		AdapterID:    adapter.ID,
		ErrorClass:   qEx.ErrorClass,
	}))
	if deferred.State != Ready || deferred.AttemptNo != t2.AttemptNo {
		t.Fatalf("deferred=%+v", deferred)
	}

	const origin = "http://localhost:14000"
	hostStore := okVal[*Store](t)(Open(filepath.Join(t.TempDir(), "host-sub.db")))
	defer hostStore.Close()
	hostHandler := okVal[http.Handler](t)(NewHostHTTPHandler(hostStore, verifyFixtureSession, ""))
	if w := hostRequest(hostHandler, http.MethodPost, "/v1/organizations", "owner", origin, "h-org", `{"name":"Personal"}`, nil); w.Code != 200 {
		t.Fatalf("org=%d %s", w.Code, w.Body.String())
	}
	if w := hostRequest(hostHandler, http.MethodPost, "/v1/projects", "owner", origin, "h-proj", `{"id":"demo","name":"Demo"}`, nil); w.Code != 200 {
		t.Fatalf("proj=%d %s", w.Code, w.Body.String())
	}
	if w := hostRequest(hostHandler, http.MethodPost, "/v1/workspaces/"+DefaultWorkspace+"/subscriptions/sub-http/quota", "owner", origin, "h-q",
		`{"max_concurrency":2,"max_calls_per_day":10,"max_rounds_per_task":4,"max_tasks_per_day":5,"version":0}`, nil); w.Code != 200 {
		t.Fatalf("set quota HTTP=%d body=%s", w.Code, w.Body.String())
	}
	listW := hostRequest(hostHandler, http.MethodGet, "/v1/workspaces/"+DefaultWorkspace+"/subscriptions/quotas", "owner", "", "", "", nil)
	if listW.Code != 200 {
		t.Fatalf("list quotas HTTP=%d body=%s", listW.Code, listW.Body.String())
	}
	var hostQuotas []SubscriptionQuota
	if err := json.Unmarshal(listW.Body.Bytes(), &hostQuotas); err != nil || len(hostQuotas) != 1 || hostQuotas[0].MaxConcurrency != 2 {
		t.Fatalf("hostQuotas=%+v err=%v", hostQuotas, err)
	}
	orgW := hostRequest(hostHandler, http.MethodGet, "/v1/organizations", "owner", "", "", "", nil)
	var orgs []Organization
	if err := json.Unmarshal(orgW.Body.Bytes(), &orgs); err != nil || len(orgs) == 0 {
		t.Fatalf("orgs=%+v err=%v", orgs, err)
	}
	memW := hostRequest(hostHandler, http.MethodGet, "/v1/workspaces/"+DefaultWorkspace+"/members", "owner", "", "", "", nil)
	var members []WorkspaceMember
	if err := json.Unmarshal(memW.Body.Bytes(), &members); err != nil || len(members) == 0 {
		t.Fatalf("members=%+v err=%v", members, err)
	}
	hp := Principal{TenantID: orgs[0].ID, ActorID: members[0].ActorID, Kind: Human}
	hm := Principal{TenantID: orgs[0].ID, ActorID: "host-mock", Kind: Mock}
	okVal[AgentIdentity](t)(hostStore.CreateAgent(ctx, hp, "h-ag", DefaultWorkspace, hm.ActorID, "Host Mock"))
	if err := hostStore.RegisterMock(ctx, hp, "h-mk", "demo", hm.ActorID); err != nil {
		t.Fatal(err)
	}
	ht := mustTask(t)(hostStore.CreateTask(ctx, hp, "h-task", "demo", NewTask{
		ID: "htask", Title: "Defer HTTP", Objective: "Test defer HTTP", Acceptance: "Done", Budget: 5,
	}))
	claimed := mustTask(t)(hostStore.Claim(ctx, hm, "h-claim", "demo", ht.ID, Claim{Version: ht.Version, LeaseSeconds: 60}))
	// Seed a terminal quota failure so the HTTP deferral has real evidence.
	hostAdapter, hostAdapterErr := hostStore.RegisterAdapter(ctx, hp, "h-adapter", DefaultWorkspace, NewAdapter{
		ID: "h-adapter", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	hostAdapter = must(t, hostAdapter, hostAdapterErr)
	stamp := time.Now().Unix()
	_, seedErr := hostStore.db.Exec(`INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,error_class,retry_after,usage_json,requested_by,created_at,started_at,finished_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		hp.TenantID, DefaultWorkspace, "demo", ht.ID, hostAdapter.ID, "h-quota-evidence", ExecutionQuotaExhausted, 0, "", 0, 0, "rate limited", "rate_limit", 0, "", "mock_harness:host-mock", stamp, stamp, stamp)
	if seedErr != nil {
		t.Fatal(seedErr)
	}
	deferW := hostRequest(hostHandler, http.MethodPost, "/v1/projects/demo/tasks/"+claimed.ID+"/defer-quota", "owner", origin, "h-defer",
		`{"version":`+strconv.FormatInt(claimed.Version, 10)+`,"error_class":"rate_limit"}`, nil)
	if deferW.Code != 200 {
		t.Fatalf("defer HTTP=%d body=%s", deferW.Code, deferW.Body.String())
	}
}

func TestCLIAdapterMigrationFromVersion23(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v23.db")
	s := okVal[*Store](t)(Open(path))
	okVal[Organization](t)(s.CreateOrganization(ctx, operator, "org", "Personal"))
	okVal[Project](t)(s.CreateProject(ctx, operator, "proj-mig", "demo", "Demo"))
	root := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(root, "tool"+executableSuffix())
	copyFile(t, cliFixtureBinary(t), prog)
	okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-mig", DefaultWorkspace, NewAdapter{
		ID: "legacy-local", Kind: AdapterLocal, Version: "1.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{prog}},
	}))

	for _, stmt := range []string{
		`PRAGMA foreign_keys = OFF`,
		`DROP TABLE IF EXISTS cc_subscription_quota`,
		`CREATE TABLE cc_adapter_v23 (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('local','ssh','remote')),
  version TEXT NOT NULL, capabilities TEXT NOT NULL, config TEXT NOT NULL,
  credential_ref TEXT NOT NULL,
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
  health TEXT NOT NULL CHECK(health IN ('unknown','healthy','unhealthy')),
  health_detail TEXT NOT NULL DEFAULT '', health_checked_at INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
)`,
		`INSERT INTO cc_adapter_v23(tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at)
 SELECT tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at FROM cc_adapter`,
		`DROP TABLE cc_adapter`,
		`ALTER TABLE cc_adapter_v23 RENAME TO cc_adapter`,
		`CREATE TABLE cc_execution_v23 (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, project_id TEXT NOT NULL,
  task_id TEXT NOT NULL, adapter_id TEXT NOT NULL, id TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('running','succeeded','failed','cancelled','timed_out')),
  exit_code INTEGER NOT NULL, output TEXT NOT NULL,
  output_truncated INTEGER NOT NULL CHECK(output_truncated IN (0,1)),
  duration_ms INTEGER NOT NULL CHECK(duration_ms >= 0), error TEXT NOT NULL DEFAULT '',
  requested_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,project_id,task_id,id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,workspace_id,adapter_id) REFERENCES cc_adapter(tenant_id,workspace_id,id)
)`,
		`DROP TABLE cc_execution`,
		`ALTER TABLE cc_execution_v23 RENAME TO cc_execution`,
		`PRAGMA user_version = 23`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := okVal[*Store](t)(Open(path))
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d err = %v", version, err)
	}
	adapters := okVal[[]Adapter](t)(reopened.Adapters(ctx, operator, DefaultWorkspace))
	if len(adapters) != 1 || adapters[0].ID != "legacy-local" {
		t.Fatalf("adapters = %+v", adapters)
	}
	quotas := okVal[[]SubscriptionQuota](t)(reopened.SubscriptionQuotas(ctx, operator, DefaultWorkspace))
	if len(quotas) != 0 {
		t.Fatalf("quotas = %+v", quotas)
	}
	updatedQuota := okVal[SubscriptionQuota](t)(reopened.SetSubscriptionQuota(ctx, operator, "mig-set-q", DefaultWorkspace, "sub-mig", NewSubscriptionQuota{
		MaxConcurrency: 1, MaxCallsPerTask: 3, MaxDurationMSPerTask: 5000, Version: 0,
	}))
	if updatedQuota.MaxCallsPerTask != 3 || updatedQuota.MaxDurationMSPerTask != 5000 {
		t.Fatalf("updatedQuota=%+v", updatedQuota)
	}
}

func TestSubscriptionPerTaskCallAndDurationQuotas(t *testing.T) {
	s := setup(t)
	root := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "success.json"), filepath.Join(root, "success.json"))
	copyFile(t, filepath.Join("testdata", "cli_fixtures", "quota_exhausted.json"), filepath.Join(root, "quota.json"))

	adapter, program := registerAndProbeLocalCLI(t, s, "cli-pertask", root, "", "sub-pertask", 1, &CLIAdapterContract{
		CLIName:                 "codex-cli",
		LockedVersion:           "1.4.2",
		OutputProtocol:          CLIOutputProtocolV1,
		RequireStructuredOutput: true,
	})
	quota := okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "set-pertask", DefaultWorkspace, "sub-pertask", NewSubscriptionQuota{
		MaxConcurrency:       1,
		MaxCallsPerTask:      2,
		MaxDurationMSPerTask: 5000,
		Version:              1,
	}))

	t1 := start(t, s, create(t, s, "pt-task"))
	// A quota_exhausted run must not count toward per-task cumulative call/duration quotas.
	qExec := okVal[Execution](t)(s.Execute(ctx, mock, "pt-q1", "demo", t1.ID, ExecutionRequest{
		Version: t1.Version, LeaseID: t1.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "quota.json")},
	}))
	if qExec.State != ExecutionQuotaExhausted {
		t.Fatalf("qExec=%+v", qExec)
	}
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "pt-reprobe", DefaultWorkspace, adapter.ID))
	quota = okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "set-pertask-tight", DefaultWorkspace, "sub-pertask", NewSubscriptionQuota{
		MaxConcurrency:       1,
		MaxCallsPerTask:      2,
		MaxDurationMSPerTask: 250,
		Version:              quota.Version,
	}))

	checkConsumption := func(wantCalls, wantDuration int64) {
		t.Helper()
		tx := okVal[*sql.Tx](t)(s.db.BeginTx(ctx, nil))
		defer tx.Rollback()
		calls, duration, err := taskSubscriptionConsumptionInTx(ctx, tx, operator.TenantID, "demo", t1.ID, "sub-pertask")
		if err != nil || calls != wantCalls || duration != wantDuration {
			t.Fatalf("per-task consumption = (%d, %d), want (%d, %d), err=%v", calls, duration, wantCalls, wantDuration, err)
		}
	}
	checkConsumption(0, 0)
	fixtureOutput := okVal[[]byte](t)(os.ReadFile(filepath.Join(root, "success.json")))
	request := ExecutionRequest{
		Version: t1.Version, LeaseID: t1.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "success.json")},
	}
	// Exercise the same quota admission and durable settlement as Execute, but
	// supply measured durations from a synthetic outcome instead of an OS process
	// wall clock. Real process execution remains covered by the quota-exhausted
	// runs above and below and the other CLI adapter integration tests.
	settle := func(key string, measured time.Duration) Execution {
		t.Helper()
		normalized, _, _, err := normalizeExecutionRequest(request)
		if err != nil {
			t.Fatal(err)
		}
		fingerprint := okVal[string](t)(commandFingerprint("execution.start", struct {
			Project string
			Task    string
			Request ExecutionRequest
		}{"demo", t1.ID, normalized}))
		started := okVal[executionStart](t)(s.beginExecution(ctx, mock, key, fingerprint, "demo", t1.ID, normalized))
		if started.release == nil {
			t.Fatal("expected a newly admitted execution")
		}
		defer started.release()
		return okVal[Execution](t)(s.finishExecution(ctx, mock, key, started, executionOutcome{
			State: ExecutionSucceeded, ExitCode: 0, Output: string(fixtureOutput), Duration: measured,
		}))
	}
	// The first call charges max(100ms measured, 145ms reported).
	e1 := settle("pt-ok1", 100*time.Millisecond)
	if e1.State != ExecutionSucceeded || e1.DurationMS != 100 || e1.Usage == nil || e1.Usage.DurationMS != 145 {
		t.Fatalf("e1=%+v", e1)
	}
	checkConsumption(1, 145)
	// The second call remains admissible and charges max(160ms, 145ms),
	// bringing cumulative duration to 305ms, over the unchanged 250ms limit.
	e2 := settle("pt-ok2", 160*time.Millisecond)
	if e2.State != ExecutionSucceeded || e2.DurationMS != 160 || e2.Usage == nil || e2.Usage.DurationMS != 145 {
		t.Fatalf("e2=%+v", e2)
	}
	checkConsumption(2, 305)
	// Third call is blocked by per-task cumulative call/duration quota.
	_, err := s.Execute(ctx, mock, "pt-blocked", "demo", t1.ID, request)
	requireError(t, err, ErrQuotaExhausted)
	// Prove each independent quota can reject admission; neither assertion
	// should pass merely because the other limit happens to be exhausted.
	quota = okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "pt-duration-only", DefaultWorkspace, "sub-pertask", NewSubscriptionQuota{
		MaxConcurrency: 1, MaxCallsPerTask: 10, MaxDurationMSPerTask: 250, Version: quota.Version,
	}))
	_, err = s.Execute(ctx, mock, "pt-duration-blocked", "demo", t1.ID, request)
	requireError(t, err, ErrQuotaExhausted)
	quota = okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "pt-calls-only", DefaultWorkspace, "sub-pertask", NewSubscriptionQuota{
		MaxConcurrency: 1, MaxCallsPerTask: 2, MaxDurationMSPerTask: 1000, Version: quota.Version,
	}))
	_, err = s.Execute(ctx, mock, "pt-calls-blocked", "demo", t1.ID, request)
	requireError(t, err, ErrQuotaExhausted)
	checkConsumption(2, 305)
	okVal[SubscriptionQuota](t)(s.SetSubscriptionQuota(ctx, operator, "pt-restore-quotas", DefaultWorkspace, "sub-pertask", NewSubscriptionQuota{
		MaxConcurrency: 1, MaxCallsPerTask: 2, MaxDurationMSPerTask: 5000, Version: quota.Version,
	}))

	// Reassigning a quota-deferred task with future retry_after clears the cooldown
	// so an alternate registered mock can claim immediately without consuming AttemptNo.
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	altMock := Principal{TenantID: operator.TenantID, ActorID: "mock-alt", Kind: Mock}
	okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "ag-alt", DefaultWorkspace, altMock.ActorID, "Alt Mock"))
	if err := s.RegisterMock(ctx, operator, "mk-alt", "demo", altMock.ActorID); err != nil {
		t.Fatal(err)
	}
	t2 := start(t, s, create(t, s, "pt-reassign-task"))
	// Bind the deferral to a real quota failure on this task.
	qEx2 := okVal[Execution](t)(s.Execute(ctx, mock, "pt-evidence", "demo", t2.ID, ExecutionRequest{
		Version: t2.Version, LeaseID: t2.LeaseID, AdapterID: adapter.ID,
		Argv: []string{program, "emit-file", filepath.Join(root, "quota.json")},
	}))
	if qEx2.State != ExecutionQuotaExhausted {
		t.Fatalf("quota evidence execution = %+v", qEx2)
	}
	okVal[Adapter](t)(s.CheckAdapterHealth(ctx, operator, "pt-reprobe-evidence", DefaultWorkspace, adapter.ID))
	def2 := mustTask(t)(s.DeferTaskOnQuota(ctx, mock, "pt-def2", "demo", t2.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: t2.Version, LeaseID: t2.LeaseID},
		AdapterID:    adapter.ID,
		ErrorClass:   qEx2.ErrorClass,
		RetryAfter:   now.Unix() + 300,
	}))
	reassigned := mustTask(t)(s.ReassignTask(ctx, operator, "pt-reas", "demo", def2.ID, ReassignRequest{
		Version: def2.Version, TargetActor: altMock.ActorID, Reason: "move to alternate healthy adapter",
	}))
	if reassigned.DeferredUntil != 0 || !reassigned.QuotaDeferred {
		t.Fatalf("expected cooldown cleared and quota_deferred preserved: %+v", reassigned)
	}
	altClaimed := mustTask(t)(s.Claim(ctx, altMock, "pt-alt-claim", "demo", reassigned.ID, Claim{Version: reassigned.Version, LeaseSeconds: 60}))
	if altClaimed.AttemptNo != t2.AttemptNo || altClaimed.QuotaDeferred {
		t.Fatalf("alternate claim after quota defer must keep attempt_no=%d: %+v", t2.AttemptNo, altClaimed)
	}
}

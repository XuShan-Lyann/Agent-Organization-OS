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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// helperSource is a tiny cross-platform program used as a declared local
// adapter program. It exercises argv handling, exit codes, output volume,
// sleeping and environment inspection without a shell.
const helperSource = `package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "echo":
		fmt.Println(strings.Join(os.Args[2:], " "))
	case "fail":
		code, _ := strconv.Atoi(os.Args[2])
		os.Exit(code)
	case "spam":
		n, _ := strconv.Atoi(os.Args[2])
		fmt.Print(strings.Repeat("x", n))
	case "sleep":
		ms, _ := strconv.Atoi(os.Args[2])
		time.Sleep(time.Duration(ms) * time.Millisecond)
		fmt.Println("awake")
	case "alloc":
		// Touch one byte per page so the OS must commit every byte the Job
		// Object quota accounts.
		mb, _ := strconv.Atoi(os.Args[2])
		buffer := make([]byte, mb<<20)
		for i := 0; i < len(buffer); i += 4096 {
			buffer[i] = 1
		}
		fmt.Println("allocated", mb)
	case "env":
		fmt.Printf("CC_TEST_SECRET=%s\n", os.Getenv("CC_TEST_SECRET"))
		fmt.Printf("PATH_SET=%t\n", os.Getenv("PATH") != "")
	case "cwd":
		dir, _ := os.Getwd()
		fmt.Println(dir)
	case "append":
		// Append one line per invocation so a test can observe from the
		// filesystem whether a command actually ran.
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		file, err := os.OpenFile(os.Args[2], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Println("append:", err)
			os.Exit(3)
		}
		fmt.Fprintln(file, "run")
		if err := file.Close(); err != nil {
			fmt.Println("append:", err)
			os.Exit(4)
		}
	case "child", "spawn":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		marker := os.Args[2]
		self, err := os.Executable()
		if err != nil {
			fmt.Println("self:", err)
			os.Exit(4)
		}
		child := exec.Command(self, "sleep", "60000")
		if err := child.Start(); err != nil {
			fmt.Println("child:", err)
			os.Exit(5)
		}
		if err := os.WriteFile(marker, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			fmt.Println("marker:", err)
			os.Exit(6)
		}
		if os.Args[1] == "spawn" {
			return
		}
		time.Sleep(60 * time.Second)
		fmt.Println("awake")
	}
}
`

var (
	helperOnce   sync.Once
	helperPath   string
	helperErr    error
	helperExeDir string
)

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// helperProgram builds the fixture once per test package, then callers copy it
// into the workspace root they declared to the adapter.
func helperProgram(t *testing.T) string {
	t.Helper()
	helperOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cc-runtime-helper-")
		if err != nil {
			helperErr = err
			return
		}
		helperExeDir = dir
		source := filepath.Join(dir, "main.go")
		if err := os.WriteFile(source, []byte(helperSource), 0o600); err != nil {
			helperErr = err
			return
		}
		output := filepath.Join(dir, "helper"+executableSuffix())
		command := exec.Command("go", "build", "-o", output, source)
		command.Env = append(os.Environ(), "CGO_ENABLED=0")
		combined, err := command.CombinedOutput()
		if err != nil {
			helperErr = fmt.Errorf("build helper: %v: %s", err, combined)
			return
		}
		helperPath = output
	})
	if helperErr != nil {
		t.Skipf("helper program unavailable: %v", helperErr)
	}
	return helperPath
}

func copyFile(t *testing.T, source, target string) {
	t.Helper()
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
}

func localCapabilities() AdapterCapabilities {
	return AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace"}
}

func checkHealth(t *testing.T, s *Store, key, adapter string) Adapter {
	t.Helper()
	checked, err := s.CheckAdapterHealth(ctx, operator, key, DefaultWorkspace, adapter)
	return must(t, checked, err)
}

type localFixture struct {
	store   *Store
	task    Task
	adapter Adapter
	root    string
	program string
}

func newLocalFixture(t *testing.T) localFixture {
	t.Helper()
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-local", DefaultWorkspace, NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "test-1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	task := create(t, s, "runtime-task")
	running := start(t, s, task)
	return localFixture{store: s, task: running, adapter: adapter, root: root, program: program}
}

func executionRequest(task Task, adapter Adapter, argv ...string) ExecutionRequest {
	return ExecutionRequest{Version: task.Version, LeaseID: task.LeaseID, AdapterID: adapter.ID, Argv: argv}
}

func TestAdapterRegistrationValidationAndIsolation(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	register := func(key string, in NewAdapter) (Adapter, error) {
		return s.RegisterAdapter(ctx, operator, key, DefaultWorkspace, in)
	}
	adapter, err := register("adapter-a", NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	if adapter.Health != HealthUnknown || !adapter.Enabled || adapter.Capabilities.FileSystem != "workspace" {
		t.Fatalf("adapter=%+v", adapter)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if adapter.Local == nil || adapter.Local.ResolvedRoot != filepath.Clean(resolvedRoot) {
		t.Fatalf("resolved local root was not recorded: %+v", adapter.Local)
	}
	_, err = register("adapter-a-dup", NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	requireError(t, err, ErrConflict)

	_, err = register("adapter-unknown", NewAdapter{
		ID: "unknown", Kind: "container", Version: "1", Capabilities: localCapabilities(),
	})
	requireError(t, err, ErrUnsupported)
	streaming := localCapabilities()
	streaming.Streaming = true
	_, err = register("adapter-streaming", NewAdapter{
		ID: "streamer", Kind: AdapterLocal, Version: "1", Capabilities: streaming,
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	requireError(t, err, ErrUnsupported)
	_, err = register("adapter-outside", NewAdapter{
		ID: "outside", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{filepath.Join(string(filepath.Separator), "tmp", "escape")}},
	})
	requireError(t, err, ErrInvalid)
	_, err = register("adapter-nolist", NewAdapter{
		ID: "nolist", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root},
	})
	requireError(t, err, ErrInvalid)
	_, err = register("adapter-network", NewAdapter{
		ID: "networked", Kind: AdapterLocal, Version: "1",
		Capabilities: AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace", Network: true},
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	requireError(t, err, ErrInvalid)

	viewer := secondHuman(t, s, "viewer", RoleViewer)
	if _, err := s.Adapters(ctx, viewer, DefaultWorkspace); err != nil {
		t.Fatal(err)
	}
	_, err = s.RegisterAdapter(ctx, viewer, "adapter-viewer", DefaultWorkspace, NewAdapter{
		ID: "viewer-local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	requireError(t, err, ErrDenied)

	other, err := s.CreateWorkspace(ctx, operator, "workspace-b", "workspace-b", "Other")
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	adapters, err := s.Adapters(ctx, operator, "workspace-b")
	if err != nil || len(adapters) != 0 {
		t.Fatalf("adapters=%v err=%v", adapters, err)
	}
}

func TestAdapterHealthAndDisable(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-health", DefaultWorkspace, NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	task := create(t, s, "health-task")
	running := start(t, s, task)
	_, err = s.Execute(ctx, mock, "exec-before-health", "demo", running.ID, executionRequest(running, adapter, program, "echo", "hi"))
	requireError(t, err, ErrUnhealthy)

	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthHealthy || adapter.HealthCheckedAt == 0 || adapter.HealthDetail == "" {
		t.Fatalf("adapter=%+v", adapter)
	}
	execution, err := s.Execute(ctx, mock, "exec-after-health", "demo", running.ID, executionRequest(running, adapter, program, "echo", "hi"))
	execution = must(t, execution, err)
	if execution.State != ExecutionSucceeded || !strings.Contains(execution.Output, "hi") {
		t.Fatalf("execution=%+v", execution)
	}

	disabled, err := s.DisableAdapter(ctx, operator, "adapter-disable", DefaultWorkspace, adapter.ID)
	disabled = must(t, disabled, err)
	adapter = disabled
	if adapter.Enabled {
		t.Fatalf("adapter=%+v", adapter)
	}
	_, err = s.DisableAdapter(ctx, operator, "adapter-disable-2", DefaultWorkspace, adapter.ID)
	requireError(t, err, ErrConflict)
	_, err = s.CheckAdapterHealth(ctx, operator, "adapter-health-disabled", DefaultWorkspace, adapter.ID)
	requireError(t, err, ErrConflict)
	_, err = s.Execute(ctx, mock, "exec-disabled", "demo", running.ID, executionRequest(running, adapter, program, "echo", "hi"))
	requireError(t, err, ErrConflict)

	events, err := s.GovernanceEvents(ctx, operator, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.Action] = true
	}
	for _, kind := range []string{"adapter.registered", "adapter.health_checked", "adapter.disabled"} {
		if !seen[kind] {
			t.Fatalf("missing governance event %s in %+v", kind, events)
		}
	}
}

func TestAdapterHealthFailsWhenProgramRemoved(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-removed", DefaultWorkspace, NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthUnhealthy || adapter.HealthDetail == "" {
		t.Fatalf("adapter=%+v", adapter)
	}
	viewer := secondHuman(t, s, "health-viewer", RoleViewer)
	visible, err := s.Adapters(ctx, viewer, DefaultWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || visible[0].Health != HealthUnhealthy || visible[0].HealthDetail != "" {
		t.Fatalf("read-only adapter view leaked diagnostic detail: %+v", visible)
	}
}

// symlinkForTest creates a symlink and guarantees the link itself is unlinked
// before TempDir cleanup. On Windows CreateSymbolicLinkW can leave a reparse
// entry behind even when it fails with a privilege error; removing only the
// link with non-recursive os.Remove avoids RemoveAll following a half-created
// directory symlink into its target (or a filesystem root).
func symlinkForTest(t *testing.T, oldname, newname string) error {
	t.Helper()
	t.Cleanup(func() { _ = os.Remove(newname) })
	err := os.Symlink(oldname, newname)
	if err != nil {
		_ = os.Remove(newname)
	}
	return err
}

func TestAdapterRejectsSymlinkedRootAndEscapingProgram(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	// The target must be an actual volume root: the security rule under test is
	// that a symlink resolving to a filesystem/volume root (not just lexical root)
	// is rejected. symlinkForTest registers its non-recursive os.Remove cleanup
	// after root's TempDir cleanup, so LIFO unlink runs strictly before RemoveAll
	// and a failed CreateSymbolicLinkW half-link is also removed immediately.
	volumeRoot := string(filepath.Separator)
	if vol := filepath.VolumeName(root); vol != "" {
		volumeRoot = vol + string(filepath.Separator)
	}
	link := filepath.Join(root, "root-link")
	if err := symlinkForTest(t, volumeRoot, link); err != nil {
		t.Logf("symlink unavailable: %v", err)
	} else {
		_, err := s.RegisterAdapter(ctx, operator, "adapter-root-link", DefaultWorkspace, NewAdapter{
			ID: "root-link", Kind: AdapterLocal, Version: "1",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: link, Programs: []string{filepath.Join(link, "bin", "sh")}},
		})
		requireError(t, err, ErrInvalid)
	}

	realRoot := filepath.Join(t.TempDir(), "real-root")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	realProgram := filepath.Join(realRoot, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), realProgram)
	rootLink := filepath.Join(t.TempDir(), "root-link")
	if err := symlinkForTest(t, realRoot, rootLink); err != nil {
		t.Logf("directory symlink unavailable: %v", err)
	} else {
		linked, err := s.RegisterAdapter(ctx, operator, "adapter-root-symlink", DefaultWorkspace, NewAdapter{
			ID: "root-symlink", Kind: AdapterLocal, Version: "1",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: rootLink, Programs: []string{filepath.Join(rootLink, "helper"+executableSuffix())}},
		})
		linked = must(t, linked, err)
		resolved, err := filepath.EvalSymlinks(rootLink)
		if err != nil {
			t.Fatal(err)
		}
		if linked.Local == nil || linked.Local.Root != filepath.Clean(rootLink) || linked.Local.ResolvedRoot != filepath.Clean(resolved) || linked.Local.Root == linked.Local.ResolvedRoot {
			t.Fatalf("adapter root was not kept distinct from its resolved path: %+v", linked.Local)
		}
	}

	outside := filepath.Join(t.TempDir(), "outside"+executableSuffix())
	copyFile(t, helperProgram(t), outside)
	workspace := t.TempDir()
	inside := filepath.Join(workspace, "helper"+executableSuffix())
	if err := symlinkForTest(t, outside, inside); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-escape", DefaultWorkspace, NewAdapter{
		ID: "escape", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: workspace, Programs: []string{inside}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "adapter-escape-health", adapter.ID)
	if adapter.Health != HealthUnhealthy {
		t.Fatalf("adapter=%+v", adapter)
	}
	task := create(t, s, "escape-task")
	running := start(t, s, task)
	_, err = s.Execute(ctx, mock, "escape-exec", "demo", running.ID, executionRequest(running, adapter, inside, "echo", "x"))
	requireError(t, err, ErrUnhealthy)
}

func TestRuntimeHTTPContract(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		switch r.Header.Get("Authorization") {
		case "test-human":
			return operator, nil
		case "test-mock":
			return mock, nil
		default:
			return Principal{}, ErrDenied
		}
	})
	assert := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d want %d, body=%s", w.Code, code, w.Body.String())
		}
	}
	body, err := json.Marshal(NewAdapter{
		ID: "local", Kind: AdapterLocal, Version: "1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assert(request(h, "GET", "/v1/workspaces/default/adapters", "test-mock", "", ""), 403)
	assert(request(h, "POST", "/v1/workspaces/default/adapters", "test-human", "http-adapter", string(body)), 200)
	assert(request(h, "POST", "/v1/workspaces/default/adapters", "test-human", "http-adapter-dup", string(body)), 409)
	assert(request(h, "GET", "/v1/workspaces/default/adapters", "test-human", "", ""), 200)
	assert(request(h, "POST", "/v1/workspaces/default/adapters/local/health", "test-human", "http-health", ""), 200)
	assert(request(h, "POST", "/v1/workspaces/default/adapters/local/health", "test-mock", "http-health-mock", ""), 403)
	assert(request(h, "GET", "/v1/projects/demo/tasks/missing/executions", "test-human", "", ""), 404)
	streaming := localCapabilities()
	streaming.Streaming = true
	body, err = json.Marshal(NewAdapter{
		ID: "streamer", Kind: AdapterLocal, Version: "1", Capabilities: streaming,
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assert(request(h, "POST", "/v1/workspaces/default/adapters", "test-human", "http-stream", string(body)), 501)
}

func TestHostRoutesExcludeExecutionPlane(t *testing.T) {
	for _, route := range HostRoutes() {
		if strings.Contains(route.Path, "adapter") || strings.Contains(route.Path, "execution") {
			t.Fatalf("execution plane leaked into host routes: %s", route.Path)
		}
	}
}

func TestBoundedBufferTruncatesWithoutBlocking(t *testing.T) {
	buffer := &boundedBuffer{limit: 4}
	if _, err := buffer.Write([]byte("abcdef")); err != nil {
		t.Fatal(err)
	}
	if buffer.String() != "abcd" || !buffer.truncated {
		t.Fatalf("buffer=%q truncated=%v", buffer.String(), buffer.truncated)
	}
	if _, err := buffer.Write([]byte("gh")); err != nil {
		t.Fatal(err)
	}
	if buffer.String() != "abcd" {
		t.Fatalf("buffer=%q", buffer.String())
	}
}

func TestMinimalEnvironmentExcludesSecrets(t *testing.T) {
	t.Setenv("CC_TEST_SECRET", "do-not-leak")
	environment := strings.Join(minimalEnvironment(), "\n")
	if strings.Contains(environment, "do-not-leak") || strings.Contains(environment, "CC_TEST_SECRET") {
		t.Fatalf("environment leaked secrets: %s", environment)
	}
}

func TestExecutionFingerprintBindsPayload(t *testing.T) {
	first, err := commandFingerprint("execution.start", ExecutionRequest{Version: 1, LeaseID: "lease", AdapterID: "local", Argv: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := commandFingerprint("execution.start", ExecutionRequest{Version: 1, LeaseID: "lease", AdapterID: "local", Argv: []string{"b"}})
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != 64 {
		t.Fatalf("first=%q second=%q", first, second)
	}
}

func TestExecutionRequiresRunningTaskAndLease(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	ready := create(t, s, "still-ready")
	_, err := s.Execute(ctx, mock, "exec-ready", "demo", ready.ID, ExecutionRequest{Version: ready.Version, LeaseID: fixture.task.LeaseID, AdapterID: fixture.adapter.ID, Argv: []string{fixture.program, "echo", "x"}})
	requireError(t, err, ErrConflict)
	_, err = s.Execute(ctx, mock, "exec-wrong-lease", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "x").withLease("other-lease"))
	requireError(t, err, ErrDenied)
	hijacker := Principal{TenantID: "org-a", ActorID: "intruder", Kind: Mock}
	_, err = s.Execute(ctx, hijacker, "exec-intruder", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "x"))
	requireError(t, err, ErrDenied)
}

func (r ExecutionRequest) withLease(lease string) ExecutionRequest {
	r.LeaseID = lease
	return r
}

func TestLocalExecutionRejectsUnlistedProgram(t *testing.T) {
	fixture := newLocalFixture(t)
	_, err := fixture.store.Execute(ctx, mock, "exec-unlisted", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, filepath.Join(fixture.root, "other"), "echo", "x"))
	requireError(t, err, ErrDenied)
}

func TestSSHCommandQuoting(t *testing.T) {
	command := sshCommand("/srv/agent", []string{"/srv/agent/helper", "echo", "it's ok", "$HOME; rm -rf /"}, "/srv/agent/.cc-exec-test.pid", "/srv/agent/.cc-exec-test.nonce")
	want := `cd -- '/srv/agent' && setsid sh -c 'if [ -e "$2" ]; then exit 77; fi; echo $$ > "$1"; : > "$2"; shift 2; exec "$@"' sh '/srv/agent/.cc-exec-test.pid' '/srv/agent/.cc-exec-test.nonce' '/srv/agent/helper' 'echo' 'it'\''s ok' '$HOME; rm -rf /'`
	if command != want {
		t.Fatalf("command=%q want=%q", command, want)
	}
}

func TestCancelUnknownExecutionIsNotFound(t *testing.T) {
	fixture := newLocalFixture(t)
	_, err := fixture.store.CancelExecution(ctx, mock, "cancel-unknown", "demo", fixture.task.ID, "missing", CancelExecution{LeaseID: fixture.task.LeaseID})
	requireError(t, err, ErrNotFound)
}

func TestExecutionTimeoutBoundRejectsTooLong(t *testing.T) {
	fixture := newLocalFixture(t)
	request := executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "x")
	request.TimeoutSeconds = 600
	_, err := fixture.store.Execute(ctx, mock, "exec-too-long", "demo", fixture.task.ID, request)
	requireError(t, err, ErrInvalid)
	request = executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "x")
	request.TimeoutSeconds = 1 << 62
	_, err = fixture.store.Execute(ctx, mock, "exec-overflow", "demo", fixture.task.ID, request)
	requireError(t, err, ErrInvalid)
	request = executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "x")
	request.MaxOutputBytes = 1
	_, err = fixture.store.Execute(ctx, mock, "exec-too-small", "demo", fixture.task.ID, request)
	requireError(t, err, ErrInvalid)
}

func TestIsUniqueViolationOnlyMatchesUniqueness(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"UNIQUE constraint failed: cc_execution.id", true},
		{"constraint failed: UNIQUE constraint failed: cc_execution.id", true},
		{"constraint failed: FOREIGN KEY constraint failed", false},
		{"constraint failed: CHECK constraint failed: state", false},
		{"constraint failed: NOT NULL constraint failed: state", false},
	} {
		if got := isUniqueViolation(errors.New(tc.message)); got != tc.want {
			t.Fatalf("isUniqueViolation(%q) = %v, want %v", tc.message, got, tc.want)
		}
	}
}

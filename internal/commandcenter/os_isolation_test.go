// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOSIsolationValidationRejectsRootAndWeakContainerConfig(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)

	cases := []struct {
		name string
		in   NewAdapter
		want error
	}{
		{
			name: "os_user_rejects_uid_zero",
			in: NewAdapter{
				ID:           "a-uid-zero",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:      root,
					Programs:  []string{prog},
					Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 0, RunAsGID: 1000},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "os_user_rejects_gid_zero",
			in: NewAdapter{
				ID:           "a-gid-zero",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:      root,
					Programs:  []string{prog},
					Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 1000, RunAsGID: 0},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "container_requires_readonly_and_drop_caps",
			in: NewAdapter{
				ID:           "a-weak-ctr",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:     root,
					Programs: []string{prog},
					Isolation: &OSIsolationConfig{
						Mode:           IsolationContainer,
						ContainerImage: "ghcr.io/openagent/runner:1.0",
						ReadOnlyRootFS: false,
					},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "container_rejects_shell_chars_in_image",
			in: NewAdapter{
				ID:           "a-bad-img",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:     root,
					Programs: []string{prog},
					Isolation: &OSIsolationConfig{
						Mode:                IsolationContainer,
						ContainerImage:      "alpine;rm -rf /",
						ReadOnlyRootFS:      true,
						DropAllCapabilities: true,
					},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "ssh_rejects_root_user",
			in: NewAdapter{
				ID:            "a-ssh-root",
				Kind:          AdapterSSH,
				Version:       "1",
				CredentialRef: "ssh-key-1",
				Capabilities:  AdapterCapabilities{FileSystem: "workspace", Network: true},
				SSH: &SSHAdapterConfig{
					Host:          "10.0.0.2",
					Port:          22,
					User:          "root",
					HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					RemoteDir:     "/srv/agent",
					Programs:      []string{"/srv/agent/helper"},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "ssh_rejects_administrator_user",
			in: NewAdapter{
				ID:            "a-ssh-admin",
				Kind:          AdapterSSH,
				Version:       "1",
				CredentialRef: "ssh-key-1",
				Capabilities:  AdapterCapabilities{FileSystem: "workspace", Network: true},
				SSH: &SSHAdapterConfig{
					Host:          "10.0.0.2",
					Port:          22,
					User:          "Administrator",
					HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					RemoteDir:     "/srv/agent",
					Programs:      []string{"/srv/agent/helper"},
				},
			},
			want: ErrInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.RegisterAdapter(ctx, operator, "k-"+tc.name, DefaultWorkspace, tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("RegisterAdapter(%s) error = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestOSIsolationFailsClosedOnUnsupportedPlatformOrUnconfiguredContainer(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)

	// Hardened container config must fail closed with ErrUnsupported when no container runtime is wired.
	_, err := s.RegisterAdapter(ctx, operator, "k-ctr", DefaultWorkspace, NewAdapter{
		ID:           "a-ctr",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:     root,
			Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode:                IsolationContainer,
				ContainerImage:      "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
			},
		},
	})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("hardened container without runtime error = %v, want ErrUnsupported", err)
	}

	// os_user with valid non-zero UID/GID: ErrUnsupported on Windows, allowed on Unix.
	_, err = s.RegisterAdapter(ctx, operator, "k-osu", DefaultWorkspace, NewAdapter{
		ID:           "a-osu",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:      root,
			Programs:  []string{prog},
			Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 10001, RunAsGID: 10001},
		},
	})
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("windows os_user error = %v, want ErrUnsupported", err)
		}
	} else if err != nil {
		t.Fatalf("unix os_user register error = %v", err)
	}

	// Direct execution path defense-in-depth: unvalidated OSUser/Container config fails closed.
	outcome := runLocalWithSecrets(ctx, &LocalAdapterConfig{
		Root:      root,
		Programs:  []string{prog},
		Isolation: &OSIsolationConfig{Mode: IsolationContainer, ContainerImage: "alpine:3.20", ReadOnlyRootFS: true, DropAllCapabilities: true},
	}, []string{prog, "echo", "hello"}, 4096, "")
	if outcome.State != ExecutionFailed || outcome.Error == "" {
		t.Fatalf("expected failed outcome for unconfigured container, got %+v", outcome)
	}

	// Explicit process_home isolation registers and executes normally.
	adapter, err := s.RegisterAdapter(ctx, operator, "k-ph", DefaultWorkspace, NewAdapter{
		ID:           "a-ph",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:      root,
			Programs:  []string{prog},
			Isolation: &OSIsolationConfig{Mode: IsolationProcessHome},
		},
	})
	if err != nil {
		t.Fatalf("process_home register error = %v", err)
	}
	if adapter.Local.Isolation == nil || adapter.Local.Isolation.Mode != IsolationProcessHome {
		t.Fatalf("expected process_home isolation, got %+v", adapter.Local.Isolation)
	}

	// Verify applyOSUserIsolation returns nil for process_home.
	if err := applyOSUserIsolation(&exec.Cmd{}, adapter.Local.Isolation); err != nil {
		t.Fatalf("applyOSUserIsolation(process_home) error = %v", err)
	}
}

func buildMockContainerRuntime(t *testing.T, dir, name string) string {
	return buildRecordingMockContainerRuntime(t, dir, name, "")
}

func buildRecordingMockContainerRuntime(t *testing.T, dir, name, logPath string) string {
	t.Helper()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "main.go")
	code := `package main
import (
	"fmt"
	"os"
	"strings"
	"time"
)
const cleanupLogPath = ` + fmt.Sprintf("%q", logPath) + `
func main() {
	if len(os.Args) > 1 && os.Args[1] == "rm" {
		if cleanupLogPath != "" {
			f, err := os.OpenFile(cleanupLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				os.Exit(1)
			}
			_, _ = fmt.Fprintf(f, "%s|LEAK=%s\n", strings.Join(os.Args[1:], "|"), os.Getenv("HOST_SECRET_SHOULD_NOT_LEAK"))
			_ = f.Close()
		}
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "run" {
		switch os.Args[len(os.Args)-1] {
		case "fixture-cli-error":
			os.Exit(125)
		case "fixture-workload-exit":
			os.Exit(3)
		case "fixture-cli-block":
			if err := os.WriteFile(os.Args[len(os.Args)-2], []byte("started"), 0o600); err != nil {
				os.Exit(125)
			}
			time.Sleep(30 * time.Second)
		}
	}
	fmt.Println("CONTAINER_ARGS:" + strings.Join(os.Args[1:], "|"))
	fmt.Println("CONTAINER_HOME:" + os.Getenv("HOME"))
	fmt.Println("CONTAINER_USERPROFILE:" + os.Getenv("USERPROFILE"))
	fmt.Println("CONTAINER_LEAK:" + os.Getenv("HOST_SECRET_SHOULD_NOT_LEAK"))
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, name+executableSuffix())
	cmd := exec.Command("go", "build", "-o", bin, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mock container runtime: %v\n%s", err, out)
	}
	return bin
}

func TestContainerExecutionNameSanitizationAndDeterminism(t *testing.T) {
	pattern := regexp.MustCompile(`^cc-exec-[0-9a-f]{24}$`)
	a1 := containerExecutionName("exec-1")
	a2 := containerExecutionName("exec-1")
	b := containerExecutionName("exec-2")
	if a1 != a2 || !pattern.MatchString(a1) || !pattern.MatchString(b) || a1 == b {
		t.Fatalf("unexpected deterministic container names: a1=%q a2=%q b=%q", a1, a2, b)
	}
	dirty := containerExecutionName("bad; rm -rf / --privileged")
	if !pattern.MatchString(dirty) || strings.ContainsAny(dirty, "; /") {
		t.Fatalf("unsanitized container name: %q", dirty)
	}
	anon1 := containerExecutionName("")
	anon2 := containerExecutionName("")
	if !pattern.MatchString(anon1) || !pattern.MatchString(anon2) || anon1 == anon2 {
		t.Fatalf("unexpected anonymous container names: anon1=%q anon2=%q", anon1, anon2)
	}
	if !validContainerName(a1) || !validContainerName(dirty) || !validContainerName(anon1) {
		t.Fatalf("validContainerName rejected valid generated names")
	}
	for _, bad := range []string{"", "--flag", "cc-exec-SHORT", "cc-exec-ZZZZZZZZZZZZZZZZZZZZZZZZ", "other-0123456789abcdef01234567"} {
		if validContainerName(bad) {
			t.Fatalf("validContainerName accepted invalid name %q", bad)
		}
	}
}

func TestContainerIsolationCommandAndExecutionHardening(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)

	// Invalid container runtime binaries fail closed.
	requireError(t, s.SetContainerRuntime(ContainerRuntimeConfig{Binary: "podman"}), ErrInvalid)
	requireError(t, s.SetContainerRuntime(ContainerRuntimeConfig{Binary: filepath.Join(t.TempDir(), "bash"+executableSuffix())}), ErrInvalid)
	requireError(t, s.SetContainerRuntime(ContainerRuntimeConfig{Binary: filepath.Join(t.TempDir(), "podman"+executableSuffix())}), ErrInvalid)

	runtimeBin := buildMockContainerRuntime(t, t.TempDir(), "podman")
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatalf("SetContainerRuntime: %v", err)
	}

	// Partial non-zero UID/GID rejected.
	_, err := s.RegisterAdapter(ctx, operator, "adp-ctr-partial", DefaultWorkspace, NewAdapter{
		ID:           "adp-ctr-partial",
		Kind:         AdapterLocal,
		Version:      "1.0.0",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:     root,
			Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode:                IsolationContainer,
				ContainerImage:      "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
				RunAsUID:            10001,
			},
		},
	})
	requireError(t, err, ErrInvalid)

	// Valid hardened container adapter registers, probes healthy, and executes
	// with read-only rootfs, dropped capabilities, non-root user, and network=none.
	adp, err := s.RegisterAdapter(ctx, operator, "adp-ctr-ok", DefaultWorkspace, NewAdapter{
		ID:           "adp-ctr-ok",
		Kind:         AdapterLocal,
		Version:      "1.0.0",
		Capabilities: AdapterCapabilities{FileSystem: "workspace", Network: false, MaxConcurrency: 1},
		Local: &LocalAdapterConfig{
			Root:             root,
			Programs:         []string{prog},
			MemoryLimitBytes: 128 << 20,
			CpuRatePercent:   50,
			Isolation: &OSIsolationConfig{
				Mode:                IsolationContainer,
				ContainerImage:      "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
				RunAsUID:            10001,
				RunAsGID:            10001,
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterAdapter(container) err=%v", err)
	}
	if adp.Local.Isolation == nil || adp.Local.Isolation.Mode != IsolationContainer || adp.Local.Isolation.RunAsUID != 10001 {
		t.Fatalf("unexpected container isolation config: %+v", adp.Local.Isolation)
	}

	probed, err := s.CheckAdapterHealth(ctx, operator, "probe-ctr", DefaultWorkspace, adp.ID)
	if err != nil || probed.Health != HealthHealthy {
		t.Fatalf("CheckAdapterHealth(container) err=%v adapter=%+v", err, probed)
	}

	t.Setenv("HOST_SECRET_SHOULD_NOT_LEAK", "top-secret-host-token")
	task := create(t, s, "ctr-task")
	running := start(t, s, task)
	execRes, err := s.Execute(ctx, mock, "exec-ctr-ok", "demo", task.ID, ExecutionRequest{
		Version:   running.Version,
		LeaseID:   running.LeaseID,
		AdapterID: adp.ID,
		Argv:      []string{prog, "echo", "hello"},
	})
	if err != nil || execRes.State != ExecutionSucceeded {
		t.Fatalf("Execute(container) err=%v res=%+v", err, execRes)
	}
	normalizedOut := strings.ReplaceAll(execRes.Output, "\r\n", "\n")
	for _, want := range []string{
		"--rm",
		"--name|" + containerExecutionName(execRes.ID),
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--network=none",
		"--user|10001:10001",
		"--tmpfs|/tmp:rw,noexec,nosuid,size=64m",
		"--pids-limit=256",
		"--memory=134217728",
		"--cpus=0.50",
		"ghcr.io/openagent/runner:1.0|/workspace/" + filepath.Base(prog) + "|echo|hello",
		"CONTAINER_LEAK:\n",
	} {
		if !strings.Contains(normalizedOut, want) {
			t.Fatalf("container output missing %q:\n%s", want, normalizedOut)
		}
	}
	if strings.Contains(normalizedOut, "top-secret-host-token") {
		t.Fatalf("host secret leaked into container output: %s", normalizedOut)
	}

	// Removing the container runtime binary must cause health checks to fail closed.
	if err := os.Remove(runtimeBin); err != nil {
		t.Fatalf("remove runtime binary: %v", err)
	}
	probedRemoved, err := s.CheckAdapterHealth(ctx, operator, "probe-ctr-removed", DefaultWorkspace, adp.ID)
	if err != nil {
		t.Fatalf("CheckAdapterHealth(removed) error = %v", err)
	}
	if probedRemoved.Health != HealthUnhealthy {
		t.Fatalf("expected HealthUnhealthy after removing OCI binary, got %+v", probedRemoved)
	}
}

func TestContainerExecutionTerminationRequiresNormalAttachedExit(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	cleanupLog := filepath.Join(t.TempDir(), "oci-cleanup.log")
	runtimeBin := buildRecordingMockContainerRuntime(t, t.TempDir(), "podman", cleanupLog)
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOST_SECRET_SHOULD_NOT_LEAK", "top-secret-host-token")
	adapter := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "register-termination-fixture", DefaultWorkspace, NewAdapter{
		ID: "container-termination", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root: root, Programs: []string{program},
			Isolation: &OSIsolationConfig{
				Mode: IsolationContainer, ContainerImage: "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS: true, DropAllCapabilities: true, RunAsUID: 10001, RunAsGID: 10001,
			},
		},
	}))
	mustHealth(t, s, "probe-termination-fixture", adapter)

	t.Run("prelaunch error is settled", func(t *testing.T) {
		missing := filepath.Join(root, "missing-podman"+executableSuffix())
		outcome := runLocalWithOptions(ctx, adapter.Local, []string{program, "fixture"}, 1024, "", &ContainerRuntimeConfig{Binary: missing}, false)
		if outcome.State != ExecutionFailed || outcome.TerminationUnknown {
			t.Fatalf("outcome=%+v", outcome)
		}
	})

	for _, tc := range []struct {
		name        string
		want        ExecutionState
		unconfirmed bool
	}{
		{name: "normal", want: ExecutionSucceeded},
		{name: "workload-exit", want: ExecutionFailed},
		{name: "cli-error", want: ExecutionFailed, unconfirmed: true},
		{name: "timeout", want: ExecutionTimedOut, unconfirmed: true},
		{name: "cancel", want: ExecutionCancelled, unconfirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(cleanupLog)
			id := "ctr-termination-" + tc.name
			running := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", NewTask{
				ID: id, Title: "OCI termination fixture", Objective: "Run fixture", Acceptance: "Check outcome", Budget: 10, MaxAttempts: 3, Idempotent: true,
			})))
			request := executionRequest(running, adapter, program, "fixture")
			marker := filepath.Join(root, id+".started")
			switch tc.name {
			case "cli-error":
				request.Argv = []string{program, "fixture-cli-error"}
			case "workload-exit":
				request.Argv = []string{program, "fixture-workload-exit"}
			case "timeout":
				request.Argv = []string{program, marker, "fixture-cli-block"}
				request.TimeoutSeconds = 2
			case "cancel":
				request.Argv = []string{program, marker, "fixture-cli-block"}
				request.TimeoutSeconds = 15
			}

			var outcome Execution
			if tc.name == "cancel" {
				type result struct {
					execution Execution
					err       error
				}
				finished := make(chan result, 1)
				go func() {
					item, err := s.Execute(ctx, mock, "execute-"+id, "demo", id, request)
					finished <- result{execution: item, err: err}
				}()
				admitted := waitForRunning(t, s, id)
				defer s.signalExecution(admitted.ID)
				for deadline := time.Now().Add(5 * time.Second); ; {
					if _, err := os.Stat(marker); err == nil {
						break
					}
					if !time.Now().Before(deadline) {
						t.Fatal("OCI CLI did not start")
					}
					time.Sleep(10 * time.Millisecond)
				}
				okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-"+id, "demo", id, admitted.ID, CancelExecution{}))
				select {
				case item := <-finished:
					outcome = must(t, item.execution, item.err)
				case <-time.After(5 * time.Second):
					t.Fatal("OCI CLI did not return after cancellation")
				}
			} else {
				outcome = okVal[Execution](t)(s.Execute(ctx, mock, "execute-"+id, "demo", id, request))
			}
			if outcome.State != tc.want || outcome.TerminationUnconfirmed != tc.unconfirmed {
				t.Fatalf("outcome=%+v, want state=%q unconfirmed=%v", outcome, tc.want, tc.unconfirmed)
			}
			if tc.name == "timeout" {
				if _, err := os.Stat(marker); err != nil {
					t.Fatalf("verify OCI CLI had started before timeout: %v", err)
				}
			}
			cleanupBytes, readCleanupErr := os.ReadFile(cleanupLog)
			if readCleanupErr != nil && !errors.Is(readCleanupErr, os.ErrNotExist) {
				t.Fatalf("read cleanup log: %v", readCleanupErr)
			}
			cleanupLines := strings.ReplaceAll(string(cleanupBytes), "\r\n", "\n")
			cName := containerExecutionName(outcome.ID)
			if tc.unconfirmed {
				wantCleanup := "rm|-f|" + cName + "|LEAK=\n"
				if !strings.Contains(cleanupLines, wantCleanup) {
					t.Fatalf("expected forced OCI cleanup %q on unconfirmed exit, got %q", wantCleanup, cleanupLines)
				}
			} else if strings.Contains(cleanupLines, cName) {
				t.Fatalf("unexpected OCI cleanup for normal exit %q: %q", cName, cleanupLines)
			}
			if !tc.unconfirmed {
				okVal[Execution](t)(s.Execute(ctx, mock, "ordinary-next-"+id, "demo", id, request))
				return
			}
			_, err := s.Execute(ctx, mock, "blocked-next-"+id, "demo", id, request)
			requireError(t, err, ErrBusy)
			mustTask(t)(s.FailTask(ctx, mock, "report-"+id, "demo", id, FailureReport{
				LeaseCommand: LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
				Reason:       "OCI client exit was ambiguous",
				Retryable:    true,
			}))
			report := okVal[AutoRecoveryReport](t)(s.ReconcileAutoRecoveryOnce(ctx))
			if report.RetriedTasks != 0 {
				t.Fatalf("recovery=%+v", report)
			}
		})
	}
}

func TestPrepareIsolatedRuntimeHomeContainerAndCleanup(t *testing.T) {
	home, cleanup, err := prepareIsolatedRuntimeHome(&LocalAdapterConfig{
		Root: t.TempDir(),
		Isolation: &OSIsolationConfig{
			Mode:                IsolationContainer,
			ContainerImage:      "ghcr.io/openagent/runner:1.0",
			ReadOnlyRootFS:      true,
			DropAllCapabilities: true,
			RunAsUID:            65534,
			RunAsGID:            65534,
		},
	}, "")
	if err != nil {
		t.Fatalf("prepareIsolatedRuntimeHome(container) error = %v", err)
	}
	if filepath.Base(home) != "home" {
		cleanup()
		t.Fatalf("expected inner container runtime_home dir named \"home\", got %q", home)
	}
	outer := filepath.Dir(home)
	info, err := os.Stat(outer)
	if err != nil {
		cleanup()
		t.Fatalf("stat outer dir: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		cleanup()
		t.Fatalf("expected outer dir mode 0700, got %o", info.Mode().Perm())
	}
	for _, sub := range []string{filepath.Join(home, ".cache"), filepath.Join(home, "tmp")} {
		if _, err := os.Stat(sub); err != nil {
			cleanup()
			t.Fatalf("missing subdir %s: %v", sub, err)
		}
	}
	cleanup()
	if _, err := os.Stat(outer); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected outer dir %s removed on cleanup, stat err = %v", outer, err)
	}
}

func buildStatefulMockContainerRuntime(t *testing.T, dir, name, modeFile string) string {
	t.Helper()
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "main.go")
	code := `package main
import (
	"fmt"
	"os"
	"strings"
)
const modePath = ` + fmt.Sprintf("%q", modeFile) + `
func currentMode() string {
	b, err := os.ReadFile(modePath)
	if err != nil {
		return "daemon-down"
	}
	return strings.TrimSpace(string(b))
}
func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		if os.Args[len(os.Args)-1] == "fixture-cli-error" {
			os.Exit(125)
		}
		fmt.Println("OK")
	case "rm":
		return
	case "ps":
		mode := currentMode()
		if mode == "daemon-down" {
			os.Exit(1)
		}
		if mode == "still-present" {
			var cname string
			for _, a := range os.Args[2:] {
				if strings.HasPrefix(a, "name=") {
					cname = strings.TrimPrefix(a, "name=")
				}
			}
			fmt.Println(cname)
		}
	case "inspect":
		mode := currentMode()
		if mode == "still-present" || mode == "spoof-ok" {
			fmt.Println("[{}]")
			return
		}
		cname := os.Args[len(os.Args)-1]
		switch mode {
		case "inspect-daemon-down":
			fmt.Fprintln(os.Stderr, "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")
		case "inspect-permission-denied":
			fmt.Fprintln(os.Stderr, "permission denied while trying to connect to the Docker daemon socket")
		case "inspect-silent-failure":
			// Non-zero exit with empty stderr: ambiguous failure, never confirm.
		default:
			fmt.Fprintf(os.Stderr, "Error: No such container: %s\n", cname)
		}
		os.Exit(1)
	default:
		os.Exit(2)
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, name+executableSuffix())
	cmd := exec.Command("go", "build", "-o", bin, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stateful mock container runtime: %v\n%s", err, out)
	}
	return bin
}

func TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)
	modeFile := filepath.Join(t.TempDir(), "oci-mode.txt")
	runtimeBin := buildStatefulMockContainerRuntime(t, t.TempDir(), "podman", modeFile)
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatal(err)
	}
	adp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-reconfirm", DefaultWorkspace, NewAdapter{
		ID:           "ctr-reconfirm",
		Kind:         AdapterLocal,
		Version:      "1.0.0",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:     root,
			Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode:                IsolationContainer,
				ContainerImage:      "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
				RunAsUID:            10001,
				RunAsGID:            10001,
			},
		},
	}))
	mustHealth(t, s, "probe-reconfirm", adp)

	running := start(t, s, create(t, s, "reconfirm-task"))
	errReq := executionRequest(running, adp, prog, "fixture-cli-error")
	failed := okVal[Execution](t)(s.Execute(ctx, mock, "exec-cli-err", "demo", running.ID, errReq))
	if failed.State != ExecutionFailed || !failed.TerminationUnconfirmed {
		t.Fatalf("expected failed with TerminationUnconfirmed=true, got %+v", failed)
	}
	_, err := s.Execute(ctx, mock, "exec-blocked", "demo", running.ID, executionRequest(running, adp, prog, "ok"))
	requireError(t, err, ErrBusy)

	for _, mode := range []string{"daemon-down", "still-present", "spoof-ok", "inspect-daemon-down", "inspect-permission-denied", "inspect-silent-failure"} {
		if err := os.WriteFile(modeFile, []byte(mode), 0o600); err != nil {
			t.Fatal(err)
		}
		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "confirm-"+mode, "demo", running.ID, failed.ID, CancelExecution{}))
		if !res.TerminationUnconfirmed {
			t.Fatalf("mode %s must remain TerminationUnconfirmed=true, got %+v", mode, res)
		}
		_, err := s.Execute(ctx, mock, "blocked-"+mode, "demo", running.ID, executionRequest(running, adp, prog, "ok"))
		requireError(t, err, ErrBusy)
	}

	if err := os.WriteFile(modeFile, []byte("removed"), 0o600); err != nil {
		t.Fatal(err)
	}
	confirmed := okVal[Execution](t)(s.CancelExecution(ctx, operator, "confirm-removed", "demo", running.ID, failed.ID, CancelExecution{}))
	if confirmed.TerminationUnconfirmed {
		t.Fatalf("mode removed must clear TerminationUnconfirmed, got %+v", confirmed)
	}
	nextExec := okVal[Execution](t)(s.Execute(ctx, mock, "exec-after-confirm", "demo", running.ID, executionRequest(running, adp, prog, "ok")))
	if nextExec.State != ExecutionSucceeded || nextExec.TerminationUnconfirmed {
		t.Fatalf("expected follow-up execution to succeed cleanly, got %+v", nextExec)
	}
}

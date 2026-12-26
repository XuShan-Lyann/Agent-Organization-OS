// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestContainerInspectNotFoundClassification(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stderr string
		want   bool
	}{
		{name: "docker no such container", stderr: "Error: No such container: cc-abc123", want: true},
		{name: "podman no such object", stderr: `Error: no such object: "cc-abc123"`, want: true},
		{name: "podman wrapped message", stderr: `Error: no container with name or ID "cc-abc123" found: no such container`, want: true},
		{name: "mixed case not found", stderr: "ERROR: NO SUCH CONTAINER: x", want: true},
		{name: "daemon unreachable", stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?", want: false},
		{name: "permission denied", stderr: "permission denied while trying to connect to the Docker daemon socket", want: false},
		{name: "socket busy", stderr: "Error: Cannot connect to the Docker daemon: permission denied / socket busy", want: false},
		{name: "silent failure", stderr: "", want: false},
		{name: "image not found is not container absence", stderr: "Error: image ghcr.io/openagent/runner:1.0 not found", want: false},
		{name: "network not found is not container absence", stderr: "Error response from daemon: network not found", want: false},
		{name: "not found without container or object noun", stderr: "Error: no such image: example", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := containerInspectNotFound(tc.stderr); got != tc.want {
				t.Fatalf("containerInspectNotFound(%q) = %v, want %v", tc.stderr, got, tc.want)
			}
		})
	}
}

func insertUnconfirmedExecutionForRecovery(t *testing.T, s *Store, adapterID, taskID, id string, state ExecutionState, exitCode int) {
	t.Helper()
	placeholders := strings.TrimSuffix(strings.Repeat("?,", 20), ",")
	query := "INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,error_class,retry_after,usage_json,requested_by,created_at,started_at,finished_at,termination_confirmed) VALUES(" + placeholders + ")"
	_, err := s.db.ExecContext(ctx, query,
		operator.TenantID, DefaultWorkspace, "demo", taskID, adapterID, id, state, exitCode, "", 0, 0, "", "", 0, "", "mock_harness:mock-1", 1, 1, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
}

func taskExecutionIdleForRecovery(t *testing.T, s *Store, taskID string) error {
	t.Helper()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	return s.requireTaskExecutionIdle(ctx, tx, operator, "demo", taskID)
}

func TestLocalNonContainerLifetimeLockRecovery(t *testing.T) {
	t.Run("cancel keeps live lock holder fenced and recovers after release", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		task := start(t, s, create(t, s, "local-lock-live"))
		started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-lock-live", "fp-lock-live", "demo", task.ID,
			executionRequest(task, fixture.adapter, fixture.program, "sleep", "50")))
		started.release()
		execID := started.Execution.ID
		lockPath := s.localLifetimeLockPath(execID)
		if _, err := os.Stat(lockPath); err != nil {
			t.Fatalf("admission must pre-create lifetime lock file: %v", err)
		}

		// Simulate an external runner/workload process still holding the lock
		// while a cancel already committed its terminal database state.
		holder, err := os.OpenFile(lockPath, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		locked, err := tryLockLifetimeFile(holder)
		if err != nil || !locked {
			t.Fatalf("test failed to hold lifetime lock: locked=%v err=%v", locked, err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, ExecutionCancelled, execID); err != nil {
			t.Fatal(err)
		}

		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-lock-live", "demo", task.ID, execID, CancelExecution{}))
		if !res.TerminationUnconfirmed {
			t.Fatalf("must not confirm while OS lifetime lock is still held: %+v", res)
		}
		_, err = s.Execute(ctx, mock, "exec-blocked-live", "demo", task.ID, executionRequest(task, fixture.adapter, fixture.program, "echo", "next"))
		requireError(t, err, ErrBusy)

		// Workload exits (last lock reference closes).
		closeLifetimeLockFile(holder)

		// Execute self-heals on ErrBusy without another manual intervention,
		// because the OS lifetime lock is now provably free.
		next := okVal[Execution](t)(s.Execute(ctx, mock, "exec-after-live", "demo", task.ID, executionRequest(task, fixture.adapter, fixture.program, "echo", "recovered")))
		if next.State != ExecutionSucceeded {
			t.Fatalf("follow-up execution did not succeed after lock release: %+v", next)
		}
		if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
			t.Fatalf("task should be idle after lock-based confirmation: %v", err)
		}
	})

	t.Run("single cancel confirms orphaned unconfirmed local row once lock free", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		task := start(t, s, create(t, s, "local-lock-orphan"))
		started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-lock-orphan", "fp-lock-orphan", "demo", task.ID,
			executionRequest(task, fixture.adapter, fixture.program, "sleep", "50")))
		started.release()
		execID := started.Execution.ID
		// Simulate cancel/timeout committing terminal state, process exiting,
		// and runner crashing before finishExecution writes confirmation.
		if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, ExecutionTimedOut, execID); err != nil {
			t.Fatal(err)
		}
		if err := taskExecutionIdleForRecovery(t, s, task.ID); err != ErrBusy {
			t.Fatalf("precondition: expected ErrBusy before recovery, got %v", err)
		}

		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-orphan-once", "demo", task.ID, execID, CancelExecution{}))
		if res.TerminationUnconfirmed {
			t.Fatalf("single CancelExecution must confirm local non-container when lifetime lock is free: %+v", res)
		}
		if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
			t.Fatalf("expected task idle after confirmation, got %v", err)
		}
	})

	t.Run("legacy row without lifetime lock file remains fail closed", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		task := start(t, s, create(t, s, "local-no-lock-file"))
		execID := "legacy-local-unconfirmed"
		insertUnconfirmedExecutionForRecovery(t, s, fixture.adapter.ID, task.ID, execID, ExecutionCancelled, -1)
		if _, err := os.Stat(s.localLifetimeLockPath(execID)); !os.IsNotExist(err) {
			t.Fatalf("test expects no lifetime lock file for synthetic row, stat err=%v", err)
		}

		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-no-lock-file", "demo", task.ID, execID, CancelExecution{}))
		if !res.TerminationUnconfirmed {
			t.Fatalf("row without lifetime lock must never be auto-confirmed by guessing: %+v", res)
		}
		_, err := s.Execute(ctx, mock, "exec-no-lock-blocked", "demo", task.ID, executionRequest(task, fixture.adapter, fixture.program, "echo", "blocked"))
		requireError(t, err, ErrBusy)
	})
}

func TestLocalNonContainerNormalRunManagesLifetimeLock(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	exec := okVal[Execution](t)(s.Execute(ctx, mock, "exec-normal-lifetime", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "done")))
	if exec.State != ExecutionSucceeded || exec.TerminationUnconfirmed {
		t.Fatalf("unexpected normal local execution result: %+v", exec)
	}
	if _, err := os.Stat(s.localLifetimeLockPath(exec.ID)); !os.IsNotExist(err) {
		t.Fatalf("confirmed execution should release/remove its lifetime lock file, stat err=%v", err)
	}
}

func TestLocalNonContainerLiveProcessHoldsLifetimeLockAcrossStores(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	task := start(t, s, create(t, s, "local-real-lock-task"))

	var dbPath string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	other := okVal[*Store](t)(Open(dbPath))
	t.Cleanup(func() { _ = other.Close() })

	marker := filepath.Join(t.TempDir(), "child.pid")
	type execResult struct {
		execution Execution
		err       error
	}
	done := make(chan execResult, 1)
	req := executionRequest(task, fixture.adapter, fixture.program, "child", marker)
	go func() {
		res, err := s.Execute(ctx, mock, "exec-real-lock-running", "demo", task.ID, req)
		done <- execResult{execution: res, err: err}
	}()

	// Marker file is written by the child AFTER spawn: once it exists, the real
	// runner and child process are alive and holding the lifetime lock (both
	// directly and via inherited descriptor / job containment).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(marker); err == nil && info.Size() > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	raw, err := os.ReadFile(marker)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		t.Fatalf("child marker was not written before timeout: err=%v", err)
	}

	// Probe lock directly from another Store: it must be busy while the real
	// process tree is alive.
	execID := mustQueryRunningExecID(t, s, task.ID)
	lockPath := s.localLifetimeLockPath(execID)
	if heldLock, ok := tryLifetimeLockExclusive(lockPath); ok {
		closeLifetimeLockFile(heldLock)
		t.Fatalf("lifetime lock was free while real child process is alive (marker pid %s)", strings.TrimSpace(string(raw)))
	}

	// Cancel via the owning Store; it must cleanly kill and confirm termination.
	_, err = s.CancelExecution(ctx, operator, "cancel-real-lock-running", "demo", task.ID, execID, CancelExecution{})
	if err != nil {
		t.Fatalf("CancelExecution failed: %v", err)
	}
	r := <-done
	if r.err != nil {
		t.Fatalf("background Execute returned error: %v", r.err)
	}
	if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
		t.Fatalf("expected task idle after real execution was cancelled and settled, got %v (exec=%+v)", err, r.execution)
	}
}

func mustQueryRunningExecID(t *testing.T, s *Store, taskID string) string {
	t.Helper()
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM cc_execution WHERE task_id=? AND state=?`, taskID, ExecutionRunning).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCancelExecutionConfirmsSSHPositiveExitWithoutRemoteProbe(t *testing.T) {
	s := setup(t)
	adp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-ssh-pos-exit", DefaultWorkspace, NewAdapter{
		ID: "ssh-pos-exit", Kind: AdapterSSH, Version: "1", CredentialRef: "ssh-key-1",
		Capabilities: AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace", Network: true},
		SSH: &SSHAdapterConfig{
			Host: "127.0.0.1", Port: 22, User: "runner",
			HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RemoteDir:     "/srv/agent", Programs: []string{"/srv/agent/helper"},
		},
	}))

	t.Run("positive exit code is confirmed without pidfile probe", func(t *testing.T) {
		task := start(t, s, create(t, s, "ssh-pos-exit-task"))
		execID := "ssh-failed-exit-7"
		insertUnconfirmedExecutionForRecovery(t, s, adp.ID, task.ID, execID, ExecutionFailed, 7)

		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-ssh-pos-7", "demo", task.ID, execID, CancelExecution{}))
		if res.TerminationUnconfirmed {
			t.Fatalf("SSH failed with exit_code>0 must confirm without remote pidfile/nonce probe: %+v", res)
		}
		if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
			t.Fatalf("expected task idle after positive-exit SSH confirmation: %v", err)
		}
	})

	t.Run("negative exit code transport failure remains fenced", func(t *testing.T) {
		task := start(t, s, create(t, s, "ssh-neg-exit-task"))
		execID := "ssh-failed-exit-neg1"
		insertUnconfirmedExecutionForRecovery(t, s, adp.ID, task.ID, execID, ExecutionFailed, -1)

		res := okVal[Execution](t)(s.CancelExecution(ctx, operator, "cancel-ssh-neg-1", "demo", task.ID, execID, CancelExecution{}))
		if !res.TerminationUnconfirmed {
			t.Fatalf("SSH transport loss (exit_code=-1) must remain unconfirmed: %+v", res)
		}
		if err := taskExecutionIdleForRecovery(t, s, task.ID); err != ErrBusy {
			t.Fatalf("expected ErrBusy to remain for unconfirmed transport loss, got %v", err)
		}
	})
}

func TestMigrationV37RepairsLegacySSHPositiveExitRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		v35  bool
	}{
		{name: "database already at v36", v35: false},
		{name: "database upgrading directly from v35", v35: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := setup(t)
			var path string
			if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
				t.Fatal(err)
			}
			adp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-ssh-mig", DefaultWorkspace, NewAdapter{
				ID: "ssh-mig", Kind: AdapterSSH, Version: "1", CredentialRef: "ssh-key-1",
				Capabilities: AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace", Network: true},
				SSH: &SSHAdapterConfig{
					Host: "10.0.0.9", Port: 22, User: "runner",
					HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					RemoteDir:     "/srv/agent", Programs: []string{"/srv/agent/helper"},
				},
			}))
			type legacyRow struct {
				taskID string
				id     string
				state  ExecutionState
				code   int
				want   int
			}
			var rows []legacyRow
			add := func(name string, state ExecutionState, code, want int) {
				task := start(t, s, create(t, s, "mig-"+name))
				id := "mig-exec-" + name
				if tc.v35 {
					// Insert after dropping the column below.
					rows = append(rows, legacyRow{taskID: task.ID, id: id, state: state, code: code, want: want})
				} else {
					insertUnconfirmedExecutionForRecovery(t, s, adp.ID, task.ID, id, state, code)
					rows = append(rows, legacyRow{taskID: task.ID, id: id, state: state, code: code, want: want})
				}
			}
			add("exit7", ExecutionFailed, 7, 1)
			add("exit1", ExecutionFailed, 1, 1)
			add("exit255", ExecutionFailed, 255, 1)
			add("transport-loss", ExecutionFailed, -1, 0)
			add("timeout-unknown", ExecutionTimedOut, -1, 0)
			add("cancelled-ambiguous", ExecutionCancelled, -1, 0)

			if tc.v35 {
				for _, statement := range []string{
					"DROP INDEX cc_execution_unconfirmed",
					"ALTER TABLE cc_execution DROP COLUMN termination_confirmed",
					"PRAGMA user_version = 35",
				} {
					if _, err := s.db.Exec(statement); err != nil {
						t.Fatal(err)
					}
				}
				for _, r := range rows {
					_, err := s.db.ExecContext(ctx, `INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,requested_by,created_at,started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
						operator.TenantID, DefaultWorkspace, "demo", r.taskID, adp.ID, r.id, r.state, r.code, "", 0, 0, "mock_harness:mock-1", 1, 1)
					if err != nil {
						t.Fatal(err)
					}
				}
			} else {
				if _, err := s.db.Exec("PRAGMA user_version = 36"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened := okVal[*Store](t)(Open(path))
			t.Cleanup(func() { _ = reopened.Close() })

			for _, r := range rows {
				var confirmed int
				if err := reopened.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id=?`, r.id).Scan(&confirmed); err != nil {
					t.Fatal(err)
				}
				if confirmed != r.want {
					t.Fatalf("row %s: termination_confirmed=%d, want %d", r.id, confirmed, r.want)
				}
				err := taskExecutionIdleForRecovery(t, reopened, r.taskID)
				if r.want == 1 && err != nil {
					t.Fatalf("row %s expected idle task, got %v", r.id, err)
				}
				if r.want == 0 && err != ErrBusy {
					t.Fatalf("row %s expected ErrBusy to remain fenced, got %v", r.id, err)
				}
			}
			var version int
			if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
				t.Fatal(err)
			}
			if version != currentSchemaVersion {
				t.Fatalf("user_version=%d, want %d", version, currentSchemaVersion)
			}
		})
	}
}

func TestContainerPreStartLifetimeLockBlocksPrematureConfirmation(t *testing.T) {
	s := setup(t)
	var dbPath string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)
	modeFile := filepath.Join(t.TempDir(), "oci-mode.txt")
	if err := os.WriteFile(modeFile, []byte("removed"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeBin := buildStatefulMockContainerRuntime(t, t.TempDir(), "podman", modeFile)
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatal(err)
	}
	adp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-ctr-prestart", DefaultWorkspace, NewAdapter{
		ID: "ctr-prestart", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root: root, Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode: IsolationContainer, ContainerImage: "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS: true, DropAllCapabilities: true, RunAsUID: 10001, RunAsGID: 10001,
			},
		},
	}))
	mustHealth(t, s, "probe-ctr-prestart", adp)

	task := start(t, s, create(t, s, "ctr-prestart-task"))
	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-ctr-prestart", "fp-ctr-prestart", "demo", task.ID,
		executionRequest(task, adp, prog, "ok")))
	released := false
	defer func() {
		if !released {
			started.release()
		}
	}()
	execID := started.Execution.ID
	lockPath := s.localContainerLifetimeLockPath(execID)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("admission must pre-create container host lifetime lock: %v", err)
	}

	other := okVal[*Store](t)(Open(dbPath))
	t.Cleanup(func() { _ = other.Close() })
	if err := other.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatal(err)
	}

	// Simulate cross-Store cancellation before the container daemon creates the
	// container object: OCI inspect reports "No such container" while Store A's
	// host wrapper still holds the admission lock.
	if _, err := other.CancelExecution(ctx, operator, "cancel-ctr-prestart-1", "demo", task.ID, execID, CancelExecution{}); err != nil {
		t.Fatal(err)
	}
	res := okVal[Execution](t)(other.CancelExecution(ctx, operator, "cancel-ctr-prestart-2", "demo", task.ID, execID, CancelExecution{}))
	if !res.TerminationUnconfirmed {
		t.Fatalf("container must stay unconfirmed while host admission lock is held: %+v", res)
	}
	if err := taskExecutionIdleForRecovery(t, other, task.ID); err != ErrBusy {
		t.Fatalf("expected ErrBusy while host container lock is held, got %v", err)
	}

	// Once Store A's host wrapper exits and releases its lock, reconfirmation
	// probes the OCI daemon, confirms absence, and removes the lock file.
	started.release()
	released = true
	confirmed := okVal[Execution](t)(other.CancelExecution(ctx, operator, "cancel-ctr-prestart-3", "demo", task.ID, execID, CancelExecution{}))
	if confirmed.TerminationUnconfirmed {
		t.Fatalf("container should confirm after host lock release and OCI not-found: %+v", confirmed)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected container host lock removed after confirmation, stat err=%v", err)
	}
	if err := taskExecutionIdleForRecovery(t, other, task.ID); err != nil {
		t.Fatalf("expected task idle after container confirmation, got %v", err)
	}
}

func TestLocalNonContainerOrphanHealsAcrossLifecycleEntrypoints(t *testing.T) {
	bindTarget := func(t *testing.T, s *Store, adp Adapter) {
		t.Helper()
		okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-"+mock.ActorID, DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
			ActiveAdapterID: adp.ID, AllowedAdapters: []string{adp.ID},
		}))
	}
	setupOrphan := func(t *testing.T, taskID string, taskState State, execState ExecutionState, expiredLease bool, bindRuntime bool) (*localFixture, Task, string, *os.File) {
		t.Helper()
		fixture := newLocalFixture(t)
		s := fixture.store
		if bindRuntime {
			bindTarget(t, s, fixture.adapter)
		}
		task := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create-"+taskID, "demo", NewTask{
			ID: taskID, Title: taskID, Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
		})))
		started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-"+taskID, "fp-"+taskID, "demo", task.ID,
			executionRequest(task, fixture.adapter, fixture.program, "sleep", "50")))
		execID := started.Execution.ID
		started.release()
		holder, err := os.OpenFile(s.localLifetimeLockPath(execID), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { closeLifetimeLockFile(holder) })
		locked, err := tryLockLifetimeFile(holder)
		if err != nil || !locked {
			closeLifetimeLockFile(holder)
			t.Fatalf("failed to lock orphan fixture: locked=%v err=%v", locked, err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, execState, execID); err != nil {
			closeLifetimeLockFile(holder)
			t.Fatal(err)
		}
		if expiredLease {
			if _, err := s.db.ExecContext(ctx, `UPDATE cc_task SET lease_expires=1 WHERE project_id='demo' AND id=?`, task.ID); err != nil {
				closeLifetimeLockFile(holder)
				t.Fatal(err)
			}
		} else if taskState == Ready || taskState == FailedRetryable {
			if _, err := s.db.ExecContext(ctx, `UPDATE cc_task SET state=?, claimant='', lease_id='', lease_expires=0 WHERE project_id='demo' AND id=?`, taskState, task.ID); err != nil {
				closeLifetimeLockFile(holder)
				t.Fatal(err)
			}
		}
		task = mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
		return &fixture, task, execID, holder
	}

	t.Run("RetryTask", func(t *testing.T) {
		f, task, _, holder := setupOrphan(t, "heal-retry", FailedRetryable, ExecutionCancelled, false, false)
		_, err := f.store.RetryTask(ctx, operator, "retry-blocked", "demo", task.ID, Versioned{Version: task.Version})
		requireError(t, err, ErrBusy)
		closeLifetimeLockFile(holder)
		retried := mustTask(t)(f.store.RetryTask(ctx, operator, "retry-healed", "demo", task.ID, Versioned{Version: task.Version}))
		if retried.State != Ready {
			t.Fatalf("retried=%+v", retried)
		}
	})
	t.Run("ReconcileAutoRecoveryOnce", func(t *testing.T) {
		f, _, _, holder := setupOrphan(t, "heal-auto", FailedRetryable, ExecutionCancelled, false, false)
		rep := okVal[AutoRecoveryReport](t)(f.store.ReconcileAutoRecoveryOnce(ctx))
		if rep.RetriedTasks != 0 {
			t.Fatalf("auto recovery must stay blocked while lock held: %+v", rep)
		}
		closeLifetimeLockFile(holder)
		rep = okVal[AutoRecoveryReport](t)(f.store.ReconcileAutoRecoveryOnce(ctx))
		if rep.RetriedTasks != 1 {
			t.Fatalf("auto recovery should self-heal once lock is free: %+v", rep)
		}
	})
	t.Run("RecoverExpired", func(t *testing.T) {
		f, task, _, holder := setupOrphan(t, "heal-recover", Running, ExecutionTimedOut, true, false)
		_, err := f.store.RecoverExpired(ctx, operator, "rec-blocked", "demo", task.ID, Versioned{Version: task.Version})
		requireError(t, err, ErrBusy)
		closeLifetimeLockFile(holder)
		recovered := mustTask(t)(f.store.RecoverExpired(ctx, operator, "rec-healed", "demo", task.ID, Versioned{Version: task.Version}))
		if recovered.State != Ready {
			t.Fatalf("recovered=%+v", recovered)
		}
	})
	t.Run("Claim", func(t *testing.T) {
		f, task, _, holder := setupOrphan(t, "heal-claim", Ready, ExecutionCancelled, false, false)
		_, err := f.store.Claim(ctx, mock, "claim-blocked", "demo", task.ID, Claim{Version: task.Version, LeaseSeconds: 60})
		requireError(t, err, ErrBusy)
		closeLifetimeLockFile(holder)
		claimed := mustTask(t)(f.store.Claim(ctx, mock, "claim-healed", "demo", task.ID, Claim{Version: task.Version, LeaseSeconds: 60}))
		if claimed.State != Claimed {
			t.Fatalf("claimed=%+v", claimed)
		}
	})
	t.Run("ReassignTask", func(t *testing.T) {
		f, task, _, holder := setupOrphan(t, "heal-reassign", FailedRetryable, ExecutionCancelled, false, false)
		_, err := f.store.ReassignTask(ctx, operator, "reassign-blocked", "demo", task.ID, ReassignRequest{
			Version: task.Version, TargetActor: mock.ActorID, Reason: "blocked",
		})
		requireError(t, err, ErrBusy)
		closeLifetimeLockFile(holder)
		reassigned := mustTask(t)(f.store.ReassignTask(ctx, operator, "reassign-healed", "demo", task.ID, ReassignRequest{
			Version: task.Version, TargetActor: mock.ActorID, Reason: "healed",
		}))
		if reassigned.State != Ready || reassigned.AssignedClaimant != mock.ActorID {
			t.Fatalf("reassigned=%+v", reassigned)
		}
	})
	t.Run("HandoffExecution", func(t *testing.T) {
		f, task, _, holder := setupOrphan(t, "heal-handoff", FailedRetryable, ExecutionCancelled, false, true)
		in := HarnessHandoffInput{
			Version: task.Version, TargetActor: mock.ActorID, TargetAdapterID: f.adapter.ID, Reason: "handoff check",
		}
		_, err := f.store.HandoffExecution(ctx, operator, "handoff-blocked", "demo", task.ID, in)
		requireError(t, err, ErrBusy)
		closeLifetimeLockFile(holder)
		handed := okVal[HarnessHandoffRecord](t)(f.store.HandoffExecution(ctx, operator, "handoff-healed", "demo", task.ID, in))
		if handed.Task.State != Ready || handed.ToAdapterID != f.adapter.ID {
			t.Fatalf("handed=%+v", handed)
		}
	})
}

func TestUnconfirmedExecutionBlocksHandoffReassignAndRuntimeSwitch(t *testing.T) {
	s := setup(t)
	adpA, _ := registerNamedLocalAdapter(t, s, "guard-adp-a")
	adpB, _ := registerNamedLocalAdapter(t, s, "guard-adp-b")
	bound := okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-guards", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		ActiveAdapterID: adpA.ID, AllowedAdapters: []string{adpA.ID, adpB.ID},
	}))
	task := start(t, s, mustTask(t)(s.CreateTask(ctx, operator, "create-guard-task", "demo", NewTask{
		ID: "guard-unconfirmed", Title: "Guard", Objective: "obj", Acceptance: "acc", Budget: 10, MaxAttempts: 3, Idempotent: true,
	})))
	// Synthetic unconfirmed row with no lock file stays fail-closed.
	insertUnconfirmedExecutionForRecovery(t, s, adpA.ID, task.ID, "unconfirmed-no-lock", ExecutionCancelled, -1)

	_, err := s.HandoffExecution(ctx, operator, "handoff-unconfirmed", "demo", task.ID, HarnessHandoffInput{
		Version: task.Version, TargetActor: mock.ActorID, TargetAdapterID: adpB.ID, Reason: "must block",
	})
	requireError(t, err, ErrBusy)
	_, err = s.ReassignTask(ctx, operator, "reassign-unconfirmed", "demo", task.ID, ReassignRequest{
		Version: task.Version, TargetActor: mock.ActorID, Reason: "must block",
	})
	requireError(t, err, ErrBusy)
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-unconfirmed", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: adpB.ID, Version: bound.Version, Reason: "must block",
	})
	requireError(t, err, ErrConflict)
	_, err = s.BindAgentRuntime(ctx, operator, "rebind-unconfirmed", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		ActiveAdapterID: adpB.ID, AllowedAdapters: []string{adpA.ID, adpB.ID}, Version: bound.Version,
	})
	requireError(t, err, ErrConflict)

	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET termination_confirmed=1 WHERE id='unconfirmed-no-lock'`); err != nil {
		t.Fatal(err)
	}
	handed := okVal[HarnessHandoffRecord](t)(s.HandoffExecution(ctx, operator, "handoff-after-confirm", "demo", task.ID, HarnessHandoffInput{
		Version: task.Version, TargetActor: mock.ActorID, TargetAdapterID: adpB.ID, Reason: "confirmed",
	}))
	if handed.Task.State != Ready || handed.ToAdapterID != adpB.ID {
		t.Fatalf("unexpected handoff after confirm: %+v", handed)
	}
}

func TestMigrationV35ToV37KeepsContainerFailuresUnconfirmed(t *testing.T) {
	s := setup(t)
	var dbPath string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)
	modeFile := filepath.Join(t.TempDir(), "oci-mode.txt")
	runtimeBin := buildStatefulMockContainerRuntime(t, t.TempDir(), "podman", modeFile)
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: runtimeBin}); err != nil {
		t.Fatal(err)
	}
	localAdp, _ := registerNamedLocalAdapter(t, s, "mig-local-nonctr")
	ctrAdp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "mig-ctr", DefaultWorkspace, NewAdapter{
		ID: "mig-ctr", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root: root, Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode: IsolationContainer, ContainerImage: "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS: true, DropAllCapabilities: true, RunAsUID: 10001, RunAsGID: 10001,
			},
		},
	}))
	localTask := start(t, s, create(t, s, "mig-local-task"))
	ctrTask := start(t, s, create(t, s, "mig-ctr-task"))

	for _, stmt := range []string{
		"DROP INDEX cc_execution_unconfirmed",
		"ALTER TABLE cc_execution DROP COLUMN termination_confirmed",
		"PRAGMA user_version = 35",
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		adpID, taskID, execID string
	}{
		{localAdp.ID, localTask.ID, "v35-local-failed"},
		{ctrAdp.ID, ctrTask.ID, "v35-ctr-failed"},
	} {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,requested_by,created_at,started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, DefaultWorkspace, "demo", row.taskID, row.adpID, row.execID, ExecutionFailed, 1, "", 0, 0, "mock_harness:mock-1", 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := okVal[*Store](t)(Open(dbPath))
	t.Cleanup(func() { _ = reopened.Close() })

	var localConfirmed, ctrConfirmed int
	if err := reopened.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id='v35-local-failed'`).Scan(&localConfirmed); err != nil {
		t.Fatal(err)
	}
	if err := reopened.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id='v35-ctr-failed'`).Scan(&ctrConfirmed); err != nil {
		t.Fatal(err)
	}
	if localConfirmed != 1 || ctrConfirmed != 0 {
		t.Fatalf("unexpected v35->v37 backfill: local=%d container=%d (want 1, 0)", localConfirmed, ctrConfirmed)
	}
	if err := taskExecutionIdleForRecovery(t, reopened, localTask.ID); err != nil {
		t.Fatalf("non-container local failure should be idle after migration: %v", err)
	}
	if err := taskExecutionIdleForRecovery(t, reopened, ctrTask.ID); err != ErrBusy {
		t.Fatalf("container failure must remain fenced (ErrBusy) after v35->v37 migration, got %v", err)
	}
}

func TestResolveSQLiteLifetimeDirAndExecutionCancelCLI(t *testing.T) {
	if got := resolveSQLiteLifetimeDir(":memory:"); got != "" {
		t.Fatalf("memory DSN = %q, want empty", got)
	}
	if got := resolveSQLiteLifetimeDir("file::memory:?cache=shared"); got != "" {
		t.Fatalf("file::memory: DSN = %q, want empty", got)
	}
	if got := resolveSQLiteLifetimeDir("file:///tmp/cc.db?mode=memory&cache=shared"); got != "" {
		t.Fatalf("mode=memory DSN = %q, want empty", got)
	}
	diskPath := filepath.Join(t.TempDir(), "commandcenter.db")
	wantDir := filepath.Join(filepath.Dir(diskPath), "cc-lifetime-locks")
	if got := resolveSQLiteLifetimeDir(diskPath); got != wantDir {
		t.Fatalf("plain disk DSN = %q, want %q", got, wantDir)
	}
	fileURI := "file:" + filepath.ToSlash(diskPath) + "?_pragma=busy_timeout(5000)"
	if got := resolveSQLiteLifetimeDir(fileURI); got != wantDir {
		t.Fatalf("file: disk DSN = %q, want %q", got, wantDir)
	}

	// Verify ccctl execution-cancel validates flags, rejects viewers, and confirms
	// an orphaned unconfirmed local execution for an operator.
	fixture := newLocalFixture(t)
	s := fixture.store
	viewer := secondHuman(t, s, "cli-cancel-viewer", RoleViewer)
	var dbPath string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	task := start(t, s, create(t, s, "cli-cancel-task"))
	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-cli-cancel", "fp-cli-cancel", "demo", task.ID,
		executionRequest(task, fixture.adapter, fixture.program, "sleep", "50")))
	execID := started.Execution.ID
	started.release()
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, ExecutionCancelled, execID); err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return "" }
	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"execution-cancel", "--db", dbPath}, getenv, &stdout, &stderr, nil); code != 2 {
		t.Fatalf("missing flags exit=%d want 2 stderr=%s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{
		"execution-cancel", "--db", dbPath, "--tenant", viewer.TenantID, "--actor", viewer.ActorID,
		"--project", "demo", "--task", task.ID, "--execution", execID, "--key", "cli-cancel-viewer-1",
	}, getenv, &stdout, &stderr, nil); code != 1 {
		t.Fatalf("viewer exit=%d want 1 stderr=%s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{
		"execution-cancel", "--db", dbPath, "--tenant", operator.TenantID, "--actor", operator.ActorID,
		"--project", "demo", "--task", task.ID, "--execution", execID, "--key", "cli-cancel-op-1",
	}, getenv, &stdout, &stderr, nil); code != 0 {
		t.Fatalf("operator exit=%d want 0 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"state": "cancelled"`) || strings.Contains(stdout.String(), `"termination_unconfirmed": true`) {
		t.Fatalf("unexpected execution-cancel output: %s", stdout.String())
	}
	if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
		t.Fatalf("expected task idle after ccctl execution-cancel, got %v", err)
	}
}

func TestSubmitResultBlockedWhileExecutionRunning(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	dependent := create(t, s, "p0-1-dependent", fixture.task.ID)

	type runOutcome struct {
		execution Execution
		err       error
	}
	outcomeCh := make(chan runOutcome, 1)
	finished := make(chan struct{})
	var runningExecID string
	go func() {
		defer close(finished)
		exec, err := s.Execute(ctx, mock, "exec-p0-1-live", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "2000"))
		outcomeCh <- runOutcome{execution: exec, err: err}
	}()
	t.Cleanup(func() {
		select {
		case <-finished:
			return
		default:
		}
		if runningExecID != "" {
			_, _ = s.CancelExecution(context.WithoutCancel(ctx), operator, "cleanup-p0-1-exec", "demo", fixture.task.ID, runningExecID, CancelExecution{})
		}
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
		}
	})

	runningExec := waitForRunning(t, s, fixture.task.ID)
	runningExecID = runningExec.ID
	earlyResult := MockResult(fixture.task, "p0-1-early-artifact", 2)

	_, err := s.SubmitResult(ctx, mock, "p0-1-submit", "demo", fixture.task.ID, earlyResult)
	requireError(t, err, ErrBusy)

	// The REST surface must surface the same fence as 409 execution_busy.
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return mock, nil })
	payload, err := json.Marshal(earlyResult)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+fixture.task.ID+"/result", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "p0-1-http-submit")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"execution_busy"`) {
		t.Fatalf("http submit while execution running = %d %s, want 409 execution_busy", rec.Code, rec.Body.String())
	}

	// A rejected submission must not clear the lease, settle budget, record an
	// artifact/review, cancel the process, or release downstream tasks.
	current := mustTask(t)(s.GetTask(ctx, operator, "demo", fixture.task.ID))
	var dbLeaseID string
	if err := s.db.QueryRowContext(ctx, `SELECT lease_id FROM cc_task WHERE tenant_id=? AND project_id=? AND id=?`, operator.TenantID, "demo", fixture.task.ID).Scan(&dbLeaseID); err != nil {
		t.Fatal(err)
	}
	if current.State != Running || current.Version != fixture.task.Version || dbLeaseID != fixture.task.LeaseID || current.ArtifactVersion != 0 || current.Usage != 0 {
		t.Fatalf("blocked submit mutated task: %+v lease_id=%q (was %+v)", current, dbLeaseID, fixture.task)
	}
	if b := budgetSnapshot(t, s); b.Spent != 0 {
		t.Fatalf("blocked submit settled budget: %+v", b)
	}
	if err := taskExecutionIdleForRecovery(t, s, fixture.task.ID); err != ErrBusy {
		t.Fatalf("execution was disturbed by blocked submit: idle err=%v", err)
	}
	gotDep := mustTask(t)(s.GetTask(ctx, operator, "demo", dependent.ID))
	if gotDep.State != Blocked || gotDep.Version != dependent.Version {
		t.Fatalf("dependent changed while upstream execution running: %+v", gotDep)
	}

	// Let the local process finish on its own; once termination is confirmed,
	// the very same idempotency key, lease and task version must succeed.
	select {
	case outcome := <-outcomeCh:
		if outcome.err != nil || outcome.execution.State != ExecutionSucceeded || outcome.execution.TerminationUnconfirmed {
			t.Fatalf("natural execution outcome=%+v err=%v", outcome.execution, outcome.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("execution did not finish naturally within timeout")
	}

	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "p0-1-submit", "demo", fixture.task.ID, earlyResult))
	if submitted.State != AwaitingReview || submitted.LeaseID != "" {
		t.Fatalf("submitted after idle=%+v", submitted)
	}
	completed := mustTask(t)(s.Review(ctx, operator, "p0-1-approve", "demo", fixture.task.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "confirmed idle",
	}))
	if completed.State != Completed {
		t.Fatalf("completed=%+v", completed)
	}
	gotDep = mustTask(t)(s.GetTask(ctx, operator, "demo", dependent.ID))
	if gotDep.State != Ready {
		t.Fatalf("dependent not released after confirmed completion: %+v", gotDep)
	}
	executions, err := s.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil || len(executions) != 1 || executions[0].State != ExecutionSucceeded || executions[0].TerminationUnconfirmed {
		t.Fatalf("executions after completion=%+v err=%v", executions, err)
	}
}

func TestReviewAndRequestRevisionFenceUnconfirmedExecutions(t *testing.T) {
	t.Run("legacy awaiting_review with live execution", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		dependent := create(t, s, "p0-1-legacy-dep", fixture.task.ID)

		finished := make(chan struct{})
		var runningExecID string
		go func() {
			defer close(finished)
			_, _ = s.Execute(ctx, mock, "exec-p0-1-legacy", "demo", fixture.task.ID,
				executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "2000"))
		}()
		t.Cleanup(func() {
			select {
			case <-finished:
				return
			default:
			}
			if runningExecID != "" {
				_, _ = s.CancelExecution(context.WithoutCancel(ctx), operator, "cleanup-p0-1-legacy-exec", "demo", fixture.task.ID, runningExecID, CancelExecution{})
			}
			select {
			case <-finished:
			case <-time.After(10 * time.Second):
			}
		})
		runningExecID = waitForRunning(t, s, fixture.task.ID).ID

		// Reproduce a pre-fix row that already reached awaiting_review while its
		// execution stayed running (the exact P0-1 intermediate state).
		legacy := MockResult(fixture.task, "p0-1-legacy-artifact", 0)
		if _, err := s.db.ExecContext(ctx, `UPDATE cc_task SET state=?, lease_id='', lease_expires=0, artifact_hash=?, evidence=?, artifact_version=1, version=version+1 WHERE tenant_id=? AND project_id=? AND id=?`,
			AwaitingReview, legacy.ArtifactHash, legacy.Evidence, operator.TenantID, "demo", fixture.task.ID); err != nil {
			t.Fatal(err)
		}
		awaiting := mustTask(t)(s.GetTask(ctx, operator, "demo", fixture.task.ID))
		if _, err := s.db.ExecContext(ctx, `INSERT INTO cc_artifact_version(tenant_id,project_id,task_id,version,task_version,hash,evidence,usage,submitted_by,source,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, "demo", fixture.task.ID, 1, awaiting.Version+1, legacy.ArtifactHash, legacy.Evidence, 0, mock.ActorID, "mock_fixture", s.now().Unix()); err != nil {
			t.Fatal(err)
		}

		for _, approve := range []bool{true, false} {
			key := map[bool]string{true: "p0-1-legacy-approve", false: "p0-1-legacy-reject"}[approve]
			_, err := s.Review(ctx, operator, key, "demo", fixture.task.ID, Review{
				Version: awaiting.Version, ArtifactVersion: awaiting.ArtifactVersion, ArtifactHash: awaiting.ArtifactHash, Approve: approve, Reason: "must fence",
			})
			requireError(t, err, ErrBusy)
		}
		stillAwaiting := mustTask(t)(s.GetTask(ctx, operator, "demo", fixture.task.ID))
		if stillAwaiting.State != AwaitingReview || stillAwaiting.Version != awaiting.Version {
			t.Fatalf("blocked review mutated task: %+v", stillAwaiting)
		}
		deliverables, err := s.TaskDeliverables(ctx, operator, "demo", fixture.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(deliverables.Reviews) != 0 {
			t.Fatalf("blocked review recorded review rows: %+v", deliverables.Reviews)
		}
		if gotDep := mustTask(t)(s.GetTask(ctx, operator, "demo", dependent.ID)); gotDep.State != Blocked {
			t.Fatalf("dependent released while legacy execution running: %+v", gotDep)
		}

		select {
		case <-finished:
		case <-time.After(15 * time.Second):
			t.Fatal("legacy execution did not finish naturally")
		}
		completed := mustTask(t)(s.Review(ctx, operator, "p0-1-legacy-after-exit", "demo", fixture.task.ID, Review{
			Version: awaiting.Version, ArtifactVersion: awaiting.ArtifactVersion, ArtifactHash: awaiting.ArtifactHash, Approve: true, Reason: "confirmed exited",
		}))
		if completed.State != Completed || mustTask(t)(s.GetTask(ctx, operator, "demo", dependent.ID)).State != Ready {
			t.Fatalf("review after confirmed exit failed to release dependent")
		}
	})

	t.Run("unconfirmed non-running executions fence submit review and revision", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		task := fixture.task
		confirm := func(id string) {
			t.Helper()
			if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET termination_confirmed=1 WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
		}

		insertUnconfirmedExecutionForRecovery(t, s, fixture.adapter.ID, task.ID, "p0-1-unconf-submit", ExecutionCancelled, -1)
		_, err := s.SubmitResult(ctx, mock, "p0-1-unconf-submit-call", "demo", task.ID, MockResult(task, "unconfirmed", 1))
		requireError(t, err, ErrBusy)
		if got := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID)); got.State != Running || got.Version != task.Version {
			t.Fatalf("unconfirmed submit mutated task: %+v", got)
		}
		confirm("p0-1-unconf-submit")

		submitted := mustTask(t)(s.SubmitResult(ctx, mock, "p0-1-confirmed-submit", "demo", task.ID, MockResult(task, "confirmed", 1)))
		insertUnconfirmedExecutionForRecovery(t, s, fixture.adapter.ID, task.ID, "p0-1-unconf-review", ExecutionCancelled, -1)
		for _, approve := range []bool{true, false} {
			_, err := s.Review(ctx, operator, map[bool]string{true: "p0-1-unconf-approve", false: "p0-1-unconf-reject"}[approve], "demo", task.ID, Review{
				Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: approve, Reason: "unconfirmed review",
			})
			requireError(t, err, ErrBusy)
		}
		confirm("p0-1-unconf-review")

		rejected := mustTask(t)(s.Review(ctx, operator, "p0-1-confirmed-reject", "demo", task.ID, Review{
			Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: false, Reason: "rejected once confirmed",
		}))
		insertUnconfirmedExecutionForRecovery(t, s, fixture.adapter.ID, task.ID, "p0-1-unconf-revision", ExecutionCancelled, -1)
		_, err = s.RequestRevision(ctx, operator, "p0-1-unconf-revision-call", "demo", task.ID, Revision{Version: rejected.Version, Reason: "must fence"})
		requireError(t, err, ErrBusy)
		confirm("p0-1-unconf-revision")

		reopened := mustTask(t)(s.RequestRevision(ctx, operator, "p0-1-confirmed-revision", "demo", task.ID, Revision{Version: rejected.Version, Reason: "idle now"}))
		if reopened.State != Ready {
			t.Fatalf("reopened after confirmation = %+v, want Ready", reopened)
		}
	})
}

func TestSubmitResultReconcilesExitedLocalExecutionUnderLifetimeLock(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	task := fixture.task

	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-p0-1-orphan", "fp-p0-1-orphan", "demo", task.ID,
		executionRequest(task, fixture.adapter, fixture.program, "echo", "done")))
	execID := started.Execution.ID
	started.release()

	holder, err := os.OpenFile(s.localLifetimeLockPath(execID), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLifetimeLockFile(holder) })
	locked, err := tryLockLifetimeFile(holder)
	if err != nil || !locked {
		t.Fatalf("failed to hold lifetime lock: locked=%v err=%v", locked, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_execution SET state=? WHERE id=?`, ExecutionCancelled, execID); err != nil {
		t.Fatal(err)
	}

	// Lock still held: termination is not proven, submission must stay fenced.
	_, err = s.SubmitResult(ctx, mock, "p0-1-orphan-locked-submit", "demo", task.ID, MockResult(task, "p0-1-orphan", 1))
	requireError(t, err, ErrBusy)

	// Runner released its OS lock without persisting termination_confirmed:
	// SubmitResult reconciles the provably dead local execution and proceeds.
	closeLifetimeLockFile(holder)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "p0-1-orphan-locked-submit", "demo", task.ID, MockResult(task, "p0-1-orphan", 1)))
	if submitted.State != AwaitingReview {
		t.Fatalf("submitted=%+v, want awaiting_review after self-heal", submitted)
	}
	if err := taskExecutionIdleForRecovery(t, s, task.ID); err != nil {
		t.Fatalf("expected idle after self-heal submit, got %v", err)
	}
}

type cancelTestRun struct {
	exec Execution
	err  error
}

func startCancelTestProcess(s *Store, task Task, adapter Adapter, program string, key string) <-chan cancelTestRun {
	ch := make(chan cancelTestRun, 1)
	go func() {
		defer close(ch)
		ex, err := s.Execute(ctx, mock, key, "demo", task.ID, executionRequest(task, adapter, program, "sleep", "5000"))
		ch <- cancelTestRun{exec: ex, err: err}
	}()
	return ch
}

func drainCancelTestProcess(t *testing.T, s *Store, taskID, execID, cleanupKey string, ch <-chan cancelTestRun) {
	t.Helper()
	select {
	case <-ch:
		return
	default:
	}
	if execID != "" {
		_, _ = s.CancelExecution(context.WithoutCancel(ctx), operator, cleanupKey, "demo", taskID, execID, CancelExecution{})
	}
	select {
	case <-ch:
	case <-time.After(12 * time.Second):
	}
}

func TestCancelExecutionIdempotencyConflictAcrossTargets(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	taskA := fixture.task
	taskB := start(t, s, create(t, s, "cancel-idem-b"))
	adapterB, programB := registerNamedLocalAdapter(t, s, "cancel-idem-local-b")

	doneA := startCancelTestProcess(s, taskA, fixture.adapter, fixture.program, "exec-cancel-idem-a")
	doneB := startCancelTestProcess(s, taskB, adapterB, programB, "exec-cancel-idem-b")
	execA := waitForRunning(t, s, taskA.ID)
	execB := waitForRunning(t, s, taskB.ID)
	if execA.ID == execB.ID {
		t.Fatal("expected distinct execution IDs")
	}
	t.Cleanup(func() { drainCancelTestProcess(t, s, taskA.ID, execA.ID, "cleanup-cancel-idem-a", doneA) })
	t.Cleanup(func() { drainCancelTestProcess(t, s, taskB.ID, execB.ID, "cleanup-cancel-idem-b", doneB) })

	countCancelEvents := func(taskID string) int {
		t.Helper()
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_event WHERE tenant_id=? AND project_id='demo' AND task_id=? AND type='task.execution_cancel_requested'`, operator.TenantID, taskID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Exact reported reproduction: key "same-cancel-key" cancels Execution A, then
	// reusing it for Execution B must conflict and leave B completely untouched.
	first, err := s.CancelExecution(ctx, operator, "same-cancel-key", "demo", taskA.ID, execA.ID, CancelExecution{})
	first = must(t, first, err)
	if first.State != ExecutionCancelled {
		t.Fatalf("first cancel=%+v", first)
	}
	select {
	case outcome := <-doneA:
		if outcome.err != nil || outcome.exec.State != ExecutionCancelled {
			t.Fatalf("process A outcome=%+v err=%v", outcome.exec, outcome.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("process A did not exit after cancel")
	}

	_, err = s.CancelExecution(ctx, operator, "same-cancel-key", "demo", taskB.ID, execB.ID, CancelExecution{})
	requireError(t, err, ErrConflict)

	// Also conflict on same execution ID but different task path under one key.
	_, err = s.CancelExecution(ctx, operator, "same-cancel-key", "demo", taskB.ID, execA.ID, CancelExecution{})
	requireError(t, err, ErrConflict)

	execsB := okVal[[]Execution](t)(s.Executions(ctx, operator, "demo", taskB.ID))
	if len(execsB) != 1 || execsB[0].State != ExecutionRunning {
		t.Fatalf("Execution B was cancelled by conflicting key reuse: %+v", execsB)
	}
	select {
	case outcome := <-doneB:
		t.Fatalf("Execution B live process exited after conflicting cancel: %+v", outcome)
	case <-time.After(100 * time.Millisecond):
	}
	if n := countCancelEvents(taskB.ID); n != 0 {
		t.Fatalf("conflicting cancel wrote %d cancel events on task B", n)
	}
	var commandRows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, operator.TenantID, operator.ActorID, operator.Kind, "same-cancel-key").Scan(&commandRows); err != nil {
		t.Fatal(err)
	}
	if commandRows != 1 {
		t.Fatalf("expected exactly 1 cc_command receipt for same-cancel-key, got %d", commandRows)
	}

	// Keys are scoped per actor (tenant + actor_id + kind), matching cc_command PK:
	// a different authorized human using the same key string is independent.
	editor := secondHuman(t, s, "cancel-idem-editor", RoleOperator)
	otherCancel, err := s.CancelExecution(ctx, editor, "same-cancel-key", "demo", taskB.ID, execB.ID, CancelExecution{})
	otherCancel = must(t, otherCancel, err)
	if otherCancel.State != ExecutionCancelled || otherCancel.ID != execB.ID {
		t.Fatalf("independent actor cancel=%+v", otherCancel)
	}
	select {
	case outcome := <-doneB:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("process B did not exit after its own cancel")
	}
}

func TestCancelExecutionReceiptReplayAndAuthorization(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	task := fixture.task

	done := startCancelTestProcess(s, task, fixture.adapter, fixture.program, "exec-cancel-replay")
	exec := waitForRunning(t, s, task.ID)
	t.Cleanup(func() { drainCancelTestProcess(t, s, task.ID, exec.ID, "cleanup-cancel-replay", done) })

	in := CancelExecution{LeaseID: task.LeaseID}
	first, err := s.CancelExecution(ctx, mock, "mock-cancel-idem-key", "demo", task.ID, exec.ID, in)
	first = must(t, first, err)
	if first.State != ExecutionCancelled {
		t.Fatalf("first=%+v", first)
	}
	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("execution did not exit after mock cancel")
	}

	// Read durable receipt from cc_command: must hold the finalized Execution
	// (post-wait, post-reconfirmation), matching the first call's return value.
	var storedHash, storedResponse string
	var rowCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(fingerprint),''), COALESCE(MAX(response),'') FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, mock.TenantID, mock.ActorID, mock.Kind, "mock-cancel-idem-key").Scan(&rowCount, &storedHash, &storedResponse); err != nil {
		t.Fatal(err)
	}
	if rowCount != 1 || storedHash == "" {
		t.Fatalf("expected 1 persisted command receipt, count=%d hash=%q", rowCount, storedHash)
	}
	var fromReceipt Execution
	if err := json.Unmarshal([]byte(storedResponse), &fromReceipt); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromReceipt, first) {
		t.Fatalf("persisted receipt does not match finalized first response:\nreceipt=%+v\nfirst  =%+v", fromReceipt, first)
	}
	if first.TerminationUnconfirmed {
		t.Fatalf("expected local non-container termination confirmed after exit, got %+v", first)
	}

	// Replaying with the same key & payload returns the exact stored receipt even
	// after the task lease has expired, with zero new events or side effects.
	if _, err := s.db.ExecContext(ctx, `UPDATE cc_task SET lease_expires=1 WHERE tenant_id=? AND project_id='demo' AND id=?`, mock.TenantID, task.ID); err != nil {
		t.Fatal(err)
	}
	var eventsBefore int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_event WHERE task_id=?`, task.ID).Scan(&eventsBefore); err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now()
	replay, err := s.CancelExecution(ctx, mock, "mock-cancel-idem-key", "demo", task.ID, exec.ID, in)
	replay = must(t, replay, err)
	if !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay differs from stored receipt:\nreplay=%+v\nfirst =%+v", replay, first)
	}
	if elapsed := time.Since(startedAt); elapsed > 2*time.Second {
		t.Fatalf("receipt replay took %s (should not wait on runner)", elapsed)
	}
	var eventsAfter, commandsAfter int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM cc_event WHERE task_id=?), (SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND actor_id=? AND idempotency_key=?)`, task.ID, mock.TenantID, mock.ActorID, "mock-cancel-idem-key").Scan(&eventsAfter, &commandsAfter); err != nil {
		t.Fatal(err)
	}
	if eventsAfter != eventsBefore || commandsAfter != 1 {
		t.Fatalf("replay produced side effects: events %d->%d, commands=%d", eventsBefore, eventsAfter, commandsAfter)
	}

	// Current authorization is checked before serving a stored receipt:
	// revoking human write permission makes replay fail with ErrDenied.
	editor := secondHuman(t, s, "cancel-replay-human", RoleOperator)
	editorTask := start(t, s, create(t, s, "cancel-replay-human-task"))
	started := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-cancel-replay-human", "fp-cancel-replay-human", "demo", editorTask.ID, executionRequest(editorTask, fixture.adapter, fixture.program, "echo", "x")))
	started.release()
	humanFirst := okVal[Execution](t)(s.CancelExecution(ctx, editor, "human-cancel-idem-key", "demo", editorTask.ID, started.Execution.ID, CancelExecution{}))
	if humanFirst.State != ExecutionCancelled {
		t.Fatalf("humanFirst=%+v", humanFirst)
	}
	_ = okVal[WorkspaceMember](t)(s.SetWorkspaceRole(ctx, operator, "role-downgrade-cancel-replay-human", DefaultWorkspace, editor.ActorID, RoleViewer))
	_, err = s.CancelExecution(ctx, editor, "human-cancel-idem-key", "demo", editorTask.ID, started.Execution.ID, CancelExecution{})
	requireError(t, err, ErrDenied)
	// Another operator has an independent key namespace (actor_id is in the PK).
	otherOperator, err := s.CancelExecution(ctx, operator, "human-cancel-idem-key", "demo", editorTask.ID, started.Execution.ID, CancelExecution{})
	otherOperator = must(t, otherOperator, err)
	if otherOperator.ID != started.Execution.ID || otherOperator.State != ExecutionCancelled {
		t.Fatalf("otherOperator=%+v", otherOperator)
	}
}

func TestCancelExecutionReplaySkipsSSHProbe(t *testing.T) {
	server := newSSHTestServer(t)
	secrets := &mutableSecrets{items: map[string]Secret{"ssh-main": {Password: []byte("secret")}}}
	s := setupWithSecrets(t, secrets)
	adapter := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "reg-ssh-idem-replay", DefaultWorkspace, sshAdapterFor(server.port(), server.fingerprint)))

	task1 := start(t, s, create(t, s, "ssh-idem-replay-1"))
	task2 := start(t, s, create(t, s, "ssh-idem-replay-2"))
	exec1 := "ssh-idem-replay-exec-1"
	exec2 := "ssh-idem-replay-exec-2"
	insertUnconfirmedExecutionForRecovery(t, s, adapter.ID, task1.ID, exec1, ExecutionFailed, -1)
	insertUnconfirmedExecutionForRecovery(t, s, adapter.ID, task2.ID, exec2, ExecutionFailed, -1)

	alive := true
	probes := 0
	server.setExecHandler(func(command string) (uint32, string) {
		_, _, challenge, isConfirm := parseSSHConfirmProbeArgs(t, command)
		if !isConfirm {
			return 0, "ssh-ok\n"
		}
		probes++
		if alive {
			return 4, ""
		}
		return 0, "CC_SSH_TERMINATED " + challenge + "\n"
	})

	// First cancel: remote still alive -> 3 probes, termination unconfirmed.
	first, err := s.CancelExecution(ctx, operator, "ssh-idem-key-1", "demo", task1.ID, exec1, CancelExecution{})
	first = must(t, first, err)
	if !first.TerminationUnconfirmed || probes != 3 {
		t.Fatalf("first unconfirmed cancel=%+v probes=%d (want unconfirmed, probes=3)", first, probes)
	}
	commandsAfterFirst := len(server.recordedCommands())

	// Remote becomes confirmable, but same-key replay must NOT re-probe SSH.
	alive = false
	replay, err := s.CancelExecution(ctx, operator, "ssh-idem-key-1", "demo", task1.ID, exec1, CancelExecution{})
	replay = must(t, replay, err)
	if !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay should return exact stored receipt: replay=%+v first=%+v", replay, first)
	}
	if probes != 3 || len(server.recordedCommands()) != commandsAfterFirst {
		t.Fatalf("replay triggered SSH probes/commands: probes=%d (want 3), commands=%d (want %d)", probes, len(server.recordedCommands()), commandsAfterFirst)
	}

	// A fresh key explicitly requests reconfirmation and proves termination.
	confirmed, err := s.CancelExecution(ctx, operator, "ssh-idem-key-2", "demo", task1.ID, exec1, CancelExecution{})
	confirmed = must(t, confirmed, err)
	if confirmed.TerminationUnconfirmed || probes != 4 {
		t.Fatalf("fresh-key reconfirmation=%+v probes=%d (want confirmed, probes=4)", confirmed, probes)
	}
	if err := taskExecutionIdleForRecovery(t, s, task1.ID); err != nil {
		t.Fatalf("expected idle after fresh-key SSH confirmation: %v", err)
	}

	// Replaying the OLD key still returns its original immutable receipt.
	oldReplay, err := s.CancelExecution(ctx, operator, "ssh-idem-key-1", "demo", task1.ID, exec1, CancelExecution{})
	oldReplay = must(t, oldReplay, err)
	if !reflect.DeepEqual(oldReplay, first) || probes != 4 {
		t.Fatalf("old-key replay after fresh-key confirmation mutated receipt/probed: %+v probes=%d", oldReplay, probes)
	}

	// Reusing key-2 for a different execution conflicts and does not probe it.
	_, err = s.CancelExecution(ctx, operator, "ssh-idem-key-2", "demo", task2.ID, exec2, CancelExecution{})
	requireError(t, err, ErrConflict)
	if probes != 4 {
		t.Fatalf("conflicting key reuse probed remote: probes=%d (want 4)", probes)
	}
	if execs2 := okVal[[]Execution](t)(s.Executions(ctx, operator, "demo", task2.ID)); execs2[0].State != ExecutionFailed {
		t.Fatalf("conflicting reuse changed execution B: %+v", execs2[0])
	}
}

func TestCancelExecutionHTTPAndCLIIdempotency(t *testing.T) {
	t.Run("http 409 conflict on shared key for different execution", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		taskB := start(t, s, create(t, s, "http-cancel-idem-b"))
		taskA := fixture.task
		execA := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-http-cancel-a", "fp-http-cancel-a", "demo", taskA.ID, executionRequest(taskA, fixture.adapter, fixture.program, "echo", "a")))
		execA.release()
		execB := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-http-cancel-b", "fp-http-cancel-b", "demo", taskB.ID, executionRequest(taskB, fixture.adapter, fixture.program, "echo", "b")))
		execB.release()

		handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
		post := func(taskID, execID, key string) *httptest.ResponseRecorder {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+taskID+"/executions/"+execID+"/cancel", strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", key)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec
		}
		rec1 := post(taskA.ID, execA.Execution.ID, "http-same-cancel-key")
		if rec1.Code != http.StatusOK {
			t.Fatalf("first HTTP cancel = %d %s", rec1.Code, rec1.Body.String())
		}
		rec2 := post(taskB.ID, execB.Execution.ID, "http-same-cancel-key")
		if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), `"conflict"`) {
			t.Fatalf("second HTTP cancel with shared key = %d %s, want 409 conflict", rec2.Code, rec2.Body.String())
		}
		var stateB ExecutionState
		if err := s.db.QueryRowContext(ctx, `SELECT state FROM cc_execution WHERE id=?`, execB.Execution.ID).Scan(&stateB); err != nil {
			t.Fatal(err)
		}
		if stateB != ExecutionRunning {
			t.Fatalf("HTTP conflicting cancel changed Execution B state to %q", stateB)
		}
		recReplay := post(taskA.ID, execA.Execution.ID, "http-same-cancel-key")
		if recReplay.Code != http.StatusOK {
			t.Fatalf("HTTP replay = %d %s", recReplay.Code, recReplay.Body.String())
		}
		var replayed Execution
		if err := json.Unmarshal(recReplay.Body.Bytes(), &replayed); err != nil || replayed.ID != execA.Execution.ID || replayed.State != ExecutionCancelled {
			t.Fatalf("HTTP replay body=%s parsed=%+v err=%v", recReplay.Body.String(), replayed, err)
		}
	})

	t.Run("ccctl execution-cancel exit 1 on conflict and exit 0 on replay", func(t *testing.T) {
		fixture := newLocalFixture(t)
		s := fixture.store
		var dbPath string
		if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
			t.Fatal(err)
		}
		taskA := start(t, s, create(t, s, "cli-cancel-idem-a"))
		taskB := start(t, s, create(t, s, "cli-cancel-idem-b"))
		execA := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-cli-cancel-a", "fp-cli-cancel-a", "demo", taskA.ID, executionRequest(taskA, fixture.adapter, fixture.program, "echo", "a")))
		execA.release()
		execB := okVal[executionStart](t)(s.beginExecution(ctx, mock, "exec-cli-cancel-b", "fp-cli-cancel-b", "demo", taskB.ID, executionRequest(taskB, fixture.adapter, fixture.program, "echo", "b")))
		execB.release()
		t.Cleanup(func() {
			_, _ = s.CancelExecution(context.WithoutCancel(ctx), operator, "cleanup-cli-cancel-idem-b", "demo", taskB.ID, execB.Execution.ID, CancelExecution{})
		})

		run := func(taskID, execID, key string) (int, string, string) {
			t.Helper()
			var stdout, stderr bytes.Buffer
			code := RunCLI(ctx, []string{
				"execution-cancel", "--db", dbPath, "--tenant", operator.TenantID, "--actor", operator.ActorID,
				"--project", "demo", "--task", taskID, "--execution", execID, "--key", key,
			}, func(string) string { return "" }, &stdout, &stderr, nil)
			return code, stdout.String(), stderr.String()
		}

		code, out, errOut := run(taskA.ID, execA.Execution.ID, "cli-same-cancel-key")
		if code != 0 || !strings.Contains(out, `"state": "cancelled"`) {
			t.Fatalf("first CLI cancel code=%d stdout=%s stderr=%s", code, out, errOut)
		}
		code, out, errOut = run(taskB.ID, execB.Execution.ID, "cli-same-cancel-key")
		if code != 1 || !strings.Contains(errOut, "version or state conflict") {
			t.Fatalf("conflicting CLI cancel code=%d stdout=%s stderr=%s, want exit 1 conflict", code, out, errOut)
		}
		var stateB ExecutionState
		if err := s.db.QueryRowContext(ctx, `SELECT state FROM cc_execution WHERE id=?`, execB.Execution.ID).Scan(&stateB); err != nil {
			t.Fatal(err)
		}
		if stateB != ExecutionRunning {
			t.Fatalf("conflicting CLI cancel changed Execution B state to %q", stateB)
		}

		// Safe retry: identical command line replays stored receipt with exit 0.
		code, out, errOut = run(taskA.ID, execA.Execution.ID, "cli-same-cancel-key")
		if code != 0 || !strings.Contains(out, `"state": "cancelled"`) {
			t.Fatalf("CLI replay code=%d stdout=%s stderr=%s", code, out, errOut)
		}
		var commandRows int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_command WHERE tenant_id=? AND actor_id=? AND idempotency_key=?`, operator.TenantID, operator.ActorID, "cli-same-cancel-key").Scan(&commandRows); err != nil {
			t.Fatal(err)
		}
		if commandRows != 1 {
			t.Fatalf("expected 1 command receipt after CLI replay, got %d", commandRows)
		}
	})
}

// legacyV36MigrateExecutionTermination3a605210 is copied verbatim from
// 3a605210:internal/commandcenter/execution_termination.go (migrateExecutionTermination).
// Unlike the current worktree version, that historical v36 function did not filter
// out local adapters with isolation.mode == 'container', so upgrading through it
// stamped container failures as termination_confirmed=1.
func legacyV36MigrateExecutionTermination3a605210(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_execution")
	if err != nil || !present {
		return err
	}
	exists, err := tableHasColumn(tx, "cc_execution", "termination_confirmed")
	if err != nil {
		return err
	}
	if !exists {
		if _, err := tx.Exec(`ALTER TABLE cc_execution ADD COLUMN termination_confirmed INTEGER NOT NULL DEFAULT 0 CHECK(termination_confirmed IN (0,1))`); err != nil {
			return err
		}
		// A legacy local receipt was updated only after the runner returned.
		// The cancelled row by itself could have preceded process exit. For
		// SSH and remote failures the old receipt did not distinguish a lost
		// transport from a definitive termination.
		if _, err := tx.Exec(`
WITH cancelled_receipts AS (
  SELECT tenant_id, actor_kind || ':' || actor_id AS requested_by,
    json_extract(response, '$.project_id') AS project_id,
    json_extract(response, '$.task_id') AS task_id,
    json_extract(response, '$.id') AS id
  FROM cc_command
  WHERE json_valid(response) AND json_extract(response, '$.state') = 'cancelled'
)
UPDATE cc_execution AS e SET termination_confirmed=1
WHERE e.state='succeeded' OR (e.state<>'running' AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id
    AND a.id=e.adapter_id AND a.kind='local'
) AND (e.state<>'cancelled' OR EXISTS (
  SELECT 1 FROM cancelled_receipts r
  WHERE r.tenant_id=e.tenant_id AND r.requested_by=e.requested_by
    AND r.project_id=e.project_id AND r.task_id=e.task_id AND r.id=e.id
)))`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS cc_execution_unconfirmed ON cc_execution(tenant_id,project_id,task_id) WHERE termination_confirmed=0;
CREATE INDEX IF NOT EXISTS cc_execution_by_id ON cc_execution(id)`)
	return err
}

// applyLegacyV36Migration3a605210 upgrades a v35 database file to v36 exactly as
// Open did at commit 3a605210 (foreign_keys OFF, migrateExecutionTermination,
// PRAGMA user_version = 36, foreign_key_check, commit).
func applyLegacyV36Migration3a605210(t *testing.T, dbPath string) {
	t.Helper()
	raw := okVal[*sql.DB](t)(sql.Open("sqlite", dbPath))
	defer raw.Close()
	if _, err := raw.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	tx := okVal[*sql.Tx](t)(raw.Begin())
	defer tx.Rollback()
	if err := legacyV36MigrateExecutionTermination3a605210(tx); err != nil {
		t.Fatalf("historical v36 migration failed: %v", err)
	}
	if _, err := tx.Exec(`PRAGMA user_version = 36`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// applyLegacyReleasedV37OnV36 applies the released v37 migration from commit
// 61676e17 (and HEAD 968a2be8) verbatim on a v36 database and stamps user_version=37.
func applyLegacyReleasedV37OnV36(t *testing.T, dbPath string) {
	t.Helper()
	raw := okVal[*sql.DB](t)(sql.Open("sqlite", dbPath))
	defer raw.Close()
	if _, err := raw.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	tx := okVal[*sql.Tx](t)(raw.Begin())
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE cc_execution AS e SET termination_confirmed=1
WHERE e.termination_confirmed=0 AND e.state=? AND COALESCE(e.exit_code,0)>0 AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id
    AND a.id=e.adapter_id AND a.kind='ssh'
)`, ExecutionFailed); err != nil {
		t.Fatalf("legacy v37 migration failed: %v", err)
	}
	if _, err := tx.Exec(`PRAGMA user_version = 37`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

type p04MigrationRow struct {
	execID    string
	taskID    string
	legacyV36 int
	want      int
}

func buildP04LegacyV35Fixture(t *testing.T) (string, []p04MigrationRow) {
	t.Helper()
	s := setup(t)
	var dbPath string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	// SetContainerRuntime only checks for a regular docker/podman file at this
	// stage; this fixture never executes or contacts any container runtime.
	podmanBin := filepath.Join(t.TempDir(), "podman"+executableSuffix())
	if err := os.WriteFile(podmanBin, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.SetContainerRuntime(ContainerRuntimeConfig{Binary: podmanBin}); err != nil {
		t.Fatal(err)
	}
	localAdp, _ := registerNamedLocalAdapter(t, s, "p04-local")
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)
	ctrAdp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "p04-ctr-reg", DefaultWorkspace, NewAdapter{
		ID: "p04-ctr", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root: root, Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode: IsolationContainer, ContainerImage: "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS: true, DropAllCapabilities: true, RunAsUID: 10001, RunAsGID: 10001,
			},
		},
	}))
	sshAdp := okVal[Adapter](t)(s.RegisterAdapter(ctx, operator, "p04-ssh-reg", DefaultWorkspace, NewAdapter{
		ID: "p04-ssh", Kind: AdapterSSH, Version: "1", CredentialRef: "ssh-key-1",
		Capabilities: AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace", Network: true},
		SSH: &SSHAdapterConfig{
			Host: "10.0.0.9", Port: 22, User: "runner",
			HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			RemoteDir:     "/srv/agent", Programs: []string{"/srv/agent/helper"},
		},
	}))

	specs := []struct {
		name               string
		adpID              string
		state              ExecutionState
		code               int
		withCancelReceipt  bool
		legacyV36, wantVal int
	}{
		{name: "local-failed", adpID: localAdp.ID, state: ExecutionFailed, code: 1, legacyV36: 1, wantVal: 1},
		{name: "local-timeout", adpID: localAdp.ID, state: ExecutionTimedOut, code: -1, legacyV36: 1, wantVal: 1},
		{name: "local-cancel-no-receipt", adpID: localAdp.ID, state: ExecutionCancelled, code: -1, legacyV36: 0, wantVal: 0},
		{name: "ctr-failed-125", adpID: ctrAdp.ID, state: ExecutionFailed, code: 125, legacyV36: 1, wantVal: 0},
		{name: "ctr-failed-1", adpID: ctrAdp.ID, state: ExecutionFailed, code: 1, legacyV36: 1, wantVal: 0},
		{name: "ctr-failed-minus1", adpID: ctrAdp.ID, state: ExecutionFailed, code: -1, legacyV36: 1, wantVal: 0},
		{name: "ctr-timeout", adpID: ctrAdp.ID, state: ExecutionTimedOut, code: -1, legacyV36: 1, wantVal: 0},
		{name: "ctr-cancel-receipt", adpID: ctrAdp.ID, state: ExecutionCancelled, code: -1, withCancelReceipt: true, legacyV36: 1, wantVal: 0},
		{name: "ctr-cancel-no-receipt", adpID: ctrAdp.ID, state: ExecutionCancelled, code: -1, legacyV36: 0, wantVal: 0},
		{name: "ctr-succeeded", adpID: ctrAdp.ID, state: ExecutionSucceeded, code: 0, legacyV36: 1, wantVal: 1},
		{name: "ctr-running", adpID: ctrAdp.ID, state: ExecutionRunning, code: 0, legacyV36: 0, wantVal: 0},
		{name: "ssh-failed-exit7", adpID: sshAdp.ID, state: ExecutionFailed, code: 7, legacyV36: 0, wantVal: 1},
		{name: "ssh-transport-loss", adpID: sshAdp.ID, state: ExecutionFailed, code: -1, legacyV36: 0, wantVal: 0},
	}

	for _, stmt := range []string{
		"DROP INDEX cc_execution_unconfirmed",
		"ALTER TABLE cc_execution DROP COLUMN termination_confirmed",
		"PRAGMA user_version = 35",
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	out := make([]p04MigrationRow, 0, len(specs))
	for _, sp := range specs {
		task := create(t, s, "p04-"+sp.name)
		execID := "p04-exec-" + sp.name
		finishedAt := int64(100)
		if sp.state == ExecutionRunning {
			finishedAt = 0
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,requested_by,created_at,started_at,finished_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			operator.TenantID, DefaultWorkspace, "demo", task.ID, sp.adpID, execID, sp.state, sp.code, "", 0, 0, string(mock.Kind)+":"+mock.ActorID, 1, 1, finishedAt); err != nil {
			t.Fatal(err)
		}
		if sp.withCancelReceipt {
			receiptBytes, err := json.Marshal(map[string]string{
				"state": "cancelled", "project_id": "demo", "task_id": task.ID, "id": execID,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx,
				`INSERT INTO cc_command(tenant_id,actor_id,actor_kind,idempotency_key,fingerprint,response) VALUES(?,?,?,?,?,?)`,
				operator.TenantID, mock.ActorID, string(mock.Kind), "legacy-cancel-"+execID, "fp-"+execID, string(receiptBytes)); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, p04MigrationRow{
			execID: execID, taskID: task.ID,
			legacyV36: sp.legacyV36, want: sp.wantVal,
		})
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath, out
}

func assertP04FlagsAndFences(t *testing.T, s *Store, rows []p04MigrationRow) {
	t.Helper()
	for _, r := range rows {
		var confirmed int
		if err := s.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id=?`, r.execID).Scan(&confirmed); err != nil {
			t.Fatalf("row %s: %v", r.execID, err)
		}
		if confirmed != r.want {
			t.Errorf("row %s: termination_confirmed=%d, want %d", r.execID, confirmed, r.want)
		}
		idleErr := taskExecutionIdleForRecovery(t, s, r.taskID)
		if r.want == 1 && idleErr != nil {
			t.Errorf("row %s: expected task execution idle, got %v", r.execID, idleErr)
		}
		if r.want == 0 && idleErr != ErrBusy {
			t.Errorf("row %s: expected ErrBusy fence, got %v", r.execID, idleErr)
		}
	}
}

func TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade(t *testing.T) {
	basePath, rows := buildP04LegacyV35Fixture(t)
	dir := t.TempDir()
	directPath := filepath.Join(dir, "direct-v38.db")
	viaV36Path := filepath.Join(dir, "via-v36-to-v38.db")
	for _, dst := range []string{directPath, viaV36Path} {
		data, err := os.ReadFile(basePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Path A: direct v35 -> current (v38).
	directStore := okVal[*Store](t)(Open(directPath))
	directFlags := map[string]int{}
	for _, r := range rows {
		var c int
		if err := directStore.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id=?`, r.execID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		directFlags[r.execID] = c
	}
	assertP04FlagsAndFences(t, directStore, rows)
	if err := directStore.Close(); err != nil {
		t.Fatal(err)
	}

	// Path B: v35 -> real v36 migration from commit 3a605210 -> current (v38).
	applyLegacyV36Migration3a605210(t, viaV36Path)
	raw := okVal[*sql.DB](t)(sql.Open("sqlite", viaV36Path))
	var v36Version int
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&v36Version); err != nil {
		t.Fatal(err)
	}
	if v36Version != 36 {
		t.Fatalf("after historical v36 step user_version=%d, want 36", v36Version)
	}
	// Verify historical v36 genuinely reproduced the mis-stamped container flags
	// (otherwise the reproduction fixture itself is invalid).
	for _, r := range rows {
		var c int
		if err := raw.QueryRow(`SELECT termination_confirmed FROM cc_execution WHERE id=?`, r.execID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c != r.legacyV36 {
			t.Fatalf("fixture check after historical v36: row %s termination_confirmed=%d, want %d", r.execID, c, r.legacyV36)
		}
	}
	_ = raw.Close()

	reopened := okVal[*Store](t)(Open(viaV36Path))
	t.Cleanup(func() { _ = reopened.Close() })
	assertP04FlagsAndFences(t, reopened, rows)
	for _, r := range rows {
		var c int
		if err := reopened.db.QueryRowContext(ctx, `SELECT termination_confirmed FROM cc_execution WHERE id=?`, r.execID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c != directFlags[r.execID] {
			t.Errorf("path divergence for %s: via-v36=%d, direct=%d", r.execID, c, directFlags[r.execID])
		}
	}
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != currentSchemaVersion || currentSchemaVersion != 38 {
		t.Fatalf("user_version=%d currentSchemaVersion=%d, want 38", version, currentSchemaVersion)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening an already-v38 database must be a stable no-op.
	again := okVal[*Store](t)(Open(viaV36Path))
	t.Cleanup(func() { _ = again.Close() })
	assertP04FlagsAndFences(t, again, rows)
}

func TestMigrationV38RepairsDatabaseAlreadyStampedV37(t *testing.T) {
	dbPath, rows := buildP04LegacyV35Fixture(t)
	// Simulate a real deployment that ran v35 -> historical v36 (3a605210) ->
	// released buggy v37 (61676e17 .. 968a2be8), leaving user_version=37 on disk.
	applyLegacyV36Migration3a605210(t, dbPath)
	applyLegacyReleasedV37OnV36(t, dbPath)

	raw := okVal[*sql.DB](t)(sql.Open("sqlite", dbPath))
	var beforeVersion, beforeFlag int
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&beforeVersion); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT termination_confirmed FROM cc_execution WHERE id=?`, "p04-exec-ctr-failed-125").Scan(&beforeFlag); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	if beforeVersion != 37 || beforeFlag != 1 {
		t.Fatalf("precondition failed: user_version=%d ctr-failed-125 flag=%d, want 37 and 1", beforeVersion, beforeFlag)
	}

	reopened := okVal[*Store](t)(Open(dbPath))
	defer reopened.Close()
	assertP04FlagsAndFences(t, reopened, rows)
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if currentSchemaVersion != 38 || version != currentSchemaVersion {
		t.Fatalf("user_version=%d currentSchemaVersion=%d, want 38", version, currentSchemaVersion)
	}
}

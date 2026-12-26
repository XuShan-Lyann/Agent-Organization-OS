package commandcenter

import (
	"os"
	"path/filepath"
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

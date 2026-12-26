// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Non-container local executions cannot be confirmed terminated through an
// external control plane (container runtime / SSH). They therefore hold an OS
// advisory lock on a per-execution lifetime file from admission (before the
// execution row commits) until after the child (and, on Unix, every descendant
// that inherited the lock descriptor) has exited:
//   - Unix: flock(LOCK_EX) on the parent descriptor is inherited by the child
//     through ExtraFiles (fd 3+), so an orphaned child keeps the lock held even
//     if the server process crashes. The parent never calls LOCK_UN; it only
//     closes its descriptor after Wait, leaving surviving descendants holding.
//   - Windows: LockFileEx is held by the parent from admission until after
//     Wait + Job Object ActiveProcesses drain. Non-container child processes
//     belong to a KILL_ON_JOB_CLOSE Job Object, so child exit is implied when
//     the lock is released or when a crashed parent is reaped and its job
//     handle is closed.
//
// Containerized local executions also hold a separate host-runner lifetime lock
// (*.container.lock) from admission until the host docker/podman wrapper exits,
// without passing ExtraFiles into the container. This prevents a concurrent
// CancelExecution from mistaking a pre-start "No such container" response for a
// terminated container.
//
// A lock file is pre-created and exclusively locked before the execution row
// commits and is never re-created on open (O_CREATE is only used at admission).
// Missing lock files on legacy or synthetic rows are treated as unknown and
// never auto-confirmed.
type heldLifetimeLock struct {
	mu   sync.Mutex
	file *os.File
	path string
}

func (h *heldLifetimeLock) take() *os.File {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.file
	h.file = nil
	return f
}

func (h *heldLifetimeLock) close() {
	closeLifetimeLockFile(h.take())
}

type localLifetimeGuard struct {
	path        string
	held        *heldLifetimeLock
	beforeStart func() bool
}

func localExecutionUsesContainer(cfg *LocalAdapterConfig) bool {
	return cfg != nil && cfg.Isolation != nil && cfg.Isolation.Mode == IsolationContainer
}

func (s *Store) localLifetimeLockPath(executionID string) string {
	return filepath.Join(s.lifetimeDir, executionID+".lock")
}

func (s *Store) localContainerLifetimeLockPath(executionID string) string {
	return filepath.Join(s.lifetimeDir, executionID+".container.lock")
}

func (s *Store) localExecutionLockPath(executionID string, cfg *LocalAdapterConfig) string {
	if localExecutionUsesContainer(cfg) {
		return s.localContainerLifetimeLockPath(executionID)
	}
	return s.localLifetimeLockPath(executionID)
}

// prepareLocalLifetimeLock creates and exclusively locks a fresh lock file
// before admission commits. O_EXCL guarantees this execution never shares a
// lock inode with another run, and locking immediately closes the admission-to-
// runner startup window.
func (s *Store) prepareLocalLifetimeLock(executionID string, containerized bool) (*heldLifetimeLock, error) {
	if err := os.MkdirAll(s.lifetimeDir, 0o700); err != nil {
		return nil, err
	}
	path := s.localLifetimeLockPath(executionID)
	if containerized {
		path = s.localContainerLifetimeLockPath(executionID)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	locked, lockErr := tryLockLifetimeFile(f)
	if lockErr != nil || !locked {
		closeLifetimeLockFile(f)
		_ = os.Remove(path)
		if lockErr != nil {
			return nil, lockErr
		}
		return nil, ErrBusy
	}
	return &heldLifetimeLock{file: f, path: path}, nil
}

func closeLifetimeLockFile(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}

// tryLifetimeLockExclusive attempts to acquire the exclusive lock on a fresh
// handle without blocking. The caller keeps the handle open until it has
// finished persisting termination_confirmed and then closes it (no explicit
// unlock, so Unix child-inherited descriptors are never unlocked underneath).
func tryLifetimeLockExclusive(path string) (*os.File, bool) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, false
	}
	locked, err := tryLockLifetimeFile(f)
	if err != nil || !locked {
		closeLifetimeLockFile(f)
		return nil, false
	}
	return f, true
}

func waitForLifetimeLockReleased(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		f, ok := tryLifetimeLockExclusive(path)
		if ok {
			closeLifetimeLockFile(f)
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// confirmLocalNonContainerTermination confirms termination_confirmed=1 only
// while holding the execution's exclusive OS lifetime lock, which proves no
// live runner or surviving child tree still holds the execution open. Rows
// still recorded as running are never confirmed through this path.
func (s *Store) confirmLocalNonContainerTermination(ctx context.Context, tenant, executionID string) bool {
	if s.lifetimeDir == "" || tenant == "" || executionID == "" {
		return false
	}
	path := s.localLifetimeLockPath(executionID)
	f, ok := tryLifetimeLockExclusive(path)
	if !ok {
		return false
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	released := false
	defer func() {
		if !released {
			closeLifetimeLockFile(f)
		}
	}()

	var state ExecutionState
	var confirmed int
	err := s.db.QueryRowContext(dbCtx, `SELECT state, termination_confirmed FROM cc_execution
WHERE tenant_id=? AND id=? AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=cc_execution.tenant_id AND a.workspace_id=cc_execution.workspace_id
    AND a.id=cc_execution.adapter_id AND a.kind='local'
    AND json_valid(a.config)
    AND COALESCE(json_extract(a.config, '$.local.isolation.mode'), '') <> 'container'
)`, tenant, executionID).Scan(&state, &confirmed)
	if err != nil || state == ExecutionRunning {
		return false
	}
	if confirmed == 1 {
		return true
	}
	res, err := s.db.ExecContext(dbCtx, `UPDATE cc_execution SET termination_confirmed=1
WHERE tenant_id=? AND id=? AND state<>? AND termination_confirmed=0 AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=cc_execution.tenant_id AND a.workspace_id=cc_execution.workspace_id
    AND a.id=cc_execution.adapter_id AND a.kind='local'
    AND json_valid(a.config)
    AND COALESCE(json_extract(a.config, '$.local.isolation.mode'), '') <> 'container'
)`, tenant, executionID, ExecutionRunning)
	if err != nil {
		return false
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false
	}
	closeLifetimeLockFile(f)
	released = true
	_ = os.Remove(path)
	return true
}

type executionQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func localTerminationCandidates(ctx context.Context, q executionQueryer, tenant, project, task string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM cc_execution
WHERE tenant_id=? AND project_id=? AND task_id=? AND state<>? AND termination_confirmed=0 AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=cc_execution.tenant_id AND a.workspace_id=cc_execution.workspace_id
    AND a.id=cc_execution.adapter_id AND a.kind='local'
    AND json_valid(a.config)
    AND COALESCE(json_extract(a.config, '$.local.isolation.mode'), '') <> 'container'
)`, tenant, project, task, ExecutionRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// localTerminationLocks keeps the OS proof of process exit until the command
// commits. A rejected command leaves both the database and the file intact.
type localTerminationLocks struct {
	files     []*os.File
	committed bool
}

func (locks *localTerminationLocks) close() {
	for _, f := range locks.files {
		closeLifetimeLockFile(f)
		if locks.committed {
			_ = os.Remove(f.Name())
		}
	}
}

func (s *Store) stageLocalTerminations(ctx context.Context, tx *sql.Tx, locks *localTerminationLocks, tenant, project, task string) error {
	if s.lifetimeDir == "" {
		return nil
	}
	ids, err := localTerminationCandidates(ctx, tx, tenant, project, task)
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, ok := tryLifetimeLockExclusive(s.localLifetimeLockPath(id))
		if !ok {
			continue // Missing or held lock. The execution remains unconfirmed.
		}
		locks.files = append(locks.files, f)
		if _, err := tx.ExecContext(ctx, `UPDATE cc_execution SET termination_confirmed=1
WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state<>? AND termination_confirmed=0`,
			tenant, project, task, id, ExecutionRunning); err != nil {
			return err
		}
	}
	return nil
}

// transitionWithLocalRecovery runs only for a fresh, authorized command.
// The normal transition checks permissions, receipts and version first.
func (s *Store) transitionWithLocalRecovery(ctx context.Context, p Principal, key, project, id, operation string, version int64, input any, apply func(*sql.Tx, *Task) error) (Task, error) {
	var locks localTerminationLocks
	defer locks.close()
	result, err := s.transition(ctx, p, key, project, id, operation, version, input, func(tx *sql.Tx, t *Task) error {
		if err := s.stageLocalTerminations(ctx, tx, &locks, p.TenantID, project, id); err != nil {
			return err
		}
		return apply(tx, t)
	})
	locks.committed = err == nil
	return result, err
}

// reconcileLocalNonContainerTerminations runs outside transactions before
// admission retries and recovery. Never re-create missing lifetime files.
func (s *Store) reconcileLocalNonContainerTerminations(ctx context.Context, tenant, project, task string) int {
	if s.lifetimeDir == "" || tenant == "" || project == "" || task == "" {
		return 0
	}
	qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	ids, err := localTerminationCandidates(qCtx, s.db, tenant, project, task)
	cancel()
	if err != nil {
		return 0
	}

	confirmed := 0
	for _, id := range ids {
		if s.confirmLocalNonContainerTermination(ctx, tenant, id) {
			confirmed++
		}
	}
	return confirmed
}

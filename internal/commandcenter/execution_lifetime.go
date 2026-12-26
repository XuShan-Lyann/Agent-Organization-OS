package commandcenter

import (
	"context"
	"os"
	"time"
)

// Non-container local executions cannot be confirmed terminated through an
// external control plane (container runtime / SSH). They therefore hold an OS
// advisory lock on a per-execution lifetime file from before process start
// until after the child (and, on Unix, every descendant that inherited the
// lock descriptor) has exited:
//   - Unix: flock(LOCK_EX) on the parent descriptor is inherited by the child
//     through ExtraFiles (fd 3+), so an orphaned child keeps the lock held even
//     if the server process crashes. The parent never calls LOCK_UN; it only
//     closes its descriptor after Wait, leaving surviving descendants holding.
//   - Windows: LockFileEx is held by the parent from before CreateProcess until
//     after Wait + process-tree release. Non-container child processes belong to
//     a KILL_ON_JOB_CLOSE Job Object, so child exit is implied when the lock is
//     released or when a crashed parent is reaped and its job handle is closed.
//
// A lock file is pre-created before the execution row commits and is never
// re-created on open (O_CREATE is only used at admission). Missing lock files on
// legacy or synthetic rows are treated as unknown and never auto-confirmed.
type localLifetimeGuard struct {
	path        string
	beforeStart func() bool
}

func localExecutionUsesContainer(cfg *LocalAdapterConfig) bool {
	return cfg != nil && cfg.Isolation != nil && cfg.Isolation.Mode == IsolationContainer
}

func (s *Store) localLifetimeLockPath(executionID string) string {
	return s.lifetimeDir + string(os.PathSeparator) + executionID + ".lock"
}

// prepareLocalLifetimeLock creates a fresh lock file before admission commits.
// O_EXCL guarantees this execution never shares a lock inode with another run.
func (s *Store) prepareLocalLifetimeLock(executionID string) (string, error) {
	if err := os.MkdirAll(s.lifetimeDir, 0o700); err != nil {
		return "", err
	}
	path := s.localLifetimeLockPath(executionID)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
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
	err := s.db.QueryRowContext(dbCtx, `SELECT state, termination_confirmed FROM cc_execution WHERE tenant_id=? AND id=?`, tenant, executionID).Scan(&state, &confirmed)
	if err != nil || state == ExecutionRunning {
		return false
	}
	if confirmed == 1 {
		return true
	}
	if _, err := s.db.ExecContext(dbCtx, `UPDATE cc_execution SET termination_confirmed=1 WHERE tenant_id=? AND id=? AND state<>? AND termination_confirmed=0`, tenant, executionID, ExecutionRunning); err != nil {
		return false
	}
	closeLifetimeLockFile(f)
	released = true
	_ = os.Remove(path)
	return true
}

// reconcileLocalNonContainerTerminations heals non-running unconfirmed local
// executions whose OS lifetime lock is free. It never touches running rows or
// rows without a lock file. Used outside transactions before admission retries.
func (s *Store) reconcileLocalNonContainerTerminations(ctx context.Context, tenant, project, task string) int {
	if s.lifetimeDir == "" || tenant == "" || project == "" || task == "" {
		return 0
	}
	qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	rows, err := s.db.QueryContext(qCtx, `SELECT id FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND state<>? AND termination_confirmed=0`, tenant, project, task, ExecutionRunning)
	if err != nil {
		cancel()
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			cancel()
			return 0
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	cancel()

	confirmed := 0
	for _, id := range ids {
		if s.confirmLocalNonContainerTermination(ctx, tenant, id) {
			confirmed++
		}
	}
	return confirmed
}

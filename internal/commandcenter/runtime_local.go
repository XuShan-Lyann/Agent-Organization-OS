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
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errExecutionCancelled = errors.New("execution cancelled by operator")

// runningExecution is the in-process handle for one execution. The database
// row remains the durable source of truth; this handle can only interrupt the
// process it names.
type runningExecution struct {
	cancel      context.CancelCauseFunc
	done        chan struct{}
	tenantID    string
	workspaceID string
	adapterID   string
}

type executionOutcome struct {
	// Only set by the runner after observing a normal process exit, never from adapter input.
	processExited      bool
	TerminationUnknown bool
	State              ExecutionState
	ExitCode           int
	Output             string
	Truncated          bool
	Duration           time.Duration
	Error              string
}

// runPlan dispatches one already-authorized command. Request cancellation is
// detached so an HTTP client disconnect never hides what the platform did.
func (s *Store) runPlan(ctx context.Context, scope SecretScope, id string, plan adapterPlan, argv []string, timeout time.Duration, maxOutput int64) (outcome executionOutcome) {
	return s.runPlanWithLifetime(ctx, scope, id, plan, argv, timeout, maxOutput, nil)
}

func (s *Store) runPlanWithLifetime(ctx context.Context, scope SecretScope, id string, plan adapterPlan, argv []string, timeout time.Duration, maxOutput int64, held *heldLifetimeLock) (outcome executionOutcome) {
	return s.runTrackedPlanWithLifetime(ctx, scope, id, plan, "", argv, timeout, maxOutput, true, held)
}

func (s *Store) dispatchPlan(runCtx context.Context, scope SecretScope, id string, plan adapterPlan, argv []string, maxOutput int64, durable bool, held *heldLifetimeLock) executionOutcome {
	switch plan.kind {
	case AdapterLocal:
		var guard *localLifetimeGuard
		if durable && id != "" && s.lifetimeDir != "" {
			guard = &localLifetimeGuard{
				path: s.localExecutionLockPath(id, plan.local),
				held: held,
				beforeStart: func() bool {
					state, err := s.durableExecutionState(context.WithoutCancel(runCtx), id)
					return err == nil && state == ExecutionRunning
				},
			}
		}
		return runLocalWithExecution(runCtx, id, plan.local, argv, maxOutput, s.secretsDir(), s.containerRuntimeConfig(), plan.network, guard)
	case AdapterSSH:
		return s.runSSH(runCtx, scope, id, plan.ssh, plan.credentialRef, argv, maxOutput)
	case AdapterRemote:
		return s.runRemote(runCtx, scope, id, plan.remote, plan.credentialRef, argv, maxOutput)
	default:
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: ErrUnsupported.Error()}
	}
}

func (s *Store) runPlanWithLifecycle(ctx context.Context, scope SecretScope, id string, plan adapterPlan, argv []string, timeout time.Duration, maxOutput int64, durable bool) (outcome executionOutcome) {
	return s.runTrackedPlanWithLifetime(ctx, scope, id, plan, "", argv, timeout, maxOutput, durable, nil)
}

func (s *Store) runVerifierPlan(ctx context.Context, scope SecretScope, id string, plan adapterPlan, adapterID string, argv []string, timeout time.Duration, maxOutput int64) executionOutcome {
	return s.runTrackedPlanWithLifetime(ctx, scope, id, plan, adapterID, argv, timeout, maxOutput, false, nil)
}

func (s *Store) runTrackedPlanWithLifetime(ctx context.Context, scope SecretScope, id string, plan adapterPlan, adapterID string, argv []string, timeout time.Duration, maxOutput int64, durable bool, held *heldLifetimeLock) (outcome executionOutcome) {
	base := ctx
	if durable {
		base = context.WithoutCancel(ctx)
	}
	timeoutCtx, cancelTimeout := context.WithTimeout(base, timeout)
	runCtx, cancelCause := context.WithCancelCause(timeoutCtx)
	var entry *runningExecution
	if durable || adapterID != "" {
		entry = &runningExecution{
			cancel:      cancelCause,
			done:        make(chan struct{}),
			tenantID:    scope.TenantID,
			workspaceID: scope.WorkspaceID,
			adapterID:   adapterID,
		}
		s.mu.Lock()
		if s.running == nil {
			s.running = make(map[string]*runningExecution)
		}
		s.running[id] = entry
		s.mu.Unlock()
	}
	defer func() {
		cancelCause(nil)
		cancelTimeout()
		if entry != nil {
			s.mu.Lock()
			delete(s.running, id)
			s.mu.Unlock()
			close(entry.done)
		}
	}()
	started := time.Now()
	// A panic inside an adapter must still produce a terminal outcome. Otherwise
	// the execution row stays "running", finishExecution is never called, and the
	// partial unique index turns every later execution of the task into ErrBusy
	// until an operator cancels it by hand. runGuarded records the failure and
	// keeps the admission gate closed if completion cannot be confirmed.
	outcome = runGuarded(started, func() executionOutcome {
		if durable {
			// A cancel may have committed its terminal state between receipt commit and
			// this goroutine registering its handle. Check the durable row before any
			// process or SSH session is started.
			if state, stateErr := s.durableExecutionState(context.WithoutCancel(runCtx), id); stateErr != nil {
				return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(stateErr)}
			} else if state != ExecutionRunning {
				return executionOutcome{State: ExecutionCancelled, ExitCode: -1, Error: "cancelled before start"}
			}
			watchCtx, stopWatching := context.WithCancel(runCtx)
			watcherDone := make(chan struct{})
			go func() {
				defer close(watcherDone)
				s.watchExecutionCancellation(watchCtx, id, cancelCause)
			}()
			defer func() {
				stopWatching()
				<-watcherDone
			}()
		}
		return s.dispatchPlan(runCtx, scope, id, plan, argv, maxOutput, durable, held)
	})
	outcome.Duration = time.Since(started)
	// Redact before the outcome crosses into the durable store or any API
	// response. This covers local, SSH and all early-failure paths.
	redactExecutionOutcome(&outcome)
	switch cause := context.Cause(runCtx); {
	case errors.Is(cause, errExecutionCancelled):
		outcome.State = ExecutionCancelled
		if outcome.Error == "" {
			outcome.Error = "cancelled by operator"
		}
	case errors.Is(cause, context.DeadlineExceeded) && outcome.State != ExecutionSucceeded:
		outcome.State = ExecutionTimedOut
		outcome.Error = "execution exceeded its deadline"
	}
	return outcome
}

// runGuarded executes one adapter call and converts a panic into a failed
// outcome. The caller can record the failure without assuming the process
// has exited.
func runGuarded(started time.Time, run func() executionOutcome) (outcome executionOutcome) {
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome = executionOutcome{
				State:              ExecutionFailed,
				ExitCode:           -1,
				Duration:           time.Since(started),
				Error:              boundedError(fmt.Errorf("execution panicked: %v", recovered)),
				TerminationUnknown: true,
			}
		}
	}()
	return run()
}

const maxAdapterQueueWait = 5 * time.Second

type adapterMetric struct {
	Active    int
	Waiting   int
	Rejected  uint64
	Waited    uint64
	MaxWaitMS int64
}

// AdapterBackpressure is a process-local snapshot. Counters are monotonic for
// rejected and completed waits; active and waiting are instantaneous.
type AdapterBackpressure struct {
	TenantID    string `json:"tenant_id"`
	WorkspaceID string `json:"workspace_id"`
	AdapterID   string `json:"adapter_id"`
	Active      int    `json:"active"`
	Waiting     int    `json:"waiting"`
	Rejected    uint64 `json:"rejected"`
	Waited      uint64 `json:"waited"`
	MaxWaitMS   int64  `json:"max_wait_ms"`
}

func (s *Store) adapterMetricLocked(id string) *adapterMetric {
	if s.adapterMetrics == nil {
		s.adapterMetrics = make(map[string]*adapterMetric)
	}
	if s.adapterMetrics[id] == nil {
		s.adapterMetrics[id] = &adapterMetric{}
	}
	return s.adapterMetrics[id]
}

// Backpressure snapshots the process-local adapter queues. It is a pure read.
func (s *Store) Backpressure() []AdapterBackpressure {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AdapterBackpressure, 0, len(s.adapterRunning)+len(s.adapterWaiters))
	ids := map[string]bool{}
	for id := range s.adapterRunning {
		ids[id] = true
	}
	for id := range s.adapterWaiters {
		ids[id] = true
	}
	for id := range s.adapterMetrics {
		ids[id] = true
	}
	for id := range ids {
		metric := s.adapterMetricLocked(id)
		parts := strings.SplitN(id, ":", 3)
		if len(parts) != 3 {
			continue
		}
		out = append(out, AdapterBackpressure{
			TenantID: parts[0], WorkspaceID: parts[1], AdapterID: parts[2], Active: s.adapterRunning[id], Waiting: s.adapterWaiters[id],
			Rejected: metric.Rejected, Waited: metric.Waited, MaxWaitMS: metric.MaxWaitMS,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return adapterSlotKey(out[i].TenantID, out[i].WorkspaceID, out[i].AdapterID) < adapterSlotKey(out[j].TenantID, out[j].WorkspaceID, out[j].AdapterID)
	})
	return out
}

// acquireAdapterSlot admits one in-flight execution for an adapter. The caller
// may wait for a bounded queue declared by the adapter; an over-limit or timed
// out wait is rejected with ErrBusy and never moves task state.
func adapterSlotKey(tenantID, workspaceID, adapterID string) string {
	// validID excludes the separator from every component.
	return tenantID + ":" + workspaceID + ":" + adapterID
}

func (s *Store) acquireAdapterSlot(ctx context.Context, tenantID, workspaceID, adapterID string, limit, depth int) (func(), error) {
	if !validID(tenantID) || !validID(workspaceID) || !validID(adapterID) {
		return nil, ErrInvalid
	}
	return s.acquirePoolSlot(ctx, &s.adapterRunning, &s.adapterWaiters, &s.queueChanged, adapterSlotKey(tenantID, workspaceID, adapterID), limit, depth, true)
}

func (s *Store) acquireSubscriptionSlot(ctx context.Context, subscriptionKey string, limit int) (func(), error) {
	if subscriptionKey == "" {
		return func() {}, nil
	}
	return s.acquirePoolSlot(ctx, &s.subRunning, &s.subWaiters, &s.subChanged, subscriptionKey, limit, 0, false)
}

func (s *Store) acquirePoolSlot(ctx context.Context, runningMap, waitersMap *map[string]int, changedMap *map[string]chan struct{}, key string, limit, depth int, trackMetrics bool) (func(), error) {
	if limit < 1 || depth < 0 {
		return nil, ErrBusy
	}
	start := time.Now()
	waited := false
	for {
		s.mu.Lock()
		if *runningMap == nil {
			*runningMap = make(map[string]int)
		}
		if *waitersMap == nil {
			*waitersMap = make(map[string]int)
		}
		if *changedMap == nil {
			*changedMap = make(map[string]chan struct{})
		}
		if (*runningMap)[key] < limit {
			(*runningMap)[key]++
			if trackMetrics {
				metric := s.adapterMetricLocked(key)
				if waited {
					metric.Waited++
					if elapsed := time.Since(start).Milliseconds(); elapsed > metric.MaxWaitMS {
						metric.MaxWaitMS = elapsed
					}
				}
			}
			released := false
			release := func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if released {
					return
				}
				released = true
				if (*runningMap)[key] > 0 {
					(*runningMap)[key]--
				}
				if (*runningMap)[key] <= 0 {
					delete(*runningMap, key)
				}
				if ch := (*changedMap)[key]; ch != nil {
					close(ch)
					(*changedMap)[key] = make(chan struct{})
				}
			}
			s.mu.Unlock()
			return release, nil
		}
		if depth == 0 || (*waitersMap)[key] >= depth {
			if trackMetrics {
				s.adapterMetricLocked(key).Rejected++
			}
			s.mu.Unlock()
			return nil, ErrBusy
		}
		(*waitersMap)[key]++
		changed := (*changedMap)[key]
		if changed == nil {
			changed = make(chan struct{})
			(*changedMap)[key] = changed
		}
		s.mu.Unlock()
		waited = true
		timer := time.NewTimer(maxAdapterQueueWait)
		select {
		case <-changed:
			timer.Stop()
			s.mu.Lock()
			(*waitersMap)[key]--
			if (*waitersMap)[key] <= 0 {
				delete(*waitersMap, key)
			}
			s.mu.Unlock()
			continue
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		s.mu.Lock()
		(*waitersMap)[key]--
		if (*waitersMap)[key] <= 0 {
			delete(*waitersMap, key)
		}
		if trackMetrics {
			s.adapterMetricLocked(key).Rejected++
		}
		s.mu.Unlock()
		return nil, ErrBusy
	}
}

// reserveAdapterSlot is the immediate-admission form used by diagnostics and
// tests; production execution acquisition goes through acquireAdapterSlot.
func (s *Store) reserveAdapterSlot(tenantID, workspaceID, adapterID string, limit int) (func(), bool) {
	release, err := s.acquireAdapterSlot(context.Background(), tenantID, workspaceID, adapterID, limit, 0)
	if err != nil {
		return nil, false
	}
	return release, true
}

func (s *Store) signalExecution(id string) {
	s.mu.Lock()
	entry := s.running[id]
	s.mu.Unlock()
	if entry != nil {
		entry.cancel(errExecutionCancelled)
	}
}

func (s *Store) signalAdapterRuns(tenantID, workspaceID, adapterID string) {
	s.mu.Lock()
	var entries []*runningExecution
	for _, entry := range s.running {
		if entry.tenantID == tenantID && entry.workspaceID == workspaceID && entry.adapterID == adapterID {
			entries = append(entries, entry)
		}
	}
	s.mu.Unlock()
	for _, entry := range entries {
		entry.cancel(errExecutionCancelled)
	}
}

func (s *Store) waitExecution(id string, limit time.Duration) {
	s.mu.Lock()
	entry := s.running[id]
	s.mu.Unlock()
	if entry == nil {
		return
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-entry.done:
	case <-timer.C:
	}
}

// secureLocalProgram resolves a declared program and proves, after symlink
// resolution, that it is still a regular file inside the workspace root.
func secureLocalProgram(root, program string) (string, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(program)
	if err != nil {
		return "", fmt.Errorf("resolve program: %w", err)
	}
	relative, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", errors.New("program escapes the workspace root")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("program is not a regular file")
	}
	return resolved, nil
}

func probeLocal(cfg *LocalAdapterConfig) error {
	info, err := os.Stat(cfg.Root)
	if err != nil {
		return fmt.Errorf("workspace root: %w", err)
	}
	if !info.IsDir() {
		return errors.New("workspace root is not a directory")
	}
	for _, program := range cfg.Programs {
		if _, err := secureLocalProgram(cfg.Root, program); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(program), err)
		}
	}
	return nil
}

func runLocal(ctx context.Context, cfg *LocalAdapterConfig, argv []string, maxOutput int64) executionOutcome {
	return runLocalWithSecrets(ctx, cfg, argv, maxOutput, "")
}

// runLocalWithSecrets executes one declared program with an argv array inside
// an isolated runtime home directory. It never uses a shell, PATH lookup,
// caller-selected directory or host credential environment variables.
func runLocalWithSecrets(ctx context.Context, cfg *LocalAdapterConfig, argv []string, maxOutput int64, secretsDir string) executionOutcome {
	return runLocalWithOptions(ctx, cfg, argv, maxOutput, secretsDir, nil, false)
}

func runLocalWithOptions(ctx context.Context, cfg *LocalAdapterConfig, argv []string, maxOutput int64, secretsDir string, containerRT *ContainerRuntimeConfig, allowNetwork bool) executionOutcome {
	return runLocalWithExecution(ctx, "", cfg, argv, maxOutput, secretsDir, containerRT, allowNetwork, nil)
}

func runLocalWithExecution(ctx context.Context, executionID string, cfg *LocalAdapterConfig, argv []string, maxOutput int64, secretsDir string, containerRT *ContainerRuntimeConfig, allowNetwork bool, guard *localLifetimeGuard) executionOutcome {
	if isDeniedCredentialPath(cfg.Root, secretsDir, cfg.RuntimeHome) {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: "workspace root is denied"}
	}
	program, err := secureLocalProgram(cfg.Root, argv[0])
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	if isDeniedCredentialPath(program, secretsDir, cfg.RuntimeHome) {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: "program path is denied"}
	}
	runtimeHome, cleanupHome, err := prepareIsolatedRuntimeHome(cfg, secretsDir)
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	defer cleanupHome()
	if err := validateExecutionArgv(cfg.Root, runtimeHome, secretsDir, argv); err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	root, err := filepath.EvalSymlinks(cfg.Root)
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	var command *exec.Cmd
	var containerName string
	containerized := localExecutionUsesContainer(cfg)
	if containerized {
		if containerRT == nil {
			return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: ErrUnsupported.Error()}
		}
		containerName = containerExecutionName(executionID)
		containerArgs, err := buildContainerRunArgs(cfg, root, runtimeHome, program, argv[1:], allowNetwork, containerRT, containerName)
		if err != nil {
			return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
		}
		command = exec.CommandContext(ctx, containerRT.Binary, containerArgs...)
		command.Dir = root
		command.Env = isolatedEnvironment(runtimeHome)
	} else {
		command = exec.CommandContext(ctx, program, argv[1:]...)
		command.Dir = root
		command.Env = isolatedEnvironment(runtimeHome)
		if err := applyOSUserIsolation(command, cfg.Isolation); err != nil {
			return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
		}
	}
	output := &boundedBuffer{limit: int(maxOutput)}
	command.Stdout, command.Stderr = output, output
	// WaitDelay bounds a child that keeps inherited pipes open after exit.
	command.WaitDelay = 2 * time.Second
	prepareProcessTree(command, cfg.MemoryLimitBytes, cfg.CpuRatePercent)
	tree := newProcessTree(cfg.MemoryLimitBytes, cfg.CpuRatePercent)
	command.Cancel = tree.kill

	// Hold the OS lifetime lock before starting any durable local child
	// (including container host wrappers). On Unix non-container children
	// inherit this descriptor; on Windows non-container children are held
	// suspended until attached to a KILL_ON_JOB_CLOSE Job Object and this
	// process holds LockFileEx until after Wait and job drain. Container
	// wrappers keep the host lock exclusively without passing ExtraFiles.
	var lifetimeFile *os.File
	if guard != nil {
		lifetimeFile = guard.held.take()
		if lifetimeFile == nil {
			f, err := os.OpenFile(guard.path, os.O_RDWR, 0)
			if err != nil {
				tree.release()
				return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: "execution lifetime lock unavailable: " + boundedError(err)}
			}
			locked, err := tryLockLifetimeFile(f)
			if err != nil || !locked {
				closeLifetimeLockFile(f)
				tree.release()
				msg := "execution lifetime lock is already held by another runner"
				if err != nil {
					msg = "execution lifetime lock failed: " + boundedError(err)
				}
				return executionOutcome{State: ExecutionCancelled, ExitCode: -1, Error: msg}
			}
			lifetimeFile = f
		}
		// Re-check durable state while holding the exclusive lock so a cancel
		// that committed before lock acquisition always prevents process start.
		if guard.beforeStart != nil && !guard.beforeStart() {
			closeLifetimeLockFile(lifetimeFile)
			lifetimeFile = nil
			tree.release()
			return executionOutcome{State: ExecutionCancelled, ExitCode: -1, Error: "execution cancelled before process start"}
		}
		if !containerized {
			command.ExtraFiles = lifetimeLockExtraFiles(lifetimeFile)
		}
	}
	defer closeLifetimeLockFile(lifetimeFile)

	if err := command.Start(); err != nil {
		tree.release()
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	if err := tree.attach(command.Process); err != nil {
		// attach failed before the process could be safely contained; do not
		// let a suspended or uncontained child linger.
		_ = command.Process.Kill()
		_ = command.Wait()
		tree.release()
		if containerized {
			cleanupContainerExecution(containerRT.Binary, runtimeHome, containerName)
		}
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err), TerminationUnknown: containerized}
	}
	runErr := command.Wait()
	treeSettled := tree.release()

	lifetimeTreeGone := treeSettled
	if lifetimeFile != nil {
		// Close only the parent's descriptor (never LOCK_UN on Unix, which
		// would release child-inherited descriptors too) and then probe the
		// lock with a fresh handle: the lock is free only once every process
		// holding the inherited/open description has exited.
		closeLifetimeLockFile(lifetimeFile)
		lifetimeFile = nil
		if !containerized {
			lifetimeTreeGone = treeSettled && waitForLifetimeLockReleased(guard.path, 2*time.Second)
		}
	}

	// A canceled host CLI can leave the container daemon running its workload.
	// Only an ordinary attached exit can confirm termination after start.
	outcome := executionOutcome{
		Output: output.String(), Truncated: output.Truncated(),
		TerminationUnknown: containerized && ctx.Err() != nil,
	}
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
		outcome.State = ExecutionSucceeded
	case errors.As(runErr, &exitErr):
		outcome.State = ExecutionFailed
		outcome.ExitCode = exitErr.ExitCode()
		outcome.processExited = outcome.ExitCode >= 0 && ctx.Err() == nil && (!containerized || outcome.ExitCode < 125 || outcome.ExitCode > 127)
		outcome.Error = "process exited with code " + strconv.Itoa(outcome.ExitCode)
		// Both OCI CLIs report runtime errors as 125, rather than a
		// workload exit. Out-of-range codes are host process failures.
		if containerized && (outcome.ExitCode < 0 || outcome.ExitCode > 255 || outcome.ExitCode == 125) {
			outcome.TerminationUnknown = true
		}
	default:
		outcome.State = ExecutionFailed
		outcome.ExitCode = -1
		outcome.Error = boundedError(runErr)
		outcome.TerminationUnknown = containerized
	}
	if !containerized && !lifetimeTreeGone {
		// A surviving descendant still holds the inherited lifetime lock;
		// keep the fence up until a later lock-based check proves it exited.
		outcome.TerminationUnknown = true
		if outcome.Error == "" {
			outcome.Error = "local process tree still holds execution lifetime lock after exit"
		}
	}
	if containerized && outcome.TerminationUnknown {
		cleanupContainerExecution(containerRT.Binary, runtimeHome, containerName)
	}
	return outcome
}

// boundedBuffer keeps at most limit bytes and drains the rest so the child is
// never blocked by a full pipe.
type boundedBuffer struct {
	mu        sync.Mutex
	limit     int
	buffer    bytes.Buffer
	truncated bool
}

// Write is called concurrently by SSH stdout and stderr pumps, so every reader
// and writer takes the lock. Returning len(p) keeps a bounded prefix from being
// reported as a short write.
func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			b.buffer.Write(p)
		} else {
			b.buffer.Write(p[:remaining])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// Truncated reports whether any byte was dropped. Callers read it only after
// the output pumps have finished, but the lock keeps that contract explicit.
func (b *boundedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

// minimalEnvironment preserves compatibility for tests/callers and delegates to
// isolatedEnvironment with an OS temp fallback rather than host HOME.
func minimalEnvironment() []string {
	return isolatedEnvironment(os.TempDir())
}

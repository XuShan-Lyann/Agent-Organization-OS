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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const adapterColumns = `workspace_id, id, kind, version, capabilities, config, credential_ref, subscription_id, enabled, health, health_detail, health_error_class, health_retry_after, health_checked_at, created_at, updated_at`

func scanAdapter(row rowScanner) (Adapter, error) {
	var (
		adapter      Adapter
		capabilities string
		config       string
		enabled      int
	)
	if err := row.Scan(&adapter.WorkspaceID, &adapter.ID, &adapter.Kind, &adapter.Version, &capabilities, &config, &adapter.CredentialRef, &adapter.SubscriptionID, &enabled, &adapter.Health, &adapter.HealthDetail, &adapter.HealthErrorClass, &adapter.HealthRetryAfter, &adapter.HealthCheckedAt, &adapter.CreatedAt, &adapter.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Adapter{}, ErrNotFound
		}
		return Adapter{}, err
	}
	adapter.Enabled = enabled == 1
	if err := json.Unmarshal([]byte(capabilities), &adapter.Capabilities); err != nil {
		return Adapter{}, fmt.Errorf("decode adapter capabilities: %w", err)
	}
	var stored struct {
		Local  *LocalAdapterConfig  `json:"local,omitempty"`
		SSH    *SSHAdapterConfig    `json:"ssh,omitempty"`
		Remote *RemoteAdapterConfig `json:"remote,omitempty"`
		CLI    *CLIAdapterContract  `json:"cli,omitempty"`
	}
	if err := json.Unmarshal([]byte(config), &stored); err != nil {
		return Adapter{}, fmt.Errorf("decode adapter config: %w", err)
	}
	adapter.Local, adapter.SSH, adapter.Remote, adapter.CLI = stored.Local, stored.SSH, stored.Remote, stored.CLI
	return adapter, nil
}

func readAdapter(ctx context.Context, tx *sql.Tx, p Principal, workspace, id string) (Adapter, error) {
	return scanAdapter(tx.QueryRowContext(ctx, `SELECT `+adapterColumns+` FROM cc_adapter WHERE tenant_id=? AND workspace_id=? AND id=?`, p.TenantID, workspace, id))
}

// RegisterAdapter records a declarative execution adapter inside one
// workspace. It stores connection metadata and an opaque credential reference,
// never a password, key or token. Registration does not contact the runtime.
func (s *Store) RegisterAdapter(ctx context.Context, p Principal, key, workspace string, in NewAdapter) (Adapter, error) {
	if err := authorize(p, Human); err != nil {
		return Adapter{}, err
	}
	if !validID(workspace) {
		return Adapter{}, ErrInvalid
	}
	normalized, capabilities, config, err := normalizeAdapter(in)
	if err != nil {
		return Adapter{}, err
	}
	if err := validateAdapterSecurityPaths(normalized, s.secretsDir()); err != nil {
		return Adapter{}, err
	}
	if normalized.Local != nil && normalized.Local.Isolation != nil && normalized.Local.Isolation.Mode == IsolationContainer {
		if s.containerRuntimeConfig() == nil {
			return Adapter{}, ErrUnsupported
		}
	}
	return mutate(ctx, s, p, key, "adapter.register", struct {
		Workspace string
		Adapter   NewAdapter
	}{workspace, normalized}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		if err := requireWorkspaceActive(ctx, tx, p, workspace); err != nil {
			return err
		}
		return evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionAdapterRegister, PolicyEvalContext{AdapterKind: normalized.Kind})
	}, func(tx *sql.Tx) (Adapter, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_adapter WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, normalized.ID)
		if err != nil {
			return Adapter{}, err
		}
		if present {
			return Adapter{}, ErrConflict
		}
		nowTime := s.now()
		if err := ensureSubscriptionQuotaOnAdapterRegister(ctx, tx, p, workspace, normalized.SubscriptionID, normalized.Capabilities.MaxConcurrency, normalized.SubscriptionMaxConcurrency, nowTime); err != nil {
			return Adapter{}, err
		}
		now := nowTime.Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_adapter(tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,subscription_id,enabled,health,health_detail,health_error_class,health_retry_after,health_checked_at,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.TenantID, workspace, normalized.ID, normalized.Kind, normalized.Version, capabilities, config, normalized.CredentialRef, normalized.SubscriptionID, 1, HealthUnknown, "", "", 0, 0, p.ActorID, now, now); err != nil {
			return Adapter{}, err
		}
		adapter := Adapter{
			WorkspaceID: workspace, ID: normalized.ID, Kind: normalized.Kind, Version: normalized.Version,
			Capabilities: normalized.Capabilities, CredentialRef: normalized.CredentialRef, SubscriptionID: normalized.SubscriptionID,
			Local: normalized.Local, SSH: normalized.SSH, Remote: normalized.Remote, CLI: normalized.CLI, Enabled: true, Health: HealthUnknown,
			CreatedAt: now, UpdatedAt: now,
		}
		return adapter, s.governanceEvent(ctx, tx, p, workspace, adapter.ID, "adapter.registered", string(adapter.Kind))
	})
}

func (s *Store) Adapters(ctx context.Context, p Principal, workspace string) ([]Adapter, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return nil, err
	}
	if !roleAllows(role, readPermission) {
		return nil, ErrDenied
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+adapterColumns+` FROM cc_adapter WHERE tenant_id=? AND workspace_id=? ORDER BY id`, p.TenantID, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Adapter, 0)
	for rows.Next() {
		adapter, err := scanAdapter(rows)
		if err != nil {
			return nil, err
		}
		// The reference itself is not a secret, but it names credential material
		// in the host store. Read-only roles have no use for it, so they only see
		// that a credential is configured.
		if !roleAllows(role, writePermission) {
			adapter.CredentialRef = ""
			// Probe errors can include resolver or filesystem detail. A read-only
			// role only needs the health category, not the raw diagnostic text.
			adapter.HealthDetail = ""
		}
		result = append(result, adapter)
	}
	return result, rows.Err()
}

// DisableAdapter is one-way in this increment: it blocks new health checks and
// executions, marks any running executions on that adapter as cancelled in the
// same transaction, and signals in-process runners after commit.
func (s *Store) DisableAdapter(ctx context.Context, p Principal, key, workspace, id string) (Adapter, error) {
	if err := authorize(p, Human); err != nil {
		return Adapter{}, err
	}
	if !validID(workspace) || !validID(id) {
		return Adapter{}, ErrInvalid
	}
	var executionIDs []string
	disabled, err := mutate(ctx, s, p, key, "adapter.disable", []string{workspace, id}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, writePermission)
	}, func(tx *sql.Tx) (Adapter, error) {
		adapter, err := readAdapter(ctx, tx, p, workspace, id)
		if err != nil {
			return Adapter{}, err
		}
		if !adapter.Enabled {
			return Adapter{}, ErrConflict
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE cc_adapter SET enabled=0, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=?`, now, p.TenantID, workspace, id); err != nil {
			return Adapter{}, err
		}
		ids, err := s.cancelWorkspaceExecutions(ctx, tx, p, workspace, "adapter_id", id, "cancelled by adapter disable")
		if err != nil {
			return Adapter{}, err
		}
		executionIDs = append(executionIDs, ids...)
		adapter.Enabled, adapter.UpdatedAt = false, now
		return adapter, s.governanceEvent(ctx, tx, p, workspace, id, "adapter.disabled", "")
	})
	if err != nil {
		return Adapter{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	s.signalAdapterRuns(p.TenantID, workspace, id)
	return disabled, nil
}

// CheckAdapterHealth performs one explicit probe: a local allowlist file check
// or a pinned SSH handshake. Network and file I/O happen outside the database
// transaction; the recorded health is a timestamped observation, not a promise.
func (s *Store) CheckAdapterHealth(ctx context.Context, p Principal, key, workspace, id string) (Adapter, error) {
	if err := authorize(p, Human); err != nil {
		return Adapter{}, err
	}
	if !validID(workspace) || !validID(id) {
		return Adapter{}, ErrInvalid
	}
	adapter, err := s.adapterForProbe(ctx, p, workspace, id)
	if err != nil {
		return Adapter{}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	health, detail, errClass, retryAfter := s.probeAdapter(probeCtx, p, adapter)
	cancel()
	return mutate(ctx, s, p, key, "adapter.health", []string{workspace, id}, func(tx *sql.Tx) error {
		return requireWorkspace(ctx, tx, p, workspace, writePermission)
	}, func(tx *sql.Tx) (Adapter, error) {
		current, err := readAdapter(ctx, tx, p, workspace, id)
		if err != nil {
			return Adapter{}, err
		}
		if !current.Enabled {
			return Adapter{}, ErrConflict
		}
		now := s.now().Unix()
		detail = healthDetail(detail)
		if _, err := tx.ExecContext(ctx, `UPDATE cc_adapter SET health=?, health_detail=?, health_error_class=?, health_retry_after=?, health_checked_at=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=?`, health, detail, errClass, retryAfter, now, now, p.TenantID, workspace, id); err != nil {
			return Adapter{}, err
		}
		current.Health, current.HealthDetail, current.HealthErrorClass, current.HealthRetryAfter, current.HealthCheckedAt, current.UpdatedAt = health, detail, errClass, retryAfter, now, now
		if err := s.governanceEvent(ctx, tx, p, workspace, id, "adapter.health_checked", string(health)); err != nil {
			return Adapter{}, err
		}
		if health == HealthAuthRequired {
			if err := s.governanceEvent(ctx, tx, p, workspace, id, "adapter.auth_required", "human terminal re-login required"); err != nil {
				return Adapter{}, err
			}
		} else if health == HealthQuotaExhausted {
			if err := s.governanceEvent(ctx, tx, p, workspace, id, "adapter.quota_exhausted", fmt.Sprintf("class=%s retry_after=%d", errClass, retryAfter)); err != nil {
				return Adapter{}, err
			}
		}
		return current, nil
	})
}

func (s *Store) adapterForProbe(ctx context.Context, p Principal, workspace, id string) (Adapter, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Adapter{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
		return Adapter{}, err
	}
	adapter, err := readAdapter(ctx, tx, p, workspace, id)
	if err != nil {
		return Adapter{}, err
	}
	if !adapter.Enabled {
		return Adapter{}, ErrConflict
	}
	return adapter, nil
}

func (s *Store) probeAdapter(ctx context.Context, p Principal, adapter Adapter) (AdapterHealth, string, string, int64) {
	plan, err := planAdapter(adapter)
	if err != nil {
		return HealthUnhealthy, err.Error(), "probe_error", 0
	}
	switch plan.kind {
	case AdapterLocal:
		return s.probeLocalCLIContract(ctx, adapter, plan)
	case AdapterSSH:
		client, err := s.dialSSH(ctx, SecretScope{TenantID: p.TenantID, WorkspaceID: adapter.WorkspaceID, ActorID: p.ActorID}, plan.ssh, plan.credentialRef)
		if err != nil {
			return HealthUnhealthy, err.Error(), "probe_error", 0
		}
		_ = client.Close()
		return HealthHealthy, "SSH handshake verified against the pinned host key", "", 0
	case AdapterRemote:
		h, d := s.probeRemote(ctx, SecretScope{TenantID: p.TenantID, WorkspaceID: adapter.WorkspaceID, ActorID: p.ActorID}, plan.remote, plan.credentialRef, adapter.Version, adapter.Capabilities)
		if h != HealthHealthy {
			return h, d, "probe_error", 0
		}
		return h, d, "", 0
	default:
		return HealthUnhealthy, ErrUnsupported.Error(), "probe_error", 0
	}
}

// executionStart is the committed pre-execution state.
type executionStart struct {
	Execution Execution
	Adapter   Adapter
	Plan      adapterPlan
	timeout   time.Duration
	// release returns the adapter and subscription concurrency slots and closes
	// any unconsumed admission lifetime lock. It is nil for an idempotent
	// receipt replay, which starts no work.
	release  func()
	lifetime *heldLifetimeLock
}

func executionColumns() string {
	return `id, workspace_id, project_id, task_id, adapter_id, state, exit_code, output, output_truncated, duration_ms, error, error_class, retry_after, usage_json, requested_by, created_at, started_at, finished_at, termination_confirmed`
}

func scanExecution(row rowScanner) (Execution, error) {
	var (
		execution Execution
		truncated int
		usageJSON string
		confirmed bool
	)
	if err := row.Scan(&execution.ID, &execution.WorkspaceID, &execution.ProjectID, &execution.TaskID, &execution.AdapterID, &execution.State, &execution.ExitCode, &execution.Output, &truncated, &execution.DurationMS, &execution.Error, &execution.ErrorClass, &execution.RetryAfter, &usageJSON, &execution.RequestedBy, &execution.CreatedAt, &execution.StartedAt, &execution.FinishedAt, &confirmed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Execution{}, ErrNotFound
		}
		return Execution{}, err
	}
	execution.OutputTruncated = truncated == 1
	execution.TerminationUnconfirmed = execution.State != ExecutionRunning && !confirmed
	if strings.TrimSpace(usageJSON) != "" {
		var u CLIUsage
		if err := json.Unmarshal([]byte(usageJSON), &u); err != nil {
			return Execution{}, fmt.Errorf("decode execution usage: %w", err)
		}
		execution.Usage = &u
	}
	return execution, nil
}

func readExecution(ctx context.Context, tx *sql.Tx, p Principal, project, task, id string) (Execution, error) {
	return scanExecution(tx.QueryRowContext(ctx, `SELECT `+executionColumns()+` FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND id=?`, p.TenantID, project, task, id))
}

// durableExecutionState supports the pre-start guard and the cancellation
// observer without materializing an execution's output.
func (s *Store) durableExecutionState(ctx context.Context, id string) (ExecutionState, error) {
	var state ExecutionState
	err := s.db.QueryRowContext(ctx, `SELECT state FROM cc_execution WHERE id=?`, id).Scan(&state)
	return state, err
}

// requireTaskExecutionIdle guards result submission, review, revision, a new
// claim, retry, recovery, handoff, or execution. Only durable termination
// confirmation from the owning runner releases the gate.
func (s *Store) requireTaskExecutionIdle(ctx context.Context, tx *sql.Tx, p Principal, project, task string) error {
	busy, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND (state=? OR termination_confirmed=0))`,
		p.TenantID, project, task, ExecutionRunning)
	if err != nil {
		return err
	}
	if busy {
		return ErrBusy
	}
	return nil
}

// Execute runs one bounded, synchronous command for the lease-owning mock. The
// operation is at-most-once: a committed receipt is returned on replay and the
// command is never started twice. A partial unique index allows only one
// running execution per task.
func (s *Store) Execute(ctx context.Context, p Principal, key, project, task string, in ExecutionRequest) (Execution, error) {
	request, timeout, maxOutput, err := normalizeExecutionRequest(in)
	if err != nil {
		return Execution{}, err
	}
	if err := authorize(p, Mock); err != nil {
		return Execution{}, err
	}
	if !validID(project) || !validID(task) || !validText(key, 200) {
		return Execution{}, ErrInvalid
	}
	fingerprint, err := commandFingerprint("execution.start", struct {
		Project string
		Task    string
		Request ExecutionRequest
	}{project, task, request})
	if err != nil {
		return Execution{}, err
	}
	started, err := s.beginExecution(ctx, p, key, fingerprint, project, task, request)
	if err != nil && errors.Is(err, ErrBusy) && s.reconcileLocalNonContainerTerminations(ctx, p.TenantID, project, task) > 0 {
		// A prior non-container local execution may have exited after cancel or
		// server crash before persisting termination_confirmed. Reconcile only
		// runs for executions whose OS lifetime lock is provably released.
		started, err = s.beginExecution(ctx, p, key, fingerprint, project, task, request)
	}
	if err != nil {
		return Execution{}, err
	}
	// A receipt replay is a read of committed state, not a runtime action.
	// Keep the entire runner lifecycle and its cancellation registry exclusive
	// to newly admitted work.
	if started.Plan.kind == "" {
		return started.Execution, nil
	}
	if started.release != nil {
		defer started.release()
	}
	timeout = min(timeout, started.timeout)
	// The credential scope is bound to the principal and the durable execution's
	// workspace, so a moved or re-scoped adapter cannot read another scope's
	// material mid-flight.
	scope := SecretScope{TenantID: p.TenantID, WorkspaceID: started.Execution.WorkspaceID, ActorID: p.ActorID}
	outcome := s.runPlanWithLifetime(ctx, scope, started.Execution.ID, started.Plan, request.Argv, timeout, maxOutput, started.lifetime)
	return s.finishExecution(ctx, p, key, started, outcome)
}

// adapterSlotLimits reads only the adapter's concurrency parameters in a short
// transaction. The pool connection is released before a caller waits on the
// adapter queue; callers re-check the values in their main transaction and
// reject concurrent configuration changes with ErrConflict.
func (s *Store) adapterSlotLimits(ctx context.Context, p Principal, project, adapterID string) (string, int, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, 0, err
	}
	defer tx.Rollback()
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return "", 0, 0, err
	}
	adapter, err := readAdapter(ctx, tx, p, workspace, adapterID)
	if err != nil {
		return "", 0, 0, err
	}
	return workspace, adapter.Capabilities.MaxConcurrency, adapter.Capabilities.QueueDepth, nil
}

// executionReceipt returns a committed execution result for an identical
// command in a short transaction. A replay must not acquire a queue slot,
// because the original execution may still be holding it.
func (s *Store) executionReceipt(ctx context.Context, p Principal, project, key, fingerprint string) (Execution, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Execution{}, false, err
	}
	defer tx.Rollback()
	if err := mockRegistered(ctx, tx, p, project); err != nil {
		return Execution{}, false, err
	}
	if err := requireProjectActive(ctx, tx, p, project); err != nil {
		return Execution{}, false, err
	}
	return readExecutionStartReceipt(ctx, tx, p, project, key, fingerprint)
}

// An execution.start receipt binds the command to a single execution. After
// runner loss, cancellation or migration can settle the row without a call to
// finishExecution. Resolve its state in this same authorized read transaction.
// Cancellation commands keep their own immutable per-key snapshots.
func readExecutionStartReceipt(ctx context.Context, tx *sql.Tx, p Principal, project, key, fingerprint string) (Execution, bool, error) {
	var storedHash, response string
	err := tx.QueryRowContext(ctx, `SELECT fingerprint, response FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, p.TenantID, p.ActorID, p.Kind, key).Scan(&storedHash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return Execution{}, false, nil
	}
	if err != nil {
		return Execution{}, false, err
	}
	if storedHash != fingerprint {
		return Execution{}, false, ErrConflict
	}
	var stored Execution
	if err := json.Unmarshal([]byte(response), &stored); err != nil {
		return Execution{}, false, err
	}
	current, err := readExecution(ctx, tx, p, project, stored.TaskID, stored.ID)
	return current, true, err
}

func (s *Store) beginExecution(ctx context.Context, p Principal, key, fingerprint, project, task string, request ExecutionRequest) (executionStart, error) {
	if stored, ok, err := s.executionReceipt(ctx, p, project, key, fingerprint); err != nil {
		return executionStart{}, err
	} else if ok {
		return executionStart{Execution: stored}, nil
	}
	// A bounded adapter queue wait must not hold the single SQLite connection.
	// Acquire the slot before the main transaction; any later failure releases
	// it through the deferred guard below.
	slotWorkspace, adapterLimit, adapterDepth, err := s.adapterSlotLimits(ctx, p, project, request.AdapterID)
	if err != nil {
		return executionStart{}, err
	}
	adapterRelease, err := s.acquireAdapterSlot(ctx, p.TenantID, slotWorkspace, request.AdapterID, adapterLimit, adapterDepth)
	if err != nil {
		return executionStart{}, err
	}
	subRelease := func() {}
	var held *heldLifetimeLock
	handoff := false
	defer func() {
		if !handoff {
			if held != nil {
				lockPath := held.path
				held.close()
				_ = os.Remove(lockPath)
			}
			if adapterRelease != nil {
				adapterRelease()
			}
			if subRelease != nil {
				subRelease()
			}
		}
	}()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return executionStart{}, err
	}
	defer tx.Rollback()
	if err := mockRegistered(ctx, tx, p, project); err != nil {
		return executionStart{}, err
	}
	if err := requireProjectActive(ctx, tx, p, project); err != nil {
		return executionStart{}, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return executionStart{}, err
	}
	// Authorization and project binding are rechecked before a stored receipt
	// is returned, so revocation takes effect immediately.
	if stored, ok, err := readExecutionStartReceipt(ctx, tx, p, project, key, fingerprint); err != nil {
		return executionStart{}, err
	} else if ok {
		return executionStart{Execution: stored}, nil
	}
	t, err := readTask(ctx, tx, p, project, task)
	if err != nil {
		return executionStart{}, err
	}
	if t.Version != request.Version {
		return executionStart{}, ErrConflict
	}
	if t.State != Running {
		return executionStart{}, ErrConflict
	}
	if err := s.checkLease(p, &t, request.LeaseID); err != nil {
		return executionStart{}, err
	}
	if sessionControlHeld(t) {
		return executionStart{}, ErrDenied
	}
	if t.budgetExhausted() {
		return executionStart{}, ErrTaskBudgetExhausted
	}
	if err := s.requireTaskExecutionIdle(ctx, tx, p, project, task); err != nil {
		return executionStart{}, err
	}
	adapter, err := readAdapter(ctx, tx, p, workspace, request.AdapterID)
	if err != nil {
		return executionStart{}, err
	}
	if workspace != slotWorkspace || adapter.Capabilities.MaxConcurrency != adapterLimit || adapter.Capabilities.QueueDepth != adapterDepth {
		return executionStart{}, ErrConflict
	}
	if err := evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionExecutionStart, PolicyEvalContext{
		BudgetCents: t.Budget,
		AdapterKind: adapter.Kind,
	}); err != nil {
		return executionStart{}, err
	}
	if err := checkAdapterAdmissible(adapter, s.now().Unix()); err != nil {
		return executionStart{}, err
	}
	if err := checkAgentExecutionRuntimeInTx(ctx, tx, p.TenantID, workspace, p.ActorID, adapter.ID); err != nil {
		return executionStart{}, err
	}
	if err := checkAgentExecutionRoleInTx(ctx, tx, p.TenantID, workspace, p.ActorID, request.Argv[0]); err != nil {
		return executionStart{}, err
	}
	plan, err := planAdapter(adapter)
	if err != nil {
		return executionStart{}, err
	}
	if !plan.programs[request.Argv[0]] {
		return executionStart{}, ErrDenied
	}
	if plan.kind == AdapterLocal {
		if _, err := secureLocalProgram(plan.local.Root, request.Argv[0]); err != nil {
			return executionStart{}, ErrDenied
		}
		if isDeniedCredentialPath(plan.local.Root, s.secretsDir(), plan.local.RuntimeHome) ||
			isDeniedCredentialPath(request.Argv[0], s.secretsDir(), plan.local.RuntimeHome) {
			return executionStart{}, ErrDenied
		}
		if err := validateExecutionArgv(plan.local.Root, plan.local.RuntimeHome, s.secretsDir(), request.Argv); err != nil {
			return executionStart{}, err
		}
	}
	id, err := newID()
	if err != nil {
		return executionStart{}, err
	}
	_, requestedTimeout, _, err := normalizeExecutionRequest(request)
	if err != nil {
		return executionStart{}, err
	}
	admittedAt := s.now()
	subLimit, timeout, err := reserveSubscriptionAdmissionInTx(ctx, tx, p.TenantID, workspace, project, task, adapter, "execution", id, requestedTimeout, admittedAt)
	if err != nil {
		return executionStart{}, err
	}
	now := admittedAt.Unix()
	pending := Execution{
		ID: id, WorkspaceID: workspace, ProjectID: project, TaskID: task, AdapterID: adapter.ID,
		State: ExecutionRunning, RequestedBy: string(p.Kind) + ":" + p.ActorID, CreatedAt: now, StartedAt: now,
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,error_class,retry_after,usage_json,requested_by,created_at,started_at,finished_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.TenantID, workspace, project, task, adapter.ID, id, ExecutionRunning, 0, "", 0, 0, "", "", 0, "", pending.RequestedBy, now, now, 0); err != nil {
		if isUniqueViolation(err) {
			return executionStart{}, ErrBusy
		}
		return executionStart{}, err
	}
	encoded, err := json.Marshal(pending)
	if err != nil {
		return executionStart{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cc_command(tenant_id, actor_id, actor_kind, idempotency_key, fingerprint, response) VALUES(?,?,?,?,?,?)`, p.TenantID, p.ActorID, p.Kind, key, fingerprint, string(encoded)); err != nil {
		return executionStart{}, err
	}
	// The adapter slot was acquired before the transaction. The subscription
	// slot uses depth=0 and never waits, so it can be reserved here safely.
	if adapter.SubscriptionID != "" {
		subKey := p.TenantID + ":" + workspace + ":" + adapter.SubscriptionID
		var err error
		subRelease, err = s.acquireSubscriptionSlot(ctx, subKey, subLimit)
		if err != nil {
			return executionStart{}, err
		}
	}
	release := func() {
		if held != nil {
			held.close()
		}
		adapterRelease()
		subRelease()
	}
	if err := s.event(ctx, tx, p, project, task, "task.execution_started", t.State, t.Version); err != nil {
		return executionStart{}, err
	}
	if plan.kind == AdapterLocal && s.lifetimeDir != "" {
		// Pre-create and exclusively lock the lifetime file before the
		// execution row becomes visible. Non-container runners and container
		// host wrappers both keep this exact inode locked before starting the
		// child so recovery/reconfirmation never mistakes a pre-start window for
		// a terminated execution.
		held, err = s.prepareLocalLifetimeLock(id, localExecutionUsesContainer(plan.local))
		if err != nil {
			return executionStart{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return executionStart{}, err
	}
	handoff = true
	return executionStart{Execution: pending, Adapter: adapter, Plan: plan, timeout: timeout, release: release, lifetime: held}, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	// Only a uniqueness violation means "another execution owns this slot".
	// Matching every "constraint failed" would turn FK, CHECK and NOT NULL
	// failures into a misleading execution_busy response.
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "constraint failed: unique")
}

func (s *Store) finishExecution(ctx context.Context, p Principal, key string, started executionStart, outcome executionOutcome) (Execution, error) {
	if started.Plan.kind == "" {
		// Replay of an already stored receipt: no work was started this call.
		return started.Execution, nil
	}
	// Persisting the outcome is local bookkeeping: it must not be aborted by a
	// disconnected caller.
	base := context.WithoutCancel(ctx)
	tx, err := s.db.BeginTx(base, nil)
	if err != nil {
		return Execution{}, err
	}
	defer tx.Rollback()
	nowTime := s.now()
	nowUnix := nowTime.Unix()
	contract := evaluateCLIContractOutcome(started.Adapter.CLI, outcome, nowUnix)
	final := started.Execution
	final.State = contract.State
	final.TerminationUnconfirmed = outcome.TerminationUnknown
	final.ExitCode = outcome.ExitCode
	final.Output = outcome.Output
	final.OutputTruncated = outcome.Truncated
	final.Error = contract.Error
	if final.Error == "" {
		final.Error = outcome.Error
	}
	final.ErrorClass = contract.ErrorClass
	final.RetryAfter = contract.RetryAfter
	final.Usage = contract.Usage
	final.DurationMS = outcome.Duration.Milliseconds()
	final.FinishedAt = nowUnix
	var usageJSON string
	if final.Usage != nil {
		encodedUsage, err := json.Marshal(final.Usage)
		if err != nil {
			return Execution{}, err
		}
		usageJSON = string(encodedUsage)
	}
	result, err := tx.ExecContext(base, `UPDATE cc_execution SET state=?, exit_code=?, output=?, output_truncated=?, duration_ms=?, error=?, error_class=?, retry_after=?, usage_json=?, finished_at=?, termination_confirmed=? WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state=?`, final.State, final.ExitCode, final.Output, boolInt(final.OutputTruncated), final.DurationMS, final.Error, final.ErrorClass, final.RetryAfter, usageJSON, final.FinishedAt, boolInt(!outcome.TerminationUnknown), p.TenantID, final.ProjectID, final.TaskID, final.ID, ExecutionRunning)
	if err != nil {
		return Execution{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Execution{}, err
	}
	// Even when cancellation already committed the execution's terminal state,
	// settle its original admission exactly once using the observed outcome.
	// An unknown/crashed outcome retains its conservative reservation.
	if err := settleSubscriptionAdmissionInTx(base, tx, p.TenantID, final.WorkspaceID, started.Adapter.SubscriptionID, "execution", final.ID, contract.Usage, outcome.Duration.Milliseconds(), contract.State == ExecutionQuotaExhausted || contract.State == ExecutionAuthRequired); err != nil {
		return Execution{}, err
	}
	if affected == 0 {
		// A concurrent cancel already recorded a terminal state. Keep it and
		// report what the platform recorded, not what this goroutine observed.
		if !outcome.TerminationUnknown {
			if _, err := tx.ExecContext(base, `UPDATE cc_execution SET termination_confirmed=1 WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state=?`, p.TenantID, final.ProjectID, final.TaskID, final.ID, ExecutionCancelled); err != nil {
				return Execution{}, err
			}
		}
		stored, err := readExecution(base, tx, p, final.ProjectID, final.TaskID, final.ID)
		if err != nil {
			return Execution{}, err
		}
		final = stored
	} else {
		switch {
		case final.State == ExecutionAuthRequired:
			if _, err := tx.ExecContext(base, `UPDATE cc_adapter SET health=?, health_detail=?, health_error_class=?, health_retry_after=?, health_checked_at=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=?`, HealthAuthRequired, healthDetail(final.Error), "auth_required", 0, nowUnix, nowUnix, p.TenantID, final.WorkspaceID, started.Adapter.ID); err != nil {
				return Execution{}, err
			}
			if err := s.governanceEvent(base, tx, p, final.WorkspaceID, started.Adapter.ID, "adapter.auth_required", "human terminal re-login required"); err != nil {
				return Execution{}, err
			}
		case final.State == ExecutionQuotaExhausted:
			if _, err := tx.ExecContext(base, `UPDATE cc_adapter SET health=?, health_detail=?, health_error_class=?, health_retry_after=?, health_checked_at=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=?`, HealthQuotaExhausted, healthDetail(final.Error), final.ErrorClass, final.RetryAfter, nowUnix, nowUnix, p.TenantID, final.WorkspaceID, started.Adapter.ID); err != nil {
				return Execution{}, err
			}
			if err := s.governanceEvent(base, tx, p, final.WorkspaceID, started.Adapter.ID, "adapter.quota_exhausted", fmt.Sprintf("class=%s retry_after=%d", final.ErrorClass, final.RetryAfter)); err != nil {
				return Execution{}, err
			}
		case final.ErrorClass == "version_drift" || final.ErrorClass == "format_drift":
			if _, err := tx.ExecContext(base, `UPDATE cc_adapter SET health=?, health_detail=?, health_error_class=?, health_retry_after=?, health_checked_at=?, updated_at=? WHERE tenant_id=? AND workspace_id=? AND id=?`, HealthUnhealthy, healthDetail(final.Error), final.ErrorClass, 0, nowUnix, nowUnix, p.TenantID, final.WorkspaceID, started.Adapter.ID); err != nil {
				return Execution{}, err
			}
			if err := s.governanceEvent(base, tx, p, final.WorkspaceID, started.Adapter.ID, "adapter.health_checked", string(HealthUnhealthy)); err != nil {
				return Execution{}, err
			}
		}
	}
	encoded, err := json.Marshal(final)
	if err != nil {
		return Execution{}, err
	}
	if _, err := tx.ExecContext(base, `UPDATE cc_command SET response=? WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, string(encoded), p.TenantID, p.ActorID, p.Kind, key); err != nil {
		return Execution{}, err
	}
	t, err := readTask(base, tx, p, final.ProjectID, final.TaskID)
	if err != nil {
		return Execution{}, err
	}
	if err := s.event(base, tx, p, final.ProjectID, final.TaskID, executionEventType(final.State), t.State, t.Version); err != nil {
		return Execution{}, err
	}
	if err := tx.Commit(); err != nil {
		return Execution{}, err
	}
	if started.Plan.kind == AdapterLocal && !final.TerminationUnconfirmed && s.lifetimeDir != "" {
		if started.lifetime != nil {
			started.lifetime.close()
		}
		_ = os.Remove(s.localExecutionLockPath(final.ID, started.Plan.local))
	}
	return final, nil
}

func executionEventType(state ExecutionState) string {
	switch state {
	case ExecutionSucceeded:
		return "task.execution_succeeded"
	case ExecutionFailed:
		return "task.execution_failed"
	case ExecutionCancelled:
		return "task.execution_cancelled"
	case ExecutionTimedOut:
		return "task.execution_timed_out"
	case ExecutionQuotaExhausted:
		return "task.execution_quota_exhausted"
	case ExecutionAuthRequired:
		return "task.execution_auth_required"
	default:
		return "task.execution_started"
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// CancelExecution marks the named execution terminal before signaling the
// in-process runner, so cancellation survives a runner that has not started yet
// or has already crashed. The idempotency key is bound to the target request in
// cc_command: replaying the same key and request returns the persisted receipt
// without side effects, while a different target or payload returns ErrConflict.
func (s *Store) CancelExecution(ctx context.Context, p Principal, key, project, task, id string, in CancelExecution) (Execution, error) {
	if !validID(project) || !validID(task) || !validID(id) || !validText(key, 200) {
		return Execution{}, ErrInvalid
	}
	if p.Kind != Human && p.Kind != Mock {
		return Execution{}, ErrDenied
	}
	lease := in.LeaseID
	if p.Kind == Mock && !validID(lease) {
		return Execution{}, ErrInvalid
	}
	payload := struct {
		Project, Task, Execution string
		Request                  CancelExecution
	}{project, task, id, in}
	var t Task
	var wasRunning bool
	// Reuse the command transaction for both access checks and receipt binding.
	// A replay still requires current membership, but a now-expired lease must
	// not turn a previously authorized read of the same receipt into a new write.
	stored, replay, err := mutateReplay(ctx, s, p, key, "execution.cancel", payload, func(tx *sql.Tx) error {
		var err error
		t, err = readTask(ctx, tx, p, project, task)
		if err != nil {
			return err
		}
		if p.Kind == Mock {
			return mockRegistered(ctx, tx, p, project)
		}
		return requireProject(ctx, tx, p, project, writePermission)
	}, func(tx *sql.Tx) (Execution, error) {
		if p.Kind == Mock {
			if err := s.checkLease(p, &t, lease); err != nil {
				return Execution{}, err
			}
		}
		execution, err := readExecution(ctx, tx, p, project, task, id)
		if err != nil || execution.State != ExecutionRunning {
			return execution, err
		}
		wasRunning = true
		now := s.now().Unix()
		reason := "cancelled by " + string(p.Kind) + ":" + p.ActorID
		if _, err := tx.ExecContext(ctx, `UPDATE cc_execution SET state=?, error=?, finished_at=?, termination_confirmed=0
WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state=?`,
			ExecutionCancelled, reason, now, p.TenantID, project, task, id, ExecutionRunning); err != nil {
			return Execution{}, err
		}
		if err := s.event(ctx, tx, p, project, task, "task.execution_cancel_requested", t.State, t.Version); err != nil {
			return Execution{}, err
		}
		// A crash or duplicate request before the runner drains must see the
		// cancellation as pending, never as proof that the process has exited.
		execution.State, execution.Error, execution.FinishedAt = ExecutionCancelled, reason, now
		execution.TerminationUnconfirmed = true
		return execution, nil
	})
	if err != nil || replay || !stored.TerminationUnconfirmed {
		return stored, err
	}

	final, err := func() (Execution, error) {
		s.signalExecution(id)
		// Give the runner a bounded opportunity to stop and settle; the recorded
		// state is already terminal even if the process needs longer to exit.
		s.waitExecution(id, 10*time.Second)
		// The cancellation has already committed. A client disconnect must not turn
		// that success into an error, so read back with a detached bounded context.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		readTx, err := s.db.BeginTx(readCtx, nil)
		if err != nil {
			return Execution{}, err
		}
		defer readTx.Rollback()
		current, err := readExecution(readCtx, readTx, p, project, task, id)
		if err != nil {
			return Execution{}, err
		}
		adapter, err := readAdapter(readCtx, readTx, p, current.WorkspaceID, current.AdapterID)
		if err != nil {
			return Execution{}, err
		}
		if err := readTx.Commit(); err != nil {
			return Execution{}, err
		}
		if !current.TerminationUnconfirmed {
			return current, nil
		}
		confirmed := false
		switch {
		case adapter.Kind == AdapterRemote:
			confirmCtx, cancelConfirm := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			confirmed = s.confirmRemoteTermination(confirmCtx, p.TenantID, current, adapter)
			cancelConfirm()
		case adapter.Kind == AdapterLocal && adapter.Local != nil && localExecutionUsesContainer(adapter.Local):
			if !wasRunning {
				confirmCtx, cancelConfirm := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
				confirmed = s.confirmContainerTermination(confirmCtx, current, adapter)
				cancelConfirm()
			}
		case adapter.Kind == AdapterLocal && adapter.Local != nil:
			// Non-container local termination is proven by the OS lifetime lock,
			// regardless of whether the runner was seen by this Store.
			confirmed = s.confirmLocalNonContainerTermination(ctx, p.TenantID, current.ID)
		case adapter.Kind == AdapterSSH && adapter.SSH != nil:
			if current.State == ExecutionFailed && current.ExitCode > 0 {
				// Positive exit status comes only from *ssh.ExitError: the remote
				// command exited. Do not depend on surviving pidfile/nonces left by
				// normal cleanup to re-confirm an already-exited remote process.
				confirmed = true
			} else if !wasRunning {
				confirmCtx, cancelConfirm := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				confirmed = s.confirmSSHTermination(confirmCtx, p.TenantID, current, adapter)
				cancelConfirm()
			}
		}
		if confirmed {
			// Use a fresh detached budget so a near-expired read/confirm context
			// cannot roll back a proven termination confirmation.
			writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, err := s.db.ExecContext(writeCtx, `UPDATE cc_execution SET termination_confirmed=1 WHERE tenant_id=? AND project_id=? AND task_id=? AND id=? AND state<>?`, p.TenantID, project, task, id, ExecutionRunning)
			cancelWrite()
			if err != nil {
				return Execution{}, err
			}
			current.TerminationUnconfirmed = false
		}
		return current, nil
	}()
	if err != nil {
		// The initial committed cancelled snapshot remains as a truthful receipt.
		return Execution{}, err
	}

	// Persist the settled execution back into the receipt (finishExecution
	// precedent) so later replays return the final result including termination
	// confirmation, rather than the intermediate pre-wait snapshot.
	fingerprint, err := commandFingerprint("execution.cancel", payload)
	if err != nil {
		return Execution{}, err
	}
	encodedFinal, err := json.Marshal(final)
	if err != nil {
		return Execution{}, err
	}
	receiptCtx, cancelReceipt := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelReceipt()
	if _, err := s.db.ExecContext(receiptCtx, `UPDATE cc_command SET response=? WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=? AND fingerprint=?`, string(encodedFinal), p.TenantID, p.ActorID, p.Kind, key, fingerprint); err != nil {
		return Execution{}, err
	}
	return final, nil
}

// Executions lists the recorded execution history of one task for humans with
// read permission. Output is stored evidence and is not re-executed by reads.
// ExecutionOutput is a resumable read of one execution's bounded output. It is
// a pure read: no execution state changes and no work is restarted.
type ExecutionOutput struct {
	ExecutionID string         `json:"execution_id"`
	State       ExecutionState `json:"state"`
	Offset      int            `json:"offset"`
	NextOffset  int            `json:"next_offset"`
	Chunk       string         `json:"chunk"`
	Truncated   bool           `json:"truncated"`
	Finished    bool           `json:"finished"`
}

const executionOutputChunk = 16 << 10

// ReadExecutionOutput returns one bounded chunk after a byte offset. The
// offset is echoed and bounded so a client can resume after a disconnect or a
// process restart without refetching or duplicating earlier output.
func (s *Store) ReadExecutionOutput(ctx context.Context, p Principal, project, task, id string, after int) (ExecutionOutput, error) {
	if !validID(project) || !validID(task) || !validID(id) || after < 0 {
		return ExecutionOutput{}, ErrInvalid
	}
	items, err := s.Executions(ctx, p, project, task)
	if err != nil {
		return ExecutionOutput{}, err
	}
	for _, item := range items {
		if item.ID != id {
			continue
		}
		total := len(item.Output)
		if after > total {
			return ExecutionOutput{}, ErrInvalid
		}
		end := after + executionOutputChunk
		if end > total {
			end = total
		}
		return ExecutionOutput{
			ExecutionID: id, State: item.State, Offset: after, NextOffset: end,
			Chunk: item.Output[after:end], Truncated: item.OutputTruncated,
			Finished: item.State != ExecutionRunning && end == total,
		}, nil
	}
	return ExecutionOutput{}, ErrNotFound
}

const MaxExecutionList = 200

func (s *Store) Executions(ctx context.Context, p Principal, project, task string) ([]Execution, error) {
	page, err := s.ExecutionsPage(ctx, p, project, task, "", MaxExecutionList)
	return page.Executions, err
}

func (s *Store) ExecutionsPage(ctx context.Context, p Principal, project, task, after string, limit int) (ExecutionPage, error) {
	if err := authorize(p, Human); err != nil {
		return ExecutionPage{}, err
	}
	if !validID(project) || !validID(task) || (after != "" && !validID(after)) {
		return ExecutionPage{}, ErrInvalid
	}
	if limit == 0 {
		limit = MaxExecutionList
	}
	if limit < 1 || limit > MaxExecutionList {
		return ExecutionPage{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ExecutionPage{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return ExecutionPage{}, err
	}
	if _, err := readTask(ctx, tx, p, project, task); err != nil {
		return ExecutionPage{}, err
	}
	query := `SELECT ` + executionColumns() + ` FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=?`
	args := []any{p.TenantID, project, task}
	if after != "" {
		var afterCreated int64
		err := tx.QueryRowContext(ctx, `SELECT created_at FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? AND id=?`, p.TenantID, project, task, after).Scan(&afterCreated)
		if errors.Is(err, sql.ErrNoRows) {
			return ExecutionPage{}, ErrNotFound
		}
		if err != nil {
			return ExecutionPage{}, err
		}
		query += ` AND (created_at > ? OR (created_at = ? AND id > ?))`
		args = append(args, afterCreated, afterCreated, after)
	}
	query += ` ORDER BY created_at, id LIMIT ?`
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return ExecutionPage{}, err
	}
	defer rows.Close()
	result := make([]Execution, 0, limit)
	for rows.Next() {
		execution, err := scanExecution(rows)
		if err != nil {
			return ExecutionPage{}, err
		}
		result = append(result, execution)
	}
	if err := rows.Err(); err != nil {
		return ExecutionPage{}, err
	}
	page := ExecutionPage{Executions: result}
	if len(result) > limit {
		page.Executions = result[:limit]
		page.NextAfter = page.Executions[len(page.Executions)-1].ID
		page.Truncated = true
	}
	return page, nil
}

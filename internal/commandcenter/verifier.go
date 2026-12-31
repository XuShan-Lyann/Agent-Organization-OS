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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxVerifierTerms = 16

// Only a committed check can decide the gate. Receipt replay never changes
// sequence, and the same bytes in a later revision require a fresh check.
func latestPassingVerification(ctx context.Context, tx *sql.Tx, tenant string, task Task) (*RecoveryVerificationRef, error) {
	var id string
	var passed bool
	err := tx.QueryRowContext(ctx, `SELECT id,passed FROM cc_verification_record
 WHERE tenant_id=? AND project_id=? AND task_id=? AND artifact_version=? AND artifact_hash=?
 ORDER BY sequence DESC LIMIT 1`, tenant, task.ProjectID, task.ID, task.ArtifactVersion, task.ArtifactHash).Scan(&id, &passed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !passed {
		return nil, nil
	}
	return &RecoveryVerificationRef{VerificationID: id, ArtifactVersion: task.ArtifactVersion, ArtifactHash: task.ArtifactHash, Passed: true}, nil
}

func verifierExitMatches(outcome executionOutcome, expected int) bool {
	if outcome.TerminationUnknown || outcome.ExitCode != expected {
		return false
	}
	if outcome.State == ExecutionSucceeded {
		return true
	}
	// A transport failure must never impersonate an expected process exit.
	return outcome.State == ExecutionFailed && expected > 0 && outcome.processExited
}

func normalizeVerifierSpec(in VerifierSpec) (VerifierSpec, string, error) {
	out := VerifierSpec{
		RequireArtifactContent: in.RequireArtifactContent,
		MinArtifactBytes:       in.MinArtifactBytes,
	}
	if out.MinArtifactBytes < 0 || out.MinArtifactBytes > MaxArtifactContentBytes {
		return VerifierSpec{}, "", ErrInvalid
	}
	if out.MinArtifactBytes > 0 {
		out.RequireArtifactContent = true
	}
	if len(in.RequiredEvidenceTerms) > maxVerifierTerms {
		return VerifierSpec{}, "", ErrInvalid
	}
	for _, term := range in.RequiredEvidenceTerms {
		if !validText(term, 200) {
			return VerifierSpec{}, "", ErrInvalid
		}
		out.RequiredEvidenceTerms = append(out.RequiredEvidenceTerms, term)
	}
	if in.AdapterCheck != nil {
		check := *in.AdapterCheck
		check.AdapterID = strings.TrimSpace(check.AdapterID)
		if !validID(check.AdapterID) {
			return VerifierSpec{}, "", ErrInvalid
		}
		if len(check.Argv) == 0 || len(check.Argv) > maxArgvElements {
			return VerifierSpec{}, "", ErrInvalid
		}
		totalArgvBytes := 0
		argv := make([]string, len(check.Argv))
		for i, arg := range check.Argv {
			if arg == "" || len(arg) > maxArgvElementBytes || strings.ContainsRune(arg, 0) {
				return VerifierSpec{}, "", ErrInvalid
			}
			totalArgvBytes += len(arg)
			argv[i] = arg
		}
		if totalArgvBytes > maxArgvTotalBytes {
			return VerifierSpec{}, "", ErrInvalid
		}
		check.Argv = argv
		if check.TimeoutSeconds != 0 && (check.TimeoutSeconds < 1 || check.TimeoutSeconds > int64(maxExecutionTimeout/time.Second)) {
			return VerifierSpec{}, "", ErrInvalid
		}
		if check.MaxOutputBytes != 0 && (check.MaxOutputBytes < minExecutionOutput || check.MaxOutputBytes > maxExecutionOutput) {
			return VerifierSpec{}, "", ErrInvalid
		}
		if check.ExpectedExitCode < 0 || check.ExpectedExitCode > 255 {
			return VerifierSpec{}, "", ErrInvalid
		}
		if len(check.RequiredOutputTerms) > maxVerifierTerms {
			return VerifierSpec{}, "", ErrInvalid
		}
		var outTerms []string
		for _, term := range check.RequiredOutputTerms {
			if !validText(term, 200) {
				return VerifierSpec{}, "", ErrInvalid
			}
			outTerms = append(outTerms, term)
		}
		check.RequiredOutputTerms = outTerms
		out.AdapterCheck = &check
	}
	if !out.RequireArtifactContent && out.MinArtifactBytes == 0 && len(out.RequiredEvidenceTerms) == 0 && out.AdapterCheck == nil {
		return VerifierSpec{}, "", ErrInvalid
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return VerifierSpec{}, "", err
	}
	return out, string(encoded), nil
}

func verifierBounds(check *VerifierAdapterCheck) (time.Duration, int64) {
	timeout := 30 * time.Second
	if check.TimeoutSeconds != 0 {
		timeout = time.Duration(check.TimeoutSeconds) * time.Second
	}
	maxOutput := int64(16 << 10)
	if check.MaxOutputBytes != 0 {
		maxOutput = check.MaxOutputBytes
	}
	return timeout, maxOutput
}

func requireProjectVerifier(ctx context.Context, tx *sql.Tx, p Principal, project string) (WorkspaceRole, string, error) {
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return RoleNone, "", err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		if errors.Is(err, ErrNotFound) && o.OwnerID != p.ActorID {
			return RoleNone, "", ErrDenied
		}
		return RoleNone, "", err
	}
	role, err := workspaceRole(ctx, tx, p, workspace)
	if err != nil {
		return RoleNone, "", err
	}
	if !roleAllows(role, reviewPermission) && !roleAllows(role, writePermission) {
		return RoleNone, "", ErrDenied
	}
	return role, workspace, nil
}

func readTaskVerifier(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) (*VerifierSpec, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT spec_json FROM cc_task_verifier WHERE tenant_id=? AND project_id=? AND task_id=?`, p.TenantID, project, taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var spec VerifierSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func attachTaskVerifiers(ctx context.Context, tx *sql.Tx, p Principal, project string, tasks []Task) error {
	if len(tasks) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT task_id,spec_json FROM cc_task_verifier WHERE tenant_id=? AND project_id=?`, p.TenantID, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	specs := make(map[string]*VerifierSpec)
	for rows.Next() {
		var taskID, raw string
		if err := rows.Scan(&taskID, &raw); err != nil {
			return err
		}
		var spec VerifierSpec
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			return err
		}
		specs[taskID] = &spec
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range tasks {
		if spec, ok := specs[tasks[i].ID]; ok {
			tasks[i].Verifier = spec
		}
	}
	return nil
}

func validateVerifierAdapter(ctx context.Context, tx *sql.Tx, p Principal, workspace string, check *VerifierAdapterCheck) error {
	adapter, err := readAdapter(ctx, tx, p, workspace, check.AdapterID)
	if err != nil {
		return err
	}
	if !adapter.Enabled {
		return ErrConflict
	}
	plan, err := planAdapter(adapter)
	if err != nil {
		return err
	}
	if !plan.programs[check.Argv[0]] {
		return ErrDenied
	}
	return nil
}

type pendingVerificationReceipt struct {
	PendingVerificationID string `json:"pending_verification_id,omitempty"`
}

func decodeVerificationCommandReceipt(storedHash, fingerprint, response string) (VerificationRecord, string, error) {
	if storedHash != fingerprint {
		return VerificationRecord{}, "", ErrConflict
	}
	var pending pendingVerificationReceipt
	if err := json.Unmarshal([]byte(response), &pending); err == nil && pending.PendingVerificationID != "" {
		return VerificationRecord{}, pending.PendingVerificationID, nil
	}
	var rec VerificationRecord
	if err := json.Unmarshal([]byte(response), &rec); err != nil {
		return VerificationRecord{}, "", err
	}
	if rec.ID == "" || rec.Sequence <= 0 {
		return VerificationRecord{}, "", ErrConflict
	}
	return rec, "", nil
}

func (s *Store) registerInFlightVerification(verifID string) func() {
	ch := make(chan struct{})
	s.mu.Lock()
	if s.verifying == nil {
		s.verifying = make(map[string]chan struct{})
	}
	s.verifying[verifID] = ch
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.verifying[verifID] == ch {
				delete(s.verifying, verifID)
			}
			s.mu.Unlock()
			close(ch)
		})
	}
}

func (s *Store) lookupInFlightVerification(verifID string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.verifying[verifID]
}

// readOrWaitVerificationReceipt checks cc_command for an existing verification
// receipt or an in-flight pending reservation while re-checking current access.
// Finalized records are returned only after re-authorizing in a fresh
// transaction; interrupted or crashed pending reservations fail closed with
// ErrConflict so external adapter checks never auto-replay on the same key.
func (s *Store) readOrWaitVerificationReceipt(ctx context.Context, p Principal, project, key, fingerprint string) (VerificationRecord, bool, error) {
	readOnce := func() (VerificationRecord, string, bool, error) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return VerificationRecord{}, "", false, err
		}
		defer tx.Rollback()
		if _, _, err := requireProjectVerifier(ctx, tx, p, project); err != nil {
			return VerificationRecord{}, "", false, err
		}
		if err := requireProjectOpen(ctx, tx, p, project); err != nil {
			return VerificationRecord{}, "", false, err
		}
		var storedHash, response string
		err = tx.QueryRowContext(ctx, `SELECT fingerprint, response FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, p.TenantID, p.ActorID, p.Kind, key).Scan(&storedHash, &response)
		if errors.Is(err, sql.ErrNoRows) {
			return VerificationRecord{}, "", false, nil
		}
		if err != nil {
			return VerificationRecord{}, "", false, err
		}
		rec, pendingID, err := decodeVerificationCommandReceipt(storedHash, fingerprint, response)
		if err != nil {
			return VerificationRecord{}, "", false, err
		}
		return rec, pendingID, true, nil
	}
	rec, pendingID, found, err := readOnce()
	if err != nil || !found {
		return VerificationRecord{}, false, err
	}
	if pendingID == "" {
		return rec, true, nil
	}
	if waitCh := s.lookupInFlightVerification(pendingID); waitCh != nil {
		select {
		case <-waitCh:
		case <-ctx.Done():
			return VerificationRecord{}, false, ctx.Err()
		case <-s.done:
			return VerificationRecord{}, false, ErrConflict
		}
	}
	rec2, pendingID2, found2, err2 := readOnce()
	if err2 != nil {
		return VerificationRecord{}, false, err2
	}
	if !found2 || pendingID2 != "" {
		return VerificationRecord{}, false, ErrConflict
	}
	return rec2, true, nil
}

// verifierAdapterCheckTarget resolves the adapter used by an AdapterCheck in
// a short transaction. It lets VerifyTask acquire the queue slot before any
// transaction holds the single SQLite connection.
func (s *Store) verifierAdapterCheckTarget(ctx context.Context, p Principal, project, id string, in VerifyTaskInput) (string, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	_, workspace, err := requireProjectVerifier(ctx, tx, p, project)
	if err != nil {
		return "", "", err
	}
	t, err := readTask(ctx, tx, p, project, id)
	if err != nil {
		return "", "", err
	}
	if t.State != AwaitingReview || t.Version != in.Version || t.ArtifactVersion != in.ArtifactVersion || t.ArtifactHash != in.ArtifactHash {
		return "", "", ErrConflict
	}
	spec, err := readTaskVerifier(ctx, tx, p, project, id)
	if err != nil {
		return "", "", err
	}
	if spec == nil || spec.AdapterCheck == nil || t.budgetExhausted() {
		return "", "", nil
	}
	return workspace, spec.AdapterCheck.AdapterID, nil
}

// VerifyTask runs the task's immutable verifier specification against the
// submitted artifact version and hash, persisting an immutable verification
// record and event. Any rule or adapter check runs only after authorization,
// version matching and idempotency checks pass.
func (s *Store) VerifyTask(ctx context.Context, p Principal, key, project, id string, in VerifyTaskInput) (VerificationRecord, error) {
	if err := authorize(p, Human); err != nil {
		return VerificationRecord{}, err
	}
	if !validID(project) || !validID(id) || !validText(key, 200) || in.Version <= 0 || in.ArtifactVersion <= 0 || in.ArtifactVersion > MaxArtifactVersions || !validHash(in.ArtifactHash) {
		return VerificationRecord{}, ErrInvalid
	}
	payload := struct {
		Project string
		Task    string
		Input   VerifyTaskInput
	}{project, id, in}
	fingerprint, err := commandFingerprint("task.verify", payload)
	if err != nil {
		return VerificationRecord{}, err
	}

	if stored, ok, err := s.readOrWaitVerificationReceipt(ctx, p, project, key, fingerprint); err != nil {
		return VerificationRecord{}, err
	} else if ok {
		return stored, nil
	}

	// Phase 1: check authorization, idempotent replay, task/artifact state and
	// deterministic rule checks inside a short transaction. If an adapter check
	// is required and rules passed, persist an in-flight cc_command reservation
	// and acquire the subscription slot before committing and exiting the
	// transaction (never holding the SQLite pool while the adapter runs).
	type precheck struct {
		replayed       bool
		waitPendingID  string
		stored         VerificationRecord
		workspace      string
		spec           *VerifierSpec
		checks         []VerificationCheckResult
		rulesPassed    bool
		adapter        Adapter
		plan           adapterPlan
		release        func()
		finishInFlight func()
		runID          string
		timeout        time.Duration
	}

	// A bounded adapter queue wait must not hold the single SQLite connection.
	// Resolve the target and acquire the slot before the precheck transaction;
	// the transaction re-checks the adapter config and rejects stale limits.
	preWorkspace, preAdapterID, targetErr := s.verifierAdapterCheckTarget(ctx, p, project, id, in)
	preLimit, preDepth := 0, 0
	adapterRelease := func() {}
	handoff := false
	if targetErr == nil && preAdapterID != "" {
		var err error
		var slotWorkspace string
		slotWorkspace, preLimit, preDepth, err = s.adapterSlotLimits(ctx, p, project, preAdapterID)
		if err == nil {
			if slotWorkspace != preWorkspace {
				return VerificationRecord{}, ErrConflict
			}
			adapterRelease, err = s.acquireAdapterSlot(ctx, p.TenantID, preWorkspace, preAdapterID, preLimit, preDepth)
		}
		if err != nil {
			if errors.Is(err, ErrBusy) {
				if stored, ok, rErr := s.readOrWaitVerificationReceipt(ctx, p, project, key, fingerprint); rErr != nil {
					return VerificationRecord{}, rErr
				} else if ok {
					return stored, nil
				}
			}
			return VerificationRecord{}, err
		}
	}
	defer func() {
		if !handoff && adapterRelease != nil {
			adapterRelease()
		}
	}()

	prep, err := func() (precheck, error) {
		var phase1Locks localTerminationLocks
		defer phase1Locks.close()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return precheck{}, err
		}
		defer tx.Rollback()
		_, workspace, err := requireProjectVerifier(ctx, tx, p, project)
		if err != nil {
			return precheck{}, err
		}
		if err := requireProjectOpen(ctx, tx, p, project); err != nil {
			return precheck{}, err
		}
		var storedHash, response string
		err = tx.QueryRowContext(ctx, `SELECT fingerprint, response FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, p.TenantID, p.ActorID, p.Kind, key).Scan(&storedHash, &response)
		if err == nil {
			rec, pendingID, decErr := decodeVerificationCommandReceipt(storedHash, fingerprint, response)
			if decErr != nil {
				return precheck{}, decErr
			}
			if pendingID != "" {
				return precheck{waitPendingID: pendingID}, nil
			}
			return precheck{replayed: true, stored: rec}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return precheck{}, err
		}
		t, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return precheck{}, err
		}
		if t.State != AwaitingReview || t.Version != in.Version || t.ArtifactVersion != in.ArtifactVersion || t.ArtifactHash != in.ArtifactHash {
			return precheck{}, ErrConflict
		}
		spec, err := readTaskVerifier(ctx, tx, p, project, id)
		if err != nil {
			return precheck{}, err
		}
		if spec == nil {
			return precheck{}, ErrConflict
		}
		checks, rulesPassed, err := s.evaluateVerifierRules(ctx, tx, p, project, id, in, spec)
		if err != nil {
			return precheck{}, err
		}
		out := precheck{
			workspace:   workspace,
			spec:        spec,
			checks:      checks,
			rulesPassed: rulesPassed,
		}
		if spec.AdapterCheck != nil && rulesPassed {
			// Pure checks may still examine completed work. Do not reserve a
			// subscription or run a new external program without task funds.
			if t.budgetExhausted() {
				return precheck{}, ErrTaskBudgetExhausted
			}
			if err := s.stageLocalTerminations(ctx, tx, &phase1Locks, p.TenantID, project, id); err != nil {
				return precheck{}, err
			}
			if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
				return precheck{}, err
			}
			adapter, err := readAdapter(ctx, tx, p, workspace, spec.AdapterCheck.AdapterID)
			if err != nil {
				return precheck{}, err
			}
			if workspace != preWorkspace || adapter.ID != preAdapterID || adapter.Capabilities.MaxConcurrency != preLimit || adapter.Capabilities.QueueDepth != preDepth {
				return precheck{}, ErrConflict
			}
			if err := checkAdapterAdmissible(adapter, s.now().Unix()); err != nil {
				return precheck{}, err
			}
			plan, err := planAdapter(adapter)
			if err != nil {
				return precheck{}, err
			}
			if !plan.programs[spec.AdapterCheck.Argv[0]] {
				return precheck{}, ErrDenied
			}
			if plan.kind == AdapterLocal {
				if _, err := secureLocalProgram(plan.local.Root, spec.AdapterCheck.Argv[0]); err != nil {
					return precheck{}, ErrDenied
				}
				if err := validateExecutionArgv(plan.local.Root, plan.local.RuntimeHome, s.secretsDir(), spec.AdapterCheck.Argv); err != nil {
					return precheck{}, ErrDenied
				}
			}
			if err := evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionExecutionStart, PolicyEvalContext{
				BudgetCents: t.Budget,
				AdapterKind: adapter.Kind,
			}); err != nil {
				return precheck{}, err
			}
			verifID, err := newID()
			if err != nil {
				return precheck{}, err
			}
			subRelease := func() {}
			out.timeout, _ = verifierBounds(spec.AdapterCheck)
			subHandoff := false
			defer func() {
				if !subHandoff && subRelease != nil {
					subRelease()
				}
			}()
			if adapter.SubscriptionID != "" {
				subLimit, timeout, err := reserveSubscriptionAdmissionInTx(ctx, tx, p.TenantID, workspace, project, id, adapter, "verification", verifID, out.timeout, s.now())
				if err != nil {
					return precheck{}, err
				}
				out.timeout = timeout
				subRelease, err = s.acquireSubscriptionSlot(ctx, p.TenantID+":"+workspace+":"+adapter.SubscriptionID, subLimit)
				if err != nil {
					return precheck{}, err
				}
			}
			pendingBytes, err := json.Marshal(pendingVerificationReceipt{PendingVerificationID: verifID})
			if err != nil {
				return precheck{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_command(tenant_id, actor_id, actor_kind, idempotency_key, fingerprint, response) VALUES(?,?,?,?,?,?)`,
				p.TenantID, p.ActorID, p.Kind, key, fingerprint, string(pendingBytes)); err != nil {
				return precheck{}, err
			}
			finishInFlight := s.registerInFlightVerification(verifID)
			if err := tx.Commit(); err != nil {
				finishInFlight()
				return precheck{}, err
			}
			phase1Locks.committed = true
			out.adapter = adapter
			out.plan = plan
			out.release = func() {
				adapterRelease()
				subRelease()
			}
			out.finishInFlight = finishInFlight
			subHandoff = true
			out.runID = verifID
		}
		return out, nil
	}()
	if err != nil {
		return VerificationRecord{}, err
	}
	if prep.replayed {
		return prep.stored, nil
	}
	if prep.waitPendingID != "" {
		// Release any acquired adapter slot before waiting on the in-flight run.
		if adapterRelease != nil {
			adapterRelease()
			adapterRelease = nil
		}
		stored, ok, wErr := s.readOrWaitVerificationReceipt(ctx, p, project, key, fingerprint)
		if wErr != nil {
			return VerificationRecord{}, wErr
		}
		if !ok {
			return VerificationRecord{}, ErrConflict
		}
		return stored, nil
	}
	// Register finishInFlight before release so LIFO defers free adapter and
	// subscription slots before waking coalesced same-key waiters.
	if prep.finishInFlight != nil {
		defer prep.finishInFlight()
	}
	if prep.release != nil {
		handoff = true
		defer prep.release()
	}

	var outcome executionOutcome
	hasOutcome := false
	checks := append([]VerificationCheckResult(nil), prep.checks...)
	passed := prep.rulesPassed
	if prep.spec.AdapterCheck != nil && prep.rulesPassed {
		timeout, maxOutput := verifierBounds(prep.spec.AdapterCheck)
		timeout = min(timeout, prep.timeout)
		scope := SecretScope{TenantID: p.TenantID, WorkspaceID: prep.workspace, ActorID: p.ActorID}
		outcome = s.runVerifierPlan(context.WithoutCancel(ctx), scope, "verify-"+prep.runID, prep.plan, prep.spec.AdapterCheck.AdapterID, prep.spec.AdapterCheck.Argv, timeout, maxOutput)
		hasOutcome = true
		// A completed adapter check consumed its subscription even if the
		// subsequent verification commit is rejected (e.g. stale artifact).
		// Settle the authenticated admission, not an untrusted state claim.
		if prep.adapter.SubscriptionID != "" {
			if err := s.settleVerifierSubscription(ctx, p, prep.workspace, prep.adapter.SubscriptionID, prep.runID, outcome.Duration.Milliseconds()); err != nil {
				return VerificationRecord{}, err
			}
		}
		adapterOK := verifierExitMatches(outcome, prep.spec.AdapterCheck.ExpectedExitCode)
		detail := fmt.Sprintf("state=%s exit_code=%d expected=%d", outcome.State, outcome.ExitCode, prep.spec.AdapterCheck.ExpectedExitCode)
		if outcome.Error != "" {
			detail += " (" + outcome.Error + ")"
		}
		checks = append(checks, VerificationCheckResult{
			Name:   "adapter_check",
			Passed: adapterOK,
			Detail: detail,
		})
		if !adapterOK {
			passed = false
		}
		if len(prep.spec.AdapterCheck.RequiredOutputTerms) > 0 {
			var missing []string
			for _, term := range prep.spec.AdapterCheck.RequiredOutputTerms {
				if !strings.Contains(outcome.Output, term) {
					missing = append(missing, term)
				}
			}
			termsOK := len(missing) == 0
			termDetail := "all required output terms matched"
			if !termsOK {
				termDetail = "missing output terms: " + strings.Join(missing, ", ")
			}
			checks = append(checks, VerificationCheckResult{
				Name:   "adapter_output_terms",
				Passed: termsOK,
				Detail: termDetail,
			})
			if !termsOK {
				passed = false
			}
		}
	}

	// Phase 2: commit the immutable verification record, event and receipt.
	phase2Ctx := ctx
	if prep.runID != "" {
		var cancelCommit context.CancelFunc
		phase2Ctx, cancelCommit = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancelCommit()
	}
	var phase2Locks localTerminationLocks
	defer phase2Locks.close()
	tx, err := s.db.BeginTx(phase2Ctx, nil)
	if err != nil {
		return VerificationRecord{}, err
	}
	defer tx.Rollback()
	if _, _, err := requireProjectVerifier(phase2Ctx, tx, p, project); err != nil {
		return VerificationRecord{}, err
	}
	if err := requireProjectOpen(phase2Ctx, tx, p, project); err != nil {
		return VerificationRecord{}, err
	}
	var storedHash, response string
	err = tx.QueryRowContext(phase2Ctx, `SELECT fingerprint, response FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, p.TenantID, p.ActorID, p.Kind, key).Scan(&storedHash, &response)
	if prep.runID != "" {
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return VerificationRecord{}, ErrConflict
			}
			return VerificationRecord{}, err
		}
		_, pendingID, decErr := decodeVerificationCommandReceipt(storedHash, fingerprint, response)
		if decErr != nil {
			return VerificationRecord{}, decErr
		}
		if pendingID != prep.runID {
			return VerificationRecord{}, ErrConflict
		}
	} else if err == nil {
		rec, pendingID, decErr := decodeVerificationCommandReceipt(storedHash, fingerprint, response)
		if decErr != nil {
			return VerificationRecord{}, decErr
		}
		if pendingID != "" {
			return VerificationRecord{}, ErrConflict
		}
		return rec, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return VerificationRecord{}, err
	}
	if err := s.stageLocalTerminations(phase2Ctx, tx, &phase2Locks, p.TenantID, project, id); err != nil {
		return VerificationRecord{}, err
	}
	if err := s.requireTaskExecutionIdle(phase2Ctx, tx, p, project, id); err != nil {
		return VerificationRecord{}, err
	}
	t, err := readTask(phase2Ctx, tx, p, project, id)
	if err != nil {
		return VerificationRecord{}, err
	}
	if t.State != AwaitingReview || t.Version != in.Version || t.ArtifactVersion != in.ArtifactVersion || t.ArtifactHash != in.ArtifactHash {
		return VerificationRecord{}, ErrConflict
	}
	if hasOutcome {
		currentAdapter, err := readAdapter(phase2Ctx, tx, p, prep.workspace, prep.spec.AdapterCheck.AdapterID)
		if err != nil {
			return VerificationRecord{}, err
		}
		if !currentAdapter.Enabled || outcome.State == ExecutionCancelled {
			return VerificationRecord{}, ErrConflict
		}
	}

	verifID := prep.runID
	if verifID == "" {
		verifID, err = newID()
		if err != nil {
			return VerificationRecord{}, err
		}
	}
	checksJSON, err := json.Marshal(checks)
	if err != nil {
		return VerificationRecord{}, err
	}
	summary := summarizeVerification(checks, passed)
	now := s.now().Unix()
	record := VerificationRecord{
		ID:              verifID,
		TaskVersion:     t.Version,
		ArtifactVersion: in.ArtifactVersion,
		ArtifactHash:    in.ArtifactHash,
		VerifierActor:   p.ActorID,
		Passed:          passed,
		Summary:         summary,
		Checks:          checks,
		CreatedAt:       now,
	}
	if hasOutcome {
		record.AdapterID = prep.spec.AdapterCheck.AdapterID
		record.ExitCode = outcome.ExitCode
		record.Output = outcome.Output
		record.OutputTruncated = outcome.Truncated
		record.DurationMS = outcome.Duration.Milliseconds()
	}
	res, err := tx.ExecContext(phase2Ctx, `INSERT INTO cc_verification_record
		(id,tenant_id,project_id,task_id,task_version,artifact_version,artifact_hash,verifier_actor,passed,summary,checks_json,adapter_id,exit_code,output,output_truncated,duration_ms,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		record.ID, p.TenantID, project, id, record.TaskVersion, record.ArtifactVersion, record.ArtifactHash, record.VerifierActor,
		boolInt(record.Passed), record.Summary, string(checksJSON), record.AdapterID, record.ExitCode, record.Output, boolInt(record.OutputTruncated), record.DurationMS, record.CreatedAt)
	if err != nil {
		return VerificationRecord{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return VerificationRecord{}, err
	}
	record.Sequence = seq
	encoded, err := json.Marshal(record)
	if err != nil {
		return VerificationRecord{}, err
	}
	if prep.runID != "" {
		resCmd, err := tx.ExecContext(phase2Ctx, `UPDATE cc_command SET response=? WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=? AND fingerprint=?`,
			string(encoded), p.TenantID, p.ActorID, p.Kind, key, fingerprint)
		if err != nil {
			return VerificationRecord{}, err
		}
		if n, err := resCmd.RowsAffected(); err != nil || n != 1 {
			return VerificationRecord{}, ErrConflict
		}
	} else {
		if _, err := tx.ExecContext(phase2Ctx, `INSERT INTO cc_command(tenant_id, actor_id, actor_kind, idempotency_key, fingerprint, response) VALUES(?,?,?,?,?,?)`,
			p.TenantID, p.ActorID, p.Kind, key, fingerprint, string(encoded)); err != nil {
			return VerificationRecord{}, err
		}
	}
	eventType := "task.verification_failed"
	if passed {
		eventType = "task.verified"
	}
	if err := s.event(phase2Ctx, tx, p, project, id, eventType, t.State, t.Version); err != nil {
		return VerificationRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return VerificationRecord{}, err
	}
	phase2Locks.committed = true
	return record, nil
}

func (s *Store) evaluateVerifierRules(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string, in VerifyTaskInput, spec *VerifierSpec) ([]VerificationCheckResult, bool, error) {
	var artifactHash, evidence string
	err := tx.QueryRowContext(ctx, `SELECT hash,evidence FROM cc_artifact_version WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`,
		p.TenantID, project, taskID, in.ArtifactVersion).Scan(&artifactHash, &evidence)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrConflict
	}
	if err != nil {
		return nil, false, err
	}
	if artifactHash != in.ArtifactHash {
		return nil, false, ErrConflict
	}

	checks := make([]VerificationCheckResult, 0)
	allPassed := true
	if spec.RequireArtifactContent || spec.MinArtifactBytes > 0 {
		var (
			storedHash  string
			storedSize  int64
			contentType string
			content     []byte
		)
		err := tx.QueryRowContext(ctx, `SELECT hash,size,content_type,content FROM cc_artifact_content WHERE tenant_id=? AND project_id=? AND task_id=? AND version=?`,
			p.TenantID, project, taskID, in.ArtifactVersion).Scan(&storedHash, &storedSize, &contentType, &content)
		contentOK := false
		detail := ""
		switch {
		case errors.Is(err, sql.ErrNoRows):
			detail = "artifact content has not been uploaded"
		case err != nil:
			return nil, false, err
		case int64(len(content)) != storedSize || contentType != "application/octet-stream" || storedHash != in.ArtifactHash:
			detail = "stored artifact metadata does not match declared hash"
		default:
			sum := sha256.Sum256(content)
			if hex.EncodeToString(sum[:]) != in.ArtifactHash {
				detail = "stored artifact SHA-256 digest mismatch"
			} else if spec.MinArtifactBytes > 0 && storedSize < spec.MinArtifactBytes {
				detail = fmt.Sprintf("artifact size %d bytes is below minimum %d bytes", storedSize, spec.MinArtifactBytes)
			} else {
				contentOK = true
				detail = fmt.Sprintf("verified %d bytes matching %s", storedSize, in.ArtifactHash[:12])
			}
		}
		checks = append(checks, VerificationCheckResult{
			Name:   "artifact_content",
			Passed: contentOK,
			Detail: detail,
		})
		if !contentOK {
			allPassed = false
		}
	}
	if len(spec.RequiredEvidenceTerms) > 0 {
		var missing []string
		for _, term := range spec.RequiredEvidenceTerms {
			if !strings.Contains(evidence, term) {
				missing = append(missing, term)
			}
		}
		evidenceOK := len(missing) == 0
		detail := "all required evidence terms present"
		if !evidenceOK {
			detail = "missing evidence terms: " + strings.Join(missing, ", ")
		}
		checks = append(checks, VerificationCheckResult{
			Name:   "evidence_terms",
			Passed: evidenceOK,
			Detail: detail,
		})
		if !evidenceOK {
			allPassed = false
		}
	}
	return checks, allPassed, nil
}

func summarizeVerification(checks []VerificationCheckResult, passed bool) string {
	passedCount := 0
	for _, check := range checks {
		if check.Passed {
			passedCount++
		}
	}
	if passed {
		return fmt.Sprintf("passed %d/%d verification checks", passedCount, len(checks))
	}
	return fmt.Sprintf("failed verification (%d/%d checks passed)", passedCount, len(checks))
}

func (s *Store) taskVerifications(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) ([]VerificationRecord, error) {
	return s.taskVerificationsLimited(ctx, tx, p, project, taskID, 0)
}

func (s *Store) taskVerificationsLimited(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string, limit int) ([]VerificationRecord, error) {
	query := `SELECT sequence,id,task_version,artifact_version,artifact_hash,verifier_actor,passed,summary,checks_json,adapter_id,exit_code,output,output_truncated,duration_ms,created_at
		FROM cc_verification_record WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY sequence`
	args := []any{p.TenantID, project, taskID}
	if limit > 0 {
		query += " DESC LIMIT ?"
		args = append(args, limit)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]VerificationRecord, 0)
	for rows.Next() {
		var (
			rec       VerificationRecord
			passedInt int
			truncInt  int
			checksRaw string
		)
		if err := rows.Scan(&rec.Sequence, &rec.ID, &rec.TaskVersion, &rec.ArtifactVersion, &rec.ArtifactHash, &rec.VerifierActor, &passedInt, &rec.Summary, &checksRaw, &rec.AdapterID, &rec.ExitCode, &rec.Output, &truncInt, &rec.DurationMS, &rec.CreatedAt); err != nil {
			return nil, err
		}
		rec.Passed = passedInt == 1
		rec.OutputTruncated = truncInt == 1
		if err := json.Unmarshal([]byte(checksRaw), &rec.Checks); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	if limit > 0 {
		slices.Reverse(records)
	}
	return records, rows.Err()
}

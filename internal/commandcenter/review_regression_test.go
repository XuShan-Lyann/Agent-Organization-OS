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
	"path/filepath"
	"testing"
	"time"
)

// TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt guards the retry
// exemption: a caller-declared error class is not sufficient evidence, and one
// attempt can consume at most one exemption even if evidence remains.
func TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "review-adapter", DefaultWorkspace, NewAdapter{
		ID: "review-adapter", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)

	created := mustTask(t)(s.CreateTask(ctx, operator, "review-defer", "demo", NewTask{
		ID: "review-defer", Title: "Deferral", Objective: "Guard exemptions", Acceptance: "Done",
		Budget: 10, MaxAttempts: 3, Idempotent: true,
	}))
	claimed := mustTask(t)(s.Claim(ctx, mock, "review-claim-1", "demo", created.ID, Claim{Version: created.Version, LeaseSeconds: 60}))
	deferCmd := func(key string, version int64, lease string) error {
		_, err := s.DeferTaskOnQuota(ctx, operator, key, "demo", created.ID, QuotaDeferral{
			LeaseCommand: LeaseCommand{Version: version, LeaseID: lease},
			AdapterID:    adapter.ID,
			ErrorClass:   "rate_limit",
		})
		return err
	}
	if err := deferCmd("review-defer-no-evidence", claimed.Version, claimed.LeaseID); err != ErrConflict {
		t.Fatalf("defer without quota evidence = %v, want ErrConflict", err)
	}

	stamp := s.now().Unix()
	_, err = s.db.Exec(`INSERT INTO cc_execution(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,error_class,retry_after,usage_json,requested_by,created_at,started_at,finished_at,termination_confirmed) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		operator.TenantID, DefaultWorkspace, "demo", created.ID, adapter.ID, "review-quota-evidence", ExecutionQuotaExhausted,
		0, "", 0, 0, "rate limited", "rate_limit", 0, "", "mock_harness:mock-1", stamp, stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}
	deferred, deferErr := s.DeferTaskOnQuota(ctx, operator, "review-defer-with-evidence", "demo", created.ID, QuotaDeferral{
		LeaseCommand: LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID},
		AdapterID:    adapter.ID,
		ErrorClass:   "rate_limit",
	})
	deferred = must(t, deferred, deferErr)
	second := mustTask(t)(s.Claim(ctx, mock, "review-claim-2", "demo", created.ID, Claim{Version: deferred.Version, LeaseSeconds: 60}))
	if second.AttemptNo != claimed.AttemptNo {
		t.Fatalf("exempted claim must preserve attempt_no=%d, got %d", claimed.AttemptNo, second.AttemptNo)
	}
	if err := deferCmd("review-defer-second", second.Version, second.LeaseID); err != ErrConflict {
		t.Fatalf("second exemption in the same attempt = %v, want ErrConflict", err)
	}
}

// TestCLIContractProgramPinningAndEnvelopeScan guards the two parser/registration
// fixes: a pinned program must be declared, and a broken '{' log line must not
// hide a later valid envelope.
func TestCLIContractProgramPinningAndEnvelopeScan(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	_, err := s.RegisterAdapter(ctx, operator, "bad-cli-program", DefaultWorkspace, NewAdapter{
		ID: "bad-cli-program", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
		CLI: &CLIAdapterContract{
			CLIName: "cli", LockedVersion: "1", OutputProtocol: CLIOutputProtocolV1,
			Program: filepath.Join(root, "not-declared"),
		},
	})
	if err != ErrInvalid {
		t.Fatalf("undeclared pinned program = %v, want ErrInvalid", err)
	}

	envelope, ok, err := parseCLIEnvelope("{broken\n" + `{"protocol_version":"cc-cli-v1","cli_version":"1","status":"ok"}`)
	if err != nil || !ok || envelope.Status != "ok" {
		t.Fatalf("envelope scan = %+v, ok=%v, err=%v", envelope, ok, err)
	}
}

// TestVerifierAdapterCheckChargesSubscriptionQuota guards against unlimited
// adapter checks bypassing the subscription's daily and per-task call caps.
func TestVerifierAdapterCheckChargesSubscriptionQuota(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "verify-quota-adapter", DefaultWorkspace, NewAdapter{
		ID: "verify-quota-adapter", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		SubscriptionID: "verify-quota-sub",
		Local:          &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "verify-quota-health", adapter.ID)
	_, err = s.SetSubscriptionQuota(ctx, operator, "verify-quota-set", DefaultWorkspace, "verify-quota-sub", NewSubscriptionQuota{
		MaxConcurrency: 1, MaxCallsPerDay: 1, MaxCallsPerTask: 1, Version: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	for i, id := range []string{"verify-quota-1", "verify-quota-2"} {
		task := mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", NewTask{
			ID: id, Title: id, Objective: id, Acceptance: id, Budget: 5,
			Verifier: &VerifierSpec{AdapterCheck: &VerifierAdapterCheck{
				AdapterID: adapter.ID, Argv: []string{program, "echo", "ok"}, ExpectedExitCode: 0,
			}},
		}))
		submitted := submitCustomResult(t, s, "submit-"+id, start(t, s, task), []byte("ok"), "done")
		_, err := s.VerifyTask(ctx, operator, "verify-"+id, "demo", task.ID, VerifyTaskInput{
			Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash,
		})
		if i == 0 {
			if err != nil {
				t.Fatalf("first verification = %v", err)
			}
			continue
		}
		if err != ErrQuotaExhausted {
			t.Fatalf("second verification = %v, want ErrQuotaExhausted", err)
		}
	}
	quotas, err := s.SubscriptionQuotas(ctx, operator, DefaultWorkspace)
	if err != nil || len(quotas) != 1 || quotas[0].CallsToday != 1 {
		t.Fatalf("quotas=%+v err=%v, want one counted adapter check", quotas, err)
	}
}

// TestQueuedAdapterSlotDoesNotBlockDatabase verifies that waiting on a busy
// adapter queue cannot starve the single SQLite connection used by the rest of
// the control plane.
func TestQueuedAdapterSlotDoesNotBlockDatabase(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	caps := localCapabilities()
	caps.QueueDepth = 1
	adapter, err := s.RegisterAdapter(ctx, operator, "review-queue", DefaultWorkspace, NewAdapter{
		ID: "review-queue", Kind: AdapterLocal, Version: "1", Capabilities: caps,
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "review-queue-health", adapter.ID)

	created := mustTask(t)(s.CreateTask(ctx, operator, "review-queue-task", "demo", NewTask{
		ID: "review-queue-task", Title: "Queue", Objective: "Connection isolation", Acceptance: "Done", Budget: 10,
	}))
	running := start(t, s, created)
	holder, err := s.acquireAdapterSlot(context.Background(), operator.TenantID, DefaultWorkspace, adapter.ID, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Execute(ctx, mock, "review-queued-exec", "demo", running.ID, ExecutionRequest{
			Version: running.Version, LeaseID: running.LeaseID, AdapterID: adapter.ID,
			Argv: []string{program, "echo", "ok"},
		})
	}()
	defer func() { <-done }()

	time.Sleep(200 * time.Millisecond)
	probeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var one int
	if err := s.db.QueryRowContext(probeCtx, `SELECT 1`).Scan(&one); err != nil {
		t.Fatalf("database query starved while adapter queue wait was in progress: %v", err)
	}
}

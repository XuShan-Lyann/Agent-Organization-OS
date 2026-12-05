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
	"testing"
	"time"
)

func TestAdapterSlotReservationIsBoundedAndReleased(t *testing.T) {
	s := setup(t)
	if _, ok := s.reserveAdapterSlot(operator.TenantID, DefaultWorkspace, "local", 0); ok {
		t.Fatal("zero concurrency admitted")
	}
	release, ok := s.reserveAdapterSlot(operator.TenantID, DefaultWorkspace, "local", 1)
	if !ok {
		t.Fatal("first slot rejected")
	}
	if _, ok := s.reserveAdapterSlot(operator.TenantID, DefaultWorkspace, "local", 1); ok {
		t.Fatal("second slot admitted beyond declared limit")
	}
	if other, ok := s.reserveAdapterSlot(operator.TenantID, DefaultWorkspace, "other", 1); !ok {
		t.Fatal("independent adapter blocked")
	} else {
		other()
	}
	release()
	// A repeated release must not corrupt another adapter's count.
	release()
	again, ok := s.reserveAdapterSlot(operator.TenantID, DefaultWorkspace, "local", 1)
	if !ok {
		t.Fatal("slot not released")
	}
	again()
}

func TestAdapterPoolScopesCapacityAndMetrics(t *testing.T) {
	s := setup(t)
	for _, scope := range [][2]string{{"tenant-a", "workspace-a"}, {"tenant-a", "workspace-b"}, {"tenant-b", "workspace-a"}} {
		release, err := s.acquireAdapterSlot(ctx, scope[0], scope[1], "local", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	snapshot := s.Backpressure()
	if len(snapshot) != 3 {
		t.Fatalf("expected three independent pools, got %+v", snapshot)
	}
	for _, item := range snapshot {
		if item.TenantID == "" || item.WorkspaceID == "" || item.AdapterID != "local" || item.Active != 1 {
			t.Fatalf("unexpected scoped pool: %+v", item)
		}
	}
}

func TestAdapterWaitQueueAndBackpressure(t *testing.T) {
	s := setup(t)
	release, err := s.acquireAdapterSlot(ctx, operator.TenantID, DefaultWorkspace, "queued", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	admitted := make(chan func(), 1)
	errs := make(chan error, 1)
	go func() {
		next, err := s.acquireAdapterSlot(ctx, operator.TenantID, DefaultWorkspace, "queued", 1, 1)
		if err != nil {
			errs <- err
			return
		}
		admitted <- next
	}()
	// An adapter that declares no queue rejects immediately.
	if _, err := s.acquireAdapterSlot(ctx, operator.TenantID, DefaultWorkspace, "queued", 1, 0); err != ErrBusy {
		t.Fatalf("immediate admission err=%v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		snapshot := s.Backpressure()
		if len(snapshot) == 1 && snapshot[0].Waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("caller never entered queue: %+v", snapshot)
		}
		time.Sleep(5 * time.Millisecond)
	}
	release()
	select {
	case next := <-admitted:
		next()
	case err := <-errs:
		t.Fatalf("queued caller rejected: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("queued caller was never admitted")
	}
	snapshot := s.Backpressure()
	if len(snapshot) != 1 {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	entry := snapshot[0]
	if entry.AdapterID != "queued" || entry.Waited != 1 || entry.Rejected != 1 ||
		entry.Active != 0 || entry.Waiting != 0 || entry.MaxWaitMS < 0 {
		t.Fatalf("backpressure=%+v", entry)
	}
}

func TestAdapterConcurrencyLimitAdmissionAndRecovery(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	second := start(t, s, create(t, s, "concurrency-second"))

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		if _, err := s.Execute(ctx, mock, "exec-concurrency-first", "demo", fixture.task.ID,
			executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "1200")); err != nil {
			t.Errorf("first execution failed: %v", err)
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		count := s.adapterRunning[adapterSlotKey(operator.TenantID, DefaultWorkspace, fixture.adapter.ID)]
		s.mu.Unlock()
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first execution never admitted")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A receipt replay must not need a slot: no work is started for it.
	replay, err := s.Execute(ctx, mock, "exec-concurrency-first", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "sleep", "1200"))
	if err != nil || replay.ID == "" {
		t.Fatalf("replay at capacity failed: replay=%+v err=%v", replay, err)
	}

	_, err = s.Execute(ctx, mock, "exec-concurrency-second", "demo", second.ID,
		executionRequest(second, fixture.adapter, fixture.program, "echo", "blocked"))
	requireError(t, err, ErrBusy)
	<-firstDone

	result, err := s.Execute(ctx, mock, "exec-concurrency-after", "demo", second.ID,
		executionRequest(second, fixture.adapter, fixture.program, "echo", "admitted"))
	if err != nil {
		t.Fatalf("execution after release failed: %v", err)
	}
	if result.State != ExecutionSucceeded || result.Output != "admitted\n" {
		t.Fatalf("result=%+v", result)
	}
}

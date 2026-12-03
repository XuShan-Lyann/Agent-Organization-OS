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
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLocalAdapterMemoryQuotaTerminatesRealProcess proves the OS-enforced cap
// against a real child: a process that commits more memory than the Job
// Object allows fails its allocation and the execution records the failure.
// On platforms without deterministic quota attachment this contract is
// enforced at registration (ErrUnsupported), so the test is Windows-only.
func TestLocalAdapterMemoryQuotaTerminatesRealProcess(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration")
	}
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	registered, err := s.RegisterAdapter(ctx, operator, "adapter-mem", DefaultWorkspace, NewAdapter{
		ID: "local-mem", Kind: AdapterLocal, Version: "test-1",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}, MemoryLimitBytes: 64 << 20},
	})
	adapter := must(t, registered, err)
	if adapter.Local == nil || adapter.Local.MemoryLimitBytes != 64<<20 {
		t.Fatalf("registered memory limit was not persisted: %+v", adapter.Local)
	}
	adapter = checkHealth(t, s, "health-mem", adapter.ID)
	task := create(t, s, "memory-task")
	running := start(t, s, task)
	// 512 MiB against a 64 MiB job cap: the allocation must fail inside the
	// child, not be absorbed by the host.
	execution, err := s.Execute(ctx, mock, "exec-mem", "demo", running.ID,
		executionRequest(running, adapter, program, "alloc", "512"))
	if err != nil {
		t.Fatal(err)
	}
	if execution.State != ExecutionFailed {
		t.Fatalf("state=%s output=%q", execution.State, execution.Output)
	}
	if strings.Contains(execution.Output, "allocated 512") {
		t.Fatalf("child completed past the quota: %q", execution.Output)
	}
	// A run inside the cap still succeeds: the quota is a ceiling, not a
	// blanket failure.
	small := create(t, s, "memory-small")
	runningSmall := start(t, s, small)
	fine, err := s.Execute(ctx, mock, "exec-mem-small", "demo", runningSmall.ID,
		executionRequest(runningSmall, adapter, program, "alloc", "8"))
	if err != nil {
		t.Fatal(err)
	}
	if fine.State != ExecutionSucceeded || !strings.Contains(fine.Output, "allocated 8") {
		t.Fatalf("state=%s output=%q", fine.State, fine.Output)
	}
}

// TestLocalAdapterMemoryQuotaDeclarationRejectsOtherPlatforms pins the
// cross-platform contract: a quota that cannot be attached deterministically
// is rejected instead of being silently ignored.
func TestLocalAdapterQuotaDeclarations(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	newAdapter := func(id string, memory int64, cpu int) NewAdapter {
		return NewAdapter{
			ID: id, Kind: AdapterLocal, Version: "test-1",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}, MemoryLimitBytes: memory, CpuRatePercent: cpu},
		}
	}
	// CPU rate bounds: 0 disables, 1 and 100 are accepted on Windows.
	for _, cpu := range []int{0, 1, 100} {
		registered, err := s.RegisterAdapter(ctx, operator, fmt.Sprintf("quota-cpu-%d", cpu), DefaultWorkspace, newAdapter(fmt.Sprintf("local-quota-%d", cpu), 64<<20, cpu))
		if err != nil {
			t.Fatalf("cpu=%d err=%v", cpu, err)
		}
		if registered.Local.CpuRatePercent != cpu {
			t.Fatalf("cpu=%d stored=%d", cpu, registered.Local.CpuRatePercent)
		}
	}
	for _, cpu := range []int{-1, 101} {
		if _, err := s.RegisterAdapter(ctx, operator, "quota-cpu-bad", DefaultWorkspace, newAdapter(fmt.Sprintf("local-quota-bad-%d", cpu), 0, cpu)); err != ErrInvalid {
			t.Fatalf("cpu=%d err=%v", cpu, err)
		}
	}
	// A throttled tree still runs: the cap schedules, it does not kill.
	registered, err := s.RegisterAdapter(ctx, operator, "quota-cpu-run", DefaultWorkspace, newAdapter("local-quota-run", 0, 80))
	if err != nil {
		t.Fatal(err)
	}
	adapter := checkHealth(t, s, "health-quota", registered.ID)
	task := create(t, s, "quota-task")
	running := start(t, s, task)
	execution, err := s.Execute(ctx, mock, "exec-quota", "demo", running.ID,
		executionRequest(running, adapter, program, "sleep", "80"))
	if err != nil {
		t.Fatal(err)
	}
	if execution.State != ExecutionSucceeded || !strings.Contains(execution.Output, "awake") {
		t.Fatalf("state=%s output=%q", execution.State, execution.Output)
	}
}

func TestLocalAdapterMemoryQuotaDeclarationRejectsOtherPlatforms(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	newAdapter := func(id string, limit int64) NewAdapter {
		return NewAdapter{
			ID: id, Kind: AdapterLocal, Version: "test-1",
			Capabilities: localCapabilities(),
			Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}, MemoryLimitBytes: limit},
		}
	}
	for _, limit := range []int64{-1, 1 << 10, (8 << 30) + 1} {
		_, err := s.RegisterAdapter(ctx, operator, "adapter-mem-bad", DefaultWorkspace, newAdapter("local-mem-bad", limit))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("limit=%d error = %v, want %v", limit, err, ErrInvalid)
		}
	}
	registered, err := s.RegisterAdapter(ctx, operator, "adapter-mem-zero", DefaultWorkspace, newAdapter("local-quota-zero", 0))
	if err != nil {
		t.Fatalf("unbounded adapter rejected: %v", err)
	}
	if registered.Local == nil || registered.Local.MemoryLimitBytes != 0 {
		t.Fatalf("adapter=%+v", registered.Local)
	}
	if runtime.GOOS != "windows" {
		if _, err := s.RegisterAdapter(ctx, operator, "adapter-mem-win", DefaultWorkspace, newAdapter("local-mem-win", 64<<20)); err != ErrUnsupported {
			t.Fatalf("non-Windows quota err=%v", err)
		}
	}
}

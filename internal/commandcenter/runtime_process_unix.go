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

//go:build !windows

package commandcenter

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// platformProcessTree puts the child in its own process group and kills the
// whole group. A descendant that calls setsid leaves the boundary explicitly.
type platformProcessTree struct {
	mu     sync.Mutex
	pid    int
	killed bool
}

func newProcessTree(memoryLimitBytes int64, cpuRatePercent int) processTree {
	return &platformProcessTree{}
}

// prepareProcessTree ignores the memory limit: the platform offers no
// deterministic in-process quota attachment, so adapters that declare one are
// rejected at registration instead of being silently unbounded here.
func prepareProcessTree(command *exec.Cmd, memoryLimitBytes int64, cpuRatePercent int) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}

func (t *platformProcessTree) attach(process *os.Process) error {
	t.mu.Lock()
	t.pid = process.Pid
	killed := t.killed
	t.mu.Unlock()
	if killed {
		return t.killGroup()
	}
	return nil
}

func (t *platformProcessTree) kill() error {
	t.mu.Lock()
	t.killed = true
	t.mu.Unlock()
	return t.killGroup()
}

func (t *platformProcessTree) killGroup() error {
	t.mu.Lock()
	pid := t.pid
	t.mu.Unlock()
	if pid == 0 {
		return nil
	}
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (t *platformProcessTree) release() bool {
	// Normal completion still ends the execution boundary: a descendant that
	// outlived its parent must not keep running outside the task.
	_ = t.killGroup()
	return true
}

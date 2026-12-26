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

//go:build windows

package commandcenter

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformProcessTree uses a Job Object with KILL_ON_JOB_CLOSE. The process is
// created suspended, assigned to the job, and only then resumed, so a child
// cannot spawn an uncontained descendant before assignment.
func newProcessTree(memoryLimitBytes int64, cpuRatePercent int) processTree {
	return &platformProcessTree{memoryLimitBytes: memoryLimitBytes, cpuRatePercent: cpuRatePercent}
}

func prepareProcessTree(command *exec.Cmd, memoryLimitBytes int64, cpuRatePercent int) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
}

type platformProcessTree struct {
	mu               sync.Mutex
	job              windows.Handle
	pid              uint32
	killed           bool
	memoryLimitBytes int64
	cpuRatePercent   int
}

// jobObjectLimitCpuRate and the rate-control structure are not exported by
// golang.org/x/sys/windows yet; the values mirror the Win32 definitions.
const (
	jobObjectLimitCpuRate       = 0x00000100
	jobObjectCpuRateControlInfo = 15 // JobObjectCpuRateControlInformation
	jobObjectCpuRateEnable      = 0x00000001
)

type jobObjectCpuRateControlInformation struct {
	ControlFlags uint32
	CpuRate      uint32
}

type jobObjectBasicAccountingInformation struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

func waitForJobZeroProcesses(job windows.Handle, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		var acct jobObjectBasicAccountingInformation
		err := windows.QueryInformationJobObject(
			job,
			windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&acct)),
			uint32(unsafe.Sizeof(acct)),
			nil,
		)
		if err == nil && acct.ActiveProcesses == 0 {
			return true
		}
		if err != nil && errors.Is(err, windows.ERROR_INVALID_HANDLE) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (t *platformProcessTree) attach(process *os.Process) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if t.cpuRatePercent > 0 {
		// CPU rate control throttles the whole tree to a share of one core
		// per scheduling period. It is a scheduling cap, not an allocation
		// failure, so unlike the memory limit its observable effect depends
		// on the host scheduler.
		rate := jobObjectCpuRateControlInformation{
			ControlFlags: jobObjectCpuRateEnable,
			CpuRate:      uint32(t.cpuRatePercent) * 100,
		}
		if _, err := windows.SetInformationJobObject(job, jobObjectCpuRateControlInfo, uintptr(unsafe.Pointer(&rate)), uint32(unsafe.Sizeof(rate))); err != nil {
			windows.CloseHandle(job)
			return fmt.Errorf("configure cpu rate: %w", err)
		}
	}
	if t.memoryLimitBytes > 0 {
		// The per-process limit is the enforced one: it applies from the
		// first byte because the process enters the job suspended, so a
		// descendant that commits more than the cap fails its allocation and
		// the failure surfaces through the command. The whole-tree limit is
		// set as well; on hosts without nested-job quota accounting the
		// per-process limit alone still bounds every descendant.
		info.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY | windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY
		info.JobMemoryLimit = uintptr(t.memoryLimitBytes)
		info.ProcessMemoryLimit = uintptr(t.memoryLimitBytes)
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("configure job object: %w", err)
	}
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("open child process: %w", err)
	}
	err = windows.AssignProcessToJobObject(job, handle)
	windows.CloseHandle(handle)
	if err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("assign child to job object: %w", err)
	}

	t.mu.Lock()
	t.job = job
	t.pid = uint32(process.Pid)
	killed := t.killed
	t.mu.Unlock()
	if killed {
		_ = windows.TerminateJobObject(job, 1)
		return nil
	}
	if err := resumeProcess(uint32(process.Pid)); err != nil {
		if t.isKilled() {
			return nil
		}
		_ = windows.TerminateJobObject(job, 1)
		return fmt.Errorf("resume child process: %w", err)
	}
	return nil
}

func (t *platformProcessTree) kill() error {
	t.mu.Lock()
	t.killed = true
	job, pid := t.job, t.pid
	t.mu.Unlock()
	if job != 0 {
		if err := windows.TerminateJobObject(job, 1); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		return nil
	}
	if pid == 0 {
		return nil
	}
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(handle)
	return windows.TerminateProcess(handle, 1)
}

func (t *platformProcessTree) release() bool {
	t.mu.Lock()
	job := t.job
	t.job, t.pid = 0, 0
	t.mu.Unlock()
	if job == 0 {
		return true
	}
	// Terminate and drain the Job Object before closing the handle and before
	// the caller releases the OS lifetime lock, because KILL_ON_JOB_CLOSE
	// tears down surviving descendants asynchronously.
	_ = windows.TerminateJobObject(job, 1)
	settled := waitForJobZeroProcesses(job, 2*time.Second)
	_ = windows.CloseHandle(job)
	return settled
}

func (t *platformProcessTree) isKilled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.killed
}

// resumeProcess finds the suspended primary thread and resumes it. Go closes
// the thread handle returned by CreateProcess, so the thread is reopened by
// enumerating the new process's threads.
func resumeProcess(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if openErr != nil {
			continue
		}
		_, resumeErr := windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if resumeErr == nil {
			return nil
		}
	}
	return errors.New("no suspended thread found")
}

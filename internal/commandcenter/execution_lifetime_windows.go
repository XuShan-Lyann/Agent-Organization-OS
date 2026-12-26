// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package commandcenter

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func tryLockLifetimeFile(f *os.File) (bool, error) {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return false, err
}

// Windows cannot pass ExtraFiles across execve; child containment relies on
// the Job Object with KILL_ON_JOB_CLOSE while the parent holds LockFileEx.
func lifetimeLockExtraFiles(_ *os.File) []*os.File {
	return nil
}

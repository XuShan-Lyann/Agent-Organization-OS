// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package commandcenter

import (
	"os"
	"syscall"
)

func tryLockLifetimeFile(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if err == syscall.EWOULDBLOCK || err == syscall.EAGAIN || err == syscall.EINTR {
		return false, nil
	}
	return false, err
}

// lifetimeLockExtraFiles passes the lock file descriptor to the child. The
// child inherits the open file description (and therefore holds the flock even
// across execve and runner process death) until it exits or closes the fd.
func lifetimeLockExtraFiles(f *os.File) []*os.File {
	if f == nil {
		return nil
	}
	return []*os.File{f}
}

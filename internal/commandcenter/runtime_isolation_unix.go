// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package commandcenter

import (
	"os/exec"
	"syscall"
)

func applyOSUserIsolation(cmd *exec.Cmd, iso *OSIsolationConfig) error {
	if iso == nil || iso.Mode == "" || iso.Mode == IsolationProcessHome {
		return nil
	}
	if iso.Mode == IsolationOSUser {
		if iso.RunAsUID <= 0 || iso.RunAsGID <= 0 {
			return ErrInvalid
		}
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Credential = &syscall.Credential{
			Uid:         uint32(iso.RunAsUID),
			Gid:         uint32(iso.RunAsGID),
			NoSetGroups: true,
		}
		return nil
	}
	return ErrUnsupported
}

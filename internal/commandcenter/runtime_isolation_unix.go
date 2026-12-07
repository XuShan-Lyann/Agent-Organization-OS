// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package commandcenter

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func chownTree(root string, uid, gid int) error {
	return filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}

func prepareIsolatedRuntimeHomeOwnership(home string, cfg *LocalAdapterConfig, ephemeral bool) error {
	if !ephemeral || cfg == nil || cfg.Isolation == nil {
		return nil
	}
	switch cfg.Isolation.Mode {
	case IsolationOSUser:
		if cfg.Isolation.RunAsUID <= 0 || cfg.Isolation.RunAsGID <= 0 {
			return ErrInvalid
		}
		return chownTree(home, cfg.Isolation.RunAsUID, cfg.Isolation.RunAsGID)
	case IsolationContainer:
		if cfg.Isolation.RunAsUID <= 0 || cfg.Isolation.RunAsGID <= 0 {
			return ErrInvalid
		}
		if os.Geteuid() == 0 {
			return chownTree(home, cfg.Isolation.RunAsUID, cfg.Isolation.RunAsGID)
		}
		// Unprivileged host callers keep the outer runtime-home parent 0o700
		// while making the inner mount writable by the container UID/GID.
		return filepath.WalkDir(home, func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chmod(p, 0o777)
		})
	default:
		return nil
	}
}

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
		// NoSetGroups must remain false so Go invokes setgroups(0, NULL)
		// before setgid/setuid, clearing inherited root supplementary groups.
		cmd.SysProcAttr.Credential = &syscall.Credential{
			Uid:         uint32(iso.RunAsUID),
			Gid:         uint32(iso.RunAsGID),
			Groups:      []uint32{},
			NoSetGroups: false,
		}
		return nil
	}
	return ErrUnsupported
}

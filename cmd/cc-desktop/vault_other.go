//go:build !windows

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"runtime"
)

func NewSecretVault(configDir string) (SecretVault, error) {
	return selectPosixSecretVault(runtime.GOOS, configDir, os.Getenv, exec.LookPath, runKeyringCommand)
}

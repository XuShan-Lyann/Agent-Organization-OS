// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package commandcenter

import "os/exec"

func applyOSUserIsolation(_ *exec.Cmd, iso *OSIsolationConfig) error {
	if iso == nil || iso.Mode == "" || iso.Mode == IsolationProcessHome {
		return nil
	}
	return ErrUnsupported
}

func prepareIsolatedRuntimeHomeOwnership(_ string, _ *LocalAdapterConfig, _ bool) error {
	return nil
}

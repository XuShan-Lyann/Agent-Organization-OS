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
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func processAliveForTest(pid int) bool {
	// A killed grandchild can remain a zombie until its new parent reaps it.
	// Treat that as terminated; Linux exposes the state in /proc.
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		text := string(data)
		if close := strings.LastIndex(text, ")"); close >= 0 && close+2 < len(text) && text[close+2] == 'Z' {
			return false
		}
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func TestApplyOSUserIsolationClearsSupplementaryGroups(t *testing.T) {
	cmd := &exec.Cmd{}
	if err := applyOSUserIsolation(cmd, &OSIsolationConfig{
		Mode:     IsolationOSUser,
		RunAsUID: 65534,
		RunAsGID: 65534,
	}); err != nil {
		t.Fatalf("applyOSUserIsolation error = %v", err)
	}
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil {
		t.Fatalf("expected SysProcAttr.Credential to be populated")
	}
	cred := cmd.SysProcAttr.Credential
	if cred.Uid != 65534 || cred.Gid != 65534 || len(cred.Groups) != 0 || cred.NoSetGroups {
		t.Fatalf("unexpected credential %+v: want Uid=65534 Gid=65534 Groups=[] NoSetGroups=false", cred)
	}
}

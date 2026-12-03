// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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

package testenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAppConfigFindsRepositoryConfig(t *testing.T) {
	if err := LoadAppConfig(); err != nil {
		t.Fatalf("LoadAppConfig failed from %q: %v", mustGetwd(), err)
	}
}

func TestRequirePathAcceptsExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "present.txt")
	if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Must return without skipping or failing.
	RequirePath(t, path)
}

func TestRequireBinaryFindsGoToolchain(t *testing.T) {
	path := RequireBinary(t, "go")
	if path == "" {
		t.Fatal("RequireBinary returned an empty path for go")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("resolved go binary %q is not usable: %v", path, err)
	}
}

func TestMySQLSkipReasonIsStable(t *testing.T) {
	first := MySQLSkipReason()
	second := MySQLSkipReason()
	if first != second {
		t.Fatalf("MySQLSkipReason is not stable: %q then %q", first, second)
	}
}

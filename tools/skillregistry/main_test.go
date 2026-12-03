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

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildAndParseMetadata(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "beta", `---
name: beta-skill
description: "A quoted description: with a colon."
---
# Beta
`)
	writeSkill(t, root, "alpha", "# Alpha\n\nAn unlabelled skill with a fallback description.\n")
	data, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	value := strings.TrimSpace(string(data))
	for _, want := range []string{`"name": "alpha"`, `"name": "beta-skill"`, `"metadata_complete": false`, `"metadata_issue": "missing frontmatter"`, `"description": "A quoted description: with a colon."`} {
		if !strings.Contains(value, want) {
			t.Fatalf("registry missing %s:\n%s", want, value)
		}
	}
	if strings.Index(value, `"name": "alpha"`) > strings.Index(value, `"name": "beta-skill"`) {
		t.Fatal("skills are not sorted by name")
	}
}

func TestBuildRejectsDuplicateNames(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "one", "---\nname: same\ndescription: first\n---\n")
	writeSkill(t, root, "two", "---\nname: same\ndescription: second\n---\n")
	if _, err := build(root); err == nil || !strings.Contains(err.Error(), "duplicate skill name") {
		t.Fatalf("error = %v", err)
	}
}

func TestBuildRejectsMissingRoot(t *testing.T) {
	if _, err := build(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected an error for a missing skills directory")
	}
}

func writeSkill(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

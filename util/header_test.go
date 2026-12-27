// Copyright 2023 The OpenAgent Authors. All Rights Reserved.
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

//go:build !skipCi
// +build !skipCi

package util

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateAllHeaders(t *testing.T) {
	// updateAllHeaders walks ../ and writes files. Use a synthetic repository
	// so the test cannot rewrite the developer's checkout or build outputs.
	root := t.TempDir()
	for _, dir := range []string{"util", "web", "node_modules"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(root, "util"))
	files := []struct {
		name, content string
		addHeader     bool
	}{
		{"util/example.go", "package example\n", true},
		{"web/example.js", "export const example = true;\n", true},
		{"licensed.go", licenseText + "package example\n", false},
		{"node_modules/vendor.js", "// third party\n", false},
		{"notes.txt", "notes\n", false},
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(root, file.name), []byte(file.content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for pass := 1; pass <= 2; pass++ {
		updateAllHeaders()
		for _, file := range files {
			got, err := os.ReadFile(filepath.Join(root, file.name))
			if err != nil {
				t.Fatal(err)
			}
			want := file.content
			if file.addHeader {
				want = licenseText + want
			}
			if string(got) != want {
				t.Fatalf("unexpected contents of %s after pass %d", file.name, pass)
			}
		}
	}
}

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

func TestMatrixCommandEnvPinsLinuxPlatform(t *testing.T) {
	env := matrixCommandEnv()
	want := map[string]string{"GOOS": matrixGOOS, "GOARCH": matrixGOARCH, "CGO_ENABLED": matrixCGOEnabled}
	for key, value := range want {
		last := ""
		for _, entry := range env {
			if strings.HasPrefix(entry, key+"=") {
				last = strings.TrimPrefix(entry, key+"=")
			}
		}
		if last != value {
			t.Fatalf("%s=%q, want %q (last value wins in exec)", key, last, value)
		}
	}
}

func TestClassifyLicense(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"apache", "Apache License\nVersion 2.0, January 2004", "Apache-2.0"},
		{"mit", "MIT License\n\nPermission is hereby granted, free of charge", "MIT"},
		{"bsd3", "Redistribution and use in source and binary forms\nNeither the name of the copyright holder", "BSD-3-Clause"},
		{"bsd2", "Redistribution and use in source and binary forms", "BSD-2-Clause"},
		{"isc", "Permission to use, copy, modify, and distribute this software\nThe software is provided", "ISC"},
		{"mpl", "Mozilla Public License Version 2.0", "MPL-2.0"},
		{"mpl-comma", "Mozilla Public License, version 2.0", "MPL-2.0"},
		{"mpl-secondary-license", "Mozilla Public License, version 2.0\n" + strings.Repeat("x ", 400) + "GNU Affero General Public License", "MPL-2.0"},
		{"isc-andor", "Permission to use, copy, modify, and/or distribute this software\nThe software is provided", "ISC"},
		{"agpl", "GNU AFFERO GENERAL PUBLIC LICENSE\nVersion 3, 19 November 2007", "AGPL-3.0-only"},
		{"gpl", "GNU GENERAL PUBLIC LICENSE\nVersion 3, 29 June 2007", "GPL-3.0-only"},
		{"lgpl-with-gpl", "GNU LESSER GENERAL PUBLIC LICENSE\nVersion 3\nThis version incorporates the terms of the GNU General Public License", "LGPL-3.0-only"},
		{"unlicense", "This is free and unencumbered software released into the public domain", "Unlicense"},
		{"cc0", "CC0 1.0 Universal", "CC0-1.0"},
		{"unknown", "All rights reserved.", "UNKNOWN"},
		{"empty", "  \n", "UNKNOWN"},
		{"dual", "Apache License\nVersion 2.0\nMIT License", "Apache-2.0 OR MIT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyLicense(tc.text); got != tc.want {
				t.Fatalf("classifyLicense() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInspectLicenseReadsEvidenceAndNotice(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("MIT License"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "NOTICE"), []byte("upstream notice"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("not a license"), 0o644); err != nil {
		t.Fatal(err)
	}
	license, evidence, notice, err := inspectLicense(dir)
	if err != nil {
		t.Fatal(err)
	}
	if license != "MIT" {
		t.Fatalf("license = %q", license)
	}
	if !notice {
		t.Fatal("NOTICE was not detected")
	}
	if len(evidence) != 2 || evidence[0] != "LICENSE" || evidence[1] != "NOTICE" {
		t.Fatalf("evidence = %v", evidence)
	}
}

func TestInspectLicenseMissingDirectoryIsUnknown(t *testing.T) {
	license, evidence, notice, err := inspectLicense(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("missing module directory should be an error, not a silent pass")
	}
	if license != "" || evidence != nil || notice {
		t.Fatalf("unexpected result: %q %v %v", license, evidence, notice)
	}
}

func TestInspectLicenseMergesGPLAndLGPLFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "COPYING"), []byte("GNU GENERAL PUBLIC LICENSE\nVersion 3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "COPYING.LESSER"), []byte("GNU LESSER GENERAL PUBLIC LICENSE\nVersion 3"), 0o644); err != nil {
		t.Fatal(err)
	}
	license, evidence, _, err := inspectLicense(dir)
	if err != nil {
		t.Fatal(err)
	}
	if license != "LGPL-3.0-only" {
		t.Fatalf("license = %q, want LGPL-3.0-only", license)
	}
	if len(evidence) != 2 || evidence[0] != "COPYING" || evidence[1] != "COPYING.LESSER" {
		t.Fatalf("evidence = %v", evidence)
	}
}

func TestInspectLicenseIgnoresUnrecognisedCompanionFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("GNU AFFERO GENERAL PUBLIC LICENSE\nVersion 3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "LICENSE.commercial"), []byte("Commercial end user license agreement"), 0o644); err != nil {
		t.Fatal(err)
	}
	license, evidence, _, err := inspectLicense(dir)
	if err != nil {
		t.Fatal(err)
	}
	if license != "AGPL-3.0-only" {
		t.Fatalf("license = %q, want AGPL-3.0-only", license)
	}
	if len(evidence) != 2 {
		t.Fatalf("evidence = %v", evidence)
	}
}

func TestRenderMarkdownIsDeterministicAndFlagsUnknown(t *testing.T) {
	rep := report{
		Schema: reportSchema,
		Scope:  []string{"./internal/commandcenter"},
		Modules: []reportModule{
			{Path: "example.com/a", Version: "v1.0.0", License: "MIT", LicenseFiles: []string{"LICENSE"}, Direct: true},
			{Path: "example.com/b", Version: "v2.0.0", License: "UNKNOWN", Direct: false},
		},
	}
	if got := countUnknown(rep); got != 1 {
		t.Fatalf("countUnknown() = %d, want 1", got)
	}
	first := string(renderMarkdown(rep))
	second := string(renderMarkdown(rep))
	if first != second {
		t.Fatal("markdown rendering is not deterministic")
	}
	for _, want := range []string{"example.com/a", "example.com/b", "UNKNOWN", "missing", "Review procedure"} {
		if !strings.Contains(first, want) {
			t.Fatalf("markdown missing %q:\n%s", want, first)
		}
	}
}

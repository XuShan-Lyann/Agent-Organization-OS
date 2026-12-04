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

// Command dependencyreport builds a deterministic license inventory for the
// modules actually linked into the command-center runtime surface. It is a
// review aid, not legal advice: every UNKNOWN entry must be inspected by hand
// before the report is treated as complete.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const reportSchema = "openagent.dependencies/v1"

// The checked-in matrix must describe the platform CI audits, not the host
// running the generator. Without this, Windows-only and Linux-only transitive
// modules produce different matrices and the Linux gate reports drift.
//
// CGO_ENABLED is part of the audited platform, not an implementation detail:
// ubuntu-latest keeps cgo on, and dependencies branch on it. go-ethereum links
// the pure-Go decred secp256k1 implementation only when cgo is disabled, so a
// CGO_ENABLED=0 generator would add a module the Linux gate never sees.
const (
	matrixGOOS       = "linux"
	matrixGOARCH     = "amd64"
	matrixCGOEnabled = "1"
)

func matrixCommandEnv() []string {
	return append(os.Environ(),
		"GOOS="+matrixGOOS,
		"GOARCH="+matrixGOARCH,
		"CGO_ENABLED="+matrixCGOEnabled,
	)
}

var runtimePackages = []string{
	"./internal/commandcenter",
	"./controllers",
	"./routers",
	"./sdk/adapter",
	"./benchmark",
}

type moduleInfo struct {
	Path     string      `json:"Path"`
	Version  string      `json:"Version"`
	Dir      string      `json:"Dir"`
	Main     bool        `json:"Main"`
	Indirect bool        `json:"Indirect"`
	Replace  *moduleInfo `json:"Replace"`
}

type packageInfo struct {
	ImportPath string      `json:"ImportPath"`
	Module     *moduleInfo `json:"Module"`
}

type reportModule struct {
	Path         string   `json:"path"`
	Version      string   `json:"version"`
	License      string   `json:"license"`
	LicenseFiles []string `json:"license_files"`
	Notice       bool     `json:"notice"`
	Direct       bool     `json:"direct"`
}

type report struct {
	Schema  string         `json:"schema"`
	Scope   []string       `json:"scope"`
	Modules []reportModule `json:"modules"`
}

func main() {
	outDir := flag.String("out", "docs", "directory for dependency-license-matrix.md and .json")
	check := flag.Bool("check", false, "compare generated files with the checked-in copies")
	flag.Parse()

	root, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	rep, err := buildReport(root)
	if err != nil {
		fatal(err)
	}
	markdown := renderMarkdown(rep)
	encoded, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		fatal(err)
	}
	encoded = append(encoded, '\n')

	mdPath := filepath.Join(root, *outDir, "dependency-license-matrix.md")
	jsonPath := filepath.Join(root, *outDir, "dependency-license-matrix.json")
	if *check {
		if err := compare(mdPath, markdown); err != nil {
			fatal(err)
		}
		if err := compare(jsonPath, encoded); err != nil {
			fatal(err)
		}
		if unknown := countUnknown(rep); unknown > 0 {
			fmt.Fprintf(os.Stderr, "manual review required for %d UNKNOWN licenses\n", unknown)
			os.Exit(2)
		}
		fmt.Printf("dependency license matrix is current (%d modules)\n", len(rep.Modules))
		return
	}
	if err := os.MkdirAll(filepath.Dir(mdPath), 0o755); err != nil {
		fatal(err)
	}
	if err := os.WriteFile(mdPath, markdown, 0o644); err != nil {
		fatal(err)
	}
	if err := os.WriteFile(jsonPath, encoded, 0o644); err != nil {
		fatal(err)
	}
	unknown := countUnknown(rep)
	fmt.Printf("wrote %s and %s (%d modules, %d unknown)\n", mdPath, jsonPath, len(rep.Modules), unknown)
	if unknown > 0 {
		fmt.Fprintln(os.Stderr, "manual review required for UNKNOWN licenses")
		os.Exit(2)
	}
}

func countUnknown(rep report) int {
	unknown := 0
	for _, module := range rep.Modules {
		if module.License == "UNKNOWN" {
			unknown++
		}
	}
	return unknown
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "dependencyreport:", err)
	os.Exit(1)
}

func compare(path string, want []byte) error {
	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w (run go run ./tools/dependencyreport)", path, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s is stale (run go run ./tools/dependencyreport)", path)
	}
	return nil
}

func buildReport(root string) (report, error) {
	all, err := listModules(root)
	if err != nil {
		return report{}, err
	}
	used, err := listUsedModulePaths(root)
	if err != nil {
		return report{}, err
	}
	rep := report{Schema: reportSchema, Scope: append([]string(nil), runtimePackages...)}
	for path := range used {
		info, ok := all[path]
		if !ok || info.Main {
			continue
		}
		effective := info
		if info.Replace != nil {
			effective = *info.Replace
		}
		license, files, notice, err := inspectLicense(effective.Dir)
		if err != nil {
			return report{}, fmt.Errorf("%s: %w", path, err)
		}
		rep.Modules = append(rep.Modules, reportModule{
			Path: path, Version: displayVersion(info), License: license,
			LicenseFiles: files, Notice: notice, Direct: !info.Indirect,
		})
	}
	sort.Slice(rep.Modules, func(i, j int) bool { return rep.Modules[i].Path < rep.Modules[j].Path })
	return rep, nil
}

func listModules(root string) (map[string]moduleInfo, error) {
	cmd := exec.Command("go", "list", "-m", "-json", "all")
	cmd.Dir = root
	cmd.Env = matrixCommandEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, commandError("go list -m all", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	modules := map[string]moduleInfo{}
	for {
		var module moduleInfo
		if err := dec.Decode(&module); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list -m all: %w", err)
		}
		if module.Path != "" {
			modules[module.Path] = module
		}
	}
	return modules, nil
}

func listUsedModulePaths(root string) (map[string]struct{}, error) {
	args := append([]string{"list", "-deps", "-json"}, runtimePackages...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = matrixCommandEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, commandError("go list -deps", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	used := map[string]struct{}{}
	for {
		var pkg packageInfo
		if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list -deps: %w", err)
		}
		if pkg.Module != nil && !pkg.Module.Main {
			used[pkg.Module.Path] = struct{}{}
		}
	}
	return used, nil
}

func commandError(name string, err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%s: %s", name, strings.TrimSpace(string(exit.Stderr)))
	}
	return fmt.Errorf("%s: %w", name, err)
}

func displayVersion(info moduleInfo) string {
	if info.Replace != nil {
		replacement := info.Replace
		version := replacement.Version
		if version == "" {
			version = "(local)"
		}
		return info.Version + " => " + replacement.Path + "@" + version
	}
	if info.Version == "" {
		return "(devel)"
	}
	return info.Version
}

func inspectLicense(dir string) (string, []string, bool, error) {
	if dir == "" {
		return "UNKNOWN", nil, false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, false, err
	}
	var licenses, notices []string
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		isLicense := strings.HasPrefix(lower, "license") || strings.HasPrefix(lower, "copying")
		isNotice := strings.HasPrefix(lower, "notice")
		if !isLicense && !isNotice {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", nil, false, err
		}
		if isLicense {
			licenses = append(licenses, name)
			if id := classifyLicense(string(content)); id != "UNKNOWN" {
				ids = append(ids, strings.Split(id, " OR ")...)
			}
		}
		if isNotice {
			notices = append(notices, name)
		}
	}
	sort.Strings(licenses)
	sort.Strings(notices)
	return mergeLicenses(ids), append(licenses, notices...), len(notices) > 0, nil
}

// mergeLicenses combines per-file results. LGPL and AGPL texts reference the
// GNU GPL, so a module that ships both COPYING and COPYING.LESSER must not be
// reported as GPL OR LGPL: the LGPL is the operative grant and the GPL text is
// its base. Unknown files are omitted in favour of a recognised licence.
func mergeLicenses(ids []string) string {
	set := map[string]struct{}{}
	for _, id := range ids {
		if id != "" {
			set[id] = struct{}{}
		}
	}
	if _, ok := set["AGPL-3.0-only"]; ok {
		delete(set, "GPL-3.0-only")
	}
	if _, ok := set["LGPL-3.0-only"]; ok {
		delete(set, "GPL-3.0-only")
	}
	if len(set) == 0 {
		return "UNKNOWN"
	}
	merged := make([]string, 0, len(set))
	for id := range set {
		merged = append(merged, id)
	}
	sort.Strings(merged)
	return strings.Join(merged, " OR ")
}

func classifyLicense(text string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if normalized == "" {
		return "UNKNOWN"
	}
	// Licence titles live at the top of the file. Secondary-licence clauses
	// (for example MPL 2.0 section 3.3) mention the GPL family later and must
	// not turn an MPL file into an AGPL/LGPL/GPL file.
	head := normalized
	if len(head) > 600 {
		head = head[:600]
	}
	var found []string
	add := func(id string) {
		for _, existing := range found {
			if existing == id {
				return
			}
		}
		found = append(found, id)
	}
	if strings.Contains(normalized, "apache license") && strings.Contains(normalized, "version 2.0") {
		add("Apache-2.0")
	}
	if strings.Contains(normalized, "mit license") ||
		strings.Contains(normalized, "permission is hereby granted, free of charge") {
		add("MIT")
	}
	if strings.Contains(normalized, "redistribution and use in source and binary forms") {
		if strings.Contains(normalized, "neither the name") {
			add("BSD-3-Clause")
		} else {
			add("BSD-2-Clause")
		}
	}
	iscGrant := strings.Contains(normalized, "permission to use, copy, modify, and distribute this software") ||
		strings.Contains(normalized, "permission to use, copy, modify, and/or distribute this software")
	if iscGrant && strings.Contains(normalized, "the software is provided") {
		add("ISC")
	}
	if strings.Contains(head, "mozilla public license") &&
		strings.Contains(head, "version 2.0") {
		add("MPL-2.0")
	}
	// The GPL family shares too much wording to test independently: the AGPL
	// and LGPL texts both reference the GNU GPL. Detect the more specific
	// variants first and treat the plain GPL as a fallback.
	agpl := strings.Contains(head, "gnu affero general public license")
	lgpl := strings.Contains(head, "gnu lesser general public license")
	if agpl {
		add("AGPL-3.0-only")
	}
	if lgpl {
		add("LGPL-3.0-only")
	}
	if !agpl && !lgpl &&
		strings.Contains(head, "gnu general public license") &&
		strings.Contains(head, "version 3") {
		add("GPL-3.0-only")
	}
	if strings.Contains(normalized, "this is free and unencumbered software released into the public domain") {
		add("Unlicense")
	}
	if strings.Contains(normalized, "cc0 1.0 universal") {
		add("CC0-1.0")
	}
	if strings.Contains(normalized, "creative commons attribution 4.0") {
		add("CC-BY-4.0")
	}
	if len(found) == 0 {
		return "UNKNOWN"
	}
	sort.Strings(found)
	return strings.Join(found, " OR ")
}

func renderMarkdown(rep report) []byte {
	var buf bytes.Buffer
	buf.WriteString("# Dependency license matrix\n\n")
	buf.WriteString("Generated by `go run ./tools/dependencyreport`; do not edit by hand. ")
	buf.WriteString("This inventory covers modules linked into the command-center runtime surface: ")
	buf.WriteString("`internal/commandcenter`, `controllers`, `routers`, `sdk/adapter` and `benchmark`. ")
	buf.WriteString("It is a review aid, not legal advice.\n\n")
	buf.WriteString("An `UNKNOWN` license or a missing license file blocks a release review until a human ")
	buf.WriteString("records the upstream terms here. `NOTICE` records whether the module ships a notice file.\n\n")
	counts := map[string]int{}
	direct := 0
	for _, module := range rep.Modules {
		counts[module.License]++
		if module.Direct {
			direct++
		}
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fmt.Fprintf(&buf, "- Modules: **%d** (%d direct, %d indirect)\n", len(rep.Modules), direct, len(rep.Modules)-direct)
	for _, key := range keys {
		fmt.Fprintf(&buf, "- %s: **%d**\n", key, counts[key])
	}
	buf.WriteString("\n| Module | Version | License | Evidence | NOTICE | Direct |\n")
	buf.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, module := range rep.Modules {
		version := module.Version
		if strings.Contains(version, "|") {
			version = strings.ReplaceAll(version, "|", "\\|")
		}
		evidence := strings.Join(module.LicenseFiles, ", ")
		if evidence == "" {
			evidence = "missing"
		}
		notice := "no"
		if module.Notice {
			notice = "yes"
		}
		direct := "no"
		if module.Direct {
			direct = "yes"
		}
		fmt.Fprintf(&buf, "| `%s` | %s | %s | %s | %s | %s |\n",
			module.Path, version, module.License, evidence, notice, direct)
	}
	buf.WriteString("\n## Review procedure\n\n")
	buf.WriteString("1. Run `go run ./tools/dependencyreport` after any `go.mod` change.\n")
	buf.WriteString("2. Run `go run ./tools/dependencyreport -check` in review or CI to detect drift.\n")
	buf.WriteString("3. For every `UNKNOWN`, read the upstream license and replace the entry only after ")
	buf.WriteString("a human records the terms and obligations in this file or an ADR.\n")
	buf.WriteString("4. A new copyleft, source-available, or missing license is a release blocker until ")
	buf.WriteString("the dependency review explicitly accepts it.\n")
	return buf.Bytes()
}

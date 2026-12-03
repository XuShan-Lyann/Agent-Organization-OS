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
//
// SPDX-License-Identifier: Apache-2.0

// Package gitdiagnostics compares explicitly supplied, read-only Git snapshot
// observations. It has no repository, filesystem, process, network, or Store
// access. Findings are diagnostic only; they cannot authorize or execute work.
package gitdiagnostics

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxStatusBytes   = 4 * 1024 * 1024
	maxStatusRecords = 4096
	maxPathBytes     = 4096
	maxOverlaps      = 4096

	DiagnosticOnly = "diagnostic_only_non_authoritative"
)

// Change preserves Git's two status bytes and the raw, repository-relative
// pathname. Renamed/copied entries name the destination first and the source
// second in porcelain v1 -z. A pathname need not contain valid UTF-8.
type Change struct {
	Status       string
	Path         string
	OriginalPath string
}

// ParsePorcelainV1Z accepts the machine-readable, NUL-terminated status format
// (without a branch header). See https://git-scm.com/docs/git-status.
// Malformed or oversized input returns an error, never a partial clean result.
func ParsePorcelainV1Z(raw []byte) ([]Change, error) {
	if len(raw) > maxStatusBytes {
		return nil, fmt.Errorf("Git status exceeds the byte limit")
	}
	changes := make([]Change, 0)
	for len(raw) > 0 {
		if len(changes) >= maxStatusRecords {
			return nil, fmt.Errorf("Git status exceeds the record limit")
		}
		record, rest, terminated := bytes.Cut(raw, []byte{0})
		if !terminated || len(record) < 4 || record[2] != ' ' {
			return nil, fmt.Errorf("Git status record %d has malformed framing", len(changes)+1)
		}
		status := string(record[:2])
		if !validStatus(status) {
			return nil, fmt.Errorf("Git status record %d has unsupported XY status", len(changes)+1)
		}
		change := Change{Status: status, Path: string(record[3:])}
		if !validGitPath(change.Path, status == "??" || status == "!!") {
			return nil, fmt.Errorf("Git status record %d has an invalid relative path", len(changes)+1)
		}
		raw = rest
		if strings.ContainsAny(status, "RC") {
			origin, remaining, terminated := bytes.Cut(raw, []byte{0})
			if !terminated || !validGitPath(string(origin), false) {
				return nil, fmt.Errorf("Git status record %d has an invalid or missing original path", len(changes)+1)
			}
			change.OriginalPath = string(origin)
			raw = remaining
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func unmerged(status string) bool {
	switch status {
	case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
		return true
	default:
		return false
	}
}

func validStatus(status string) bool {
	if len(status) != 2 {
		return false
	}
	if status == "??" || status == "!!" || unmerged(status) {
		return true
	}
	x, y := status[0], status[1]
	switch x {
	case ' ':
		return strings.ContainsRune("AMTDRC", rune(y))
	case 'D':
		return y == ' '
	case 'M', 'T', 'A', 'R', 'C':
		return strings.ContainsRune(" MTD", rune(y))
	default:
		return false
	}
}

// Git always uses slash-separated repository paths. Backslashes, whitespace,
// non-UTF-8 bytes, etc. are not interpreted as quoting or OS paths here.
func validGitPath(value string, allowDirectory bool) bool {
	if len(value) == 0 || len(value) > maxPathBytes || strings.ContainsRune(value, '\x00') {
		return false
	}
	if allowDirectory {
		value = strings.TrimSuffix(value, "/")
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// PathStyle is explicit, rather than inferred from the OS running this code;
// a Windows host can also receive a POSIX observation from WSL or a remote.
type PathStyle string

const (
	POSIX   PathStyle = "posix"
	Windows PathStyle = "windows"
)

// RepositoryIdentity identifies the namespace and the absolute common Git
// directory reported by an authorized observation. Linked worktrees may share
// that directory; separate clones and host namespaces do not. This is lexical
// normalization, not a filesystem, remote origin, or repository proof.
type RepositoryIdentity struct {
	Namespace string
	Style     PathStyle
	CommonDir string
}

// NormalizeRepositoryKey accepts only an absolute canonical common-directory
// observation (see git rev-parse --path-format=absolute --git-common-dir).
// There is no fallback to the caller's current directory, symlink resolution,
// or implicit case folding of names. Windows drive letters and separators are
// normalized; all other components remain exact.
func NormalizeRepositoryKey(in RepositoryIdentity) (RepositoryIdentity, error) {
	if !validNamespace(in.Namespace) {
		return RepositoryIdentity{}, fmt.Errorf("Git repository requires an explicit namespace token")
	}
	value := in.CommonDir
	if value == "" || len(value) > maxPathBytes || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return RepositoryIdentity{}, fmt.Errorf("Git common directory is missing or invalid")
	}
	var prefix, rest string
	unc := false
	switch in.Style {
	case POSIX:
		if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
			return RepositoryIdentity{}, fmt.Errorf("POSIX Git common directory must be absolute")
		}
		prefix, rest = "/", value[1:]
	case Windows:
		value = strings.ReplaceAll(value, `\`, "/")
		if len(value) >= 3 && asciiLetter(value[0]) && value[1:3] == ":/" {
			prefix, rest = strings.ToUpper(value[:1])+":/", value[3:]
		} else if strings.HasPrefix(value, "//") {
			prefix, rest, unc = "//", value[2:], true
		} else {
			return RepositoryIdentity{}, fmt.Errorf("Windows Git common directory must have an absolute drive or UNC path")
		}
	default:
		return RepositoryIdentity{}, fmt.Errorf("unknown Git repository path style")
	}
	// Reject ambiguous segments instead of resolving .. across possible links.
	// One final separator is harmless, including on a UNC share root.
	if rest != "" {
		if strings.HasSuffix(rest, "//") {
			return RepositoryIdentity{}, fmt.Errorf("Git common directory has ambiguous separators")
		}
		rest = strings.TrimSuffix(rest, "/")
		parts := strings.Split(rest, "/")
		if unc && len(parts) < 2 {
			return RepositoryIdentity{}, fmt.Errorf("UNC Git common directory requires a host and share")
		}
		for _, part := range parts {
			if part == "" || part == "." || part == ".." {
				return RepositoryIdentity{}, fmt.Errorf("Git common directory is not canonical")
			}
			if in.Style == Windows && (strings.ContainsAny(part, `<>:"|?*`) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
				return RepositoryIdentity{}, fmt.Errorf("Windows Git common directory has ambiguous components")
			}
		}
	} else if unc {
		return RepositoryIdentity{}, fmt.Errorf("UNC Git common directory requires a host and share")
	}
	in.CommonDir = prefix + rest
	return in, nil
}

func asciiLetter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func validNamespace(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if asciiLetter(c) || c >= '0' && c <= '9' {
			continue
		}
		if i == 0 || !strings.ContainsRune("_.:-", rune(c)) {
			return false
		}
	}
	return true
}

// NormalizeObjectID checks complete SHA-1/SHA-256 hexadecimal object IDs. It
// does not resolve a revision or assert that the object exists or is a commit.
func NormalizeObjectID(value string) (string, error) {
	if len(value) != 40 && len(value) != 64 {
		return "", fmt.Errorf("Git object ID must have 40 or 64 hexadecimal digits")
	}
	nonzero := false
	for i := range len(value) {
		c := value[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", fmt.Errorf("Git object ID is not hexadecimal")
		}
		nonzero = nonzero || c != '0'
	}
	if !nonzero {
		return "", fmt.Errorf("Git object ID cannot be the zero sentinel")
	}
	return strings.ToLower(value), nil
}

// Snapshot contains supplied observations only. Porcelain describes current
// staged/unstaged/untracked changes, not committed differences between IDs.
// A nil Porcelain slice means unavailable; a non-nil empty slice represents
// observed empty output. The caller must still verify provenance/completeness.
type Snapshot struct {
	Repository RepositoryIdentity
	CommitID   string
	Porcelain  []byte
}

type VersionRelation string

const (
	NotComparable         VersionRelation = "not_comparable"
	SameID                VersionRelation = "same_id"
	DifferentID           VersionRelation = "different_id"
	DifferentObjectFormat VersionRelation = "different_object_format"
)

type OverlapKind string

const (
	ExactPath  OverlapKind = "exact_path"
	NestedPath OverlapKind = "nested_path"
)

// Overlap reports a lexical path collision, not a guaranteed merge conflict.
// Directory markers are removed and names are compared byte-for-byte.
type Overlap struct {
	LeftPath  string
	RightPath string
	Kind      OverlapKind
}

// Report deliberately has no pass/safe-to-merge flag. A missing overlap is
// not evidence of merge safety, or permission to run or accept a task.
type Report struct {
	SameRepository bool
	Version        VersionRelation
	Overlaps       []Overlap
	LeftUnmerged   []string
	RightUnmerged  []string
	SideEffects    bool
	Authority      string
}

type observedSnapshot struct {
	repository RepositoryIdentity
	id         string
	paths      map[string]struct{}
	unmerged   []string
}

func observe(snapshot Snapshot) (observedSnapshot, error) {
	if snapshot.Porcelain == nil {
		return observedSnapshot{}, fmt.Errorf("Git status observation is unavailable")
	}
	key, err := NormalizeRepositoryKey(snapshot.Repository)
	if err != nil {
		return observedSnapshot{}, err
	}
	id, err := NormalizeObjectID(snapshot.CommitID)
	if err != nil {
		return observedSnapshot{}, err
	}
	changes, err := ParsePorcelainV1Z(snapshot.Porcelain)
	if err != nil {
		return observedSnapshot{}, err
	}
	paths := make(map[string]struct{}, len(changes))
	conflicts := make(map[string]struct{})
	for _, change := range changes {
		if change.Status == "!!" {
			continue
		}
		name := strings.TrimSuffix(change.Path, "/")
		paths[name] = struct{}{}
		if change.OriginalPath != "" {
			// Include the source of a copy as a conservative scope dependency,
			// not a claim that the file was written.
			paths[change.OriginalPath] = struct{}{}
		}
		if unmerged(change.Status) {
			conflicts[name] = struct{}{}
		}
	}
	return observedSnapshot{repository: key, id: id, paths: paths, unmerged: sortedPaths(conflicts)}, nil
}

func sortedPaths(paths map[string]struct{}) []string {
	result := make([]string, 0, len(paths))
	for name := range paths {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// CompareSnapshots compares two well-formed observations. Different host or
// common-directory keys have no comparable version or path relationship;
// differing hash formats also cannot establish equal/different commits.
func CompareSnapshots(left, right Snapshot) (Report, error) {
	a, err := observe(left)
	if err != nil {
		return Report{}, fmt.Errorf("left snapshot: %w", err)
	}
	b, err := observe(right)
	if err != nil {
		return Report{}, fmt.Errorf("right snapshot: %w", err)
	}
	report := Report{
		SameRepository: a.repository == b.repository,
		Version:        NotComparable,
		Overlaps:       make([]Overlap, 0),
		LeftUnmerged:   a.unmerged,
		RightUnmerged:  b.unmerged,
		Authority:      DiagnosticOnly,
	}
	if !report.SameRepository {
		return report, nil
	}
	switch {
	case len(a.id) != len(b.id):
		report.Version = DifferentObjectFormat
	case a.id == b.id:
		report.Version = SameID
	default:
		report.Version = DifferentID
	}
	// Membership lookups over exact names and slash-delimited ancestors avoid
	// a Cartesian comparison of both path lists. Bound output expansion as well.
	add := func(l, r string, kind OverlapKind) error {
		if len(report.Overlaps) >= maxOverlaps {
			return fmt.Errorf("Git path comparison exceeds the overlap limit")
		}
		report.Overlaps = append(report.Overlaps, Overlap{LeftPath: l, RightPath: r, Kind: kind})
		return nil
	}
	for name := range a.paths {
		if _, exists := b.paths[name]; exists {
			if err := add(name, name, ExactPath); err != nil {
				return Report{}, err
			}
		}
		for i := range len(name) {
			if name[i] == '/' {
				if _, exists := b.paths[name[:i]]; exists {
					if err := add(name, name[:i], NestedPath); err != nil {
						return Report{}, err
					}
				}
			}
		}
	}
	for name := range b.paths {
		for i := range len(name) {
			if name[i] == '/' {
				if _, exists := a.paths[name[:i]]; exists {
					if err := add(name[:i], name, NestedPath); err != nil {
						return Report{}, err
					}
				}
			}
		}
	}
	sort.Slice(report.Overlaps, func(i, j int) bool {
		left, right := report.Overlaps[i], report.Overlaps[j]
		if left.LeftPath != right.LeftPath {
			return left.LeftPath < right.LeftPath
		}
		return left.RightPath < right.RightPath
	})
	return report, nil
}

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

package gitdiagnostics

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParsePorcelainV1ZPreservesRawPaths(t *testing.T) {
	raw := []byte("M  staged.go\x00 M src/a b\t\n.go\x00R  new-name\x00old-name\x00 C copy\x00source\x00UU clash.go\x00?? workspace/\x00!! ignored/\x00 T type-change\x00 M literal\\backslash\x00 M raw-\xff\x00")
	want := []Change{
		{Status: "M ", Path: "staged.go"},
		{Status: " M", Path: "src/a b\t\n.go"},
		{Status: "R ", Path: "new-name", OriginalPath: "old-name"},
		{Status: " C", Path: "copy", OriginalPath: "source"},
		{Status: "UU", Path: "clash.go"},
		{Status: "??", Path: "workspace/"},
		{Status: "!!", Path: "ignored/"},
		{Status: " T", Path: "type-change"},
		{Status: " M", Path: "literal\\backslash"},
		{Status: " M", Path: "raw-\xff"},
	}
	before := bytes.Clone(raw)
	got, err := ParsePorcelainV1Z(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ParsePorcelainV1Z() = %#v, %v; want %#v", got, err, want)
	}
	if !bytes.Equal(raw, before) {
		t.Fatal("parser mutated input")
	}
	if got, err := ParsePorcelainV1Z(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty status = %v, %v", got, err)
	}
}

func TestParsePorcelainV1ZRejectsMalformedOrOversizedInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"missing-terminator", []byte(" M file")},
		{"empty-record", []byte("\x00")},
		{"empty-path", []byte("M  \x00")},
		{"bad-separator", []byte("MMfile\x00")},
		{"unknown-status", []byte("Z? file\x00")},
		{"unmerged-invalid", []byte("UM file\x00")},
		{"branch-header", []byte("## main\x00")},
		{"absolute-path", []byte(" M /file\x00")},
		{"dot-component", []byte(" M src/./file\x00")},
		{"parent-component", []byte(" M src/../file\x00")},
		{"empty-component", []byte(" M src//file\x00")},
		{"trailing-slash-tracked", []byte(" M dir/\x00")},
		{"missing-rename-source", []byte("R  dst\x00")},
		{"empty-copy-source", []byte("C  dst\x00\x00")},
		{"bad-copy-source", []byte("C  dst\x00../src\x00")},
		{"valid-prefix-truncated", []byte("?? good\x00 M partial")},
		{"too-long-path", []byte(" M " + strings.Repeat("x", maxPathBytes+1) + "\x00")},
		{"too-many-records", []byte(strings.Repeat(" M file\x00", maxStatusRecords+1))},
		{"too-many-bytes", make([]byte, maxStatusBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePorcelainV1Z(tc.raw)
			if err == nil || got != nil {
				t.Fatalf("malformed input returned %d records, %v", len(got), err)
			}
		})
	}
}

func TestRepositoryIdentityNormalizationKeepsNamespacesAndCase(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   RepositoryIdentity
		want string
	}{
		{"posix", RepositoryIdentity{Namespace: "local-linux", Style: POSIX, CommonDir: "/repo/Example/.git/"}, "/repo/Example/.git"},
		{"wsl", RepositoryIdentity{Namespace: "wsl:demo", Style: POSIX, CommonDir: "/mnt/c/repo/.git"}, "/mnt/c/repo/.git"},
		{"windows", RepositoryIdentity{Namespace: "local-windows", Style: Windows, CommonDir: `c:\repo\Example\.git\`}, "C:/repo/Example/.git"},
		{"unc", RepositoryIdentity{Namespace: "local-windows", Style: Windows, CommonDir: `\\host\share\repo\.git`}, "//host/share/repo/.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeRepositoryKey(tc.in)
			if err != nil || got.CommonDir != tc.want || got.Namespace != tc.in.Namespace || got.Style != tc.in.Style {
				t.Fatalf("normalized identity = %+v, %v", got, err)
			}
		})
	}
	first := RepositoryIdentity{Namespace: "local", Style: POSIX, CommonDir: "/repo/A/.git"}
	for _, other := range []RepositoryIdentity{
		{Namespace: "remote:example", Style: POSIX, CommonDir: first.CommonDir},
		{Namespace: "local", Style: POSIX, CommonDir: "/repo/a/.git"},
	} {
		a, errA := NormalizeRepositoryKey(first)
		b, errB := NormalizeRepositoryKey(other)
		if errA != nil || errB != nil || a == b {
			t.Fatalf("distinct identities must not be merged: %+v %+v, %v %v", a, b, errA, errB)
		}
	}
}

func TestRepositoryIdentityRejectsUnverifiedPathFallbacks(t *testing.T) {
	for _, tc := range []RepositoryIdentity{
		{Namespace: "local", Style: POSIX, CommonDir: ""},
		{Namespace: "local", Style: POSIX, CommonDir: ".git"},
		{Namespace: "local", Style: POSIX, CommonDir: "/repo/../other/.git"},
		{Namespace: "local", Style: POSIX, CommonDir: "/repo//.git"},
		{Namespace: "local", Style: POSIX, CommonDir: "/repo/.git\nother"},
		{Namespace: "local", Style: Windows, CommonDir: `C:repo\.git`},
		{Namespace: "local", Style: Windows, CommonDir: `\repo\.git`},
		{Namespace: "local", Style: Windows, CommonDir: `\\?\C:\repo\.git`},
		{Namespace: "local", Style: Windows, CommonDir: `\\server`},
		{Namespace: "local", Style: Windows, CommonDir: `C:\repo.\.git`},
		{Namespace: "", Style: POSIX, CommonDir: "/repo/.git"},
		{Namespace: "https://example.com", Style: POSIX, CommonDir: "/repo/.git"},
		{Namespace: "local", Style: "unknown", CommonDir: "/repo/.git"},
	} {
		if key, err := NormalizeRepositoryKey(tc); err == nil || key != (RepositoryIdentity{}) {
			t.Errorf("invalid identity accepted: %+v => %+v, %v", tc, key, err)
		}
	}
}

func TestNormalizeObjectIDRequiresFullNonzeroHex(t *testing.T) {
	for _, n := range []int{40, 64} {
		in := strings.Repeat("A", n)
		if got, err := NormalizeObjectID(in); err != nil || got != strings.ToLower(in) {
			t.Fatalf("normalizing %d-digit ID: %q, %v", n, got, err)
		}
	}
	for _, in := range []string{"", "HEAD", "abcdef1", strings.Repeat("a", 39), strings.Repeat("a", 41), strings.Repeat("z", 40), strings.Repeat("0", 40), strings.Repeat("0", 64), strings.Repeat("a", 40) + "^{commit}", " " + strings.Repeat("a", 40)} {
		if got, err := NormalizeObjectID(in); err == nil || got != "" {
			t.Errorf("invalid object ID accepted: %q", in)
		}
	}
}

func snapshot(status string) Snapshot {
	return Snapshot{
		Repository: RepositoryIdentity{Namespace: "fixture-host", Style: POSIX, CommonDir: "/synthetic/repository/.git"},
		CommitID:   strings.Repeat("a", 40),
		Porcelain:  []byte(status),
	}
}

func TestCompareSnapshotsDiagnosesOverlapsVersionsAndUnmergedPaths(t *testing.T) {
	left := snapshot("R  new/name\x00old/name\x00 C copy\x00source\x00?? dir/\x00 M src/app.go\x00!! ignored\x00UU unresolved\x00")
	right := snapshot(" M old/name\x00 M new/name\x00 M source\x00 M copy\x00?? dir/file\x00 M src/app.go\x00 M dirish/file\x00 M ignored\x00AA conflict\x00")
	right.CommitID = strings.Repeat("b", 40)
	leftBefore, rightBefore := bytes.Clone(left.Porcelain), bytes.Clone(right.Porcelain)
	got, err := CompareSnapshots(left, right)
	if err != nil {
		t.Fatal(err)
	}
	want := []Overlap{
		{LeftPath: "copy", RightPath: "copy", Kind: ExactPath},
		{LeftPath: "dir", RightPath: "dir/file", Kind: NestedPath},
		{LeftPath: "new/name", RightPath: "new/name", Kind: ExactPath},
		{LeftPath: "old/name", RightPath: "old/name", Kind: ExactPath},
		{LeftPath: "source", RightPath: "source", Kind: ExactPath},
		{LeftPath: "src/app.go", RightPath: "src/app.go", Kind: ExactPath},
	}
	if !got.SameRepository || got.Version != DifferentID || got.SideEffects || got.Authority != DiagnosticOnly || !reflect.DeepEqual(got.Overlaps, want) || !reflect.DeepEqual(got.LeftUnmerged, []string{"unresolved"}) || !reflect.DeepEqual(got.RightUnmerged, []string{"conflict"}) {
		t.Fatalf("unexpected report: %+v", got)
	}
	if !bytes.Equal(leftBefore, left.Porcelain) || !bytes.Equal(rightBefore, right.Porcelain) {
		t.Fatal("comparison mutated snapshots")
	}
	// Results are deterministic across record order, and prefix matching is symmetric.
	left.Porcelain = []byte("UU unresolved\x00 M src/app.go\x00!! ignored\x00 C copy\x00source\x00?? dir/\x00R  new/name\x00old/name\x00")
	if reordered, err := CompareSnapshots(left, right); err != nil || !reflect.DeepEqual(reordered, got) {
		t.Fatalf("reordered report = %+v, %v", reordered, err)
	}
	if reverse, err := CompareSnapshots(snapshot(" M dir/file\x00"), snapshot("?? dir/\x00")); err != nil || !reflect.DeepEqual(reverse.Overlaps, []Overlap{{LeftPath: "dir/file", RightPath: "dir", Kind: NestedPath}}) {
		t.Fatalf("reverse overlap = %+v, %v", reverse, err)
	}
}

func TestCompareSnapshotsSeparatesUnknownAndDifferentVersions(t *testing.T) {
	left := snapshot(" M same-file\x00")
	for _, tc := range []struct {
		name           string
		modify         func(*Snapshot)
		sameRepository bool
		version        VersionRelation
		overlaps       int
	}{
		{"same-id-uppercase", func(s *Snapshot) { s.CommitID = strings.ToUpper(s.CommitID) }, true, SameID, 1},
		{"different-id", func(s *Snapshot) { s.CommitID = strings.Repeat("b", 40) }, true, DifferentID, 1},
		{"different-format", func(s *Snapshot) { s.CommitID = strings.Repeat("a", 64) }, true, DifferentObjectFormat, 1},
		{"different-namespace", func(s *Snapshot) { s.Repository.Namespace = "remote:example" }, false, NotComparable, 0},
		{"different-clone", func(s *Snapshot) { s.Repository.CommonDir = "/synthetic/clone/.git" }, false, NotComparable, 0},
		{"different-case-exact-path", func(s *Snapshot) { s.Porcelain = []byte(" M Same-file\x00") }, true, SameID, 0},
		{"clean-different-id", func(s *Snapshot) { s.Porcelain = []byte{}; s.CommitID = strings.Repeat("b", 40) }, true, DifferentID, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			right := snapshot(" M same-file\x00")
			tc.modify(&right)
			got, err := CompareSnapshots(left, right)
			if err != nil || got.SameRepository != tc.sameRepository || got.Version != tc.version || len(got.Overlaps) != tc.overlaps {
				t.Fatalf("comparison = %+v, %v", got, err)
			}
		})
	}
}

func TestCompareSnapshotsRejectsInvalidAndExcessiveOverlap(t *testing.T) {
	left := snapshot(" M file\x00")
	for _, right := range []Snapshot{
		{Repository: left.Repository, CommitID: "HEAD", Porcelain: left.Porcelain},
		{Repository: left.Repository, CommitID: left.CommitID, Porcelain: []byte(" M truncated")},
		{Repository: left.Repository, CommitID: left.CommitID},
		{CommitID: left.CommitID, Porcelain: left.Porcelain},
	} {
		if got, err := CompareSnapshots(left, right); err == nil || !reflect.DeepEqual(got, Report{}) {
			t.Fatalf("expected no partial report, got %+v, %v", got, err)
		}
	}
	// A small input can generate many ancestor overlaps. Limit the output with
	// an explicit error instead of silently reporting an incomplete result.
	var a, b strings.Builder
	var path string
	for i := 0; i < 100; i++ {
		path += "p/"
		fmt.Fprintf(&a, "?? %s\x00", path)
	}
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, " M %sfile-%d\x00", path, i)
	}
	if got, err := CompareSnapshots(snapshot(a.String()), snapshot(b.String())); err == nil || !reflect.DeepEqual(got, Report{}) {
		t.Fatalf("excessive overlap returned %d matches, %v", len(got.Overlaps), err)
	}
}

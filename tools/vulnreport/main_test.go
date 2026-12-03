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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureStream = `{"config":{"protocol_version":"v1.0.0","scanner_name":"govulncheck","scanner_version":"v1.10.0","db":"https://vuln.go.dev","db_last_modified":"2026-11-24T15:56:00Z","go_version":"go1.27.4","scan_level":"symbol","scan_mode":"source"}}
{"osv":{"id":"GO-1","summary":"reachable bug","aliases":["CVE-1"]}}
{"finding":{"osv":"GO-1","trace":[{"module":"example.com/m","package":"example.com/m/p","function":"Run"}]}}
{"finding":{"osv":"GO-1","trace":[{"module":"example.com/m","package":"example.com/m/p"}]}}
{"finding":{"osv":"GO-1","trace":[{"module":"example.com/m"}]}}
{"osv":{"id":"GO-2","summary":"imported bug"}}
{"finding":{"osv":"GO-2","fixed_version":"v1.2.3","trace":[{"module":"example.com/n","package":"example.com/n/q"}]}}
{"osv":{"id":"GO-3","summary":"module bug"}}
{"finding":{"osv":"GO-3","trace":[{"module":"example.com/o"}]}}
`

func TestReadSnapshotDeduplicatesAndClassifies(t *testing.T) {
	snap, err := readSnapshot(strings.NewReader(fixtureStream))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := snap.Config.ScannerVersion, "v1.10.0"; got != want {
		t.Fatalf("scanner version = %q, want %q", got, want)
	}
	if got, want := len(snap.Vulnerabilities), 3; got != want {
		t.Fatalf("vulnerabilities = %d, want %d", got, want)
	}
	byID := map[string]vulnerability{}
	for _, v := range snap.Vulnerabilities {
		byID[v.ID] = v
	}
	if got := byID["GO-1"]; got.Level != levelReachable || got.Findings != 3 || got.Summary != "reachable bug" || len(got.Aliases) != 1 {
		t.Fatalf("GO-1 = %+v", got)
	}
	if got := byID["GO-2"]; got.Level != levelImported || got.FixedVersion != "v1.2.3" {
		t.Fatalf("GO-2 = %+v", got)
	}
	if got := byID["GO-3"]; got.Level != levelModule {
		t.Fatalf("GO-3 = %+v", got)
	}
}

func TestReadSnapshotRejectsIncompleteReports(t *testing.T) {
	for _, input := range []string{
		"",
		`{"progress":{"message":"Scanning..."}}`,
		`{"progress":{"message":"Scanning..."}}` + "\n" + `{"config":{"protocol_version":"v1.0.0"}}`,
		`{"config":{"protocol_version":"v2.0.0"}}`,
	} {
		if _, err := readSnapshot(strings.NewReader(input)); err == nil {
			t.Errorf("readSnapshot(%q) succeeded; want incomplete or unsupported report error", input)
		}
	}
}

func TestCountLevelsUsesUniqueOSVs(t *testing.T) {
	snap, err := readSnapshot(strings.NewReader(fixtureStream))
	if err != nil {
		t.Fatal(err)
	}
	reachable, importedOnly, moduleOnly := countLevels(snap.Vulnerabilities)
	if reachable != 1 || importedOnly != 1 || moduleOnly != 1 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/1", reachable, importedOnly, moduleOnly)
	}
}

func TestEvaluateBlocksUnlistedAndExpired(t *testing.T) {
	vulns := []vulnerability{
		{ID: "GO-1", Module: "example.com/m", Level: levelReachable},
		{ID: "GO-2", Module: "example.com/n", Level: levelReachable},
		{ID: "GO-3", Module: "example.com/o", Level: levelReachable},
		{ID: "GO-4", Module: "example.com/p", Level: levelImported},
	}
	a := allowlist{Schema: allowlistSchema, Entries: []allowlistEntry{
		{ID: "GO-1", Module: "example.com/m", Reason: "accepted", Expires: "2027-06-30"},
		{ID: "GO-2", Module: "example.com/n", Reason: "expired", Expires: "2026-01-01"},
	}}
	got := evaluate(vulns, a, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if len(got.Blocked) != 2 {
		t.Fatalf("blocked = %+v, want 2", got.Blocked)
	}
	if got.Blocked[0].Vulnerability.ID != "GO-2" || !strings.Contains(got.Blocked[0].Reason, "expired") {
		t.Fatalf("first block = %+v", got.Blocked[0])
	}
	if got.Blocked[1].Vulnerability.ID != "GO-3" || !strings.Contains(got.Blocked[1].Reason, "no allowlist") {
		t.Fatalf("second block = %+v", got.Blocked[1])
	}
	if len(got.Expired) != 1 || got.Expired[0].ID != "GO-2" {
		t.Fatalf("expired = %+v", got.Expired)
	}
}

func TestReadAllowlistRejectsBadEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "allow.json")
	cases := []string{
		`{"schema":"wrong","entries":[]}`,
		`{"schema":"openagent.vulnerability-allowlist/v1","entries":[{"id":"GO-1","module":"m","reason":"r","expires":"2027-01-01"},{"id":"GO-1","module":"m","reason":"r","expires":"2027-01-01"}]}`,
		`{"schema":"openagent.vulnerability-allowlist/v1","entries":[{"id":"GO-1","module":"m","reason":"r","expires":"not-a-date"}]}`,
	}
	for _, tc := range cases {
		if err := os.WriteFile(path, []byte(tc), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readAllowlist(path); err == nil {
			t.Fatalf("expected error for %s", tc)
		}
	}
}

func TestRunGate(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "vuln.json")
	allow := filepath.Join(dir, "allow.json")
	if err := os.WriteFile(input, []byte(fixtureStream), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(allow, []byte(`{"schema":"openagent.vulnerability-allowlist/v1","entries":[{"id":"GO-1","module":"example.com/m","reason":"accepted","expires":"2027-06-30"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"-input", input, "-allowlist", allow}, &out, &errOut); code != 0 {
		t.Fatalf("run code = %d, stderr = %s, stdout = %s", code, errOut.String(), out.String())
	}
	if !strings.Contains(out.String(), "gate: PASS") {
		t.Fatalf("stdout = %s", out.String())
	}

	if err := os.WriteFile(allow, []byte(`{"schema":"openagent.vulnerability-allowlist/v1","entries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"-input", input, "-allowlist", allow}, &out, &errOut); code != 1 {
		t.Fatalf("run code = %d, want 1; stdout = %s", code, out.String())
	}
	if !strings.Contains(out.String(), "gate: FAIL") {
		t.Fatalf("stdout = %s", out.String())
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		f    finding
		want level
	}{
		{"function wins", finding{Trace: []frame{{Module: "m"}, {Function: "f"}}}, levelReachable},
		{"package", finding{Trace: []frame{{Module: "m"}, {Package: "p"}}}, levelImported},
		{"module", finding{Trace: []frame{{Module: "m"}}}, levelModule},
	}
	for _, tc := range cases {
		if got := classify(tc.f); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

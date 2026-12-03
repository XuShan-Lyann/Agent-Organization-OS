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

// Command vulnreport summarizes a govulncheck JSON stream and enforces a
// checked-in allowlist for reachable vulnerabilities that cannot be fixed
// upstream yet.
//
// Usage:
//
//	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -json ./... > govulncheck.json
//	go run ./tools/vulnreport -input govulncheck.json \
//	  -allowlist docs/vulnerability-allowlist.json
//
// Exit codes: 0 means every reachable vulnerability is allowlisted; 1 means at
// least one reachable vulnerability is unallowlisted or its exception expired;
// 2 means the input or allowlist could not be read.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

const allowlistSchema = "openagent.vulnerability-allowlist/v1"

type config struct {
	ProtocolVersion string `json:"protocol_version"`
	ScannerName     string `json:"scanner_name"`
	ScannerVersion  string `json:"scanner_version"`
	DB              string `json:"db"`
	DBLastModified  string `json:"db_last_modified"`
	GoVersion       string `json:"go_version"`
	ScanLevel       string `json:"scan_level"`
	ScanMode        string `json:"scan_mode"`
}

type osv struct {
	ID               string         `json:"id"`
	Summary          string         `json:"summary"`
	Details          string         `json:"details"`
	Aliases          []string       `json:"aliases"`
	DatabaseSpecific map[string]any `json:"database_specific"`
}

type frame struct {
	Module   string `json:"module"`
	Version  string `json:"version"`
	Package  string `json:"package"`
	Function string `json:"function"`
	Receiver string `json:"receiver"`
}

type finding struct {
	OSV          string  `json:"osv"`
	FixedVersion string  `json:"fixed_version"`
	Trace        []frame `json:"trace"`
}

type message struct {
	Config  *config  `json:"config"`
	OSV     *osv     `json:"osv"`
	Finding *finding `json:"finding"`
}

type level int

const (
	levelModule level = iota
	levelImported
	levelReachable
)

func (l level) String() string {
	switch l {
	case levelReachable:
		return "reachable"
	case levelImported:
		return "imported"
	default:
		return "module"
	}
}

func classify(f finding) level {
	for _, fr := range f.Trace {
		if fr.Function != "" {
			return levelReachable
		}
	}
	for _, fr := range f.Trace {
		if fr.Package != "" {
			return levelImported
		}
	}
	return levelModule
}

func primaryModule(f finding) string {
	for _, fr := range f.Trace {
		if fr.Module != "" {
			return fr.Module
		}
	}
	return "(unknown)"
}

// vulnerability is one OSV/module pair, deduplicated across all call paths.
type vulnerability struct {
	ID           string
	Module       string
	Summary      string
	Aliases      []string
	FixedVersion string
	Level        level
	Findings     int
}

type snapshot struct {
	Config          config
	Vulnerabilities []vulnerability
}

type gateResult struct {
	Blocked []blockedVulnerability
	Expired []allowlistEntry
}

type blockedVulnerability struct {
	Vulnerability vulnerability
	Reason        string
}

type allowlist struct {
	Schema  string           `json:"schema"`
	Entries []allowlistEntry `json:"entries"`
}

type allowlistEntry struct {
	ID                   string   `json:"id"`
	Module               string   `json:"module"`
	Reason               string   `json:"reason"`
	CompensatingControls []string `json:"compensating_controls"`
	Expires              string   `json:"expires"`
	Owner                string   `json:"owner"`
}

// readSnapshot parses the stream of concatenated JSON objects produced by
// govulncheck -json.
func readSnapshot(r io.Reader) (snapshot, error) {
	dec := json.NewDecoder(r)
	var (
		cfg        config
		configSeen bool
		messageNo  int
		osvs       = map[string]osv{}
		byID       = map[string]*vulnerability{}
	)
	for {
		var m message
		if err := dec.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return snapshot{}, fmt.Errorf("decode govulncheck stream: %w", err)
		}
		messageNo++
		switch {
		case m.Config != nil:
			if configSeen || messageNo != 1 {
				return snapshot{}, errors.New("govulncheck config must be the first and only config message")
			}
			cfg = *m.Config
			if cfg.ProtocolVersion != "v1.0.0" {
				return snapshot{}, fmt.Errorf("unsupported govulncheck protocol version %q", cfg.ProtocolVersion)
			}
			configSeen = true
		case m.OSV != nil:
			if !configSeen {
				return snapshot{}, errors.New("govulncheck stream is missing its config message")
			}
			osvs[m.OSV.ID] = *m.OSV
		case m.Finding != nil:
			if !configSeen {
				return snapshot{}, errors.New("govulncheck stream is missing its config message")
			}
			f := *m.Finding
			key := f.OSV + "\x00" + primaryModule(f)
			v, ok := byID[key]
			if !ok {
				v = &vulnerability{ID: f.OSV, Module: primaryModule(f), Level: levelModule}
				byID[key] = v
			}
			v.Findings++
			if l := classify(f); l > v.Level {
				v.Level = l
			}
			if f.FixedVersion != "" {
				v.FixedVersion = f.FixedVersion
			}
		}
	}
	if !configSeen {
		return snapshot{}, errors.New("govulncheck stream is empty or missing its config message")
	}
	for _, v := range byID {
		if o, ok := osvs[v.ID]; ok {
			v.Summary = o.Summary
			v.Aliases = append([]string(nil), o.Aliases...)
		}
	}
	out := snapshot{Config: cfg}
	for _, v := range byID {
		out.Vulnerabilities = append(out.Vulnerabilities, *v)
	}
	sort.Slice(out.Vulnerabilities, func(i, j int) bool {
		if out.Vulnerabilities[i].Level != out.Vulnerabilities[j].Level {
			return out.Vulnerabilities[i].Level > out.Vulnerabilities[j].Level
		}
		if out.Vulnerabilities[i].ID != out.Vulnerabilities[j].ID {
			return out.Vulnerabilities[i].ID < out.Vulnerabilities[j].ID
		}
		return out.Vulnerabilities[i].Module < out.Vulnerabilities[j].Module
	})
	return out, nil
}

func readAllowlist(path string) (allowlist, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return allowlist{}, err
	}
	var a allowlist
	if err := json.Unmarshal(data, &a); err != nil {
		return allowlist{}, fmt.Errorf("parse allowlist: %w", err)
	}
	if a.Schema != allowlistSchema {
		return allowlist{}, fmt.Errorf("allowlist schema %q, want %q", a.Schema, allowlistSchema)
	}
	seen := map[string]bool{}
	for _, e := range a.Entries {
		if e.ID == "" || e.Module == "" {
			return allowlist{}, fmt.Errorf("allowlist entry needs id and module: %+v", e)
		}
		key := e.ID + "\x00" + e.Module
		if seen[key] {
			return allowlist{}, fmt.Errorf("duplicate allowlist entry %s %s", e.ID, e.Module)
		}
		seen[key] = true
		if e.Reason == "" {
			return allowlist{}, fmt.Errorf("allowlist entry %s %s needs a reason", e.ID, e.Module)
		}
		if _, err := time.Parse("2006-01-02", e.Expires); err != nil {
			return allowlist{}, fmt.Errorf("allowlist entry %s %s has invalid expires: %w", e.ID, e.Module, err)
		}
	}
	return a, nil
}

func evaluate(vulns []vulnerability, a allowlist, now time.Time) gateResult {
	entries := map[string]allowlistEntry{}
	for _, e := range a.Entries {
		entries[e.ID+"\x00"+e.Module] = e
	}
	var result gateResult
	for _, v := range vulns {
		if v.Level != levelReachable {
			continue
		}
		e, ok := entries[v.ID+"\x00"+v.Module]
		if !ok {
			result.Blocked = append(result.Blocked, blockedVulnerability{
				Vulnerability: v,
				Reason:        "no allowlist entry",
			})
			continue
		}
		expires, _ := time.Parse("2006-01-02", e.Expires)
		if now.After(expires.Add(24 * time.Hour)) {
			result.Expired = append(result.Expired, e)
			result.Blocked = append(result.Blocked, blockedVulnerability{
				Vulnerability: v,
				Reason:        "allowlist exception expired on " + e.Expires,
			})
		}
	}
	return result
}

func countLevels(vulns []vulnerability) (reachable, importedOnly, moduleOnly int) {
	reach := map[string]bool{}
	imported := map[string]bool{}
	all := map[string]bool{}
	for _, v := range vulns {
		all[v.ID] = true
		switch v.Level {
		case levelReachable:
			reach[v.ID] = true
		case levelImported:
			imported[v.ID] = true
		}
	}
	for id := range imported {
		if !reach[id] {
			importedOnly++
		}
	}
	for id := range all {
		if !reach[id] && !imported[id] {
			moduleOnly++
		}
	}
	return len(reach), importedOnly, moduleOnly
}

func printSummary(w io.Writer, s snapshot, result gateResult) {
	reachable, importedOnly, moduleOnly := countLevels(s.Vulnerabilities)
	fmt.Fprintf(w, "scanner: %s %s (go %s, db %s, db_last_modified %s, level %s, mode %s)\n",
		s.Config.ScannerName, s.Config.ScannerVersion, s.Config.GoVersion,
		s.Config.DB, s.Config.DBLastModified, s.Config.ScanLevel, s.Config.ScanMode)
	fmt.Fprintf(w, "unique OSVs: %d (reachable %d, imported-only %d, module-only %d)\n",
		len(uniqueIDs(s.Vulnerabilities)), reachable, importedOnly, moduleOnly)
	fmt.Fprintf(w, "finding records: %d\n", totalFindings(s.Vulnerabilities))
	for _, v := range s.Vulnerabilities {
		if v.Level != levelReachable {
			continue
		}
		fixed := v.FixedVersion
		if fixed == "" {
			fixed = "none"
		}
		fmt.Fprintf(w, "REACHABLE %s %s fixed=%s findings=%d\n", v.ID, v.Module, fixed, v.Findings)
	}
	if len(result.Blocked) == 0 {
		fmt.Fprintln(w, "gate: PASS (all reachable vulnerabilities are allowlisted)")
		return
	}
	fmt.Fprintf(w, "gate: FAIL (%d blocking)\n", len(result.Blocked))
	for _, b := range result.Blocked {
		fmt.Fprintf(w, "  BLOCKED %s %s: %s\n", b.Vulnerability.ID, b.Vulnerability.Module, b.Reason)
	}
}

func uniqueIDs(vulns []vulnerability) map[string]bool {
	out := map[string]bool{}
	for _, v := range vulns {
		out[v.ID] = true
	}
	return out
}

func totalFindings(vulns []vulnerability) int {
	n := 0
	for _, v := range vulns {
		n += v.Findings
	}
	return n
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vulnreport", flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "govulncheck.json", "govulncheck -json output file")
	allowPath := fs.String("allowlist", "docs/vulnerability-allowlist.json", "checked-in vulnerability allowlist")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, err := os.Open(*input)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer f.Close()
	snap, err := readSnapshot(f)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	a, err := readAllowlist(*allowPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	result := evaluate(snap.Vulnerabilities, a, time.Now().UTC())
	printSummary(stdout, snap, result)
	if len(result.Blocked) > 0 {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

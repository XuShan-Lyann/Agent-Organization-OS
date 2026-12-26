//go:build !skipCi

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/the-open-agent/openagent/internal/testenv"
)

// A separate synthetic fixture exercises the original validators themselves,
// not their report-shape stubs. It supplies REST-shaped input for all five
// workflows, and artifact bytes whose digests belong to that input.
func rawManifest(t *testing.T, artifacts []releaseArtifact) []byte {
	t.Helper()
	const checkout = "Run actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1"
	sha := strings.Repeat("a", 64)
	repo := map[string]any{"id": 17, "full_name": "synthetic/release"}
	definitions := []struct {
		id       int64
		file     string
		name     string
		artifact string
		jobs     map[string][]string
	}{
		{201, "build", "Build", fixtureRaceArchive, map[string][]string{
			"Running Go tests": {"Verify Beego compensating controls", "Tests", "Command Center concurrency tests", "Retain Command Center race evidence"},
			"Windows smoke":    {"CI subset on Windows", "Vet Windows-only unsafe code"},
			"Front-end":        {"Run yarn install", "Run yarn typecheck && yarn lint", "Run yarn test:command-center", "Build frontend"},
			"Back-end":         {"Build"},
			"Go-Linter":        {"Sync vendor tree", "golangci-lint"},
		}},
		{203, "sdk-conformance", "sdk-conformance", "", map[string][]string{
			"typescript":  {"Run unit tests and type check", "Run shared, desktop and mobile surface client tests and type check"},
			"python":      {"Set up minimum supported Python", "Run minimum version unit tests", "Run unit tests", "Prepare declared wheel build backend", "Verify offline wheel installation"},
			"go-contract": {"Build the governed surfaces the SDKs call", "Verify Go Adapter SDK external module consumption", "Verify both client SDKs against isolated loopback handlers", "Verify surface clients and desktop host against isolated loopback handlers"},
		}},
		{202, "command-center-browser", "Command Center browser acceptance", fixtureBrowserArchive, map[string][]string{
			"rendered-viewports": {"Require an installed Chromium-family browser", "Install locked frontend dependencies", "Verify fail-closed acceptance evidence parser", "Render all three browser viewports (integration layer)", "Retain browser test evidence"},
		}},
		{204, "dependency-audit", "dependency-audit", "", map[string][]string{
			"License matrix and vulnerability gate": {"Verify Beego compensating controls", "Verify generated license matrix is current", "Run govulncheck", "Enforce vulnerability allowlist", "Upload scan output"},
		}},
		{205, "command-center-linux-isolation", "Command Center Linux isolation", fixtureLinuxIsolationArchive, map[string][]string{
			"linux-isolation": {"Verify Docker daemon and sshd availability", "Run real Linux Docker and OpenSSH isolation tests", "Retain Linux isolation test evidence"},
		}},
	}
	var workflows []any
	for _, d := range definitions {
		run := map[string]any{
			"id": d.id, "name": d.name, "path": ".github/workflows/" + d.file + ".yml", "head_sha": sha,
			"head_branch": "main", "repository": repo, "head_repository": repo, "event": "push", "run_attempt": 1,
			"status": "completed", "conclusion": "success",
		}
		var jobs []any
		for name, required := range d.jobs {
			var steps []any
			for _, step := range append([]string{checkout}, required...) {
				steps = append(steps, map[string]any{"name": step, "status": "completed", "conclusion": "success"})
			}
			jobs = append(jobs, map[string]any{
				"id": d.id*100 + int64(len(jobs)) + 1, "name": name,
				"run_id": d.id, "run_attempt": 1, "head_sha": sha, "head_branch": "main", "workflow_name": d.name,
				"status": "completed", "conclusion": "success", "steps": steps,
			})
		}
		entry := map[string]any{"run": run, "jobs": map[string]any{"total_count": len(jobs), "jobs": jobs}}
		if d.artifact != "" {
			var page []any
			for _, a := range artifacts {
				if a.Name == d.artifact {
					page = append(page, map[string]any{
						"id": a.ID, "name": a.Name, "expired": false, "size_in_bytes": a.SizeInBytes, "digest": a.Digest,
						"workflow_run": map[string]any{"id": d.id, "repository_id": 17, "head_repository_id": 17, "head_branch": "main", "head_sha": sha},
					})
				}
			}
			entry["artifacts"] = map[string]any{"total_count": len(page), "artifacts": page}
		}
		workflows = append(workflows, entry)
	}
	out, err := json.Marshal(map[string]any{"candidate": map[string]any{"repository": "synthetic/release", "branch": "main", "sha": sha}, "workflows": workflows})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func appendEvent(t *testing.T, enc *json.Encoder, pkg, action, name, output string) {
	t.Helper()
	event := map[string]string{"Package": pkg, "Action": action}
	if name != "" {
		event["Test"] = name
	}
	if output != "" {
		event["Output"] = output
	}
	if err := enc.Encode(event); err != nil {
		t.Fatal(err)
	}
}

func raceLog(t *testing.T, omit bool) string {
	t.Helper()
	const pkg = "github.com/the-open-agent/openagent/internal/commandcenter"
	const mock = "TestMockHarnessFailureFixtures"
	const platform = "TestLocalAdapterMemoryQuotaTerminatesRealProcess"
	var log bytes.Buffer
	enc := json.NewEncoder(&log)
	appendEvent(t, enc, pkg, "start", "", "")
	for i, name := range []string{
		"TestDifferentMockClaimersCannotBothWin", "TestIdempotencyAndLeaseConcurrency", "TestDependencyCycleRejectedBeforeWrite",
		"TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget", "TestVerifierGateBlocksApprovalUntilRulesAndContentPass",
		"TestMessagesAreAppendOnlyAndDoNotMutateTasks", "TestExecutionReplayWhileRunningDoesNotStartTwice", "TestMockHarnessCannotGovernOrEscalate",
		"TestHandoffBlocksAutomaticWritesUntilExplicitRelease", "TestReplayDoesNotRunProgramsOrWriteFiles", "TestDisableAgentStopsRunningExecution",
		"TestDisableAdapterStopsInFlightVerifierCheck", "TestConcurrentAdmissionCannotOversubscribeWorkspace", "TestAdapterConcurrencyLimitAdmissionAndRecovery",
		"TestBoundedBufferConcurrentWritersStayBounded", "TestLocalAdapterQuotaDeclarations", "TestLocalAdapterMemoryQuotaDeclarationRejectsOtherPlatforms", mock,
	} {
		if omit && i == 0 {
			continue
		}
		appendEvent(t, enc, pkg, "run", name, "")
		if name == mock {
			for _, child := range []string{"normal_completion", "rejected_result", "offline_lease_recovery", "duplicate_message", "unbounded_coordination_requests", "unauthorized_access", "false_completion", "concurrent_claims", "prompt_injection_payload", "ignores_cancellation"} {
				appendEvent(t, enc, pkg, "run", name+"/"+child, "")
				appendEvent(t, enc, pkg, "pass", name+"/"+child, "")
			}
		}
		appendEvent(t, enc, pkg, "pass", name, "")
	}
	appendEvent(t, enc, pkg, "run", platform, "")
	appendEvent(t, enc, pkg, "output", platform, "memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration")
	appendEvent(t, enc, pkg, "skip", platform, "")
	appendEvent(t, enc, pkg, "pass", "", "")
	return log.String()
}

func browserLog(t *testing.T, omit bool) string {
	t.Helper()
	const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/browsertest"
	const parent = "TestCommandCenterResponsivePanelsInBrowser"
	var log bytes.Buffer
	enc := json.NewEncoder(&log)
	appendEvent(t, enc, pkg, "start", "", "")
	appendEvent(t, enc, pkg, "run", parent, "")
	for _, width := range []int{390, 768, 1280} {
		if omit && width == 768 {
			continue
		}
		child := fmt.Sprintf("%s/%dpx", parent, width)
		appendEvent(t, enc, pkg, "run", child, "")
		appendEvent(t, enc, pkg, "pass", child, "")
	}
	appendEvent(t, enc, pkg, "pass", parent, "")
	appendEvent(t, enc, pkg, "pass", "", "")
	return log.String()
}

func linuxIsolationLog(t *testing.T, tests []string, omit bool) string {
	t.Helper()
	const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/isolationtest"
	var log bytes.Buffer
	enc := json.NewEncoder(&log)
	appendEvent(t, enc, pkg, "start", "", "")
	for i, name := range tests {
		if omit && i == 0 {
			continue
		}
		appendEvent(t, enc, pkg, "run", name, "")
		appendEvent(t, enc, pkg, "pass", name, "")
	}
	appendEvent(t, enc, pkg, "pass", "", "")
	return log.String()
}

func TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers(t *testing.T) {
	testenv.RequireBinary(t, "go")
	testenv.RequireBinary(t, "node")
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"complete", "race missing test", "browser missing viewport", "linux isolation missing test", "incomplete metadata"} {
		t.Run(scenario, func(t *testing.T) {
			m, dir := fixtureBundle(t)
			setArchive(t, dir, &m.Artifacts[0], makeZIP(t, fixtureMember{name: fixtureRaceMember, data: raceLog(t, scenario == "race missing test")}))
			setArchive(t, dir, &m.Artifacts[1], makeZIP(t, fixtureMember{name: fixtureBrowserMember, data: browserLog(t, scenario == "browser missing viewport")}))
			setArchive(t, dir, &m.Artifacts[2], makeZIP(t,
				fixtureMember{name: fixtureLinuxIsolationMember, data: linuxIsolationLog(t, []string{"TestRealDockerContainerIsolationAndCancellation", "TestRealOpenSSHUserCertAndProcessGroupCancellation"}, scenario == "linux isolation missing test")},
				fixtureMember{name: fixtureLinuxOSUserMember, data: linuxIsolationLog(t, []string{"TestRealLinuxOSUserIsolationAndCancellation"}, false)},
			))
			manifest := rawManifest(t, m.Artifacts)
			if scenario == "incomplete metadata" {
				var incomplete map[string]json.RawMessage
				if err := json.Unmarshal(manifest, &incomplete); err != nil {
					t.Fatal(err)
				}
				incomplete["workflows"] = json.RawMessage(`[]`)
				manifest, err = json.Marshal(incomplete)
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			var out bytes.Buffer
			var runErr error
			// Exercise the actual command for file-based manifest input, and
			// the CLI implementation's rejection path with stdin manifests.
			if scenario == "complete" {
				path := filepath.Join(t.TempDir(), "manifest.json")
				if err := os.WriteFile(path, manifest, 0o600); err != nil {
					t.Fatal(err)
				}
				var result []byte
				result, runErr = runCommand(ctx, root, nil, "go", "run", "./tools/ccrelease-evidence", path, dir)
				out.Write(result)
			} else {
				runErr = run(ctx, root, []string{"-", dir}, bytes.NewReader(manifest), &out)
			}
			if scenario != "complete" {
				if runErr == nil || out.Len() != 0 {
					t.Fatalf("invalid evidence produced a report: %s, err=%v", out.String(), runErr)
				}
				want := map[string]string{
					"race missing test":            fixtureRaceArchive,
					"browser missing viewport":     fixtureBrowserArchive,
					"linux isolation missing test": fixtureLinuxIsolationArchive,
					"incomplete metadata":          "release metadata rejected",
				}[scenario]
				if !strings.Contains(runErr.Error(), want) {
					t.Fatalf("unexpected rejection: %v", runErr)
				}
				return
			}
			if runErr != nil {
				t.Fatal(runErr)
			}
			var report releaseEvidenceReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Schema != "openagent.release-evidence/v2" || !report.MetadataConsistent || !report.ArtifactContentsVerified || !report.RunnerEvidenceVerified || report.InputAuthenticityVerified || len(report.Artifacts) != 3 {
				t.Fatalf("invalid acceptance report: %s", out.String())
			}
			results := map[string]json.RawMessage{}
			for _, artifact := range report.Artifacts {
				if !artifact.VerifiedFromFile {
					t.Fatalf("archive was not verified: %s", artifact.Name)
				}
				results[artifact.Name] = artifact.RunnerEvidence
			}
			var race struct {
				RequiredPassed int      `json:"required_passed"`
				Passed         int      `json:"passed"`
				Skipped        []string `json:"skipped"`
			}
			if err := json.Unmarshal(results[fixtureRaceArchive], &race); err != nil || race.RequiredPassed != 28 || race.Passed != 28 || len(race.Skipped) != 1 || race.Skipped[0] != "TestLocalAdapterMemoryQuotaTerminatesRealProcess" {
				t.Fatalf("unexpected real race parser summary: %+v, %v", race, err)
			}
			var browser struct {
				Viewports []int `json:"viewports"`
			}
			if err := json.Unmarshal(results[fixtureBrowserArchive], &browser); err != nil || fmt.Sprint(browser.Viewports) != "[390 768 1280]" {
				t.Fatalf("unexpected real browser parser summary: %+v, %v", browser, err)
			}
			var linux struct {
				Tests []string `json:"tests"`
			}
			if err := json.Unmarshal(results[fixtureLinuxIsolationArchive], &linux); err != nil || len(linux.Tests) != 3 {
				t.Fatalf("unexpected real linux isolation parser summary: %+v, %v", linux, err)
			}
		})
	}
}

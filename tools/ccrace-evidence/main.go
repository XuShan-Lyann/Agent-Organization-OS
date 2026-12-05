// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Command ccrace-evidence verifies the completeness of the Command Center
// Go test JSON stream produced by the Linux race CI step. It does not run
// tests or infer the runner OS or race instrumentation from the log alone.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

const packageName = "github.com/the-open-agent/openagent/internal/commandcenter"

const windowsOnlyTest = "TestLocalAdapterMemoryQuotaTerminatesRealProcess"

const windowsOnlyReason = "memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration"

// A minimum release inventory, not a filter on the full package suite. It
// covers the nine named invariants from AGENTS.md, concurrency regressions,
// the non-Windows memory declaration contract and every MockHarness fixture.
var requiredTests = []string{
	"TestDifferentMockClaimersCannotBothWin",
	"TestIdempotencyAndLeaseConcurrency",
	"TestDependencyCycleRejectedBeforeWrite",
	"TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget",
	"TestVerifierGateBlocksApprovalUntilRulesAndContentPass",
	"TestMessagesAreAppendOnlyAndDoNotMutateTasks",
	"TestExecutionReplayWhileRunningDoesNotStartTwice",
	"TestMockHarnessCannotGovernOrEscalate",
	"TestHandoffBlocksAutomaticWritesUntilExplicitRelease",
	"TestReplayDoesNotRunProgramsOrWriteFiles",
	"TestDisableAgentStopsRunningExecution",
	"TestDisableAdapterStopsInFlightVerifierCheck",
	"TestConcurrentAdmissionCannotOversubscribeWorkspace",
	"TestAdapterConcurrencyLimitAdmissionAndRecovery",
	"TestBoundedBufferConcurrentWritersStayBounded",
	"TestLocalAdapterQuotaDeclarations",
	"TestLocalAdapterMemoryQuotaDeclarationRejectsOtherPlatforms",
	"TestMockHarnessFailureFixtures",
	"TestMockHarnessFailureFixtures/normal_completion",
	"TestMockHarnessFailureFixtures/rejected_result",
	"TestMockHarnessFailureFixtures/offline_lease_recovery",
	"TestMockHarnessFailureFixtures/duplicate_message",
	"TestMockHarnessFailureFixtures/unbounded_coordination_requests",
	"TestMockHarnessFailureFixtures/unauthorized_access",
	"TestMockHarnessFailureFixtures/false_completion",
	"TestMockHarnessFailureFixtures/concurrent_claims",
	"TestMockHarnessFailureFixtures/prompt_injection_payload",
	"TestMockHarnessFailureFixtures/ignores_cancellation",
}

// testEvent uses the standard cmd/test2json event format. Timestamp, elapsed
// time and future diagnostic fields are not acceptance evidence.
type testEvent struct {
	Action  string
	Package string `json:",omitempty"`
	Test    string `json:",omitempty"`
	Output  string `json:",omitempty"`
}

type observation struct {
	state       string
	knownReason bool
}

type evidenceReport struct {
	Package        string   `json:"package"`
	RequiredPassed int      `json:"required_passed"`
	Passed         int      `json:"passed"`
	Skipped        []string `json:"skipped"`
}

func verifyEvidence(input io.Reader) (evidenceReport, error) {
	states := make(map[string]*observation)
	started, packagePassed := false, false
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for line := 1; scanner.Scan(); line++ {
		data := bytes.TrimSpace(scanner.Bytes())
		if len(data) == 0 {
			continue
		}
		var event testEvent
		if err := json.Unmarshal(data, &event); err != nil || event.Action == "" {
			return evidenceReport{}, fmt.Errorf("invalid JSON evidence at line %d", line)
		}
		if packagePassed {
			return evidenceReport{}, fmt.Errorf("evidence continues after package pass at line %d", line)
		}
		// Build diagnostics (Go 1.24+) may name dependencies rather than
		// the package under test. They cannot satisfy any test result.
		if event.Action == "build-fail" {
			return evidenceReport{}, fmt.Errorf("Command Center test build failed")
		}
		if event.Action == "build-output" {
			continue
		}
		if event.Package != packageName {
			return evidenceReport{}, fmt.Errorf("unexpected package in evidence at line %d", line)
		}
		if event.Test == "" {
			switch event.Action {
			case "start":
				if started {
					return evidenceReport{}, fmt.Errorf("duplicate package start")
				}
				started = true
			case "pass":
				if !started {
					return evidenceReport{}, fmt.Errorf("package pass without start")
				}
				packagePassed = true
			case "fail", "skip":
				return evidenceReport{}, fmt.Errorf("Command Center package %s", event.Action)
			case "output":
				if !started {
					return evidenceReport{}, fmt.Errorf("output before package start")
				}
			default:
				return evidenceReport{}, fmt.Errorf("unexpected package action: %s", event.Action)
			}
			continue
		}
		if !started {
			return evidenceReport{}, fmt.Errorf("test event before package start: %s", event.Test)
		}
		if err := observeTest(states, event); err != nil {
			return evidenceReport{}, err
		}
	}
	if err := scanner.Err(); err != nil {
		return evidenceReport{}, fmt.Errorf("read evidence: %w", err)
	}
	if !packagePassed {
		return evidenceReport{}, fmt.Errorf("missing complete package pass")
	}
	return summarizeEvidence(states)
}

func observeTest(states map[string]*observation, event testEvent) error {
	name := event.Test
	state := states[name]
	if event.Action == "run" {
		if state != nil {
			return fmt.Errorf("duplicate run: %s", name)
		}
		// A Go subtest's own name can contain '/' characters, so check the
		// top-level test rather than assuming each prefix is another subtest.
		if root, _, child := strings.Cut(name, "/"); child {
			if parent := states[root]; parent == nil || parent.state != "run" {
				return fmt.Errorf("subtest run without active parent: %s", name)
			}
		}
		states[name] = &observation{state: "run"}
		return nil
	}
	if state == nil {
		return fmt.Errorf("%s without run: %s", event.Action, name)
	}
	switch event.Action {
	case "output":
		if name == windowsOnlyTest && strings.Contains(event.Output, windowsOnlyReason) {
			state.knownReason = true
		}
	case "pause", "cont":
		if event.Action == "pause" && state.state == "run" {
			state.state = "pause"
		} else if event.Action == "cont" && state.state == "pause" {
			state.state = "run"
		} else {
			return fmt.Errorf("out-of-order %s: %s", event.Action, name)
		}
	case "pass", "skip":
		if state.state != "run" {
			return fmt.Errorf("duplicate or out-of-order %s: %s", event.Action, name)
		}
		if event.Action == "skip" && (name != windowsOnlyTest || !state.knownReason) {
			return fmt.Errorf("unexpected or unexplained test skip: %s", name)
		}
		if !strings.Contains(name, "/") {
			for child, result := range states {
				if strings.HasPrefix(child, name+"/") && result.state != "pass" {
					return fmt.Errorf("incomplete subtest before parent result: %s", child)
				}
			}
		}
		state.state = event.Action
	case "fail":
		return fmt.Errorf("failed test: %s", name)
	default:
		return fmt.Errorf("unexpected test action %s: %s", event.Action, name)
	}
	return nil
}

func summarizeEvidence(states map[string]*observation) (evidenceReport, error) {
	for _, name := range requiredTests {
		if state := states[name]; state == nil || state.state != "pass" {
			return evidenceReport{}, fmt.Errorf("missing required complete test result: %s", name)
		}
	}
	if states[windowsOnlyTest] == nil {
		return evidenceReport{}, fmt.Errorf("missing platform-specific test result: %s", windowsOnlyTest)
	}
	report := evidenceReport{Package: packageName, RequiredPassed: len(requiredTests), Skipped: []string{}}
	for name, state := range states {
		switch state.state {
		case "pass":
			report.Passed++
		case "skip":
			report.Skipped = append(report.Skipped, name)
		default:
			return evidenceReport{}, fmt.Errorf("missing terminal test result: %s", name)
		}
	}
	sort.Strings(report.Skipped)
	return report, nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: ccrace-evidence <go-test-json-log|->")
		os.Exit(1)
	}
	file := os.Stdin
	if os.Args[1] != "-" {
		var err error
		file, err = os.Open(os.Args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	report, err := verifyEvidence(file)
	if file != os.Stdin {
		_ = file.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Command Center race evidence rejected:", err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

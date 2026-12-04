// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Keep the fixture independent of the checker's inventory: deleting a
// required test or MockHarness subtest from the checker must fail regression.
const fixturePackage = "github.com/the-open-agent/openagent/internal/commandcenter"

const fixtureMock = "TestMockHarnessFailureFixtures"

const fixtureWindowsOnly = "TestLocalAdapterMemoryQuotaTerminatesRealProcess"

var fixtureRequired = []string{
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
	fixtureMock,
}

var fixtureScenarios = []string{
	"normal_completion", "rejected_result", "offline_lease_recovery", "duplicate_message",
	"unbounded_coordination_requests", "unauthorized_access", "false_completion", "concurrent_claims",
	"prompt_injection_payload", "ignores_cancellation",
}

func event(action, name string) testEvent {
	return testEvent{Action: action, Package: fixturePackage, Test: name}
}

func fixtureEvents() []testEvent {
	events := []testEvent{{Action: "build-output", Output: "synthetic build diagnostic"}, event("start", "")}
	for _, name := range fixtureRequired {
		events = append(events, event("run", name))
		if name == fixtureMock {
			for _, scenario := range fixtureScenarios {
				child := name + "/" + scenario
				events = append(events, event("run", child), event("pass", child))
			}
		}
		events = append(events, event("pass", name))
	}
	// Go permits zero exit status with a skipped test. This already-existing
	// Windows-only test may skip on Linux, but its declaration check above is
	// mandatory. The skip is reflected separately in the acceptance report.
	reason := event("output", fixtureWindowsOnly)
	reason.Output = "    runtime_memory_test.go:36: memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration\n"
	extra := "TestAdditionalParallelCase"
	return append(events, event("run", fixtureWindowsOnly), reason, event("skip", fixtureWindowsOnly),
		event("run", extra), event("pause", extra), event("cont", extra), event("pass", extra), event("pass", ""))
}

func fixtureJSON(t *testing.T, events []testEvent) string {
	t.Helper()
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	for _, e := range events {
		if err := encoder.Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func requireRejected(t *testing.T, events []testEvent, want string) {
	t.Helper()
	_, err := verifyEvidence(strings.NewReader(fixtureJSON(t, events)))
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expected rejection containing %q; got %v", want, err)
	}
}

func TestRaceEvidenceAcceptsCompleteInventoryAndAccountsForPlatformSkip(t *testing.T) {
	report, err := verifyEvidence(strings.NewReader(fixtureJSON(t, fixtureEvents())))
	if err != nil {
		t.Fatal(err)
	}
	want := len(fixtureRequired) + len(fixtureScenarios)
	if report.Package != fixturePackage || report.RequiredPassed != want || report.Passed != want+1 ||
		len(report.Skipped) != 1 || report.Skipped[0] != fixtureWindowsOnly {
		t.Fatalf("unexpected acceptance report: %+v", report)
	}
}

func TestRaceEvidenceRequiresPlatformTestAndReportsItsPassSeparately(t *testing.T) {
	var passed, missing []testEvent
	for _, e := range fixtureEvents() {
		if e.Test != fixtureWindowsOnly {
			passed = append(passed, e)
			missing = append(missing, e)
			continue
		}
		if e.Action == "output" {
			continue
		}
		if e.Action == "skip" {
			e.Action = "pass"
		}
		passed = append(passed, e)
	}
	requireRejected(t, missing, fixtureWindowsOnly)
	report, err := verifyEvidence(strings.NewReader(fixtureJSON(t, passed)))
	want := len(fixtureRequired) + len(fixtureScenarios)
	if err != nil || report.Passed != want+2 || report.RequiredPassed != want || len(report.Skipped) != 0 {
		t.Fatalf("platform test was not accounted for as an actual pass: %+v, err=%v", report, err)
	}
}

func TestRaceEvidenceRejectsMissingRequiredTestsAndMockScenarios(t *testing.T) {
	names := append([]string{}, fixtureRequired...)
	for _, scenario := range fixtureScenarios {
		names = append(names, fixtureMock+"/"+scenario)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			var filtered []testEvent
			for _, e := range fixtureEvents() {
				if e.Test != name && !strings.HasPrefix(e.Test, name+"/") {
					filtered = append(filtered, e)
				}
			}
			requireRejected(t, filtered, name)
		})
	}
}

func TestRaceEvidenceRejectsUnexpectedOrUnexplainedSkips(t *testing.T) {
	// A successful package exit with a skipped mandatory or unexpected test
	// must not be mistaken for a verified suite.
	for _, name := range []string{fixtureRequired[0], fixtureMock + "/concurrent_claims", "TestAdditionalParallelCase"} {
		events := fixtureEvents()
		for i := range events {
			if events[i].Test == name && events[i].Action == "pass" {
				events[i].Action = "skip"
			}
		}
		requireRejected(t, events, name)
	}

	for _, reason := range []string{"helper program unavailable", ""} {
		events := fixtureEvents()
		for i := range events {
			if events[i].Test == fixtureWindowsOnly && events[i].Action == "output" {
				events[i].Output = reason
			}
		}
		requireRejected(t, events, fixtureWindowsOnly)
	}
}

func TestRaceEvidenceRejectsIncompleteOrOutOfOrderTestResults(t *testing.T) {
	name := fixtureRequired[0]
	for _, action := range []string{"run", "pass"} {
		var filtered []testEvent
		for _, e := range fixtureEvents() {
			if e.Test != name || e.Action != action {
				filtered = append(filtered, e)
			}
		}
		requireRejected(t, filtered, name)
	}
	for _, repeat := range []testEvent{event("run", name), event("pass", name)} {
		events := fixtureEvents()
		events = append(events[:len(events)-1], repeat, event("pass", ""))
		requireRejected(t, events, name)
	}
	// A parent result cannot stand in for its still-running subtest.
	child := fixtureMock + "/normal_completion"
	events := fixtureEvents()
	var reordered []testEvent
	for _, e := range events {
		if e.Test == child && e.Action == "pass" {
			continue
		}
		reordered = append(reordered, e)
		if e.Test == fixtureMock && e.Action == "pass" {
			reordered = append(reordered, event("pass", child))
		}
	}
	requireRejected(t, reordered, child)
}

func TestRaceEvidenceRejectsEmptyFailedForeignAndTruncatedPackages(t *testing.T) {
	requireRejected(t, []testEvent{event("start", ""), event("pass", "")}, fixtureRequired[0])
	requireRejected(t, []testEvent{event("start", ""), event("skip", "")}, "package")
	requireRejected(t, []testEvent{{Action: "build-fail"}}, "build")
	events := fixtureEvents()
	requireRejected(t, events[:len(events)-1], "package")
	requireRejected(t, append(fixtureEvents(), event("pass", "")), "package")
	foreign := fixtureEvents()
	foreign[2].Package = "example.invalid/foreign"
	requireRejected(t, foreign, "package")
	failed := fixtureEvents()
	failed[3].Action = "fail"
	requireRejected(t, failed, fixtureRequired[0])
	for _, bad := range []string{"null\n", "{\"Action\":\n", `{ "Action": "run", "Package": 3 }` + "\n"} {
		if _, err := verifyEvidence(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted malformed evidence %q", bad)
		}
	}
}

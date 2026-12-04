// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

func reportExpectation() expectation {
	return expectation{runID: "loopback", taskID: "sdk-live-loopback", workspace: "default", protocol: "a2a-draft/1.0", minTools: 10}
}

// Independent of the validator's required scenario inventory.
func fixtureReport(language string) clientReport {
	return clientReport{Language: language, RunID: "loopback", Results: []scenarioResult{
		{Name: "agent-card", Status: "pass", Detail: map[string]any{"protocol": "a2a-draft/1.0", "workspace_id": "default"}},
		{Name: "initialize", Status: "pass", Detail: map[string]any{"protocolVersion": "2025-06-18"}},
		{Name: "tools-list", Status: "pass", Detail: map[string]any{"count": 13}},
		{Name: "a2a-create-and-read", Status: "pass", Detail: map[string]any{"id": "sdk-live-loopback", "state": "ready", "version": 1}},
		{Name: "mcp-message-send", Status: "pass", Detail: map[string]any{"message_id": "fixture-message"}},
		{Name: "mcp-task-deliverables", Status: "pass", Detail: map[string]any{"artifacts": 0}},
		{Name: "mcp-replay", Status: "pass", Detail: map[string]any{"frames": 2, "states": 1, "side_effects": false}},
		{Name: "a2a-replay", Status: "pass", Detail: map[string]any{"frames": 2, "states": 1}},
	}}
}

func encodeReport(t *testing.T, r clientReport) []byte {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeFixture(t *testing.T, language string, report clientReport) clientReport {
	t.Helper()
	decoded, err := validateClientReport(encodeReport(t, report), language, reportExpectation())
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestClientReportsRequireEightNamedPassesAndAgree(t *testing.T) {
	ts := decodeFixture(t, "typescript", fixtureReport("typescript"))
	py := decodeFixture(t, "python", fixtureReport("python"))
	if err := compareClientReports(ts, py); err != nil {
		t.Fatal(err)
	}
	if len(ts.Results) != 8 || len(py.Results) != 8 {
		t.Fatal("incomplete scenario list")
	}
}

func TestClientReportRejectsMissingRepeatedMisboundOrFailedScenarios(t *testing.T) {
	for _, name := range []string{"missing", "repeated", "reordered", "foreign-language", "foreign-run", "failed", "no-detail"} {
		t.Run(name, func(t *testing.T) {
			r := fixtureReport("python")
			switch name {
			case "missing":
				r.Results = r.Results[:7]
			case "repeated":
				r.Results[7] = r.Results[6]
			case "reordered":
				r.Results[0], r.Results[1] = r.Results[1], r.Results[0]
			case "foreign-language":
				r.Language = "typescript"
			case "foreign-run":
				r.RunID = "old-run"
			case "failed":
				r.Results[3].Status = "skip"
			case "no-detail":
				r.Results[2].Detail = nil
			}
			if _, err := validateClientReport(encodeReport(t, r), "python", reportExpectation()); err == nil {
				t.Fatal("accepted incomplete or misbound report")
			}
		})
	}
	for _, raw := range []string{"", "null", "{}", "{bad-json", "{}\n{}"} {
		if _, err := validateClientReport([]byte(raw), "python", reportExpectation()); err == nil {
			t.Fatalf("accepted malformed report %q", raw)
		}
	}
}

func TestClientReportRejectsInvalidTaskAndReplayDetails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index int
		key   string
		value any
	}{
		{"foreign workspace", 0, "workspace_id", "other"},
		{"missing negotiated version", 1, "protocolVersion", ""},
		{"missing tools", 2, "count", 2},
		{"unexpected task", 3, "id", "other-task"},
		{"unexpected state", 3, "state", "completed"},
		{"advanced version", 3, "version", 2},
		{"missing message ID", 4, "message_id", ""},
		{"unexpected artifact", 5, "artifacts", 1},
		{"side effects", 6, "side_effects", true},
		{"unknown side effects", 6, "side_effects", nil},
		{"unbounded replay", 6, "frames", 6},
		{"inconsistent replay window", 7, "frames", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fixtureReport("typescript")
			r.Results[tc.index].Detail[tc.key] = tc.value
			if _, err := validateClientReport(encodeReport(t, r), "typescript", reportExpectation()); err == nil {
				t.Fatal("accepted invalid result detail")
			}
		})
	}
}

func TestClientReportsRejectDifferentPersistedMessageOrProtocolResult(t *testing.T) {
	ts := decodeFixture(t, "typescript", fixtureReport("typescript"))
	for _, tc := range []struct {
		index int
		key   string
		value any
	}{
		{4, "message_id", "other-message"},
		{2, "count", 14},
		{1, "protocolVersion", "2025-03-26"},
	} {
		r := fixtureReport("python")
		r.Results[tc.index].Detail[tc.key] = tc.value
		py := decodeFixture(t, "python", r)
		if err := compareClientReports(ts, py); err == nil {
			t.Fatal("accepted disagreement across languages")
		}
	}
	py := decodeFixture(t, "python", fixtureReport("python"))
	py.Results[0].Status = "fail"
	if err := compareClientReports(ts, py); err == nil {
		t.Fatal("accepted non-passing result during report comparison")
	}
}

func TestDomainEventDeltaRequiresOnlyTheExpectedTwoWrites(t *testing.T) {
	before := []cc.Event{{ID: "fixture-created", Type: "project.created", ProjectID: "sdk-live-project"}}
	after := append(append([]cc.Event{}, before...),
		cc.Event{ID: "fixture-task", Type: "task.created", TaskID: "sdk-live-loopback"},
		cc.Event{ID: "fixture-message", Type: "message.sent"})
	if err := validateDomainDelta(before, after, "sdk-live-loopback"); err != nil {
		t.Fatal(err)
	}
	changed := append([]cc.Event{}, after...)
	changed[0].ID = "rewritten-baseline"
	wrongTask := append([]cc.Event{}, after...)
	wrongTask[1].TaskID = "other-task"
	reordered := append([]cc.Event{}, after...)
	reordered[1], reordered[2] = reordered[2], reordered[1]
	for _, candidate := range [][]cc.Event{
		after[:2], append(append([]cc.Event{}, after...), cc.Event{Type: "task.changed"}), changed, wrongTask, reordered,
	} {
		if err := validateDomainDelta(before, candidate, "sdk-live-loopback"); err == nil {
			t.Fatal("accepted missing, additional or changed domain event")
		}
	}
}

func TestFixtureEnvironmentDoesNotInheritCredentialsOrExternalEndpoint(t *testing.T) {
	env := strings.Join(fixtureEnvironment([]string{
		"PATH=fixture-path", "SystemRoot=fixture-system", "LANG=C",
		"CC_BASE_URL=https://example.invalid", "CC_TOKEN=outside-token", "CC_PROJECT=outside-project", "CC_RUN_ID=outside-run",
		"OPENAI_API_KEY=outside-provider-key", "HTTP_PROXY=http://example.invalid", "NODE_OPTIONS=--require=outside", "PYTHONPATH=outside", "TEMP=outside-temp",
	}, "fixture-temp", "http://127.0.0.1:12345/api/command-center", "fixture-token"), "\n")
	for _, want := range []string{"PATH=fixture-path", "SystemRoot=fixture-system", "CC_BASE_URL=http://127.0.0.1:12345/api/command-center", "CC_TOKEN=fixture-token", "CC_PROJECT=sdk-live-project", "CC_RUN_ID=loopback", "TEMP=fixture-temp"} {
		if !strings.Contains(env, want) {
			t.Fatalf("fixture environment is missing %q", want)
		}
	}
	for _, forbidden := range []string{"outside", "example.invalid", "OPENAI_API_KEY", "HTTP_PROXY", "NODE_OPTIONS", "PYTHONPATH"} {
		if strings.Contains(env, forbidden) {
			t.Fatalf("fixture environment inherited %q", forbidden)
		}
	}
}

func TestDiagnosticRedactsFixtureCredentialBeforeTruncation(t *testing.T) {
	secret := "ccpat_synthetic_fixture_never_log"
	diagnostic := safeDiagnostic(strings.Repeat("x", 1500)+" Bearer "+secret, secret)
	if strings.Contains(diagnostic, secret) || len(diagnostic) > 1200 {
		t.Fatal("diagnostic leaked the fixture credential or exceeded its bound")
	}
}

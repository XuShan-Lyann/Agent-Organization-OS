// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

var requiredScenarios = []string{
	"agent-card", "initialize", "tools-list", "a2a-create-and-read",
	"mcp-message-send", "mcp-task-deliverables", "mcp-replay", "a2a-replay",
}

type expectation struct {
	runID, taskID, workspace, protocol string
	minTools                           int
}

type scenarioResult struct {
	Name   string         `json:"name"`
	Status string         `json:"status"`
	Detail map[string]any `json:"detail"`
}

type clientReport struct {
	Language string           `json:"language"`
	RunID    string           `json:"runId"`
	Results  []scenarioResult `json:"results"`
}

// A successful child process is insufficient: require a complete, correctly
// bound result array and validate the semantic observations from both clients.
func validateClientReport(raw []byte, language string, want expectation) (clientReport, error) {
	var report clientReport
	if len(raw) > 64<<10 || json.Unmarshal(raw, &report) != nil {
		return clientReport{}, fmt.Errorf("%s produced invalid conformance JSON", language)
	}
	if report.Language != language || report.RunID != want.runID || len(report.Results) != len(requiredScenarios) {
		return clientReport{}, fmt.Errorf("%s conformance report is incomplete or misbound", language)
	}
	for index, name := range requiredScenarios {
		step := report.Results[index]
		if step.Name != name || step.Status != "pass" || len(step.Detail) == 0 {
			return clientReport{}, fmt.Errorf("%s missing complete PASS for %s", language, name)
		}
		detail := step.Detail
		valid := false
		switch name {
		case "agent-card":
			valid = detail["protocol"] == want.protocol && detail["workspace_id"] == want.workspace
		case "initialize":
			version, _ := detail["protocolVersion"].(string)
			valid = slices.Contains(cc.MCPProtocolVersions, version)
		case "tools-list":
			valid = wholeWithin(detail["count"], want.minTools, 1<<20)
		case "a2a-create-and-read":
			valid = detail["id"] == want.taskID && detail["state"] == string(cc.Ready) && wholeWithin(detail["version"], 1, 1)
		case "mcp-message-send":
			messageID, _ := detail["message_id"].(string)
			valid = strings.TrimSpace(messageID) != ""
		case "mcp-task-deliverables":
			valid = wholeWithin(detail["artifacts"], 0, 0)
		case "mcp-replay":
			valid = detail["side_effects"] == false && wholeWithin(detail["frames"], 1, 5) && wholeWithin(detail["states"], 1, 1)
		case "a2a-replay":
			mcp := report.Results[index-1].Detail
			valid = wholeWithin(detail["frames"], 1, 5) && wholeWithin(detail["states"], 1, 1) &&
				detail["frames"] == mcp["frames"] && detail["states"] == mcp["states"]
		}
		if !valid {
			return clientReport{}, fmt.Errorf("%s invalid observation for %s", language, name)
		}
	}
	return report, nil
}

func wholeWithin(value any, min, max int) bool {
	number, ok := value.(float64)
	return ok && number >= float64(min) && number <= float64(max) && number == math.Trunc(number)
}

func compareClientReports(first, second clientReport) error {
	if first.Language != "typescript" || second.Language != "python" || first.RunID != second.RunID ||
		len(first.Results) != len(requiredScenarios) || len(second.Results) != len(requiredScenarios) {
		return fmt.Errorf("client reports do not describe the same conformance run")
	}
	for i, name := range requiredScenarios {
		if first.Results[i].Name != name || second.Results[i].Name != name ||
			first.Results[i].Status != "pass" || second.Results[i].Status != "pass" ||
			!reflect.DeepEqual(first.Results[i].Detail, second.Results[i].Detail) {
			return fmt.Errorf("client observations disagree for %s", name)
		}
	}
	return nil
}

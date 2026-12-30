// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Package conformance verifies the shared desktop/mobile surface clients
// against live Go HTTP, HostRoutes, and WebSocket /stream handlers.
package conformance

import (
	"encoding/json"
	"fmt"
	"slices"
)

var requiredScenarios = []string{
	"bearer-device-and-delivery",
	"bearer-verifier-and-review-gate",
	"bearer-single-writer-control-lease",
	"bearer-retry-idempotent-task",
	"bearer-ws-stream-reconnect-and-dedup",
	"host-session-routes-and-ws-revocation",
	"desktop-profile-ide-workspace-and-live-attention",
	"task-revision-and-reassign-loop",
	"isolated-task-group-chat-and-read-state",
	"termination-fence-facts-and-objective-harness-handoff",
}

type ScenarioResult struct {
	Name   string         `json:"name"`
	Status string         `json:"status"`
	Detail map[string]any `json:"detail,omitempty"`
}

type SurfaceConformanceReport struct {
	Suite                string           `json:"suite"`
	SideEffectsRespected bool             `json:"side_effects_respected"`
	SecretLeaks          int              `json:"secret_leaks"`
	Results              []ScenarioResult `json:"results"`
}

func ValidateReport(raw []byte) (SurfaceConformanceReport, error) {
	var report SurfaceConformanceReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return SurfaceConformanceReport{}, fmt.Errorf("decode surface conformance report: %w", err)
	}
	if report.Suite != "clients-surface-loopback/v1" {
		return SurfaceConformanceReport{}, fmt.Errorf("unexpected suite: %q", report.Suite)
	}
	if !report.SideEffectsRespected {
		return SurfaceConformanceReport{}, fmt.Errorf("side_effects_respected must be true")
	}
	if report.SecretLeaks != 0 {
		return SurfaceConformanceReport{}, fmt.Errorf("detected %d secret leak(s)", report.SecretLeaks)
	}
	if len(report.Results) != len(requiredScenarios) {
		return SurfaceConformanceReport{}, fmt.Errorf("expected %d scenarios, got %d", len(requiredScenarios), len(report.Results))
	}
	gotNames := make([]string, len(report.Results))
	for i, res := range report.Results {
		if res.Status != "pass" {
			return SurfaceConformanceReport{}, fmt.Errorf("scenario %q did not pass: status=%q", res.Name, res.Status)
		}
		gotNames[i] = res.Name
	}
	if !slices.Equal(gotNames, requiredScenarios) {
		return SurfaceConformanceReport{}, fmt.Errorf("scenarios mismatch: got %v, want %v", gotNames, requiredScenarios)
	}
	return report, nil
}

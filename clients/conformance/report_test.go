// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"testing"
)

func passingReportFixture() SurfaceConformanceReport {
	results := make([]ScenarioResult, len(requiredScenarios))
	for i, name := range requiredScenarios {
		results[i] = ScenarioResult{Name: name, Status: "pass"}
	}
	return SurfaceConformanceReport{
		Suite:                "clients-surface-loopback/v1",
		SideEffectsRespected: true,
		SecretLeaks:          0,
		Results:              results,
	}
}

func TestValidateReportAcceptsExactOrderedPasses(t *testing.T) {
	raw, err := json.Marshal(passingReportFixture())
	if err != nil {
		t.Fatal(err)
	}
	got, err := ValidateReport(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.Results) != len(requiredScenarios) {
		t.Fatalf("got %d results, want %d", len(got.Results), len(requiredScenarios))
	}
}

func TestValidateReportFailsClosed(t *testing.T) {
	cases := map[string]func(*SurfaceConformanceReport){
		"wrong suite":       func(r *SurfaceConformanceReport) { r.Suite = "other" },
		"side effects":      func(r *SurfaceConformanceReport) { r.SideEffectsRespected = false },
		"secret leak":       func(r *SurfaceConformanceReport) { r.SecretLeaks = 1 },
		"missing scenario":  func(r *SurfaceConformanceReport) { r.Results = r.Results[:len(r.Results)-1] },
		"failed scenario":   func(r *SurfaceConformanceReport) { r.Results[2].Status = "fail" },
		"reordered":         func(r *SurfaceConformanceReport) { r.Results[0], r.Results[1] = r.Results[1], r.Results[0] },
		"duplicate renamed": func(r *SurfaceConformanceReport) { r.Results[len(r.Results)-1].Name = r.Results[0].Name },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rep := passingReportFixture()
			mutate(&rep)
			raw, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ValidateReport(raw); err == nil {
				t.Fatalf("expected rejection for %s", name)
			}
		})
	}
}

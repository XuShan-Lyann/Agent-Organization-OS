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

package main

import (
	"slices"
	"testing"
)

func TestQualityGateBenchmarkComparison(t *testing.T) {
	report, err := runQualityComparison(20, 2, 0)
	if err != nil {
		t.Fatalf("runQualityComparison = %v", err)
	}
	if report.SampleSize != 20 || len(report.Arms) != 2 {
		t.Fatalf("unexpected report header: sample=%d arms=%d", report.SampleSize, len(report.Arms))
	}
	if report.QualityReportVersion != qualityReportVersion || report.WorkloadDigest != qualityWorkloadDigest(makeQualityPlan(20)) {
		t.Fatal("missing deterministic workload identity or quality report version")
	}
	plain := report.Arms[0]
	gated := report.Arms[1]
	if plain.Arm != "plain_orchestration" || gated.Arm != "contract_evidence_gates" {
		t.Fatalf("unexpected arm order: %q, %q", plain.Arm, gated.Arm)
	}
	if plain.SampleSize != 20 || gated.SampleSize != 20 {
		t.Fatalf("mismatched arm sample sizes: plain=%d gated=%d", plain.SampleSize, gated.SampleSize)
	}
	if !plain.Correct || !gated.Correct {
		t.Fatalf("expected both arms invariant-correct: plain=(%t,%s) gated=(%t,%s)", plain.Correct, plain.Failure, gated.Correct, gated.Failure)
	}
	if plain.ContractPrecheckRun || !gated.ContractPrecheckRun || !gated.ContractPrecheckPassed {
		t.Fatalf("expected contract precheck only on gated arm: plain=%t gated=(%t,%t)",
			plain.ContractPrecheckRun, gated.ContractPrecheckRun, gated.ContractPrecheckPassed)
	}
	if plain.DuplicateBusinessSideEffects != 0 || gated.DuplicateBusinessSideEffects != 0 {
		t.Fatalf("expected zero duplicate business side effects: plain=%d gated=%d", plain.DuplicateBusinessSideEffects, gated.DuplicateBusinessSideEffects)
	}
	if gated.ErroneousApprovalRate == nil || plain.ErroneousApprovalRate == nil || *gated.ErroneousApprovalRate >= *plain.ErroneousApprovalRate || gated.ErroneousApprovals != 0 || plain.ErroneousApprovals != 12 {
		t.Fatalf("expected gated arm to eliminate erroneous approvals: plain=(%d, %s) gated=(%d, %s)",
			plain.ErroneousApprovals, formatQualityRate(plain.ErroneousApprovalRate), gated.ErroneousApprovals, formatQualityRate(gated.ErroneousApprovalRate))
	}
	if gated.InvalidEvidenceDetectionRate == nil || plain.InvalidEvidenceDetectionRate == nil || *gated.InvalidEvidenceDetectionRate <= *plain.InvalidEvidenceDetectionRate || gated.InvalidEvidenceDetected != gated.InvalidEvidenceCases || gated.InvalidEvidenceCases != 16 || plain.InvalidEvidenceCases != 16 {
		t.Fatalf("expected gated arm to detect all invalid evidence cases: plain=(%d/%d) gated=(%d/%d)",
			plain.InvalidEvidenceDetected, plain.InvalidEvidenceCases, gated.InvalidEvidenceDetected, gated.InvalidEvidenceCases)
	}
	if len(plain.FailedSamples) == 0 || len(gated.FailedSamples) == 0 {
		t.Fatalf("expected failed samples to be honestly reported: plain=%d gated=%d", len(plain.FailedSamples), len(gated.FailedSamples))
	}
	for _, arm := range report.Arms {
		if !arm.MetricsComplete || arm.Coverage.Planned != 20 || arm.Coverage.Attempted != 20 || arm.Coverage.StateObserved != 20 || arm.Coverage.Evaluated != 20 || arm.Coverage.ExpectedFailures != 4 || arm.CompletedTasks != 16 || len(arm.FailedSamples) != 4 {
			t.Fatalf("arm %s coverage is incomplete: %+v", arm.Arm, arm.Coverage)
		}
		if len(arm.ScenarioResults) != len(qualityScenarios) {
			t.Fatalf("arm %s has %d scenario results", arm.Arm, len(arm.ScenarioResults))
		}
		for i, scenario := range arm.ScenarioResults {
			if scenario.Scenario != string(qualityScenarios[i]) || scenario.Coverage.Planned != 4 || scenario.Coverage.Evaluated != 4 {
				t.Fatalf("arm %s per-scenario coverage: %+v", arm.Arm, scenario)
			}
		}
		for _, failure := range arm.FailedSamples {
			if failure.Kind != "expected_fixture_failure" {
				t.Fatalf("arm %s unexpected failure: %+v", arm.Arm, failure)
			}
		}
	}
	if len(report.UnmeasurableMetrics) == 0 || !slices.Contains(report.UnmeasurableMetrics, "model_reasoning_quality") {
		t.Fatalf("expected explicit unmeasurable metrics, got %v", report.UnmeasurableMetrics)
	}
	if !plain.CapabilityReport.UntrustedClaimsExcluded || plain.CapabilityReport.SideEffects ||
		!gated.CapabilityReport.UntrustedClaimsExcluded || gated.CapabilityReport.SideEffects {
		t.Fatal("capability stats must stay side-effect free and exclude untrusted claims")
	}
	if gated.CapabilityReport.Summary.ObjectiveVerifiedRate == nil || plain.CapabilityReport.Summary.ObjectiveVerifiedRate == nil ||
		*gated.CapabilityReport.Summary.ObjectiveVerifiedRate <= *plain.CapabilityReport.Summary.ObjectiveVerifiedRate {
		t.Fatalf("expected gated arm to have higher ObjectiveVerifiedRate: plain=%v gated=%v",
			plain.CapabilityReport.Summary.ObjectiveVerifiedRate, gated.CapabilityReport.Summary.ObjectiveVerifiedRate)
	}
}

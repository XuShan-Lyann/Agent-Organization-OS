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
	"encoding/json"
	"errors"
	"testing"

	"github.com/the-open-agent/openagent/internal/commandcenter"
)

func fullyObservedQualityPlan(tasks int) []qualityObservation {
	plan := makeQualityPlan(tasks)
	for i := range plan {
		obs := &plan[i]
		obs.Attempted = true
		obs.StateObserved = true
		obs.FinalState = commandcenter.Completed
		obs.Outcome = qualityOutcome{TaskID: obs.TaskID, Scenario: obs.Scenario, InvalidEvidenceCase: obs.Scenario != scenarioValidDelivery}
		if obs.Scenario == scenarioUnrecoverableContract {
			obs.FinalState = commandcenter.FailedTerminal
			obs.FailureReason = "expected synthetic terminal failure"
		}
	}
	return plan
}

func TestQualityObservationAccountingIncomplete(t *testing.T) {
	plan := fullyObservedQualityPlan(5)
	plan[1].RunError = "synthetic execution error"
	plan[1].FinalState = commandcenter.AwaitingReview
	plan[2].Attempted = false
	plan[2].FinalState = commandcenter.Ready
	plan[2].Outcome = qualityOutcome{}
	plan[3].StateObserved = false
	plan[3].FinalState = ""
	plan[3].StateError = "synthetic observation error"
	result := qualityArmResult{SampleSize: 5}
	result.summarizeObservations(plan)
	coverage := result.Coverage
	if coverage.Planned != 5 || coverage.Attempted != 4 || coverage.StateObserved != 4 || coverage.Evaluated != 2 || coverage.ExecutionErrors != 1 || coverage.NotAttempted != 1 || coverage.StateReadErrors != 1 || coverage.ExpectedFailures != 1 {
		t.Fatalf("incomplete coverage = %+v", coverage)
	}
	if result.MetricsComplete || result.ErroneousApprovalRate != nil || result.InvalidEvidenceDetectionRate != nil || result.InvalidEvidenceCases != 4 {
		t.Fatalf("an incomplete run must not emit numeric comparison rates: %+v", result)
	}
	wantKinds := []string{"execution_error", "not_attempted", "state_observation_error", "expected_fixture_failure"}
	if len(result.FailedSamples) != len(wantKinds) {
		t.Fatalf("failed samples = %+v", result.FailedSamples)
	}
	for i, kind := range wantKinds {
		if result.FailedSamples[i].Kind != kind || result.FailedSamples[i].Reason == "" || result.FailedSamples[i].TaskID != plan[i+1].TaskID {
			t.Fatalf("failed sample %d = %+v, expected %s", i, result.FailedSamples[i], kind)
		}
	}
	if len(result.ScenarioResults) != 5 || result.ScenarioResults[1].Coverage.ExecutionErrors != 1 || result.ScenarioResults[2].Coverage.NotAttempted != 1 || result.ScenarioResults[3].Coverage.StateReadErrors != 1 {
		t.Fatalf("missing per-scenario coverage: %+v", result.ScenarioResults)
	}
	// JSON consumers must also be able to distinguish unavailable from 0%.
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if string(wire["erroneous_approval_rate"]) != "null" || string(wire["invalid_evidence_detection_rate"]) != "null" {
		t.Fatal("incomplete rate was serialized as a number or omitted")
	}
}

func TestQualityObservationAccountingRejectsUnexpectedAndMisboundOutcomes(t *testing.T) {
	plan := fullyObservedQualityPlan(2)
	plan[0].Outcome.TaskID = "other-synthetic-task"
	plan[1].FinalState = commandcenter.Running
	result := qualityArmResult{SampleSize: 2}
	result.summarizeObservations(plan)
	if result.MetricsComplete || result.Coverage.Evaluated != 0 || result.Coverage.InconsistentOutcomes != 1 || result.Coverage.UnexpectedStates != 1 || result.ErroneousApprovalRate != nil {
		t.Fatalf("unexpected or misbound observations must invalidate the comparison: %+v", result)
	}
	if len(result.FailedSamples) != 2 || result.FailedSamples[0].Kind != "inconsistent_outcome" || result.FailedSamples[1].Kind != "unexpected_state" {
		t.Fatalf("failed samples = %+v", result.FailedSamples)
	}
}

func TestQualityObservationAccountingComplete(t *testing.T) {
	plan := fullyObservedQualityPlan(5)
	for i := 1; i <= 3; i++ {
		plan[i].Outcome.ErroneousApproval = true
	}
	result := qualityArmResult{SampleSize: 5}
	result.summarizeObservations(plan)
	if !result.MetricsComplete || result.Coverage.Evaluated != 5 || result.Coverage.ExpectedFailures != 1 || result.CompletedTasks != 4 || result.ErroneousApprovals != 3 || result.InvalidEvidenceCases != 4 {
		t.Fatalf("complete result = %+v", result)
	}
	if result.ErroneousApprovalRate == nil || *result.ErroneousApprovalRate != 0.6 || result.InvalidEvidenceDetectionRate == nil || *result.InvalidEvidenceDetectionRate != 0 {
		t.Fatalf("complete report must preserve the numeric rates: %+v", result)
	}
	if len(result.FailedSamples) != 1 || result.FailedSamples[0].Kind != "expected_fixture_failure" {
		t.Fatalf("expected failures must remain visible: %+v", result.FailedSamples)
	}
	for i, scenario := range result.ScenarioResults {
		if scenario.Scenario != string(qualityScenarios[i]) || scenario.Coverage.Planned != 1 || scenario.Coverage.Evaluated != 1 {
			t.Fatalf("scenario %d = %+v", i, scenario)
		}
	}
}

func TestQualityObservationWorkloadIdentity(t *testing.T) {
	first := makeQualityPlan(10)
	if got := qualityWorkloadDigest(first); len(got) != 64 || got != qualityWorkloadDigest(makeQualityPlan(10)) || got == qualityWorkloadDigest(makeQualityPlan(11)) {
		t.Fatal("workload ID must identify the deterministic plan")
	}
	before := qualityWorkloadDigest(first)
	first[0].Attempted = true
	first[0].FinalState = commandcenter.Completed
	if qualityWorkloadDigest(first) != before {
		t.Fatal("execution observations must not change the planned workload ID")
	}
	first[0].Scenario = scenarioClaimsNotMapped
	if qualityWorkloadDigest(first) == before {
		t.Fatal("a changed scenario must change the workload ID")
	}
	if formatQualityRate(nil) != "n/a" {
		t.Fatal("the human-readable report must distinguish unavailable rates")
	}
}

func TestQualityWorkersRetainFailureAndUnattemptedPlan(t *testing.T) {
	plan := makeQualityPlan(6)
	runQualityWorkers(plan, 2, func(worker int, sample qualityObservation) (qualityOutcome, error) {
		out := qualityOutcome{TaskID: sample.TaskID, Scenario: sample.Scenario, InvalidEvidenceCase: sample.Scenario != scenarioValidDelivery}
		if worker == 1 && sample.TaskID == "qtask-001" {
			out.DuplicateBusinessSideEffects = 1
			return out, errors.New("synthetic worker failure")
		}
		return out, nil
	})
	for i := range plan {
		sample := &plan[i]
		sample.StateObserved = true
		switch {
		case !sample.Attempted:
			sample.FinalState = commandcenter.Ready
		case sample.RunError != "":
			sample.FinalState = commandcenter.AwaitingReview
		default:
			sample.FinalState, _ = expectedQualityState(sample.Scenario)
		}
	}
	result := qualityArmResult{SampleSize: 6}
	result.summarizeObservations(plan)
	if result.Coverage.Attempted != 4 || result.Coverage.Evaluated != 3 || result.Coverage.NotAttempted != 2 || result.Coverage.ExecutionErrors != 1 || result.Coverage.ExpectedFailures != 1 || result.MetricsComplete {
		t.Fatalf("worker failure coverage = %+v", result.Coverage)
	}
	if result.DuplicateBusinessSideEffects != 1 || result.ErroneousApprovalRate != nil || plan[1].RunError != "synthetic worker failure" || plan[3].Attempted || plan[5].Attempted {
		t.Fatal("worker failure, partial violation, or skipped plan was lost")
	}
}

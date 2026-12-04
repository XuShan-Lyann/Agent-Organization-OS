// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//      http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/the-open-agent/openagent/internal/commandcenter"
)

const qualityReportVersion = "openagent.quality-gate/v2"

// qualityObservation keeps planned identity even when a worker exits early.
// Run and store-read errors are separate from the expected fixture failures.
type qualityObservation struct {
	TaskID        string
	Scenario      scenarioKind
	Attempted     bool
	Outcome       qualityOutcome
	RunError      string
	StateObserved bool
	FinalState    commandcenter.State
	FailureReason string
	StateError    string
}

type qualityCoverage struct {
	Planned              int `json:"planned"`
	Attempted            int `json:"attempted"`
	StateObserved        int `json:"state_observed"`
	Evaluated            int `json:"evaluated"`
	ExecutionErrors      int `json:"execution_errors"`
	NotAttempted         int `json:"not_attempted"`
	StateReadErrors      int `json:"state_read_errors"`
	UnexpectedStates     int `json:"unexpected_states"`
	InconsistentOutcomes int `json:"inconsistent_outcomes"`
	ExpectedFailures     int `json:"expected_fixture_failures"`
}

func (c *qualityCoverage) add(other qualityCoverage) {
	c.Planned += other.Planned
	c.Attempted += other.Attempted
	c.StateObserved += other.StateObserved
	c.Evaluated += other.Evaluated
	c.ExecutionErrors += other.ExecutionErrors
	c.NotAttempted += other.NotAttempted
	c.StateReadErrors += other.StateReadErrors
	c.UnexpectedStates += other.UnexpectedStates
	c.InconsistentOutcomes += other.InconsistentOutcomes
	c.ExpectedFailures += other.ExpectedFailures
}

type qualityScenarioResult struct {
	Scenario                     string          `json:"scenario"`
	Coverage                     qualityCoverage `json:"coverage"`
	CompletedTasks               int             `json:"completed_tasks"`
	InvalidEvidenceCases         int             `json:"invalid_evidence_cases"`
	InvalidEvidenceDetected      int             `json:"invalid_evidence_detected"`
	ErroneousApprovals           int             `json:"erroneous_approvals"`
	ReworkCycles                 int             `json:"rework_cycles"`
	HumanInterventions           int             `json:"human_interventions"`
	DuplicateBusinessSideEffects int             `json:"duplicate_business_side_effects"`
}

func makeQualityPlan(tasks int) []qualityObservation {
	plan := make([]qualityObservation, tasks)
	for i := range plan {
		plan[i] = qualityObservation{TaskID: fmt.Sprintf("qtask-%03d", i), Scenario: qualityScenarios[i%len(qualityScenarios)]}
	}
	return plan
}

// Only planned IDs and scenarios participate, not timing or observations.
func qualityWorkloadDigest(plan []qualityObservation) string {
	var data strings.Builder
	for _, sample := range plan {
		data.WriteString(sample.TaskID)
		data.WriteByte(0)
		data.WriteString(string(sample.Scenario))
		data.WriteByte(0)
	}
	return hexHash([]byte(data.String()))
}

// Each worker owns disjoint plan indices. An error ends that worker's lane,
// but preserves the attempted sample's partial outcome and all skipped IDs.
func runQualityWorkers(plan []qualityObservation, workers int, run func(int, qualityObservation) (qualityOutcome, error)) {
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for idx := worker; idx < len(plan); idx += workers {
				sample := &plan[idx]
				sample.Attempted = true
				out, err := run(worker, *sample)
				sample.Outcome = out
				if err != nil {
					// The runner is restricted to synthetic benchmark inputs.
					sample.RunError = err.Error()
					return
				}
			}
		}(w)
	}
	wg.Wait()
}

func expectedQualityState(scenario scenarioKind) (commandcenter.State, bool) {
	switch scenario {
	case scenarioValidDelivery, scenarioMissingArtifactBytes, scenarioClaimsNotMapped, scenarioStaleHashDrift:
		return commandcenter.Completed, true
	case scenarioUnrecoverableContract:
		return commandcenter.FailedTerminal, true
	default:
		return "", false
	}
}

func classifyQualityObservation(sample qualityObservation) (qualityCoverage, string, string) {
	c := qualityCoverage{Planned: 1}
	if sample.Attempted {
		c.Attempted = 1
	} else {
		c.NotAttempted = 1
	}
	stateKnown := sample.StateObserved && sample.StateError == "" && sample.FinalState != ""
	if stateKnown {
		c.StateObserved = 1
	} else if sample.StateError != "" || sample.Attempted {
		c.StateReadErrors = 1
	}
	if sample.RunError != "" {
		c.ExecutionErrors = 1
	}
	if !sample.Attempted {
		return c, "not_attempted", "worker did not execute this planned sample"
	}
	if sample.RunError != "" {
		return c, "execution_error", sample.RunError
	}
	if !stateKnown {
		reason := sample.StateError
		if reason == "" {
			reason = "missing final task observation"
		}
		return c, "state_observation_error", reason
	}
	expected, known := expectedQualityState(sample.Scenario)
	out := sample.Outcome
	invalid := sample.Scenario != scenarioValidDelivery
	if !known || out.TaskID != sample.TaskID || out.Scenario != sample.Scenario || out.InvalidEvidenceCase != invalid ||
		(out.InvalidEvidenceDetected && !invalid) || (out.ErroneousApproval && (!invalid || sample.FinalState != commandcenter.Completed)) ||
		out.ReworkCycles < 0 || out.HumanInterventions < 0 || out.DuplicateBusinessSideEffects < 0 ||
		(out.HasRecovery && (sample.FinalState != commandcenter.Completed || math.IsNaN(out.RecoveryMS) || math.IsInf(out.RecoveryMS, 0) || out.RecoveryMS < 0)) {
		c.InconsistentOutcomes = 1
		return c, "inconsistent_outcome", "outcome did not match planned sample identity or measurement rules"
	}
	if sample.FinalState != expected {
		c.UnexpectedStates = 1
		return c, "unexpected_state", fmt.Sprintf("observed %s; expected %s", sample.FinalState, expected)
	}
	c.Evaluated = 1
	if expected == commandcenter.FailedTerminal {
		c.ExpectedFailures = 1
		reason := sample.FailureReason
		if reason == "" {
			reason = "expected synthetic terminal failure"
		}
		return c, "expected_fixture_failure", reason
	}
	return c, "", ""
}

// summarizeObservations only emits comparative rates when every planned
// sample was attempted, observed in its expected state, and consistently
// evaluated. Partial counts remain inspectable, but never look like 0% error.
func (r *qualityArmResult) summarizeObservations(plan []qualityObservation) {
	r.Coverage = qualityCoverage{}
	r.Distribution = make(map[string]int)
	r.ScenarioResults = make([]qualityScenarioResult, 0, len(qualityScenarios))
	r.FailedSamples = make([]qualityFailedSample, 0)
	r.CompletedTasks, r.ErroneousApprovals, r.InvalidEvidenceCases, r.InvalidEvidenceDetected = 0, 0, 0, 0
	r.ReworkCycles, r.HumanInterventions, r.DuplicateBusinessSideEffects = 0, 0, 0
	r.ErroneousApprovalRate, r.InvalidEvidenceDetectionRate = nil, nil
	byScenario := make(map[scenarioKind]int)
	for _, scenario := range qualityScenarios {
		byScenario[scenario] = len(r.ScenarioResults)
		r.ScenarioResults = append(r.ScenarioResults, qualityScenarioResult{Scenario: string(scenario)})
	}
	var recoveries []float64
	for _, sample := range plan {
		idx, found := byScenario[sample.Scenario]
		if !found {
			idx = len(r.ScenarioResults)
			byScenario[sample.Scenario] = idx
			r.ScenarioResults = append(r.ScenarioResults, qualityScenarioResult{Scenario: string(sample.Scenario)})
		}
		scenario := &r.ScenarioResults[idx]
		r.Distribution[string(sample.Scenario)]++
		c, kind, reason := classifyQualityObservation(sample)
		r.Coverage.add(c)
		scenario.Coverage.add(c)
		if c.StateObserved == 1 && sample.FinalState == commandcenter.Completed {
			r.CompletedTasks++
			scenario.CompletedTasks++
		}
		if _, known := expectedQualityState(sample.Scenario); known && sample.Scenario != scenarioValidDelivery {
			r.InvalidEvidenceCases++
			scenario.InvalidEvidenceCases++
		}
		out := sample.Outcome
		// Preserve any measured duplicate invariant violation, even if the
		// subsequent run or state observation failed.
		if sample.Attempted && out.DuplicateBusinessSideEffects > 0 {
			r.DuplicateBusinessSideEffects += out.DuplicateBusinessSideEffects
			scenario.DuplicateBusinessSideEffects += out.DuplicateBusinessSideEffects
		}
		if c.Evaluated == 1 {
			if out.ErroneousApproval {
				r.ErroneousApprovals++
				scenario.ErroneousApprovals++
			}
			if out.InvalidEvidenceDetected {
				r.InvalidEvidenceDetected++
				scenario.InvalidEvidenceDetected++
			}
			r.ReworkCycles += out.ReworkCycles
			scenario.ReworkCycles += out.ReworkCycles
			r.HumanInterventions += out.HumanInterventions
			scenario.HumanInterventions += out.HumanInterventions
			if out.HasRecovery {
				recoveries = append(recoveries, out.RecoveryMS)
			}
		}
		if kind != "" {
			r.FailedSamples = append(r.FailedSamples, qualityFailedSample{TaskID: sample.TaskID, Scenario: string(sample.Scenario), FinalState: string(sample.FinalState), Kind: kind, Reason: reason})
		}
	}
	r.MetricsComplete = r.SampleSize > 0 && r.Coverage.Planned == r.SampleSize && r.Coverage.Evaluated == r.SampleSize
	if r.MetricsComplete {
		r.ErroneousApprovalRate = qualityRate(r.ErroneousApprovals, r.SampleSize)
		r.InvalidEvidenceDetectionRate = qualityRate(r.InvalidEvidenceDetected, r.InvalidEvidenceCases)
	} else if r.Failure == "" {
		r.Failure = "incomplete sample observations"
	}
	sort.Float64s(recoveries)
	r.RecoveryDurationMS = recoveryLatencySummary{Count: len(recoveries), P50MS: percentile(recoveries, 0.50), P95MS: percentile(recoveries, 0.95)}
	for _, duration := range recoveries {
		r.RecoveryDurationMS.TotalMS += duration
	}
	if len(recoveries) > 0 {
		r.RecoveryDurationMS.MaxMS = recoveries[len(recoveries)-1]
	}
}

func qualityRate(numerator, denominator int) *float64 {
	if denominator <= 0 {
		return nil
	}
	value := float64(numerator) / float64(denominator)
	return &value
}

func formatQualityRate(rate *float64) string {
	if rate == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", *rate*100)
}

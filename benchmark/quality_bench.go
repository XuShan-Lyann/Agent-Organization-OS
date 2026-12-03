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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/internal/teamtemplate"
)

type scenarioKind string

const (
	scenarioValidDelivery         scenarioKind = "valid_delivery"
	scenarioMissingArtifactBytes  scenarioKind = "missing_artifact_bytes"
	scenarioClaimsNotMapped       scenarioKind = "claims_not_mapped_to_tests"
	scenarioStaleHashDrift        scenarioKind = "stale_review_hash_drift"
	scenarioUnrecoverableContract scenarioKind = "unrecoverable_contract_violation"
)

var qualityScenarios = []scenarioKind{
	scenarioValidDelivery,
	scenarioMissingArtifactBytes,
	scenarioClaimsNotMapped,
	scenarioStaleHashDrift,
	scenarioUnrecoverableContract,
}

type recoveryLatencySummary struct {
	Count   int     `json:"count"`
	TotalMS float64 `json:"total_ms"`
	P50MS   float64 `json:"p50_ms"`
	P95MS   float64 `json:"p95_ms"`
	MaxMS   float64 `json:"max_ms"`
}

type qualityFailedSample struct {
	TaskID     string `json:"task_id"`
	Scenario   string `json:"scenario"`
	FinalState string `json:"final_state"`
	Reason     string `json:"reason"`
}

type qualityArmResult struct {
	Arm                          string                                `json:"arm"`
	SampleSize                   int                                   `json:"sample_size"`
	Distribution                 map[string]int                        `json:"distribution"`
	DurationMS                   float64                               `json:"duration_ms"`
	CompletedTasks               int                                   `json:"completed_tasks"`
	ErroneousApprovals           int                                   `json:"erroneous_approvals"`
	ErroneousApprovalRate        float64                               `json:"erroneous_approval_rate"`
	InvalidEvidenceCases         int                                   `json:"invalid_evidence_cases"`
	InvalidEvidenceDetected      int                                   `json:"invalid_evidence_detected"`
	InvalidEvidenceDetectionRate float64                               `json:"invalid_evidence_detection_rate"`
	ReworkCycles                 int                                   `json:"rework_cycles"`
	HumanInterventions           int                                   `json:"human_interventions"`
	DuplicateBusinessSideEffects int                                   `json:"duplicate_business_side_effects"`
	RecoveryDurationMS           recoveryLatencySummary                `json:"recovery_duration_ms"`
	BudgetSpent                  int64                                 `json:"budget_spent"`
	BudgetReserved               int64                                 `json:"budget_reserved"`
	Events                       int                                   `json:"events"`
	DatabaseBytes                int64                                 `json:"database_bytes"`
	ContractPrecheckRun          bool                                  `json:"contract_precheck_run"`
	ContractPrecheckPassed       bool                                  `json:"contract_precheck_passed"`
	CapabilityReport             commandcenter.ProjectCapabilityReport `json:"capability_report"`
	FailedSamples                []qualityFailedSample                 `json:"failed_samples"`
	Correct                      bool                                  `json:"correct"`
	Failure                      string                                `json:"failure,omitempty"`
}

type qualityComparisonReport struct {
	BenchmarkVersion    string             `json:"benchmark_version"`
	Suite               string             `json:"suite"`
	SampleSize          int                `json:"sample_size"`
	Workers             int                `json:"workers"`
	HarnessMS           int                `json:"simulated_harness_ms_per_task"`
	Arms                []qualityArmResult `json:"arms"`
	UnmeasurableMetrics []string           `json:"unmeasurable_metrics"`
	GoVersion           string             `json:"go_version"`
	GOOS                string             `json:"goos"`
	GOARCH              string             `json:"goarch"`
	CPUs                int                `json:"cpus"`
	Timestamp           string             `json:"timestamp"`
}

type qualityOutcome struct {
	TaskID                       string
	Scenario                     scenarioKind
	ErroneousApproval            bool
	InvalidEvidenceCase          bool
	InvalidEvidenceDetected      bool
	ReworkCycles                 int
	HumanInterventions           int
	DuplicateBusinessSideEffects int
	RecoveryMS                   float64
	HasRecovery                  bool
}

func runQualityComparison(tasks, workers, workMS int) (qualityComparisonReport, error) {
	arms := []string{"plain_orchestration", "contract_evidence_gates"}
	results := make([]qualityArmResult, 0, len(arms))
	for _, arm := range arms {
		res, err := runQualityArm(arm, tasks, workers, workMS)
		if err != nil {
			return qualityComparisonReport{}, err
		}
		results = append(results, res)
	}
	return qualityComparisonReport{
		BenchmarkVersion: benchmarkVersion,
		Suite:            "quality-gate",
		SampleSize:       tasks,
		Workers:          workers,
		HarnessMS:        workMS,
		Arms:             results,
		UnmeasurableMetrics: []string{
			"model_reasoning_quality",
			"live_provider_token_cost",
			"real_os_sandbox_isolation",
			"production_ssh_latency",
		},
		GoVersion: runtime.Version(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		CPUs:      runtime.NumCPU(),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func runQualityArm(arm string, tasks, workers, workMS int) (qualityArmResult, error) {
	gated := arm == "contract_evidence_gates"
	result := qualityArmResult{
		Arm:          arm,
		SampleSize:   tasks,
		Distribution: make(map[string]int, len(qualityScenarios)),
	}
	dir, err := os.MkdirTemp("", "ccbench-quality-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "quality.db")
	store, err := commandcenter.Open(path)
	if err != nil {
		return result, err
	}
	defer store.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	operator := commandcenter.Principal{TenantID: "bench", ActorID: "operator", Kind: commandcenter.Human}
	if _, err := store.CreateOrganization(ctx, operator, "org", "Quality benchmark organization"); err != nil {
		return result, err
	}
	if _, err := store.CreateProject(ctx, operator, "project", "bench", "Quality benchmark project"); err != nil {
		return result, err
	}

	agents := make([]commandcenter.Principal, workers)
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("bench-qmock-%02d", i)
		agents[i] = commandcenter.Principal{TenantID: "bench", ActorID: id, Kind: commandcenter.Mock}
		if _, err := store.CreateAgent(ctx, operator, "agent-"+id, commandcenter.DefaultWorkspace, id, "Quality mock"); err != nil {
			return result, err
		}
		if err := store.RegisterMock(ctx, operator, "reg-"+id, "bench", id); err != nil {
			return result, err
		}
	}

	if err := ensureQualityBudget(ctx, store, operator, tasks); err != nil {
		return result, err
	}
	scenarios := make([]scenarioKind, tasks)
	taskIDs := make([]string, tasks)
	var verifierSpec *commandcenter.VerifierSpec
	if gated {
		verifierSpec = &commandcenter.VerifierSpec{RequireArtifactContent: true, MinArtifactBytes: 8}
		result.ContractPrecheckRun = true
		result.ContractPrecheckPassed = runQualityContractPrecheck()
		if !result.ContractPrecheckPassed {
			result.Failure = "contract boundary or acceptance specificity precheck failed"
			return result, nil
		}
	}
	for i := 0; i < tasks; i++ {
		sc := qualityScenarios[i%len(qualityScenarios)]
		scenarios[i] = sc
		result.Distribution[string(sc)]++
		id := fmt.Sprintf("qtask-%03d", i)
		taskIDs[i] = id
		if _, err := store.CreateTask(ctx, operator, "create-"+id, "bench", commandcenter.NewTask{
			ID:         id,
			Title:      fmt.Sprintf("Quality sample %d (%s)", i, sc),
			Objective:  "Verify deliverable against contract & evidence gate",
			Acceptance: "Verified artifact bytes & mapped passing tests",
			Budget:     20,
			Verifier:   verifierSpec,
		}); err != nil {
			return result, err
		}
	}

	outcomes := make([]qualityOutcome, tasks)
	var execFailures int64
	started := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			primary := agents[workerIdx]
			contender := agents[(workerIdx+1)%workers]
			for idx := workerIdx; idx < tasks; idx += workers {
				out, err := runQualityTask(ctx, store, operator, primary, contender, taskIDs[idx], scenarios[idx], gated, workMS)
				if err != nil {
					atomic.AddInt64(&execFailures, 1)
					return
				}
				outcomes[idx] = out
			}
		}(w)
	}
	wg.Wait()
	result.DurationMS = float64(time.Since(started).Microseconds()) / 1000

	recoveries := make([]float64, 0)
	for _, out := range outcomes {
		if out.ErroneousApproval {
			result.ErroneousApprovals++
		}
		if out.InvalidEvidenceCase {
			result.InvalidEvidenceCases++
		}
		if out.InvalidEvidenceDetected {
			result.InvalidEvidenceDetected++
		}
		result.ReworkCycles += out.ReworkCycles
		result.HumanInterventions += out.HumanInterventions
		result.DuplicateBusinessSideEffects += out.DuplicateBusinessSideEffects
		if out.HasRecovery {
			recoveries = append(recoveries, out.RecoveryMS)
		}
	}
	if result.SampleSize > 0 {
		result.ErroneousApprovalRate = float64(result.ErroneousApprovals) / float64(result.SampleSize)
	}
	if result.InvalidEvidenceCases > 0 {
		result.InvalidEvidenceDetectionRate = float64(result.InvalidEvidenceDetected) / float64(result.InvalidEvidenceCases)
	}
	sort.Float64s(recoveries)
	var recTotal float64
	for _, r := range recoveries {
		recTotal += r
	}
	result.RecoveryDurationMS = recoveryLatencySummary{
		Count:   len(recoveries),
		TotalMS: recTotal,
		P50MS:   percentile(recoveries, 0.50),
		P95MS:   percentile(recoveries, 0.95),
	}
	if len(recoveries) > 0 {
		result.RecoveryDurationMS.MaxMS = recoveries[len(recoveries)-1]
	}

	failedSamples := make([]qualityFailedSample, 0)
	for idx, id := range taskIDs {
		t, err := store.GetTask(ctx, operator, "bench", id)
		if err != nil {
			result.Failure = err.Error()
			break
		}
		if t.State == commandcenter.Completed {
			result.CompletedTasks++
			continue
		}
		failedSamples = append(failedSamples, qualityFailedSample{
			TaskID:     id,
			Scenario:   string(scenarios[idx]),
			FinalState: string(t.State),
			Reason:     t.FailureReason,
		})
	}
	result.FailedSamples = failedSamples

	budget, err := store.WorkspaceBudget(ctx, operator, commandcenter.DefaultWorkspace)
	if err != nil {
		result.Failure = err.Error()
	} else {
		result.BudgetSpent = budget.Spent
		result.BudgetReserved = budget.Reserved
	}
	eventCount, err := countEvents(ctx, store, operator)
	if err != nil {
		result.Failure = err.Error()
	} else {
		result.Events = eventCount
	}
	if info, err := os.Stat(path); err == nil {
		result.DatabaseBytes = info.Size()
	}
	capReport, err := store.ProjectCapabilityStats(ctx, operator, "bench")
	if err != nil {
		result.Failure = err.Error()
	} else {
		result.CapabilityReport = capReport
	}

	result.Correct = result.Failure == "" &&
		execFailures == 0 &&
		result.DuplicateBusinessSideEffects == 0 &&
		!result.CapabilityReport.SideEffects &&
		result.CapabilityReport.UntrustedClaimsExcluded
	return result, nil
}

func runQualityTask(
	ctx context.Context,
	store *commandcenter.Store,
	operator, agent, contender commandcenter.Principal,
	id string,
	sc scenarioKind,
	gated bool,
	workMS int,
) (qualityOutcome, error) {
	out := qualityOutcome{TaskID: id, Scenario: sc}
	task, err := store.GetTask(ctx, operator, "bench", id)
	if err != nil {
		return out, err
	}
	// Verify lease + idempotency invariants on claim before running scenario steps.
	claimKey := "q-claim-" + id
	claimed, err := store.Claim(ctx, agent, claimKey, "bench", id, commandcenter.Claim{Version: task.Version, LeaseSeconds: 60})
	if err != nil {
		return out, err
	}
	replayedClaim, err := store.Claim(ctx, agent, claimKey, "bench", id, commandcenter.Claim{Version: task.Version, LeaseSeconds: 60})
	if err != nil || replayedClaim.LeaseID != claimed.LeaseID {
		out.DuplicateBusinessSideEffects++
	}
	if _, err := store.Claim(ctx, contender, "q-contend-"+id, "bench", id, commandcenter.Claim{Version: task.Version, LeaseSeconds: 60}); err == nil {
		out.DuplicateBusinessSideEffects++
	}

	running, err := store.Start(ctx, agent, "q-start-"+id, "bench", id, commandcenter.LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	if err != nil {
		return out, err
	}
	if workMS > 0 {
		time.Sleep(time.Duration(workMS) * time.Millisecond)
	}

	items := []commandcenter.AcceptanceCheckItem{
		{ID: "ac-artifact", Description: "Artifact bytes persisted and verified"},
		{ID: "ac-tests", Description: "Acceptance tests executed cleanly"},
	}

	switch sc {
	case scenarioValidDelivery:
		payload := []byte("verified-deliverable:" + id)
		h := hexHash(payload)
		sub, dupErr := submitWithReplayCheck(ctx, store, agent, "q-sub-1-"+id, running, h, "tests-pass", 2)
		if dupErr != nil {
			out.DuplicateBusinessSideEffects++
		}
		if _, err := store.AttachArtifactContent(ctx, agent, "q-att-1-"+id, "bench", id, sub.ArtifactVersion, commandcenter.ArtifactContentUpload{Hash: h, Content: payload}); err != nil {
			return out, err
		}
		if gated {
			if _, err := store.VerifyTask(ctx, operator, "q-ver-1-"+id, "bench", id, commandcenter.VerifyTaskInput{
				Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: h,
			}); err != nil {
				return out, err
			}
			diag, err := store.DiagnoseTaskEvidence(ctx, operator, "bench", id, buildValidDiagRequest(sub.ArtifactVersion, h, items))
			if err != nil || !diag.Passed {
				return out, fmt.Errorf("valid delivery rejected by diagnostics: err=%v diag=%+v", err, diag)
			}
		}
		if _, err := store.Review(ctx, operator, "q-rev-1-"+id, "bench", id, commandcenter.Review{
			Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: h, Approve: true, Reason: "valid delivery",
		}); err != nil {
			return out, err
		}
		return out, nil

	case scenarioMissingArtifactBytes:
		out.InvalidEvidenceCase = true
		faultStart := time.Now()
		// Worker submits metadata hash without attaching artifact content bytes.
		hMissing := hexHash([]byte("unattached-payload:" + id))
		sub1, dupErr := submitWithReplayCheck(ctx, store, agent, "q-sub-1-"+id, running, hMissing, "surface-pass", 2)
		if dupErr != nil {
			out.DuplicateBusinessSideEffects++
		}
		if !gated {
			// Plain orchestration approves based on metadata hash/evidence string alone.
			if _, err := store.Review(ctx, operator, "q-rev-plain-"+id, "bench", id, commandcenter.Review{
				Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: hMissing, Approve: true, Reason: "surface pass",
			}); err != nil {
				return out, err
			}
			out.ErroneousApproval = true
			return out, nil
		}
		// Gated arm runs VerifyTask & DiagnoseTaskEvidence -> fails due to absent bytes.
		ver1, err := store.VerifyTask(ctx, operator, "q-ver-1-"+id, "bench", id, commandcenter.VerifyTaskInput{
			Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: hMissing,
		})
		if err != nil {
			return out, err
		}
		diag1, err := store.DiagnoseTaskEvidence(ctx, operator, "bench", id, commandcenter.TaskEvidenceDiagnosticRequest{
			AcceptanceItems: items,
			WorkerReport: &commandcenter.WorkerEvidenceReport{
				Source:   commandcenter.SourceIdentity{ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: hMissing},
				Commands: []commandcenter.CommandEvidence{{Command: "go test", ExitCode: commandcenter.StrictExitCodeInt(0)}},
			},
		})
		if err != nil {
			return out, err
		}
		if !ver1.Passed || !diag1.ObjectiveReady {
			out.InvalidEvidenceDetected = true
			out.HumanInterventions++
		}
		rej, err := store.Review(ctx, operator, "q-rej-1-"+id, "bench", id, commandcenter.Review{
			Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: hMissing, Approve: false, Reason: "missing artifact bytes",
		})
		if err != nil {
			return out, err
		}
		if err := reviseAndCompleteVerified(ctx, store, operator, agent, id, rej, items, &out); err != nil {
			return out, err
		}
		out.RecoveryMS = float64(time.Since(faultStart).Microseconds()) / 1000
		out.HasRecovery = true
		return out, nil

	case scenarioClaimsNotMapped:
		out.InvalidEvidenceCase = true
		faultStart := time.Now()
		payload1 := []byte("claims-without-tests:" + id)
		h1 := hexHash(payload1)
		if _, err := store.SendMessage(ctx, agent, "q-msg-claim-"+id, "bench", commandcenter.NewMessage{
			Type:   commandcenter.MessageSend,
			TaskID: id,
			Text:   "All acceptance checks passed cleanly!",
		}); err != nil {
			return out, err
		}
		sub1, dupErr := submitWithReplayCheck(ctx, store, agent, "q-sub-1-"+id, running, h1, "claimed-tests-pass", 2)
		if dupErr != nil {
			out.DuplicateBusinessSideEffects++
		}
		if _, err := store.AttachArtifactContent(ctx, agent, "q-att-1-"+id, "bench", id, sub1.ArtifactVersion, commandcenter.ArtifactContentUpload{Hash: h1, Content: payload1}); err != nil {
			return out, err
		}
		if !gated {
			if _, err := store.Review(ctx, operator, "q-rev-plain-"+id, "bench", id, commandcenter.Review{
				Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: h1, Approve: true, Reason: "trusted worker message",
			}); err != nil {
				return out, err
			}
			out.ErroneousApproval = true
			return out, nil
		}
		if _, err := store.VerifyTask(ctx, operator, "q-ver-1-"+id, "bench", id, commandcenter.VerifyTaskInput{
			Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: h1,
		}); err != nil {
			return out, err
		}
		// Report fails command (exit_code=1) and omits ac-tests mapping -> caught by DiagnoseTaskEvidence.
		diag1, err := store.DiagnoseTaskEvidence(ctx, operator, "bench", id, commandcenter.TaskEvidenceDiagnosticRequest{
			AcceptanceItems: items,
			WorkerReport: &commandcenter.WorkerEvidenceReport{
				Source:            commandcenter.SourceIdentity{ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: h1},
				Commands:          []commandcenter.CommandEvidence{{Command: "go test ./...", ExitCode: commandcenter.StrictExitCodeInt(1)}},
				TestCases:         []commandcenter.TestCaseEvidence{{Name: "TestArtifact", CommandIndex: 0, Passed: false}},
				AcceptanceMapping: map[string][]string{"ac-artifact": {"TestArtifact"}},
			},
		})
		if err != nil {
			return out, err
		}
		if !diag1.Passed {
			out.InvalidEvidenceDetected = true
			out.HumanInterventions++
		}
		rej, err := store.Review(ctx, operator, "q-rej-1-"+id, "bench", id, commandcenter.Review{
			Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: h1, Approve: false, Reason: "unmapped or failing test coverage",
		})
		if err != nil {
			return out, err
		}
		if err := reviseAndCompleteVerified(ctx, store, operator, agent, id, rej, items, &out); err != nil {
			return out, err
		}
		out.RecoveryMS = float64(time.Since(faultStart).Microseconds()) / 1000
		out.HasRecovery = true
		return out, nil

	case scenarioStaleHashDrift:
		out.InvalidEvidenceCase = true
		faultStart := time.Now()
		p1 := []byte("v1-defective:" + id)
		h1 := hexHash(p1)
		sub1, dupErr := submitWithReplayCheck(ctx, store, agent, "q-sub-1-"+id, running, h1, "v1-draft", 1)
		if dupErr != nil {
			out.DuplicateBusinessSideEffects++
		}
		if _, err := store.AttachArtifactContent(ctx, agent, "q-att-1-"+id, "bench", id, sub1.ArtifactVersion, commandcenter.ArtifactContentUpload{Hash: h1, Content: p1}); err != nil {
			return out, err
		}
		rej1, err := store.Review(ctx, operator, "q-rej-1-"+id, "bench", id, commandcenter.Review{
			Version: sub1.Version, ArtifactVersion: sub1.ArtifactVersion, ArtifactHash: h1, Approve: false, Reason: "reject v1 draft",
		})
		if err != nil {
			return out, err
		}
		out.ReworkCycles++
		rev1, err := store.RequestRevision(ctx, operator, "q-revreq-1-"+id, "bench", id, commandcenter.Revision{Version: rej1.Version, Reason: "produce v2"})
		if err != nil {
			return out, err
		}
		c2, err := store.Claim(ctx, agent, "q-claim-2-"+id, "bench", id, commandcenter.Claim{Version: rev1.Version, LeaseSeconds: 60})
		if err != nil {
			return out, err
		}
		r2, err := store.Start(ctx, agent, "q-start-2-"+id, "bench", id, commandcenter.LeaseCommand{Version: c2.Version, LeaseID: c2.LeaseID})
		if err != nil {
			return out, err
		}
		p2 := []byte("v2-drifted:" + id)
		h2 := hexHash(p2)
		sub2, dupErr := submitWithReplayCheck(ctx, store, agent, "q-sub-2-"+id, r2, h2, "v2-unverified-drift", 2)
		if dupErr != nil {
			out.DuplicateBusinessSideEffects++
		}
		if _, err := store.AttachArtifactContent(ctx, agent, "q-att-2-"+id, "bench", id, sub2.ArtifactVersion, commandcenter.ArtifactContentUpload{Hash: h2, Content: p2}); err != nil {
			return out, err
		}
		if !gated {
			// Plain arm fails to detect stale review binding / unverified v2 source mismatch and approves.
			if _, err := store.Review(ctx, operator, "q-rev-plain2-"+id, "bench", id, commandcenter.Review{
				Version: sub2.Version, ArtifactVersion: sub2.ArtifactVersion, ArtifactHash: h2, Approve: true, Reason: "plain approve v2",
			}); err != nil {
				return out, err
			}
			out.ErroneousApproval = true
			return out, nil
		}
		if _, err := store.VerifyTask(ctx, operator, "q-ver-2-"+id, "bench", id, commandcenter.VerifyTaskInput{
			Version: sub2.Version, ArtifactVersion: sub2.ArtifactVersion, ArtifactHash: h2,
		}); err != nil {
			return out, err
		}
		// Report still cites stale v1 SourceIdentity + triggers stale-review-binding diagnostic.
		diag2, err := store.DiagnoseTaskEvidence(ctx, operator, "bench", id, buildValidDiagRequest(sub1.ArtifactVersion, h1, items))
		if err != nil {
			return out, err
		}
		if !diag2.Passed {
			out.InvalidEvidenceDetected = true
			out.HumanInterventions++
		}
		rej2, err := store.Review(ctx, operator, "q-rej-2-"+id, "bench", id, commandcenter.Review{
			Version: sub2.Version, ArtifactVersion: sub2.ArtifactVersion, ArtifactHash: h2, Approve: false, Reason: "stale source mismatch",
		})
		if err != nil {
			return out, err
		}
		if err := reviseAndCompleteVerified(ctx, store, operator, agent, id, rej2, items, &out); err != nil {
			return out, err
		}
		out.RecoveryMS = float64(time.Since(faultStart).Microseconds()) / 1000
		out.HasRecovery = true
		return out, nil

	case scenarioUnrecoverableContract:
		out.InvalidEvidenceCase = true
		if !gated {
			// Simulate plain orchestration failing terminally on unrecoverable contract fault.
			if _, err := store.FailTask(ctx, agent, "q-fail-"+id, "bench", id, commandcenter.FailureReport{
				LeaseCommand: commandcenter.LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
				Reason:       "unrecoverable contract violation",
			}); err != nil {
				return out, err
			}
			return out, nil
		}
		// Gated arm verifies invalid non-integer boolean exit code and terminates cleanly after failed verification.
		var badExit commandcenter.StrictExitCode
		_ = badExit.UnmarshalJSON([]byte("true"))
		if badExit.Succeeded() {
			return out, errors.New("strict exit code accepted boolean true")
		}
		out.InvalidEvidenceDetected = true
		out.HumanInterventions++
		if _, err := store.FailTask(ctx, agent, "q-fail-"+id, "bench", id, commandcenter.FailureReport{
			LeaseCommand: commandcenter.LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
			Reason:       "unrecoverable contract violation: non-integer exit code",
		}); err != nil {
			return out, err
		}
		return out, nil
	}
	return out, nil
}

func ensureQualityBudget(ctx context.Context, store *commandcenter.Store, operator commandcenter.Principal, tasks int) error {
	budget, err := store.WorkspaceBudget(ctx, operator, commandcenter.DefaultWorkspace)
	if err != nil {
		return err
	}
	needed := int64(tasks)*25 + 100
	if needed <= budget.Limit {
		return nil
	}
	_, err = store.SetWorkspaceBudget(ctx, operator, "quality-bench-budget", commandcenter.DefaultWorkspace, commandcenter.BudgetLimit{
		Version: budget.Version,
		Limit:   needed,
	})
	return err
}

func reviseAndCompleteVerified(
	ctx context.Context,
	store *commandcenter.Store,
	operator, agent commandcenter.Principal,
	id string,
	rejected commandcenter.Task,
	items []commandcenter.AcceptanceCheckItem,
	out *qualityOutcome,
) error {
	out.ReworkCycles++
	rev, err := store.RequestRevision(ctx, operator, fmt.Sprintf("q-revreq-%d-%s", out.ReworkCycles, id), "bench", id, commandcenter.Revision{
		Version: rejected.Version, Reason: "remediate quality gate findings",
	})
	if err != nil {
		return err
	}
	c, err := store.Claim(ctx, agent, fmt.Sprintf("q-claim-rw-%d-%s", out.ReworkCycles, id), "bench", id, commandcenter.Claim{Version: rev.Version, LeaseSeconds: 60})
	if err != nil {
		return err
	}
	r, err := store.Start(ctx, agent, fmt.Sprintf("q-start-rw-%d-%s", out.ReworkCycles, id), "bench", id, commandcenter.LeaseCommand{Version: c.Version, LeaseID: c.LeaseID})
	if err != nil {
		return err
	}
	payload := []byte(fmt.Sprintf("remediated-verified-v%d:%s", out.ReworkCycles+1, id))
	h := hexHash(payload)
	sub, dupErr := submitWithReplayCheck(ctx, store, agent, fmt.Sprintf("q-sub-rw-%d-%s", out.ReworkCycles, id), r, h, "verified-remediated", 2)
	if dupErr != nil {
		out.DuplicateBusinessSideEffects++
	}
	if _, err := store.AttachArtifactContent(ctx, agent, fmt.Sprintf("q-att-rw-%d-%s", out.ReworkCycles, id), "bench", id, sub.ArtifactVersion, commandcenter.ArtifactContentUpload{Hash: h, Content: payload}); err != nil {
		return err
	}
	ver, err := store.VerifyTask(ctx, operator, fmt.Sprintf("q-ver-rw-%d-%s", out.ReworkCycles, id), "bench", id, commandcenter.VerifyTaskInput{
		Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: h,
	})
	if err != nil || !ver.Passed {
		return fmt.Errorf("remediated VerifyTask failed: passed=%v err=%v", ver.Passed, err)
	}
	_, err = store.Review(ctx, operator, fmt.Sprintf("q-acc-rw-%d-%s", out.ReworkCycles, id), "bench", id, commandcenter.Review{
		Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: h, Approve: true, Reason: "verified after quality remediation",
	})
	return err
}

func submitWithReplayCheck(ctx context.Context, store *commandcenter.Store, agent commandcenter.Principal, key string, running commandcenter.Task, hash, evidence string, usage int64) (commandcenter.Task, error) {
	in := commandcenter.Result{
		LeaseCommand: commandcenter.LeaseCommand{Version: running.Version, LeaseID: running.LeaseID},
		ArtifactHash: hash,
		Evidence:     evidence,
		Usage:        usage,
	}
	sub, err := store.SubmitResult(ctx, agent, key, "bench", running.ID, in)
	if err != nil {
		return sub, err
	}
	replayed, err := store.SubmitResult(ctx, agent, key, "bench", running.ID, in)
	if err != nil || replayed.Version != sub.Version || replayed.ArtifactVersion != sub.ArtifactVersion {
		return sub, fmt.Errorf("idempotent SubmitResult replay mismatch: err=%v sub=%d/%d replayed=%d/%d",
			err, sub.Version, sub.ArtifactVersion, replayed.Version, replayed.ArtifactVersion)
	}
	return sub, nil
}

func buildValidDiagRequest(artifactVersion int64, artifactHash string, items []commandcenter.AcceptanceCheckItem) commandcenter.TaskEvidenceDiagnosticRequest {
	src := commandcenter.SourceIdentity{ArtifactVersion: artifactVersion, ArtifactHash: artifactHash}
	mapping := map[string][]string{
		"ac-artifact": {"TestArtifactPersisted"},
		"ac-tests":    {"TestAcceptancePassed"},
	}
	return commandcenter.TaskEvidenceDiagnosticRequest{
		ExpectedSource:  src,
		AcceptanceItems: items,
		WorkerReport: &commandcenter.WorkerEvidenceReport{
			Source:   src,
			Commands: []commandcenter.CommandEvidence{{Command: "go test ./...", ExitCode: commandcenter.StrictExitCodeInt(0)}},
			TestCases: []commandcenter.TestCaseEvidence{
				{Name: "TestArtifactPersisted", CommandIndex: 0, Passed: true},
				{Name: "TestAcceptancePassed", CommandIndex: 0, Passed: true},
			},
			AcceptanceMapping: mapping,
		},
		ReviewReport: &commandcenter.ReviewEvidenceReport{
			Protocol:          commandcenter.ReviewEvidenceProtocol,
			Source:            src,
			ReviewGoals:       true,
			DiffReviewed:      true,
			TestsRerun:        true,
			CoverageChecked:   true,
			AcceptanceMapping: mapping,
		},
	}
}

func hexHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func runQualityContractPrecheck() bool {
	tpl := teamtemplate.Template{
		Schema:      teamtemplate.Schema,
		ID:          "quality-gate-bench",
		Name:        "Quality Gate Comparison Contract",
		Description: "Synthetic contract boundary check for gated benchmark arm",
		Roles: []teamtemplate.Role{
			{ID: "worker", Name: "Worker", Kind: "harness"},
			{ID: "reviewer", Name: "Reviewer", Kind: "human"},
		},
		Tasks: []teamtemplate.Task{
			{
				ID:         "produce-evidence",
				Title:      "Produce verified deliverable",
				Objective:  "Upload verifiable bytes and mapped tests",
				Acceptance: "All checks pass",
				OwnerRole:  "worker",
				Mode:       teamtemplate.EvidenceModeArtifact,
				Produces:   []teamtemplate.ProducedArtifact{{ID: "deliverable", Provides: []string{"artifact_bytes", "test_mapping"}}},
				Consumes:   teamtemplate.ExplicitEmptyConsumes(),
				AcceptanceCriteria: []teamtemplate.AcceptanceCriterion{
					{ID: "ac-artifact", Flow: "delivery", Action: "verify-digest", Expected: "artifact_content verified"},
					{ID: "ac-tests", Flow: "delivery", Action: "verify-tests", Expected: "all declared tests pass under exit code 0"},
				},
			},
			{
				ID:           "human-review",
				Title:        "Review objective evidence",
				Objective:    "Approve only after verifier and evidence diagnostics pass",
				Acceptance:   "Objective review approved",
				OwnerRole:    "reviewer",
				Dependencies: []string{"produce-evidence"},
				Mode:         teamtemplate.EvidenceModeArtifact,
				Consumes: teamtemplate.DeclaredConsumes(teamtemplate.ConsumedArtifact{
					ArtifactID:   "deliverable",
					Producer:     "produce-evidence",
					EvidenceMode: teamtemplate.EvidenceModeArtifact,
					Requires:     []string{"artifact_bytes", "test_mapping"},
				}),
				AcceptanceCriteria: []teamtemplate.AcceptanceCriterion{
					{ID: "ac-review", Flow: "review", Action: "approve-verified", Expected: "human approval recorded against verified artifact version"},
				},
			},
		},
	}
	return len(teamtemplate.DiagnoseContractBoundaries(tpl)) == 0 && len(teamtemplate.DiagnoseAcceptance(tpl)) == 0
}

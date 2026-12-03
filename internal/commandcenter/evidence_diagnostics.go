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

package commandcenter

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	// ReviewEvidenceProtocol identifies the structured review evidence bundle
	// envelope validated by DiagnoseEvidenceBundle.
	ReviewEvidenceProtocol = "openagent.review/v1"

	// DiagnosticAuthorityNonAuthoritative marks every evidence diagnostic output
	// as strictly advisory and read-only. It never advances task state, grants
	// authorization, or substitutes for VerifierSpec / VerifyTask / Review.
	DiagnosticAuthorityNonAuthoritative = "diagnostic_only_non_authoritative"
)

// Stable read-only evidence diagnostic finding codes.
const (
	FindingInvalidSourceIdentity        = "invalid-source-identity"
	FindingMissingWorkerReport          = "missing-worker-report"
	FindingSourceIdentityMismatch       = "source-identity-mismatch"
	FindingInvalidExitCode              = "invalid-exit-code"
	FindingCommandFailed                = "command-failed"
	FindingInvalidTestCommandIndex      = "invalid-test-command-index"
	FindingDuplicateTestCase            = "duplicate-test-case"
	FindingEmptyAcceptanceItem          = "empty-acceptance-item"
	FindingDuplicateAcceptanceItem      = "duplicate-acceptance-item"
	FindingUnknownAcceptanceMapping     = "unknown-acceptance-mapping"
	FindingUncoveredAcceptanceItem      = "uncovered-acceptance-item"
	FindingMappedTestMissing            = "mapped-test-missing"
	FindingMappedTestNotPassed          = "mapped-test-not-passed"
	FindingMappedTestCommandFailed      = "mapped-test-command-failed"
	FindingInvalidReviewProtocol        = "invalid-review-protocol"
	FindingMissingReviewFlag            = "missing-review-flag"
	FindingReviewSourceMismatch         = "review-source-mismatch"
	FindingReviewUncoveredAcceptance    = "review-uncovered-acceptance-item"
	FindingReviewMappedTestMissing      = "review-mapped-test-missing"
	FindingUnverifiedArtifactContent    = "unverified-artifact-content"
	FindingMissingObjectiveVerification = "missing-objective-verification"
	FindingStaleReviewBinding           = "stale-review-binding"
)

// StrictExitCode records a command exit code parsed strictly as a JSON integer.
// Booleans (true/false), strings ("0"), floats (0.5), and null are rejected so
// non-integer payloads cannot masquerade as exit code 0.
type StrictExitCode struct {
	Valid   bool   `json:"-"`
	Value   int    `json:"-"`
	RawType string `json:"-"`
}

// StrictExitCodeInt builds a valid integer StrictExitCode.
func StrictExitCodeInt(v int) StrictExitCode {
	return StrictExitCode{Valid: true, Value: v, RawType: "integer"}
}

// Succeeded reports whether the exit code is a valid integer equal to 0.
func (c StrictExitCode) Succeeded() bool {
	return c.Valid && c.Value == 0
}

func (c *StrictExitCode) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = StrictExitCode{Valid: false, RawType: "null"}
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) || bytes.Equal(trimmed, []byte("false")) {
		*c = StrictExitCode{Valid: false, RawType: "boolean"}
		return nil
	}
	if trimmed[0] == '"' {
		*c = StrictExitCode{Valid: false, RawType: "string"}
		return nil
	}
	if trimmed[0] == '{' {
		*c = StrictExitCode{Valid: false, RawType: "object"}
		return nil
	}
	if trimmed[0] == '[' {
		*c = StrictExitCode{Valid: false, RawType: "array"}
		return nil
	}
	text := string(trimmed)
	if strings.ContainsAny(text, ".eE") {
		*c = StrictExitCode{Valid: false, RawType: "number"}
		return nil
	}
	parsed, err := strconv.Atoi(text)
	if err != nil {
		*c = StrictExitCode{Valid: false, RawType: "invalid"}
		return nil
	}
	*c = StrictExitCode{Valid: true, Value: parsed, RawType: "integer"}
	return nil
}

func (c StrictExitCode) MarshalJSON() ([]byte, error) {
	if !c.Valid {
		return []byte("null"), nil
	}
	return []byte(strconv.Itoa(c.Value)), nil
}

// SourceIdentity identifies the exact artifact/source snapshot that a worker or
// review evidence report claims to cover.
type SourceIdentity struct {
	ArtifactVersion int64  `json:"artifact_version,omitempty"`
	ArtifactHash    string `json:"artifact_hash,omitempty"`
	CommitSHA       string `json:"commit_sha,omitempty"`
	PullRequestURL  string `json:"pull_request_url,omitempty"`
}

func (s SourceIdentity) empty() bool {
	return s.ArtifactVersion == 0 &&
		strings.TrimSpace(s.ArtifactHash) == "" &&
		strings.TrimSpace(s.CommitSHA) == "" &&
		strings.TrimSpace(s.PullRequestURL) == ""
}

// AcceptanceCheckItem declares one business acceptance criterion that must map
// to concrete passing test evidence.
type AcceptanceCheckItem struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

// CommandEvidence describes a single verification command claimed by a report.
type CommandEvidence struct {
	Command  string         `json:"command"`
	ExitCode StrictExitCode `json:"exit_code"`
}

// TestCaseEvidence links one named test result to the command that ran it.
type TestCaseEvidence struct {
	Name         string `json:"name"`
	CommandIndex int    `json:"command_index"`
	Passed       bool   `json:"passed"`
}

// WorkerEvidenceReport is an untrusted worker submission mapping declared
// acceptance criteria to commands and named tests.
type WorkerEvidenceReport struct {
	Source            SourceIdentity      `json:"source"`
	Commands          []CommandEvidence   `json:"commands"`
	TestCases         []TestCaseEvidence  `json:"test_cases"`
	AcceptanceMapping map[string][]string `json:"acceptance_mapping"`
}

// ReviewEvidenceReport is a structured review bundle checked verbatim against
// the expected source identity, review protocol, flags, and acceptance mapping.
type ReviewEvidenceReport struct {
	Protocol          string              `json:"protocol"`
	Source            SourceIdentity      `json:"source"`
	ReviewGoals       bool                `json:"review_goals"`
	DiffReviewed      bool                `json:"diff_reviewed"`
	TestsRerun        bool                `json:"tests_rerun"`
	CoverageChecked   bool                `json:"coverage_checked"`
	AcceptanceMapping map[string][]string `json:"acceptance_mapping"`
}

// EvidenceFinding is one structured read-only diagnostic issue.
type EvidenceFinding struct {
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// EvidenceDiagnosticInput configures pure offline evidence bundle diagnosis.
type EvidenceDiagnosticInput struct {
	ExpectedSource  SourceIdentity        `json:"expected_source"`
	AcceptanceItems []AcceptanceCheckItem `json:"acceptance_items"`
	WorkerReport    *WorkerEvidenceReport `json:"worker_report"`
	ReviewReport    *ReviewEvidenceReport `json:"review_report,omitempty"`
}

// TaskEvidenceDiagnosticRequest configures Store-backed read-only diagnosis
// against a live task's three-tier TaskFactModel.
type TaskEvidenceDiagnosticRequest struct {
	ExpectedSource  SourceIdentity        `json:"expected_source,omitempty"`
	AcceptanceItems []AcceptanceCheckItem `json:"acceptance_items"`
	WorkerReport    *WorkerEvidenceReport `json:"worker_report"`
	ReviewReport    *ReviewEvidenceReport `json:"review_report,omitempty"`
}

// EvidenceDiagnosticReport summarizes read-only claim consistency and, when
// evaluated against a Store task, objective evidence readiness.
type EvidenceDiagnosticReport struct {
	Passed              bool              `json:"passed"`
	ClaimsConsistent    bool              `json:"claims_consistent"`
	ObjectiveReady      bool              `json:"objective_ready"`
	SideEffects         bool              `json:"side_effects"`
	Authority           string            `json:"authority"`
	ExpectedSource      SourceIdentity    `json:"expected_source"`
	CoveredAcceptance   []string          `json:"covered_acceptance"`
	UncoveredAcceptance []string          `json:"uncovered_acceptance"`
	StaleReviewVersions []int64           `json:"stale_review_versions,omitempty"`
	Findings            []EvidenceFinding `json:"findings"`
}

// DiagnoseEvidenceBundle performs a pure, read-only validation of untrusted
// worker and review evidence bundles against an expected source identity and
// acceptance checklist. It performs no I/O, executes no commands, and never
// elevates self-reported claims into verified objective evidence.
func DiagnoseEvidenceBundle(in EvidenceDiagnosticInput) EvidenceDiagnosticReport {
	report := EvidenceDiagnosticReport{
		SideEffects:         false,
		Authority:           DiagnosticAuthorityNonAuthoritative,
		ExpectedSource:      in.ExpectedSource,
		CoveredAcceptance:   make([]string, 0),
		UncoveredAcceptance: make([]string, 0),
		Findings:            make([]EvidenceFinding, 0),
	}

	if in.ExpectedSource.empty() {
		report.Findings = append(report.Findings, EvidenceFinding{
			Code:    FindingInvalidSourceIdentity,
			Field:   "expected_source",
			Message: "expected source identity must specify artifact version/hash, commit_sha, or pull_request_url",
		})
	}

	acceptanceIDs := make([]string, 0, len(in.AcceptanceItems))
	acceptanceSet := make(map[string]bool, len(in.AcceptanceItems))
	for i, item := range in.AcceptanceItems {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingEmptyAcceptanceItem,
				Field:   fmt.Sprintf("acceptance_items[%d].id", i),
				Message: "acceptance item id must not be empty",
			})
			continue
		}
		if acceptanceSet[id] {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingDuplicateAcceptanceItem,
				Field:   fmt.Sprintf("acceptance_items[%d].id", i),
				Message: fmt.Sprintf("duplicate acceptance item id %q", id),
			})
			continue
		}
		acceptanceSet[id] = true
		acceptanceIDs = append(acceptanceIDs, id)
	}

	if in.WorkerReport == nil {
		report.Findings = append(report.Findings, EvidenceFinding{
			Code:    FindingMissingWorkerReport,
			Field:   "worker_report",
			Message: "worker evidence report is required",
		})
		report.UncoveredAcceptance = append(report.UncoveredAcceptance, acceptanceIDs...)
		sort.Strings(report.UncoveredAcceptance)
		return report
	}

	compareSourceIdentity(&report.Findings, "worker_report.source", FindingSourceIdentityMismatch, in.ExpectedSource, in.WorkerReport.Source)

	for i, cmd := range in.WorkerReport.Commands {
		if !cmd.ExitCode.Valid {
			rawType := cmd.ExitCode.RawType
			if rawType == "" {
				rawType = "missing"
			}
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingInvalidExitCode,
				Field:   fmt.Sprintf("worker_report.commands[%d].exit_code", i),
				Message: fmt.Sprintf("command %q exit_code must be an integer, got %s", cmd.Command, rawType),
			})
		} else if cmd.ExitCode.Value != 0 {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingCommandFailed,
				Field:   fmt.Sprintf("worker_report.commands[%d].exit_code", i),
				Message: fmt.Sprintf("command %q exited with non-zero code %d", cmd.Command, cmd.ExitCode.Value),
			})
		}
	}

	testsByName := make(map[string]TestCaseEvidence, len(in.WorkerReport.TestCases))
	for i, tc := range in.WorkerReport.TestCases {
		name := strings.TrimSpace(tc.Name)
		if name == "" {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingMappedTestMissing,
				Field:   fmt.Sprintf("worker_report.test_cases[%d].name", i),
				Message: "test case name must not be empty",
			})
			continue
		}
		if _, exists := testsByName[name]; exists {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingDuplicateTestCase,
				Field:   fmt.Sprintf("worker_report.test_cases[%d].name", i),
				Message: fmt.Sprintf("duplicate test case %q", name),
			})
			continue
		}
		if tc.CommandIndex < 0 || tc.CommandIndex >= len(in.WorkerReport.Commands) {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingInvalidTestCommandIndex,
				Field:   fmt.Sprintf("worker_report.test_cases[%d].command_index", i),
				Message: fmt.Sprintf("test case %q references invalid command_index %d", name, tc.CommandIndex),
			})
			continue
		}
		testsByName[name] = tc
	}

	// Flag any mapping keys that refer to undeclared acceptance items.
	for _, key := range sortedMapKeys(in.WorkerReport.AcceptanceMapping) {
		if !acceptanceSet[key] {
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingUnknownAcceptanceMapping,
				Field:   "worker_report.acceptance_mapping." + key,
				Message: fmt.Sprintf("worker acceptance_mapping references undeclared criterion %q", key),
			})
		}
	}

	validPassingTests := make(map[string]bool)
	for name, tc := range testsByName {
		if tc.Passed && in.WorkerReport.Commands[tc.CommandIndex].ExitCode.Succeeded() {
			validPassingTests[name] = true
		}
	}

	for _, id := range acceptanceIDs {
		mapped := in.WorkerReport.AcceptanceMapping[id]
		covered := false
		for _, testName := range mapped {
			tc, exists := testsByName[testName]
			if !exists {
				report.Findings = append(report.Findings, EvidenceFinding{
					Code:    FindingMappedTestMissing,
					Field:   "worker_report.acceptance_mapping." + id,
					Message: fmt.Sprintf("acceptance criterion %q references unknown test %q", id, testName),
				})
				continue
			}
			if !tc.Passed {
				report.Findings = append(report.Findings, EvidenceFinding{
					Code:    FindingMappedTestNotPassed,
					Field:   "worker_report.acceptance_mapping." + id,
					Message: fmt.Sprintf("acceptance criterion %q maps to non-passing test %q", id, testName),
				})
				continue
			}
			if !in.WorkerReport.Commands[tc.CommandIndex].ExitCode.Succeeded() {
				report.Findings = append(report.Findings, EvidenceFinding{
					Code:    FindingMappedTestCommandFailed,
					Field:   "worker_report.acceptance_mapping." + id,
					Message: fmt.Sprintf("acceptance criterion %q maps to test %q whose backing command did not succeed with integer exit code 0", id, testName),
				})
				continue
			}
			covered = true
		}
		if covered {
			report.CoveredAcceptance = append(report.CoveredAcceptance, id)
		} else {
			report.UncoveredAcceptance = append(report.UncoveredAcceptance, id)
			report.Findings = append(report.Findings, EvidenceFinding{
				Code:    FindingUncoveredAcceptanceItem,
				Field:   "worker_report.acceptance_mapping." + id,
				Message: fmt.Sprintf("acceptance criterion %q has no passing test mapped to a succeeded command", id),
			})
		}
	}

	if in.ReviewReport != nil {
		diagnoseReviewBundle(&report.Findings, in.ExpectedSource, acceptanceIDs, acceptanceSet, validPassingTests, in.ReviewReport)
	}

	sort.Strings(report.CoveredAcceptance)
	sort.Strings(report.UncoveredAcceptance)
	report.ClaimsConsistent = len(report.Findings) == 0
	report.ObjectiveReady = false
	report.Passed = report.ClaimsConsistent
	return report
}

func diagnoseReviewBundle(
	findings *[]EvidenceFinding,
	expected SourceIdentity,
	acceptanceIDs []string,
	acceptanceSet map[string]bool,
	validPassingTests map[string]bool,
	review *ReviewEvidenceReport,
) {
	if review.Protocol != ReviewEvidenceProtocol {
		*findings = append(*findings, EvidenceFinding{
			Code:    FindingInvalidReviewProtocol,
			Field:   "review_report.protocol",
			Message: fmt.Sprintf("review protocol must be %q, got %q", ReviewEvidenceProtocol, review.Protocol),
		})
	}
	compareSourceIdentity(findings, "review_report.source", FindingReviewSourceMismatch, expected, review.Source)

	flags := []struct {
		name string
		ok   bool
	}{
		{name: "review_goals", ok: review.ReviewGoals},
		{name: "diff_reviewed", ok: review.DiffReviewed},
		{name: "tests_rerun", ok: review.TestsRerun},
		{name: "coverage_checked", ok: review.CoverageChecked},
	}
	for _, flag := range flags {
		if !flag.ok {
			*findings = append(*findings, EvidenceFinding{
				Code:    FindingMissingReviewFlag,
				Field:   "review_report." + flag.name,
				Message: fmt.Sprintf("review report must confirm %s=true", flag.name),
			})
		}
	}

	for _, key := range sortedMapKeys(review.AcceptanceMapping) {
		if !acceptanceSet[key] {
			*findings = append(*findings, EvidenceFinding{
				Code:    FindingUnknownAcceptanceMapping,
				Field:   "review_report.acceptance_mapping." + key,
				Message: fmt.Sprintf("review acceptance_mapping references undeclared criterion %q", key),
			})
		}
	}

	for _, id := range acceptanceIDs {
		mapped := review.AcceptanceMapping[id]
		covered := false
		for _, testName := range mapped {
			if !validPassingTests[testName] {
				*findings = append(*findings, EvidenceFinding{
					Code:    FindingReviewMappedTestMissing,
					Field:   "review_report.acceptance_mapping." + id,
					Message: fmt.Sprintf("review criterion %q references test %q without verified passing command evidence", id, testName),
				})
				continue
			}
			covered = true
		}
		if !covered {
			*findings = append(*findings, EvidenceFinding{
				Code:    FindingReviewUncoveredAcceptance,
				Field:   "review_report.acceptance_mapping." + id,
				Message: fmt.Sprintf("review report does not cover acceptance criterion %q", id),
			})
		}
	}
}

func compareSourceIdentity(findings *[]EvidenceFinding, field, code string, expected, actual SourceIdentity) {
	if expected.ArtifactVersion > 0 && actual.ArtifactVersion != expected.ArtifactVersion {
		*findings = append(*findings, EvidenceFinding{
			Code:    code,
			Field:   field + ".artifact_version",
			Message: fmt.Sprintf("expected artifact_version %d, got %d", expected.ArtifactVersion, actual.ArtifactVersion),
		})
	}
	if expected.ArtifactHash != "" && actual.ArtifactHash != expected.ArtifactHash {
		*findings = append(*findings, EvidenceFinding{
			Code:    code,
			Field:   field + ".artifact_hash",
			Message: fmt.Sprintf("expected artifact_hash %q, got %q", expected.ArtifactHash, actual.ArtifactHash),
		})
	}
	if expected.CommitSHA != "" && actual.CommitSHA != expected.CommitSHA {
		*findings = append(*findings, EvidenceFinding{
			Code:    code,
			Field:   field + ".commit_sha",
			Message: fmt.Sprintf("expected commit_sha %q, got %q", expected.CommitSHA, actual.CommitSHA),
		})
	}
	if expected.PullRequestURL != "" && actual.PullRequestURL != expected.PullRequestURL {
		*findings = append(*findings, EvidenceFinding{
			Code:    code,
			Field:   field + ".pull_request_url",
			Message: fmt.Sprintf("expected pull_request_url %q, got %q", expected.PullRequestURL, actual.PullRequestURL),
		})
	}
}

func sortedMapKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// DiagnoseTaskEvidence evaluates an untrusted worker/review evidence bundle
// against a task's live read-only three-tier TaskFactModel. It never writes to
// the store, never runs adapters, and never elevates untrusted agent claims
// into verified objective evidence.
func (s *Store) DiagnoseTaskEvidence(ctx context.Context, p Principal, project, taskID string, req TaskEvidenceDiagnosticRequest) (EvidenceDiagnosticReport, error) {
	facts, err := s.TaskFacts(ctx, p, project, taskID)
	if err != nil {
		return EvidenceDiagnosticReport{}, err
	}

	expected := req.ExpectedSource
	if expected.ArtifactVersion == 0 && expected.ArtifactHash == "" {
		if n := len(facts.AgentClaims.ArtifactClaims); n > 0 {
			latest := facts.AgentClaims.ArtifactClaims[n-1]
			expected.ArtifactVersion = latest.ArtifactVersion
			expected.ArtifactHash = latest.ClaimedHash
		} else if n := len(facts.ObjectiveEvidence.VerifiedArtifacts); n > 0 {
			latest := facts.ObjectiveEvidence.VerifiedArtifacts[n-1]
			expected.ArtifactVersion = latest.ArtifactVersion
			expected.ArtifactHash = latest.Hash
		}
	}

	report := DiagnoseEvidenceBundle(EvidenceDiagnosticInput{
		ExpectedSource:  expected,
		AcceptanceItems: req.AcceptanceItems,
		WorkerReport:    req.WorkerReport,
		ReviewReport:    req.ReviewReport,
	})
	claimsOK := report.ClaimsConsistent

	hasVerifiedDigest := false
	for _, art := range facts.ObjectiveEvidence.VerifiedArtifacts {
		if art.ArtifactVersion == expected.ArtifactVersion && art.Hash == expected.ArtifactHash && art.DigestMatches {
			hasVerifiedDigest = true
			break
		}
	}
	if !hasVerifiedDigest {
		report.Findings = append(report.Findings, EvidenceFinding{
			Code:    FindingUnverifiedArtifactContent,
			Field:   "objective_evidence.verified_artifacts",
			Message: fmt.Sprintf("no verified artifact content matches version %d hash %q", expected.ArtifactVersion, expected.ArtifactHash),
		})
	}

	hasPassingVerification := false
	for _, ver := range facts.ObjectiveEvidence.Verifications {
		if ver.ArtifactVersion == expected.ArtifactVersion && ver.ArtifactHash == expected.ArtifactHash && ver.Passed {
			hasPassingVerification = true
			break
		}
	}
	if !hasPassingVerification {
		report.Findings = append(report.Findings, EvidenceFinding{
			Code:    FindingMissingObjectiveVerification,
			Field:   "objective_evidence.verifications",
			Message: fmt.Sprintf("no passing objective verification record exists for version %d hash %q", expected.ArtifactVersion, expected.ArtifactHash),
		})
	}

	staleSeen := make(map[int64]bool)
	for _, rev := range facts.ObjectiveEvidence.Reviews {
		if rev.ArtifactVersion != expected.ArtifactVersion || rev.ArtifactHash != expected.ArtifactHash {
			if !staleSeen[rev.ArtifactVersion] {
				staleSeen[rev.ArtifactVersion] = true
				report.StaleReviewVersions = append(report.StaleReviewVersions, rev.ArtifactVersion)
				report.Findings = append(report.Findings, EvidenceFinding{
					Code:    FindingStaleReviewBinding,
					Field:   "objective_evidence.reviews",
					Message: fmt.Sprintf("prior review bound to artifact version %d hash %q is stale against version %d hash %q", rev.ArtifactVersion, rev.ArtifactHash, expected.ArtifactVersion, expected.ArtifactHash),
				})
			}
		}
	}
	sort.Slice(report.StaleReviewVersions, func(i, j int) bool {
		return report.StaleReviewVersions[i] < report.StaleReviewVersions[j]
	})

	report.ClaimsConsistent = claimsOK
	report.ObjectiveReady = hasVerifiedDigest && hasPassingVerification
	report.SideEffects = false
	report.Authority = DiagnosticAuthorityNonAuthoritative
	report.Passed = report.ClaimsConsistent && report.ObjectiveReady && len(report.Findings) == 0
	return report, nil
}

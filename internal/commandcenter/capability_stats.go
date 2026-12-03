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
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
)

// MinRecommendedCapabilitySamples marks the threshold below which capability
// metrics carry InsufficientSample=true so small samples are never treated as authoritative.
const MinRecommendedCapabilitySamples = 5

// CapabilityStatisticsVersion versions the counting rules independently of the
// database schema so reports from different definitions are not conflated.
const CapabilityStatisticsVersion = "openagent.capability-stats/v1"

// CapabilityAdvisory is a read-only recommendation surfaced for human review.
// It never automatically modifies permissions, budgets, roles, or prompts.
type CapabilityAdvisory struct {
	Code                  string `json:"code"`
	Severity              string `json:"severity"`
	SubjectID             string `json:"subject_id"`
	Message               string `json:"message"`
	RequiresHumanApproval bool   `json:"requires_human_approval"`
}

// AgentCapabilityStats aggregates verified objective facts for one agent
// within a project's workspace while tracking uncertainty and missing records.
type AgentCapabilityStats struct {
	AgentID                  string   `json:"agent_id"`
	WorkspaceID              string   `json:"workspace_id"`
	Active                   bool     `json:"active"`
	ActiveRoleID             string   `json:"active_role_id,omitempty"`
	ActiveRoleVersion        int64    `json:"active_role_version,omitempty"`
	ActiveAdapterID          string   `json:"active_adapter_id,omitempty"`
	RuntimeVersion           int64    `json:"runtime_version,omitempty"`
	SampleTasks              int      `json:"sample_tasks"`
	CompletedTasks           int      `json:"completed_tasks"`
	FailedTerminalTasks      int      `json:"failed_terminal_tasks"`
	CancelledTasks           int      `json:"cancelled_tasks"`
	InFlightOrWaitingTasks   int      `json:"in_flight_or_waiting_tasks"`
	SubmittedArtifacts       int      `json:"submitted_artifacts"`
	DigestVerifiedArtifacts  int      `json:"digest_verified_artifacts"`
	DigestMismatchedOrAbsent int      `json:"digest_mismatched_or_absent"`
	MissingObjectiveRecords  int      `json:"missing_objective_records"`
	VerifierPassed           int      `json:"verifier_passed"`
	VerifierFailed           int      `json:"verifier_failed"`
	ApprovedReviews          int      `json:"approved_reviews"`
	RejectedReviews          int      `json:"rejected_reviews"`
	ReworkCycles             int      `json:"rework_cycles"`
	Executions               int      `json:"executions"`
	SucceededExecutions      int      `json:"succeeded_executions"`
	FailedExecutions         int      `json:"failed_executions"`
	ExecutionTotalMS         int64    `json:"execution_total_ms"`
	ExecutionAvgMS           float64  `json:"execution_avg_ms,omitempty"`
	TotalBudgetUsed          int64    `json:"total_budget_used"`
	TaskCompletionRate       *float64 `json:"task_completion_rate,omitempty"`
	ObjectiveVerifiedRate    *float64 `json:"objective_verified_rate,omitempty"`
	InsufficientSample       bool     `json:"insufficient_sample"`
}

// ProjectCapabilitySummary holds whole-project objective capability metrics.
type ProjectCapabilitySummary struct {
	TotalTasks                     int      `json:"total_tasks"`
	SampledTerminalTasks           int      `json:"sampled_terminal_tasks"`
	UnattributedTerminalTasks      int      `json:"unattributed_terminal_tasks"`
	CompletedTasks                 int      `json:"completed_tasks"`
	FailedTerminalTasks            int      `json:"failed_terminal_tasks"`
	CancelledTasks                 int      `json:"cancelled_tasks"`
	InFlightOrWaitingTasks         int      `json:"in_flight_or_waiting_tasks"`
	DigestVerifiedArtifacts        int      `json:"digest_verified_artifacts"`
	MockFixtureArtifactVersions    int      `json:"mock_fixture_artifact_versions"`
	LegacyImportedArtifactVersions int      `json:"legacy_imported_artifact_versions"`
	MissingObjectiveRecords        int      `json:"missing_objective_records"`
	VerifierPassed                 int      `json:"verifier_passed"`
	VerifierFailed                 int      `json:"verifier_failed"`
	ApprovedReviews                int      `json:"approved_reviews"`
	RejectedReviews                int      `json:"rejected_reviews"`
	ReworkCycles                   int      `json:"rework_cycles"`
	Executions                     int      `json:"executions"`
	SucceededExecutions            int      `json:"succeeded_executions"`
	FailedExecutions               int      `json:"failed_executions"`
	ExecutionTotalMS               int64    `json:"execution_total_ms"`
	TotalBudgetUsed                int64    `json:"total_budget_used"`
	TaskCompletionRate             *float64 `json:"task_completion_rate,omitempty"`
	ObjectiveVerifiedRate          *float64 `json:"objective_verified_rate,omitempty"`
	InsufficientSample             bool     `json:"insufficient_sample"`
}

// ProjectCapabilityReport is a read-only projection built exclusively from
// objective persisted outcomes, artifact content digests, verifier runs, reviews, and executions.
type ProjectCapabilityReport struct {
	SchemaVersion           int                      `json:"schema_version"`
	StatisticsVersion       string                   `json:"statistics_version"`
	ProjectID               string                   `json:"project_id"`
	WorkspaceID             string                   `json:"workspace_id"`
	GeneratedAt             int64                    `json:"generated_at"`
	MinRecommendedSamples   int                      `json:"min_recommended_samples"`
	UntrustedClaimsExcluded bool                     `json:"untrusted_claims_excluded"`
	SideEffects             bool                     `json:"side_effects"`
	Authority               string                   `json:"authority"`
	Summary                 ProjectCapabilitySummary `json:"summary"`
	Agents                  []AgentCapabilityStats   `json:"agents"`
	Advisories              []CapabilityAdvisory     `json:"advisories"`
}

type taskFactRow struct {
	ID               string
	State            State
	Claimant         string
	AssignedClaimant string
	ArtifactHash     string
	ArtifactVersion  int64
	Usage            int64
}

type artifactVersionFact struct {
	TaskID      string
	Version     int64
	Hash        string
	SubmittedBy string
	Source      string
}

type taskArtifactKey struct {
	TaskID  string
	Version int64
}

// ProjectCapabilityStats computes read-only capability statistics for one project
// from objective persisted facts only, excluding untrusted agent messages/self-reports.
func (s *Store) ProjectCapabilityStats(ctx context.Context, p Principal, project string) (ProjectCapabilityReport, error) {
	if err := authorize(p, Human); err != nil {
		return ProjectCapabilityReport{}, err
	}
	if !validID(project) {
		return ProjectCapabilityReport{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProjectCapabilityReport{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return ProjectCapabilityReport{}, err
	}

	var workspaceID string
	if err := tx.QueryRowContext(ctx, `SELECT workspace_id FROM cc_project_workspace WHERE tenant_id=? AND project_id=?`,
		p.TenantID, project).Scan(&workspaceID); err != nil {
		return ProjectCapabilityReport{}, err
	}

	agentsMap, err := loadCapabilityAgentProfiles(ctx, tx, p.TenantID, workspaceID)
	if err != nil {
		return ProjectCapabilityReport{}, err
	}
	ensureAgent := func(actorID string) *AgentCapabilityStats {
		if existing, ok := agentsMap[actorID]; ok {
			return existing
		}
		created := &AgentCapabilityStats{
			AgentID:     actorID,
			WorkspaceID: workspaceID,
		}
		agentsMap[actorID] = created
		return created
	}

	tasks, err := loadCapabilityTasks(ctx, tx, p.TenantID, project)
	if err != nil {
		return ProjectCapabilityReport{}, err
	}
	versions, err := loadCapabilityArtifactVersions(ctx, tx, p.TenantID, project)
	if err != nil {
		return ProjectCapabilityReport{}, err
	}
	digestValid, err := loadCapabilityArtifactDigests(ctx, tx, p.TenantID, project)
	if err != nil {
		return ProjectCapabilityReport{}, err
	}

	summary := ProjectCapabilitySummary{}
	taskActor := make(map[string]string, len(tasks))
	artifactSubmitter := make(map[taskArtifactKey]string, len(versions))
	artifactHashes := make(map[taskArtifactKey]string, len(versions))
	versionCountByTask := make(map[string]int, len(tasks))
	for _, av := range versions {
		key := taskArtifactKey{TaskID: av.TaskID, Version: av.Version}
		artifactHashes[key] = av.Hash
		switch av.Source {
		case "mock_fixture":
			summary.MockFixtureArtifactVersions++
		case "legacy_import":
			summary.LegacyImportedArtifactVersions++
		}
		versionCountByTask[av.TaskID]++
		dm, hasRow := digestValid[key]
		rowValid := hasRow && dm.Valid && dm.Hash == av.Hash
		if rowValid {
			summary.DigestVerifiedArtifacts++
		}
		if av.Source == "mock_fixture" && validID(av.SubmittedBy) {
			artifactSubmitter[key] = av.SubmittedBy
			taskActor[av.TaskID] = av.SubmittedBy
			st := ensureAgent(av.SubmittedBy)
			st.SubmittedArtifacts++
			if rowValid {
				st.DigestVerifiedArtifacts++
			} else {
				// Each attributed immutable version is counted once. Missing
				// bytes and digest mismatch are separate from insufficient
				// objective acceptance evidence for a completed task.
				st.DigestMismatchedOrAbsent++
			}
			if versionCountByTask[av.TaskID] > 1 {
				st.ReworkCycles++
				summary.ReworkCycles++
			}
		} else if versionCountByTask[av.TaskID] > 1 {
			summary.ReworkCycles++
		}
	}

	if err := tallyCapabilityVerifiers(ctx, tx, p.TenantID, project, artifactSubmitter, ensureAgent, &summary); err != nil {
		return ProjectCapabilityReport{}, err
	}
	if err := tallyCapabilityReviews(ctx, tx, p.TenantID, project, artifactSubmitter, ensureAgent, &summary); err != nil {
		return ProjectCapabilityReport{}, err
	}
	if err := tallyCapabilityExecutions(ctx, tx, p.TenantID, project, taskActor, ensureAgent, &summary); err != nil {
		return ProjectCapabilityReport{}, err
	}

	summaryVerifiedCompleted := 0
	agentVerifiedCompleted := make(map[string]int, len(agentsMap))
	for _, t := range tasks {
		summary.TotalTasks++
		summary.TotalBudgetUsed += t.Usage
		actor := t.Claimant
		if actor == "" {
			actor = taskActor[t.ID]
		}
		if actor == "" {
			actor = t.AssignedClaimant
		}
		if t.State == Completed {
			// Completed delivery is attributed to the current immutable
			// artifact's authenticated submitter, not a mutable claimant.
			key := taskArtifactKey{TaskID: t.ID, Version: t.ArtifactVersion}
			actor = ""
			if t.ArtifactVersion > 0 && validHash(t.ArtifactHash) && artifactHashes[key] == t.ArtifactHash {
				actor = artifactSubmitter[key]
			}
		}

		var st *AgentCapabilityStats
		if actor != "" {
			st = ensureAgent(actor)
			st.TotalBudgetUsed += t.Usage
		}

		switch t.State {
		case Completed, FailedTerminal, Cancelled:
			summary.SampledTerminalTasks++
			if st != nil {
				st.SampleTasks++
			} else {
				summary.UnattributedTerminalTasks++
			}
			switch t.State {
			case Completed:
				summary.CompletedTasks++
				if st != nil {
					st.CompletedTasks++
				}
				evidence, err := s.readObjectiveEvidence(ctx, tx, p, project, t.ID)
				if err != nil {
					return ProjectCapabilityReport{}, err
				}
				taskView := Task{
					ID:              t.ID,
					ProjectID:       project,
					State:           t.State,
					ArtifactVersion: t.ArtifactVersion,
					ArtifactHash:    t.ArtifactHash,
				}
				key := taskArtifactKey{TaskID: t.ID, Version: t.ArtifactVersion}
				dm, hasRow := digestValid[key]
				if hasRow && dm.Valid && dm.Hash == t.ArtifactHash && artifactHashes[key] == t.ArtifactHash && capabilityObjectiveAccepted(taskView, evidence) {
					summaryVerifiedCompleted++
					if st != nil {
						agentVerifiedCompleted[actor]++
					}
				} else {
					summary.MissingObjectiveRecords++
					if st != nil {
						st.MissingObjectiveRecords++
					}
				}
			case FailedTerminal:
				summary.FailedTerminalTasks++
				if st != nil {
					st.FailedTerminalTasks++
				}
			case Cancelled:
				summary.CancelledTasks++
				if st != nil {
					st.CancelledTasks++
				}
			}
		default:
			summary.InFlightOrWaitingTasks++
			if st != nil {
				st.InFlightOrWaitingTasks++
			}
		}
	}

	summary.TaskCompletionRate = ratePtr(summary.CompletedTasks, summary.SampledTerminalTasks)
	summary.ObjectiveVerifiedRate = ratePtr(summaryVerifiedCompleted, summary.SampledTerminalTasks)
	summary.InsufficientSample = summary.SampledTerminalTasks < MinRecommendedCapabilitySamples

	agentIDs := make([]string, 0, len(agentsMap))
	for id := range agentsMap {
		agentIDs = append(agentIDs, id)
	}
	sort.Strings(agentIDs)

	agents := make([]AgentCapabilityStats, 0, len(agentIDs))
	advisories := make([]CapabilityAdvisory, 0)
	for _, id := range agentIDs {
		st := agentsMap[id]
		if st.Executions > 0 {
			st.ExecutionAvgMS = float64(st.ExecutionTotalMS) / float64(st.Executions)
		}
		st.TaskCompletionRate = ratePtr(st.CompletedTasks, st.SampleTasks)
		st.ObjectiveVerifiedRate = ratePtr(agentVerifiedCompleted[id], st.SampleTasks)
		st.InsufficientSample = st.SampleTasks < MinRecommendedCapabilitySamples
		agents = append(agents, *st)
		advisories = append(advisories, buildAgentCapabilityAdvisories(*st)...)
	}
	advisories = append(advisories, buildProjectCapabilityAdvisories(project, summary)...)

	return ProjectCapabilityReport{
		SchemaVersion:           currentSchemaVersion,
		StatisticsVersion:       CapabilityStatisticsVersion,
		ProjectID:               project,
		WorkspaceID:             workspaceID,
		GeneratedAt:             s.now().Unix(),
		MinRecommendedSamples:   MinRecommendedCapabilitySamples,
		UntrustedClaimsExcluded: true,
		SideEffects:             false,
		Authority:               DiagnosticAuthorityNonAuthoritative,
		Summary:                 summary,
		Agents:                  agents,
		Advisories:              advisories,
	}, nil
}

func ratePtr(num, denom int) *float64 {
	if denom <= 0 {
		return nil
	}
	value := float64(num) / float64(denom)
	return &value
}

func loadCapabilityAgentProfiles(ctx context.Context, tx *sql.Tx, tenantID, workspaceID string) (map[string]*AgentCapabilityStats, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.id, a.active,
		COALESCE(r.role_id, ''), COALESCE(r.version, 0),
		COALESCE(rt.active_adapter_id, ''), COALESCE(rt.version, 0)
		FROM cc_agent_identity a
		LEFT JOIN cc_agent_role r ON r.tenant_id=a.tenant_id AND r.workspace_id=a.workspace_id AND r.agent_id=a.id
		LEFT JOIN cc_agent_runtime rt ON rt.tenant_id=a.tenant_id AND rt.workspace_id=a.workspace_id AND rt.agent_id=a.id
		WHERE a.tenant_id=? AND a.workspace_id=? ORDER BY a.id`,
		tenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*AgentCapabilityStats)
	for rows.Next() {
		var (
			id, roleID, adapterID  string
			activeInt              int
			roleVersion, rtVersion int64
		)
		if err := rows.Scan(&id, &activeInt, &roleID, &roleVersion, &adapterID, &rtVersion); err != nil {
			return nil, err
		}
		out[id] = &AgentCapabilityStats{
			AgentID:           id,
			WorkspaceID:       workspaceID,
			Active:            activeInt == 1,
			ActiveRoleID:      roleID,
			ActiveRoleVersion: roleVersion,
			ActiveAdapterID:   adapterID,
			RuntimeVersion:    rtVersion,
		}
	}
	return out, rows.Err()
}

func loadCapabilityTasks(ctx context.Context, tx *sql.Tx, tenantID, project string) ([]taskFactRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, state, claimant, assigned_claimant, artifact_hash, artifact_version, usage
		FROM cc_task WHERE tenant_id=? AND project_id=? ORDER BY id`, tenantID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]taskFactRow, 0)
	for rows.Next() {
		var row taskFactRow
		if err := rows.Scan(&row.ID, &row.State, &row.Claimant, &row.AssignedClaimant, &row.ArtifactHash, &row.ArtifactVersion, &row.Usage); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func loadCapabilityArtifactVersions(ctx context.Context, tx *sql.Tx, tenantID, project string) ([]artifactVersionFact, error) {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, version, hash, submitted_by, source
		FROM cc_artifact_version WHERE tenant_id=? AND project_id=? ORDER BY task_id, version`, tenantID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]artifactVersionFact, 0)
	for rows.Next() {
		var row artifactVersionFact
		if err := rows.Scan(&row.TaskID, &row.Version, &row.Hash, &row.SubmittedBy, &row.Source); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type artifactDigestFact struct {
	Hash  string
	Valid bool
}

func loadCapabilityArtifactDigests(ctx context.Context, tx *sql.Tx, tenantID, project string) (map[taskArtifactKey]artifactDigestFact, error) {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, version, hash, size, content_type, content
		FROM cc_artifact_content WHERE tenant_id=? AND project_id=?`, tenantID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[taskArtifactKey]artifactDigestFact)
	for rows.Next() {
		var (
			taskID, hash, contentType string
			version, size             int64
			content                   []byte
		)
		if err := rows.Scan(&taskID, &version, &hash, &size, &contentType, &content); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(content)
		valid := hex.EncodeToString(sum[:]) == hash && int64(len(content)) == size && contentType == "application/octet-stream" && size >= 0 && size <= MaxArtifactContentBytes
		out[taskArtifactKey{TaskID: taskID, Version: version}] = artifactDigestFact{Hash: hash, Valid: valid}
	}
	return out, rows.Err()
}

func tallyCapabilityVerifiers(ctx context.Context, tx *sql.Tx, tenantID, project string, submitter map[taskArtifactKey]string, ensureAgent func(string) *AgentCapabilityStats, summary *ProjectCapabilitySummary) error {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, artifact_version, passed
		FROM cc_verification_record WHERE tenant_id=? AND project_id=? ORDER BY sequence`, tenantID, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			taskID    string
			version   int64
			passedInt int
		)
		if err := rows.Scan(&taskID, &version, &passedInt); err != nil {
			return err
		}
		actor := submitter[taskArtifactKey{TaskID: taskID, Version: version}]
		if passedInt == 1 {
			summary.VerifierPassed++
			if actor != "" {
				ensureAgent(actor).VerifierPassed++
			}
		} else {
			summary.VerifierFailed++
			if actor != "" {
				ensureAgent(actor).VerifierFailed++
			}
		}
	}
	return rows.Err()
}

func tallyCapabilityReviews(ctx context.Context, tx *sql.Tx, tenantID, project string, submitter map[taskArtifactKey]string, ensureAgent func(string) *AgentCapabilityStats, summary *ProjectCapabilitySummary) error {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, artifact_version, approved
		FROM cc_review_record WHERE tenant_id=? AND project_id=?`, tenantID, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			taskID      string
			version     int64
			approvedInt int
		)
		if err := rows.Scan(&taskID, &version, &approvedInt); err != nil {
			return err
		}
		actor := submitter[taskArtifactKey{TaskID: taskID, Version: version}]
		if approvedInt == 1 {
			summary.ApprovedReviews++
			if actor != "" {
				ensureAgent(actor).ApprovedReviews++
			}
		} else {
			summary.RejectedReviews++
			if actor != "" {
				ensureAgent(actor).RejectedReviews++
			}
		}
	}
	return rows.Err()
}

func tallyCapabilityExecutions(ctx context.Context, tx *sql.Tx, tenantID, project string, taskActor map[string]string, ensureAgent func(string) *AgentCapabilityStats, summary *ProjectCapabilitySummary) error {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, state, duration_ms, requested_by
		FROM cc_execution WHERE tenant_id=? AND project_id=?`, tenantID, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			taskID, state, requestedBy string
			durationMS                 int64
		)
		if err := rows.Scan(&taskID, &state, &durationMS, &requestedBy); err != nil {
			return err
		}
		if requestedBy != "" && taskActor[taskID] == "" {
			taskActor[taskID] = requestedBy
		}
		summary.Executions++
		summary.ExecutionTotalMS += durationMS
		switch state {
		case string(ExecutionSucceeded):
			summary.SucceededExecutions++
		case string(ExecutionFailed), string(ExecutionTimedOut):
			summary.FailedExecutions++
		}
		if requestedBy != "" {
			st := ensureAgent(requestedBy)
			st.Executions++
			st.ExecutionTotalMS += durationMS
			switch state {
			case string(ExecutionSucceeded):
				st.SucceededExecutions++
			case string(ExecutionFailed), string(ExecutionTimedOut):
				st.FailedExecutions++
			}
		}
	}
	return rows.Err()
}

func buildAgentCapabilityAdvisories(st AgentCapabilityStats) []CapabilityAdvisory {
	out := make([]CapabilityAdvisory, 0, 3)
	if st.InsufficientSample {
		out = append(out, CapabilityAdvisory{
			Code:                  "insufficient-sample",
			Severity:              "info",
			SubjectID:             st.AgentID,
			Message:               fmt.Sprintf("agent %s has %d terminal task samples (<%d); capability rates require human interpretation", st.AgentID, st.SampleTasks, MinRecommendedCapabilitySamples),
			RequiresHumanApproval: true,
		})
	}
	if st.MissingObjectiveRecords > 0 {
		out = append(out, CapabilityAdvisory{
			Code:                  "missing-objective-evidence",
			Severity:              "warning",
			SubjectID:             st.AgentID,
			Message:               fmt.Sprintf("agent %s has %d completed task(s) without qualified current artifact, objective verification and human review evidence", st.AgentID, st.MissingObjectiveRecords),
			RequiresHumanApproval: true,
		})
	}
	if st.VerifierFailed > 0 || (st.ReworkCycles > 0 && st.ReworkCycles >= st.CompletedTasks) {
		out = append(out, CapabilityAdvisory{
			Code:                  "verifier-or-rework-review",
			Severity:              "warning",
			SubjectID:             st.AgentID,
			Message:               fmt.Sprintf("agent %s recorded %d verifier failures and %d rework cycles; inspect objective failures before reassignment or role edits", st.AgentID, st.VerifierFailed, st.ReworkCycles),
			RequiresHumanApproval: true,
		})
	}
	return out
}

func buildProjectCapabilityAdvisories(project string, sum ProjectCapabilitySummary) []CapabilityAdvisory {
	out := make([]CapabilityAdvisory, 0, 2)
	if sum.InsufficientSample {
		out = append(out, CapabilityAdvisory{
			Code:                  "insufficient-sample",
			Severity:              "info",
			SubjectID:             project,
			Message:               fmt.Sprintf("project %s has %d terminal task samples (<%d recommended minimum)", project, sum.SampledTerminalTasks, MinRecommendedCapabilitySamples),
			RequiresHumanApproval: true,
		})
	}
	if sum.MissingObjectiveRecords > 0 {
		out = append(out, CapabilityAdvisory{
			Code:                  "missing-objective-evidence",
			Severity:              "warning",
			SubjectID:             project,
			Message:               fmt.Sprintf("project %s has %d completed task(s) without qualified current artifact, objective verification and human review evidence", project, sum.MissingObjectiveRecords),
			RequiresHumanApproval: true,
		})
	}
	return out
}

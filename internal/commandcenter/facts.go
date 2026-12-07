// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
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

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// MCP carries both structuredContent and its JSON text representation. A
// one-MiB projection leaves room for both copies, JSON string escaping and the
// JSON-RPC envelope under every SDK's four-MiB transport boundary.
const maxTaskFactsJSONBytes = 1 << 20

// TaskFacts returns an explicit, read-only three-tier projection for one task,
// separating untrusted agent self-reports from platform/harness events and from
// verified objective evidence.
func (s *Store) TaskFacts(ctx context.Context, p Principal, project, id string) (TaskFactModel, error) {
	if err := authorize(p, Human); err != nil {
		return TaskFactModel{}, err
	}
	if !validID(project) || !validID(id) {
		return TaskFactModel{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskFactModel{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return TaskFactModel{}, err
	}
	task, err := readTask(ctx, tx, p, project, id)
	if err != nil {
		return TaskFactModel{}, err
	}
	claims, err := readAgentClaims(ctx, tx, p, project, id)
	if err != nil {
		return TaskFactModel{}, err
	}
	harness, err := readHarnessEvents(ctx, tx, p, project, id)
	if err != nil {
		return TaskFactModel{}, err
	}
	objective, err := s.readObjectiveEvidenceLimited(ctx, tx, p, project, id, MaxTaskFactEntries)
	if err != nil {
		return TaskFactModel{}, err
	}
	return boundTaskFacts(TaskFactModel{
		ProjectID:         project,
		TaskID:            id,
		TaskState:         task.State,
		TaskVersion:       task.Version,
		GeneratedAt:       s.now().Unix(),
		SideEffects:       false,
		AgentClaims:       claims,
		HarnessEvents:     harness,
		ObjectiveEvidence: objective,
	})
}

// limitFactRows keeps an ordered prefix (or suffix for current objective
// references) within an encoded byte budget. Truncation is explicit, with
// no changes to persisted claims, reports or execution output.
func limitFactRows[T any](rows []T, budget int, latest bool) ([]T, bool, error) {
	if len(rows) == 0 {
		return make([]T, 0), false, nil
	}
	used, kept := 2, 0
	for kept < len(rows) {
		i := kept
		if latest {
			i = len(rows) - 1 - kept
		}
		encoded, err := json.Marshal(rows[i])
		if err != nil {
			return nil, false, err
		}
		if used+len(encoded)+1 > budget {
			break
		}
		used += len(encoded) + 1
		kept++
	}
	if latest {
		return rows[len(rows)-kept:], kept != len(rows), nil
	}
	return rows[:kept], kept != len(rows), nil
}

func factOutputPreview(output string) (string, bool) {
	const previewBytes = 2048
	if len(output) <= previewBytes {
		return output, false
	}
	return strings.ToValidUTF8(output[:previewBytes], "\uFFFD"), true
}

func boundTaskFacts(model TaskFactModel) (TaskFactModel, error) {
	claims, harness, evidence := &model.AgentClaims, &model.HarnessEvents, &model.ObjectiveEvidence
	for i := range harness.Executions {
		if preview, clipped := factOutputPreview(harness.Executions[i].Output); clipped {
			harness.Executions[i].Output = preview
			harness.Executions[i].OutputTruncated = true
			harness.Truncated = true
		}
	}
	for i := range evidence.Verifications {
		if preview, clipped := factOutputPreview(evidence.Verifications[i].Output); clipped {
			evidence.Verifications[i].Output = preview
			evidence.Verifications[i].OutputTruncated = true
			evidence.Truncated = true
		}
	}
	// Fixed per-list budgets sum to 928 KiB, leaving ample room for tier
	// metadata. Independent budgets prevent one verbose log from hiding all
	// objective evidence or self-claims.
	var truncated bool
	var err error
	claims.ArtifactClaims, truncated, err = limitFactRows(claims.ArtifactClaims, 128<<10, true)
	if err != nil {
		return TaskFactModel{}, err
	}
	claims.Truncated = claims.Truncated || truncated
	claims.MessageClaims, truncated, err = limitFactRows(claims.MessageClaims, 192<<10, false)
	if err != nil {
		return TaskFactModel{}, err
	}
	claims.Truncated = claims.Truncated || truncated
	harness.Events, truncated, err = limitFactRows(harness.Events, 128<<10, false)
	if err != nil {
		return TaskFactModel{}, err
	}
	harness.Truncated = harness.Truncated || truncated
	harness.Executions, truncated, err = limitFactRows(harness.Executions, 128<<10, false)
	if err != nil {
		return TaskFactModel{}, err
	}
	harness.Truncated = harness.Truncated || truncated
	evidence.VerifiedArtifacts, truncated, err = limitFactRows(evidence.VerifiedArtifacts, 64<<10, true)
	if err != nil {
		return TaskFactModel{}, err
	}
	evidence.Truncated = evidence.Truncated || truncated
	evidence.Verifications, truncated, err = limitFactRows(evidence.Verifications, 192<<10, true)
	if err != nil {
		return TaskFactModel{}, err
	}
	evidence.Truncated = evidence.Truncated || truncated
	evidence.Reviews, truncated, err = limitFactRows(evidence.Reviews, 96<<10, true)
	if err != nil {
		return TaskFactModel{}, err
	}
	evidence.Truncated = evidence.Truncated || truncated
	model.Truncated = claims.Truncated || harness.Truncated || evidence.Truncated
	encoded, err := json.Marshal(model)
	if err != nil {
		return TaskFactModel{}, err
	}
	if len(encoded) > maxTaskFactsJSONBytes {
		return TaskFactModel{}, fmt.Errorf("task facts projection exceeds bounded encoding")
	}
	return model, nil
}

func readAgentClaims(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) (AgentClaimsTier, error) {
	tier := AgentClaimsTier{
		Trust:          TrustAgentClaim,
		ArtifactClaims: make([]AgentArtifactClaim, 0),
		MessageClaims:  make([]AgentMessageClaim, 0),
	}
	rows, err := tx.QueryContext(ctx, `SELECT version,task_version,hash,evidence,usage,submitted_by,source,created_at
		FROM cc_artifact_version WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY version`,
		p.TenantID, project, taskID)
	if err != nil {
		return AgentClaimsTier{}, err
	}
	for rows.Next() {
		var claim AgentArtifactClaim
		if err := rows.Scan(&claim.ArtifactVersion, &claim.TaskVersion, &claim.ClaimedHash, &claim.Evidence, &claim.Usage, &claim.SubmittedBy, &claim.Source, &claim.CreatedAt); err != nil {
			rows.Close()
			return AgentClaimsTier{}, err
		}
		claim.Trust = TrustAgentClaim
		tier.ArtifactClaims = append(tier.ArtifactClaims, claim)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return AgentClaimsTier{}, err
	}

	msgRows, err := tx.QueryContext(ctx, `SELECT `+messageColumns+messageSource+`
		WHERE m.tenant_id=? AND m.project_id=? AND m.task_id=? AND m.actor_kind=? ORDER BY m.sequence LIMIT ?`,
		p.TenantID, project, taskID, string(Mock), MaxTaskFactEntries+1)
	if err != nil {
		return AgentClaimsTier{}, err
	}
	defer msgRows.Close()
	for msgRows.Next() {
		m, err := scanMessage(msgRows)
		if err != nil {
			return AgentClaimsTier{}, err
		}
		if len(tier.MessageClaims) == MaxTaskFactEntries {
			tier.Truncated = true
			break
		}
		claim := AgentMessageClaim{
			Sequence:    m.Sequence,
			MessageID:   m.ID,
			MessageType: m.Type,
			ActorID:     m.Actor.ID,
			ActorKind:   m.Actor.Type,
			Trust:       TrustAgentClaim,
			CreatedAt:   m.CreatedAt,
		}
		if m.RedactedAt > 0 {
			claim.Redacted = true
			claim.RedactedAt = m.RedactedAt
			claim.RedactionReason = m.RedactionReason
		} else {
			claim.Text = m.Text
			claim.Payload = m.Payload
		}
		tier.MessageClaims = append(tier.MessageClaims, claim)
	}
	if err := msgRows.Err(); err != nil {
		return AgentClaimsTier{}, err
	}
	return tier, nil
}

func readHarnessEvents(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) (HarnessEventsTier, error) {
	tier := HarnessEventsTier{
		Trust:      TrustHarnessEvent,
		Events:     make([]Event, 0),
		Executions: make([]HarnessExecutionFact, 0),
	}
	eventRows, err := tx.QueryContext(ctx, `SELECT sequence,id,trace_id,project_id,task_id,actor,type,state,task_version,created_at
		FROM cc_event WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY sequence LIMIT ?`,
		p.TenantID, project, taskID, MaxTaskFactEntries+1)
	if err != nil {
		return HarnessEventsTier{}, err
	}
	for eventRows.Next() {
		var ev Event
		if err := eventRows.Scan(&ev.Sequence, &ev.ID, &ev.TraceID, &ev.ProjectID, &ev.TaskID, &ev.Actor, &ev.Type, &ev.State, &ev.TaskVersion, &ev.CreatedAt); err != nil {
			eventRows.Close()
			return HarnessEventsTier{}, err
		}
		ev.Version = ProtocolVersion
		if len(tier.Events) == MaxTaskFactEntries {
			tier.Truncated = true
			break
		}
		tier.Events = append(tier.Events, ev)
	}
	err = eventRows.Err()
	eventRows.Close()
	if err != nil {
		return HarnessEventsTier{}, err
	}

	execRows, err := tx.QueryContext(ctx, `SELECT id,adapter_id,state,termination_confirmed,exit_code,output,output_truncated,duration_ms,error,requested_by,created_at,started_at,finished_at
		FROM cc_execution WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY created_at,id LIMIT ?`,
		p.TenantID, project, taskID, MaxTaskFactEntries+1)
	if err != nil {
		return HarnessEventsTier{}, err
	}
	defer execRows.Close()
	for execRows.Next() {
		var ex HarnessExecutionFact
		var truncInt int
		var termConfirmed int
		if err := execRows.Scan(&ex.ID, &ex.AdapterID, &ex.State, &termConfirmed, &ex.ExitCode, &ex.Output, &truncInt, &ex.DurationMS, &ex.Error, &ex.RequestedBy, &ex.CreatedAt, &ex.StartedAt, &ex.FinishedAt); err != nil {
			return HarnessEventsTier{}, err
		}
		ex.TerminationUnconfirmed = ex.State != ExecutionRunning && termConfirmed == 0
		ex.OutputTruncated = truncInt == 1
		ex.Trust = TrustHarnessEvent
		if len(tier.Executions) == MaxTaskFactEntries {
			tier.Truncated = true
			break
		}
		tier.Executions = append(tier.Executions, ex)
	}
	if err := execRows.Err(); err != nil {
		return HarnessEventsTier{}, err
	}
	return tier, nil
}

func (s *Store) readObjectiveEvidence(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string) (ObjectiveEvidenceTier, error) {
	return s.readObjectiveEvidenceLimited(ctx, tx, p, project, taskID, 0)
}

func (s *Store) readObjectiveEvidenceLimited(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string, limit int) (ObjectiveEvidenceTier, error) {
	tier := ObjectiveEvidenceTier{
		Trust:             TrustObjectiveEvidence,
		VerifiedArtifacts: make([]VerifiedArtifactFact, 0),
		Reviews:           make([]ReviewRecord, 0),
	}
	contentRows, err := tx.QueryContext(ctx, `SELECT version,hash,size,content_type,content,created_at
		FROM cc_artifact_content WHERE tenant_id=? AND project_id=? AND task_id=? ORDER BY version`,
		p.TenantID, project, taskID)
	if err != nil {
		return ObjectiveEvidenceTier{}, err
	}
	for contentRows.Next() {
		var (
			fact    VerifiedArtifactFact
			content []byte
		)
		if err := contentRows.Scan(&fact.ArtifactVersion, &fact.Hash, &fact.Size, &fact.ContentType, &content, &fact.CreatedAt); err != nil {
			contentRows.Close()
			return ObjectiveEvidenceTier{}, err
		}
		sum := sha256.Sum256(content)
		fact.DigestMatches = hex.EncodeToString(sum[:]) == fact.Hash && int64(len(content)) == fact.Size && fact.ContentType == "application/octet-stream"
		fact.Trust = TrustObjectiveEvidence
		tier.VerifiedArtifacts = append(tier.VerifiedArtifacts, fact)
	}
	err = contentRows.Err()
	contentRows.Close()
	if err != nil {
		return ObjectiveEvidenceTier{}, err
	}

	queryLimit := 0
	if limit > 0 {
		queryLimit = limit + 1
	}
	verifications, err := s.taskVerificationsLimited(ctx, tx, p, project, taskID, queryLimit)
	if err != nil {
		return ObjectiveEvidenceTier{}, err
	}
	if limit > 0 && len(verifications) > limit {
		verifications = verifications[len(verifications)-limit:]
		tier.Truncated = true
	}
	tier.Verifications = verifications

	reviews, err := s.taskReviews(ctx, tx, p, project, taskID)
	if err != nil {
		return ObjectiveEvidenceTier{}, err
	}
	tier.Reviews = reviews
	return tier, nil
}

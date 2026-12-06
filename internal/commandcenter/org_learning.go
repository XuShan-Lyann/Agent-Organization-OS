// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	OrgProposalKindRoleUpdate   = "role_update"
	OrgProposalKindTenantPolicy = "tenant_policy"

	OrgProposalPending  = "pending"
	OrgProposalApproved = "approved"
	OrgProposalRejected = "rejected"
)

// NewOrgProposal submits an evidence-backed organizational improvement proposal
// for explicit workspace-owner review. Creating a proposal never mutates roles,
// policies, budgets, permissions, or prompts.
type NewOrgProposal struct {
	ID                string           `json:"id"`
	Kind              string           `json:"kind"`
	ProjectID         string           `json:"project_id"`
	AdvisoryCode      string           `json:"advisory_code"`
	StatisticsVersion string           `json:"statistics_version,omitempty"`
	TargetID          string           `json:"target_id"`
	Summary           string           `json:"summary"`
	EvidenceRefs      []string         `json:"evidence_refs,omitempty"`
	RoleUpdate        *UpdateAgentRole `json:"role_update,omitempty"`
	Policy            *NewTenantPolicy `json:"policy,omitempty"`
}

// DecideOrgProposalInput records an owner's explicit approval or rejection of a
// pending organizational proposal using optimistic versioning.
type DecideOrgProposalInput struct {
	Version int64  `json:"version"`
	Approve bool   `json:"approve"`
	Reason  string `json:"reason"`
}

// OrgProposal represents one versioned organizational learning proposal tied to
// objective capability statistics.
type OrgProposal struct {
	TenantID          string           `json:"tenant_id"`
	WorkspaceID       string           `json:"workspace_id"`
	ID                string           `json:"id"`
	Kind              string           `json:"kind"`
	ProjectID         string           `json:"project_id"`
	AdvisoryCode      string           `json:"advisory_code"`
	StatisticsVersion string           `json:"statistics_version"`
	TargetID          string           `json:"target_id"`
	Summary           string           `json:"summary"`
	EvidenceRefs      []string         `json:"evidence_refs"`
	RoleUpdate        *UpdateAgentRole `json:"role_update,omitempty"`
	Policy            *NewTenantPolicy `json:"policy,omitempty"`
	Status            string           `json:"status"`
	Version           int64            `json:"version"`
	ProposedBy        string           `json:"proposed_by"`
	DecidedBy         string           `json:"decided_by,omitempty"`
	DecisionReason    string           `json:"decision_reason,omitempty"`
	CreatedAt         int64            `json:"created_at"`
	DecidedAt         int64            `json:"decided_at,omitempty"`
}

func normalizeOrgProposalInput(workspace string, in NewOrgProposal) (NewOrgProposal, string, string, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.Kind = strings.TrimSpace(in.Kind)
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	in.AdvisoryCode = strings.TrimSpace(in.AdvisoryCode)
	in.StatisticsVersion = strings.TrimSpace(in.StatisticsVersion)
	in.TargetID = strings.TrimSpace(in.TargetID)
	in.Summary = strings.TrimSpace(in.Summary)
	if !validID(workspace) || !validID(in.ID) || !validID(in.ProjectID) || !validID(in.TargetID) || !validText(in.AdvisoryCode, 100) || !validText(in.Summary, 500) {
		return NewOrgProposal{}, "", "", ErrInvalid
	}
	if in.StatisticsVersion == "" {
		in.StatisticsVersion = CapabilityStatisticsVersion
	}
	if in.StatisticsVersion != CapabilityStatisticsVersion {
		return NewOrgProposal{}, "", "", ErrInvalid
	}
	refs, err := normalizeRoleTerms(in.EvidenceRefs, 16, 200)
	if err != nil {
		return NewOrgProposal{}, "", "", err
	}
	in.EvidenceRefs = refs
	refsRaw, err := json.Marshal(refs)
	if err != nil {
		return NewOrgProposal{}, "", "", err
	}
	var payloadRaw []byte
	switch in.Kind {
	case OrgProposalKindRoleUpdate:
		if in.RoleUpdate == nil || in.Policy != nil || in.RoleUpdate.Version <= 0 {
			return NewOrgProposal{}, "", "", ErrInvalid
		}
		if _, _, _, _, _, _, err := normalizeRoleSpec(in.RoleUpdate.Name, in.RoleUpdate.Objective, in.RoleUpdate.ToolsAllowlist, in.RoleUpdate.MaxBudget, in.RoleUpdate.IOContract); err != nil {
			return NewOrgProposal{}, "", "", err
		}
		payloadRaw, err = json.Marshal(in.RoleUpdate)
	case OrgProposalKindTenantPolicy:
		if in.Policy == nil || in.RoleUpdate != nil {
			return NewOrgProposal{}, "", "", ErrInvalid
		}
		// Workspace proposals cannot escalate to tenant-wide or foreign-workspace policies.
		if strings.TrimSpace(in.Policy.WorkspaceID) != workspace || strings.TrimSpace(in.Policy.ID) != in.TargetID {
			return NewOrgProposal{}, "", "", ErrInvalid
		}
		normalizedPol, _, err := normalizeTenantPolicyInput(*in.Policy)
		if err != nil {
			return NewOrgProposal{}, "", "", err
		}
		in.Policy = &normalizedPol
		payloadRaw, err = json.Marshal(in.Policy)
	default:
		return NewOrgProposal{}, "", "", ErrInvalid
	}
	if err != nil {
		return NewOrgProposal{}, "", "", err
	}
	return in, string(payloadRaw), string(refsRaw), nil
}

const orgProposalColumns = `tenant_id, workspace_id, id, kind, project_id, advisory_code, statistics_version, target_id, summary, payload_json, evidence_refs_json, status, version, proposed_by, decided_by, decision_reason, created_at, decided_at`

func scanOrgProposal(row rowScanner) (OrgProposal, error) {
	var (
		prop        OrgProposal
		payloadJSON string
		refsJSON    string
	)
	err := row.Scan(
		&prop.TenantID, &prop.WorkspaceID, &prop.ID, &prop.Kind, &prop.ProjectID,
		&prop.AdvisoryCode, &prop.StatisticsVersion, &prop.TargetID, &prop.Summary,
		&payloadJSON, &refsJSON, &prop.Status, &prop.Version,
		&prop.ProposedBy, &prop.DecidedBy, &prop.DecisionReason, &prop.CreatedAt, &prop.DecidedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OrgProposal{}, ErrNotFound
	}
	if err != nil {
		return OrgProposal{}, err
	}
	if err := json.Unmarshal([]byte(refsJSON), &prop.EvidenceRefs); err != nil {
		return OrgProposal{}, fmt.Errorf("decode org proposal evidence_refs: %w", err)
	}
	if prop.EvidenceRefs == nil {
		prop.EvidenceRefs = make([]string, 0)
	}
	switch prop.Kind {
	case OrgProposalKindRoleUpdate:
		var roleUpd UpdateAgentRole
		if err := json.Unmarshal([]byte(payloadJSON), &roleUpd); err != nil {
			return OrgProposal{}, fmt.Errorf("decode org proposal role_update: %w", err)
		}
		prop.RoleUpdate = &roleUpd
	case OrgProposalKindTenantPolicy:
		var pol NewTenantPolicy
		if err := json.Unmarshal([]byte(payloadJSON), &pol); err != nil {
			return OrgProposal{}, fmt.Errorf("decode org proposal policy: %w", err)
		}
		prop.Policy = &pol
	}
	return prop, nil
}

func readOrgProposalTx(ctx context.Context, tx *sql.Tx, tenantID, workspace, id string) (OrgProposal, error) {
	return scanOrgProposal(tx.QueryRowContext(ctx,
		`SELECT `+orgProposalColumns+` FROM cc_org_proposal WHERE tenant_id=? AND workspace_id=? AND id=?`,
		tenantID, workspace, id,
	))
}

// CreateOrgProposal persists an evidence-backed organizational improvement
// proposal in pending status without modifying roles or policies.
func (s *Store) CreateOrgProposal(ctx context.Context, p Principal, key, workspace string, in NewOrgProposal) (OrgProposal, error) {
	if err := authorize(p, Human); err != nil {
		return OrgProposal{}, err
	}
	workspace = strings.TrimSpace(workspace)
	normalized, payloadJSON, refsJSON, err := normalizeOrgProposalInput(workspace, in)
	if err != nil {
		return OrgProposal{}, err
	}
	return mutate(ctx, s, p, key, "org.proposal.create", struct {
		Workspace string
		Proposal  NewOrgProposal
	}{workspace, normalized}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		if err := requireWorkspaceActive(ctx, tx, p, workspace); err != nil {
			return err
		}
		projWS, err := projectWorkspace(ctx, tx, p, normalized.ProjectID)
		if err != nil {
			return err
		}
		if projWS != workspace {
			return ErrConflict
		}
		if normalized.Kind == OrgProposalKindRoleUpdate {
			if _, err := readAgentRole(ctx, tx, p.TenantID, workspace, normalized.TargetID); err != nil {
				return err
			}
		}
		return nil
	}, func(tx *sql.Tx) (OrgProposal, error) {
		present, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_org_proposal WHERE tenant_id=? AND workspace_id=? AND id=?)`, p.TenantID, workspace, normalized.ID)
		if err != nil {
			return OrgProposal{}, err
		}
		if present {
			return OrgProposal{}, ErrConflict
		}
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO cc_org_proposal(tenant_id,workspace_id,id,kind,project_id,advisory_code,statistics_version,target_id,summary,payload_json,evidence_refs_json,status,version,proposed_by,decided_by,decision_reason,created_at,decided_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,'pending',1,?,'','',?,0)`,
			p.TenantID, workspace, normalized.ID, normalized.Kind, normalized.ProjectID,
			normalized.AdvisoryCode, normalized.StatisticsVersion, normalized.TargetID, normalized.Summary,
			payloadJSON, refsJSON, p.ActorID, now,
		); err != nil {
			return OrgProposal{}, err
		}
		prop, err := readOrgProposalTx(ctx, tx, p.TenantID, workspace, normalized.ID)
		if err != nil {
			return OrgProposal{}, err
		}
		return prop, s.governanceEvent(ctx, tx, p, workspace, prop.ID, "org_proposal.created", fmt.Sprintf("kind=%s target=%s advisory=%s", prop.Kind, prop.TargetID, prop.AdvisoryCode))
	})
}

// DecideOrgProposal records a workspace owner's approval or rejection of a
// pending proposal. Approval atomically applies the role update or policy upsert
// in the same transaction.
func (s *Store) DecideOrgProposal(ctx context.Context, p Principal, key, workspace, id string, in DecideOrgProposalInput) (OrgProposal, error) {
	if err := authorize(p, Human); err != nil {
		return OrgProposal{}, err
	}
	workspace = strings.TrimSpace(workspace)
	id = strings.TrimSpace(id)
	in.Reason = strings.TrimSpace(in.Reason)
	if !validID(workspace) || !validID(id) || in.Version <= 0 || !validText(in.Reason, 1000) {
		return OrgProposal{}, ErrInvalid
	}
	var executionIDs []string
	decided, err := mutate(ctx, s, p, key, "org.proposal.decide", struct {
		Workspace string
		ID        string
		Input     DecideOrgProposalInput
	}{workspace, id, in}, func(tx *sql.Tx) error {
		return authorizeTenantPolicyWriteTx(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (OrgProposal, error) {
		prop, err := readOrgProposalTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return OrgProposal{}, err
		}
		if prop.Status != OrgProposalPending || prop.Version != in.Version {
			return OrgProposal{}, ErrConflict
		}
		now := s.now().Unix()
		nextStatus := OrgProposalRejected
		action := "org_proposal.rejected"
		if in.Approve {
			nextStatus = OrgProposalApproved
			action = "org_proposal.approved"
			switch prop.Kind {
			case OrgProposalKindRoleUpdate:
				if prop.RoleUpdate == nil {
					return OrgProposal{}, ErrInvalid
				}
				name, objective, _, toolsJSON, _, ioJSON, err := normalizeRoleSpec(prop.RoleUpdate.Name, prop.RoleUpdate.Objective, prop.RoleUpdate.ToolsAllowlist, prop.RoleUpdate.MaxBudget, prop.RoleUpdate.IOContract)
				if err != nil {
					return OrgProposal{}, err
				}
				_, ids, err := s.applyRoleUpdateTx(ctx, tx, p, workspace, prop.TargetID, *prop.RoleUpdate, name, objective, toolsJSON, ioJSON)
				if err != nil {
					return OrgProposal{}, err
				}
				executionIDs = append(executionIDs, ids...)
			case OrgProposalKindTenantPolicy:
				if prop.Policy == nil || prop.Policy.WorkspaceID != workspace || prop.Policy.ID != prop.TargetID {
					return OrgProposal{}, ErrInvalid
				}
				normalizedPol, rawKinds, err := normalizeTenantPolicyInput(*prop.Policy)
				if err != nil {
					return OrgProposal{}, err
				}
				if _, err := upsertTenantPolicyTx(ctx, tx, now, p, normalizedPol, rawKinds); err != nil {
					return OrgProposal{}, err
				}
			default:
				return OrgProposal{}, ErrInvalid
			}
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE cc_org_proposal SET status=?, version=version+1, decided_by=?, decision_reason=?, decided_at=? WHERE tenant_id=? AND workspace_id=? AND id=? AND status='pending' AND version=?`,
			nextStatus, p.ActorID, in.Reason, now, p.TenantID, workspace, id, in.Version,
		)
		if err != nil {
			return OrgProposal{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return OrgProposal{}, ErrConflict
		}
		updated, err := readOrgProposalTx(ctx, tx, p.TenantID, workspace, id)
		if err != nil {
			return OrgProposal{}, err
		}
		return updated, s.governanceEvent(ctx, tx, p, workspace, updated.ID, action, fmt.Sprintf("kind=%s target=%s version=%d", updated.Kind, updated.TargetID, updated.Version))
	})
	if err != nil {
		return OrgProposal{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return decided, nil
}

// OrgProposals lists workspace organizational learning proposals ordered by creation time.
func (s *Store) OrgProposals(ctx context.Context, p Principal, workspace string) ([]OrgProposal, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	workspace = strings.TrimSpace(workspace)
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT `+orgProposalColumns+` FROM cc_org_proposal WHERE tenant_id=? AND workspace_id=? ORDER BY created_at DESC, id ASC`,
		p.TenantID, workspace,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OrgProposal, 0)
	for rows.Next() {
		prop, err := scanOrgProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, prop)
	}
	return out, rows.Err()
}

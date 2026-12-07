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

// Package commandcenter implements the persistent collaboration control plane
// plus an opt-in execution plane. The control plane remains deterministic and
// mock-only; the execution plane launches only explicitly registered local
// programs or SSH commands, is never mounted on the host browser surface, and
// requires a live claim lease for the same mock identity.
package commandcenter

import (
	"encoding/json"
	"errors"
	"time"
)

const ProtocolVersion = "1.0"

var (
	ErrInvalid           = errors.New("invalid command")
	ErrDenied            = errors.New("permission denied")
	ErrNotFound          = errors.New("resource not found")
	ErrConflict          = errors.New("version or state conflict")
	ErrLifecycle         = errors.New("lifecycle state does not permit this operation")
	ErrExpired           = errors.New("lease expired")
	ErrQuota             = errors.New("workspace budget exhausted")
	ErrSubscriptionLimit = errors.New("subscription limit reached")
	ErrStreamLimit       = errors.New("concurrent event stream limit reached")
	ErrTokenLimit        = errors.New("workspace access token limit reached")
	ErrWebhookLimit      = errors.New("project webhook limit reached")
	ErrUnsupported       = errors.New("adapter kind is not supported")
	ErrUnhealthy         = errors.New("adapter is not healthy")
	ErrAuthRequired      = errors.New("adapter authentication required")
	ErrQuotaExhausted    = errors.New("adapter subscription quota exhausted")
	ErrBusy              = errors.New("task already has a running execution")
	// ErrProvenanceRequired rejects a rotation whose source token was created
	// before host provenance was recorded. Copying the empty provenance would
	// mint a token that fails closed on every later call.
	ErrProvenanceRequired = errors.New("token has no host provenance")
	// ErrSecretStoreUnavailable rejects configuration that can never work
	// because the host did not supply a credential resolver.
	ErrSecretStoreUnavailable = errors.New("secret store is not configured")
	// ErrVerification rejects approval when a task's mandatory verifier gate
	// has not passed for the current artifact version and hash.
	ErrVerification = errors.New("verification gate not satisfied")
)

type ActorKind string

const (
	Human ActorKind = "human"
	Mock  ActorKind = "mock_harness"
	// platformActorKind is internal-only for deterministic state-machine
	// transitions (e.g. dependency-gate cascading) and is never accepted by
	// external authorize() boundaries.
	platformActorKind ActorKind = "platform"
)

func platformPrincipal(tenantID string) Principal {
	return Principal{TenantID: tenantID, ActorID: "state-machine", Kind: platformActorKind}
}

// Principal must be constructed by a trusted authentication boundary. Never
// deserialize it from an untrusted command payload.
type Principal struct {
	TenantID string
	ActorID  string
	Kind     ActorKind

	// HostProvider/HostSubject/HostName are only populated by a verified host
	// session. They let a personal access token retain the host-account
	// incarnation that created it, so a later token authentication can verify
	// that the account is still active instead of trusting workspace membership
	// alone. They are never read from request bodies or headers.
	HostProvider string
	HostSubject  string
	HostName     string
}

type State string

const (
	Draft           State = "draft"
	Blocked         State = "blocked"
	Ready           State = "ready"
	Claimed         State = "claimed"
	Running         State = "running"
	AwaitingReview  State = "awaiting_review"
	Completed       State = "completed"
	Rejected        State = "rejected"
	FailedRetryable State = "failed_retryable"
	FailedTerminal  State = "failed_terminal"
	CancelRequested State = "cancel_requested"
	Cancelled       State = "cancelled"
	Handoff         State = "handoff"
)

func validTaskState(state State) bool {
	switch state {
	case Draft, Blocked, Ready, Claimed, Running, AwaitingReview, Completed, Rejected,
		FailedRetryable, FailedTerminal, CancelRequested, Cancelled, Handoff:
		return true
	default:
		return false
	}
}

const (
	MaxTaskAttempts           = 5
	MaxTaskMessageRounds      = 100
	DefaultTaskMessageRounds  = 100
	MaxProjectMockFreeMessage = 500
)

type Project struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	WorkspaceID string         `json:"workspace_id"`
	State       LifecycleState `json:"state"`
	Version     int64          `json:"version"`
	CreatedAt   int64          `json:"created_at"`
}

type Organization struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OwnerID   string `json:"owner_id"`
	CreatedAt int64  `json:"created_at"`
}

const DefaultWorkspace = "default"

type WorkspaceRole string

const (
	RoleOwner    WorkspaceRole = "owner"
	RoleOperator WorkspaceRole = "operator"
	RoleReviewer WorkspaceRole = "reviewer"
	RoleViewer   WorkspaceRole = "viewer"
	RoleNone     WorkspaceRole = "none"
)

type Workspace struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Role      WorkspaceRole  `json:"role"`
	State     LifecycleState `json:"state"`
	Version   int64          `json:"version"`
	CreatedAt int64          `json:"created_at"`
}

type WorkspaceMember struct {
	ActorID string        `json:"actor_id"`
	Role    WorkspaceRole `json:"role"`
}

// AgentIdentity describes a passive collaboration identity. Registration does
// not grant access to a shell, network, model, or external runtime. Optional
// runtime fields describe explicit workspace adapter bindings when configured.
type AgentIdentity struct {
	ID               string   `json:"id"`
	WorkspaceID      string   `json:"workspace_id"`
	Name             string   `json:"name"`
	Active           bool     `json:"active"`
	CreatedAt        int64    `json:"created_at"`
	ActiveAdapterID  string   `json:"active_adapter_id,omitempty"`
	AllowedAdapters  []string `json:"allowed_adapters,omitempty"`
	RuntimeVersion   int64    `json:"runtime_version,omitempty"`
	RuntimeUpdatedAt int64    `json:"runtime_updated_at,omitempty"`
	RoleID           string   `json:"role_id,omitempty"`
	RoleVersion      int64    `json:"role_version,omitempty"`
}

type RoleIOContract struct {
	RequiredInputTerms  []string `json:"required_input_terms,omitempty"`
	RequiredOutputTerms []string `json:"required_output_terms,omitempty"`
}

type AgentRole struct {
	WorkspaceID    string         `json:"workspace_id"`
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Objective      string         `json:"objective"`
	ToolsAllowlist []string       `json:"tools_allowlist"`
	MaxBudget      int64          `json:"max_budget"`
	IOContract     RoleIOContract `json:"io_contract"`
	Active         bool           `json:"active"`
	Version        int64          `json:"version"`
	CreatedBy      string         `json:"created_by,omitempty"`
	CreatedAt      int64          `json:"created_at"`
	UpdatedAt      int64          `json:"updated_at"`
}

type NewAgentRole struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Objective      string         `json:"objective"`
	ToolsAllowlist []string       `json:"tools_allowlist,omitempty"`
	MaxBudget      int64          `json:"max_budget,omitempty"`
	IOContract     RoleIOContract `json:"io_contract,omitempty"`
}

type UpdateAgentRole struct {
	Name           string         `json:"name"`
	Objective      string         `json:"objective"`
	ToolsAllowlist []string       `json:"tools_allowlist,omitempty"`
	MaxBudget      int64          `json:"max_budget,omitempty"`
	IOContract     RoleIOContract `json:"io_contract,omitempty"`
	Active         *bool          `json:"active,omitempty"`
	Version        int64          `json:"version"`
}

type AgentRoleBinding struct {
	WorkspaceID string     `json:"workspace_id"`
	AgentID     string     `json:"agent_id"`
	RoleID      string     `json:"role_id,omitempty"`
	Role        *AgentRole `json:"role,omitempty"`
	Version     int64      `json:"version"`
	Reason      string     `json:"reason,omitempty"`
	BoundBy     string     `json:"bound_by,omitempty"`
	BoundAt     int64      `json:"bound_at,omitempty"`
}

type BindAgentRoleInput struct {
	RoleID  string `json:"role_id"`
	Version int64  `json:"version"`
	Reason  string `json:"reason,omitempty"`
}

type UnbindAgentRoleInput struct {
	Version int64  `json:"version"`
	Reason  string `json:"reason,omitempty"`
}

// RoleTemplateSchema versions portable workspace agent role template bundles.
const RoleTemplateSchema = "openagent.role-templates/v1"

// RoleTemplateBundle captures portable workspace role specifications for
// export and transactional cross-workspace import without credentials or live bindings.
type RoleTemplateBundle struct {
	Schema      string         `json:"schema"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
	ExportedAt  int64          `json:"exported_at,omitempty"`
	SideEffects bool           `json:"side_effects"`
	Roles       []NewAgentRole `json:"roles"`
	HasMore     bool           `json:"has_more"`
	NextAfter   string         `json:"next_after,omitempty"`
}

// RoleTemplateImportResult reports the workspace roles created in one atomic import.
type RoleTemplateImportResult struct {
	Schema        string      `json:"schema"`
	WorkspaceID   string      `json:"workspace_id"`
	ImportedCount int         `json:"imported_count"`
	Roles         []AgentRole `json:"roles"`
}

type GovernanceEvent struct {
	Sequence    int64  `json:"sequence"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	ActorID     string `json:"actor_id"`
	SubjectID   string `json:"subject_id"`
	Action      string `json:"action"`
	Detail      string `json:"detail,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

type Task struct {
	ProjectID       string `json:"project_id"`
	ID              string `json:"id"`
	Title           string `json:"title"`
	Objective       string `json:"objective"`
	Acceptance      string `json:"acceptance"`
	State           State  `json:"state"`
	Version         int64  `json:"version"`
	Budget          int64  `json:"budget"`
	Usage           int64  `json:"usage"`
	Claimant        string `json:"claimant,omitempty"`
	LeaseID         string `json:"lease_id,omitempty"`
	LeaseExpires    int64  `json:"lease_expires,omitempty"`
	ArtifactHash    string `json:"artifact_hash,omitempty"`
	ArtifactVersion int64  `json:"artifact_version"`
	Evidence        string `json:"evidence,omitempty"`
	ReviewReason    string `json:"review_reason,omitempty"`
	// ControlOwner and ControlExpires are visible to humans so a takeover is
	// auditable. ControlLeaseID is a bearer-style token and is returned only to
	// the human who currently owns the lease.
	ControlOwner     string        `json:"control_owner,omitempty"`
	ControlLeaseID   string        `json:"control_lease_id,omitempty"`
	ControlExpires   int64         `json:"control_expires,omitempty"`
	PriorState       State         `json:"prior_state,omitempty"`
	AttemptNo        int           `json:"attempt_no"`
	MaxAttempts      int           `json:"max_attempts"`
	MaxRounds        int           `json:"max_rounds,omitempty"`
	Idempotent       bool          `json:"idempotent,omitempty"`
	AssignedClaimant string        `json:"assigned_claimant,omitempty"`
	FailureReason    string        `json:"failure_reason,omitempty"`
	QuotaDeferred    bool          `json:"quota_deferred,omitempty"`
	DeferredUntil    int64         `json:"deferred_until,omitempty"`
	Verifier         *VerifierSpec `json:"verifier,omitempty"`
}

type DependencyCondition string

const (
	DependencyOnCompleted      DependencyCondition = "on_completed"
	DependencyOnFailedTerminal DependencyCondition = "on_failed_terminal"
	DependencyOnCancelled      DependencyCondition = "on_cancelled"
	DependencyOnAnyTerminal    DependencyCondition = "on_any_terminal"
)

type DependencyGate struct {
	DependsOn string              `json:"depends_on"`
	Condition DependencyCondition `json:"condition"`
}

type NewTask struct {
	ID              string           `json:"id"`
	Title           string           `json:"title"`
	Objective       string           `json:"objective"`
	Acceptance      string           `json:"acceptance"`
	Dependencies    []string         `json:"dependencies"`
	DependencyGates []DependencyGate `json:"dependency_gates,omitempty"`
	Budget          int64            `json:"budget"`
	MaxAttempts     int              `json:"max_attempts,omitempty"`
	MaxRounds       int              `json:"max_rounds,omitempty"`
	Idempotent      bool             `json:"idempotent,omitempty"`
	Verifier        *VerifierSpec    `json:"verifier,omitempty"`
	Draft           bool             `json:"draft,omitempty"`
}

// DraftTaskUpdate replaces the unpublished specification under an optimistic
// version. The path owns the task ID; an optional body ID must agree with it.
type DraftTaskUpdate struct {
	Version int64 `json:"version"`
	NewTask
}

type Dependency struct {
	TaskID    string              `json:"task_id"`
	DependsOn string              `json:"depends_on"`
	Condition DependencyCondition `json:"condition,omitempty"`
}

const MaxGraphTasks = 2000

type Graph struct {
	Tasks        []Task       `json:"tasks"`
	Dependencies []Dependency `json:"dependencies"`
	NextAfter    string       `json:"next_after,omitempty"`
	Truncated    bool         `json:"truncated,omitempty"`
}

type Versioned struct {
	Version int64 `json:"version"`
}

type Claim struct {
	Version      int64 `json:"version"`
	LeaseSeconds int64 `json:"lease_seconds"`
}

type LeaseCommand struct {
	Version int64  `json:"version"`
	LeaseID string `json:"lease_id"`
}

type Result struct {
	LeaseCommand
	ArtifactHash string `json:"artifact_hash"`
	Evidence     string `json:"evidence"`
	Usage        int64  `json:"usage"`
}

// FailureReport records a lease-owning harness execution failure. Only tasks
// declared idempotent with remaining attempts move to failed_retryable; all
// other failures become failed_terminal and release remaining reserved budget.
type FailureReport struct {
	LeaseCommand
	Reason     string `json:"reason"`
	ErrorClass string `json:"error_class,omitempty"`
	Retryable  bool   `json:"retryable"`
	Usage      int64  `json:"usage"`
}

// ReassignRequest clears an active or retryable task claim and assigns the
// task back to Ready for an explicit active mock identity.
type ReassignRequest struct {
	Version     int64  `json:"version"`
	TargetActor string `json:"target_actor"`
	Reason      string `json:"reason"`
}

// CancellationAck records the harness response to a cancellation request.
// Acknowledged=false is cancellation_unknown: the platform does not assume
// the work stopped and keeps the task in cancel_requested.
type CancellationAck struct {
	LeaseCommand
	Acknowledged bool   `json:"acknowledged"`
	Reason       string `json:"reason"`
}

// HandoffRequest takes an explicit human-owned session control lease. It
// blocks automatic transitions until the same human releases control.
type HandoffRequest struct {
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

type HandoffRelease struct {
	Version int64  `json:"version"`
	LeaseID string `json:"lease_id"`
	Reason  string `json:"reason"`
}

type Review struct {
	Version         int64  `json:"version"`
	ArtifactVersion int64  `json:"artifact_version"`
	ArtifactHash    string `json:"artifact_hash"`
	Approve         bool   `json:"approve"`
	Reason          string `json:"reason"`
}

// Budget values are abstract, synthetic collaboration units, not a provider
// billing currency. No live model or runtime is started by budget operations.
const (
	DefaultWorkspaceBudget int64 = 1_000_000
	MaxArtifactVersions    int64 = 100
)

// Content is bounded and stored as an opaque blob. The host never interprets
// it, derives a filename from it, or executes it.
const MaxArtifactContentBytes = 64 << 10

type WorkspaceBudget struct {
	WorkspaceID string `json:"workspace_id"`
	Limit       int64  `json:"limit"`
	Reserved    int64  `json:"reserved"`
	Spent       int64  `json:"spent"`
	Available   int64  `json:"available"`
	Version     int64  `json:"version"`
}

type BudgetLimit struct {
	Version int64 `json:"version"`
	Limit   int64 `json:"limit"`
}

type BudgetEvent struct {
	Sequence      int64  `json:"sequence"`
	WorkspaceID   string `json:"workspace_id"`
	ProjectID     string `json:"project_id,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	Actor         string `json:"actor"`
	Type          string `json:"type"`
	DeltaReserved int64  `json:"delta_reserved"`
	DeltaSpent    int64  `json:"delta_spent"`
	LimitAfter    int64  `json:"limit_after"`
	ReservedAfter int64  `json:"reserved_after"`
	SpentAfter    int64  `json:"spent_after"`
	BudgetVersion int64  `json:"budget_version"`
	CreatedAt     int64  `json:"created_at"`
}

type ArtifactVersion struct {
	Version       int64  `json:"version"`
	TaskVersion   int64  `json:"task_version"`
	Hash          string `json:"hash"`
	Evidence      string `json:"evidence"`
	Usage         int64  `json:"usage"`
	SubmittedBy   string `json:"submitted_by,omitempty"`
	Source        string `json:"source"`
	CreatedAt     int64  `json:"created_at"`
	ContentStored bool   `json:"content_stored"`
	ContentSize   int64  `json:"content_size"`
}

type ArtifactContentUpload struct {
	Hash    string `json:"hash"`
	Content []byte `json:"content"`
}

type ArtifactContentReceipt struct {
	Version   int64  `json:"version"`
	Hash      string `json:"hash"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

type ArtifactContent struct {
	Version     int64  `json:"version"`
	Hash        string `json:"hash"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	Content     []byte `json:"content"`
	CreatedAt   int64  `json:"created_at"`
	Verified    bool   `json:"verified"`
}

type ReviewRecord struct {
	ArtifactVersion int64  `json:"artifact_version"`
	TaskVersion     int64  `json:"task_version"`
	ArtifactHash    string `json:"artifact_hash"`
	ReviewerID      string `json:"reviewer_id,omitempty"`
	Approved        bool   `json:"approved"`
	Reason          string `json:"reason"`
	Source          string `json:"source"`
	CreatedAt       int64  `json:"created_at"`
}

type Revision struct {
	Version int64  `json:"version"`
	Reason  string `json:"reason"`
}

type RevisionRecord struct {
	TaskVersion     int64  `json:"task_version"`
	ArtifactVersion int64  `json:"artifact_version"`
	RequestedBy     string `json:"requested_by"`
	Reason          string `json:"reason"`
	CreatedAt       int64  `json:"created_at"`
}

type VerifierAdapterCheck struct {
	AdapterID           string   `json:"adapter_id"`
	Argv                []string `json:"argv"`
	TimeoutSeconds      int64    `json:"timeout_seconds,omitempty"`
	MaxOutputBytes      int64    `json:"max_output_bytes,omitempty"`
	ExpectedExitCode    int      `json:"expected_exit_code,omitempty"`
	RequiredOutputTerms []string `json:"required_output_terms,omitempty"`
}

type VerifierSpec struct {
	RequireArtifactContent bool                  `json:"require_artifact_content,omitempty"`
	MinArtifactBytes       int64                 `json:"min_artifact_bytes,omitempty"`
	RequiredEvidenceTerms  []string              `json:"required_evidence_terms,omitempty"`
	AdapterCheck           *VerifierAdapterCheck `json:"adapter_check,omitempty"`
}

type VerifyTaskInput struct {
	Version         int64  `json:"version"`
	ArtifactVersion int64  `json:"artifact_version"`
	ArtifactHash    string `json:"artifact_hash"`
}

type VerificationCheckResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type VerificationRecord struct {
	Sequence        int64                     `json:"sequence"`
	ID              string                    `json:"id"`
	TaskVersion     int64                     `json:"task_version"`
	ArtifactVersion int64                     `json:"artifact_version"`
	ArtifactHash    string                    `json:"artifact_hash"`
	VerifierActor   string                    `json:"verifier_actor"`
	Passed          bool                      `json:"passed"`
	Summary         string                    `json:"summary"`
	Checks          []VerificationCheckResult `json:"checks"`
	AdapterID       string                    `json:"adapter_id,omitempty"`
	ExitCode        int                       `json:"exit_code,omitempty"`
	Output          string                    `json:"output,omitempty"`
	OutputTruncated bool                      `json:"output_truncated,omitempty"`
	DurationMS      int64                     `json:"duration_ms,omitempty"`
	CreatedAt       int64                     `json:"created_at"`
}

type Deliverables struct {
	Artifacts     []ArtifactVersion    `json:"artifacts"`
	Reviews       []ReviewRecord       `json:"reviews"`
	Revisions     []RevisionRecord     `json:"revisions"`
	Verifications []VerificationRecord `json:"verifications"`
}

const (
	TrustAgentClaim        = "untrusted_agent_claim"
	TrustHarnessEvent      = "platform_harness_event"
	TrustObjectiveEvidence = "verified_objective_evidence"
	MaxTaskFactEntries     = 200
)

type AgentArtifactClaim struct {
	ArtifactVersion int64  `json:"artifact_version"`
	TaskVersion     int64  `json:"task_version"`
	ClaimedHash     string `json:"claimed_hash"`
	Evidence        string `json:"evidence"`
	Usage           int64  `json:"usage"`
	SubmittedBy     string `json:"submitted_by"`
	Source          string `json:"source"`
	Trust           string `json:"trust"`
	CreatedAt       int64  `json:"created_at"`
}

type AgentMessageClaim struct {
	Sequence        int64           `json:"sequence"`
	MessageID       string          `json:"message_id"`
	MessageType     MessageType     `json:"message_type"`
	ActorID         string          `json:"actor_id"`
	ActorKind       ActorKind       `json:"actor_kind"`
	Text            string          `json:"text,omitempty"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	Redacted        bool            `json:"redacted,omitempty"`
	RedactedAt      int64           `json:"redacted_at,omitempty"`
	RedactionReason RedactionReason `json:"redaction_reason,omitempty"`
	Trust           string          `json:"trust"`
	CreatedAt       int64           `json:"created_at"`
}

type AgentClaimsTier struct {
	Trust          string               `json:"trust"`
	ArtifactClaims []AgentArtifactClaim `json:"artifact_claims"`
	MessageClaims  []AgentMessageClaim  `json:"message_claims"`
	Truncated      bool                 `json:"truncated,omitempty"`
}

type HarnessExecutionFact struct {
	ID                     string         `json:"id"`
	AdapterID              string         `json:"adapter_id"`
	State                  ExecutionState `json:"state"`
	TerminationUnconfirmed bool           `json:"termination_unconfirmed,omitempty"`
	ExitCode               int            `json:"exit_code"`
	Output                 string         `json:"output,omitempty"`
	OutputTruncated        bool           `json:"output_truncated,omitempty"`
	DurationMS             int64          `json:"duration_ms"`
	Error                  string         `json:"error,omitempty"`
	RequestedBy            string         `json:"requested_by"`
	Trust                  string         `json:"trust"`
	CreatedAt              int64          `json:"created_at"`
	StartedAt              int64          `json:"started_at"`
	FinishedAt             int64          `json:"finished_at,omitempty"`
}

type HarnessEventsTier struct {
	Trust      string                 `json:"trust"`
	Events     []Event                `json:"events"`
	Executions []HarnessExecutionFact `json:"executions"`
	Truncated  bool                   `json:"truncated,omitempty"`
}

type VerifiedArtifactFact struct {
	ArtifactVersion int64  `json:"artifact_version"`
	Hash            string `json:"hash"`
	Size            int64  `json:"size"`
	ContentType     string `json:"content_type"`
	DigestMatches   bool   `json:"digest_matches"`
	Trust           string `json:"trust"`
	CreatedAt       int64  `json:"created_at"`
}

type ObjectiveEvidenceTier struct {
	Trust             string                 `json:"trust"`
	VerifiedArtifacts []VerifiedArtifactFact `json:"verified_artifacts"`
	Verifications     []VerificationRecord   `json:"verifications"`
	Reviews           []ReviewRecord         `json:"reviews"`
	Truncated         bool                   `json:"truncated,omitempty"`
}

// TaskFactModel separates untrusted agent self-reports, platform/harness events,
// and verified objective evidence into explicit read-only tiers.
type TaskFactModel struct {
	ProjectID         string                `json:"project_id"`
	TaskID            string                `json:"task_id"`
	TaskState         State                 `json:"task_state"`
	TaskVersion       int64                 `json:"task_version"`
	GeneratedAt       int64                 `json:"generated_at"`
	SideEffects       bool                  `json:"side_effects"`
	Truncated         bool                  `json:"truncated,omitempty"`
	AgentClaims       AgentClaimsTier       `json:"agent_claims"`
	HarnessEvents     HarnessEventsTier     `json:"harness_events"`
	ObjectiveEvidence ObjectiveEvidenceTier `json:"objective_evidence"`
}

// Event doubles as a transactional outbox record. Sequence is a cursor, not a
// timestamp; consumers must deduplicate by ID and may replay without execution.
type Event struct {
	Sequence    int64  `json:"sequence"`
	ID          string `json:"event_id"`
	TraceID     string `json:"trace_id"`
	Version     string `json:"protocol_version"`
	ProjectID   string `json:"project_id"`
	TaskID      string `json:"task_id,omitempty"`
	Actor       string `json:"actor"`
	Type        string `json:"type"`
	State       State  `json:"state,omitempty"`
	TaskVersion int64  `json:"task_version,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

// EventSubscription is a user's independent durable read cursor. Delivery
// never advances Cursor until the same user explicitly acknowledges a page.
type EventSubscription struct {
	ID               string `json:"id"`
	ProjectID        string `json:"project_id"`
	Cursor           int64  `json:"cursor"`
	DeliveredThrough int64  `json:"delivered_through"`
	Version          int64  `json:"version"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

type NewSubscription struct {
	ID         string `json:"id"`
	StartAfter int64  `json:"start_after"`
}

type PollSubscription struct {
	Limit int `json:"limit"`
}

type AcknowledgeEvents struct {
	Version int64 `json:"version"`
	Cursor  int64 `json:"cursor"`
}

type EventBatch struct {
	Subscription EventSubscription `json:"subscription"`
	Events       []Event           `json:"events"`
	HasMore      bool              `json:"has_more"`
}

const maxLease = 30 * time.Minute

// A handoff lease bounds the period during which automatic control may be
// considered suspended. Release is always explicit and audited; expiry never
// silently resumes automatic execution against a stale human session.
const maxHandoff = 30 * time.Minute

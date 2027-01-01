# ADR-0038: Governance for budget exhaustion, objections, context isolation and knowledge entries

- Status: Accepted. M1–M4 implemented in `96dc9902` (schema v39–v42). Receipt cleanup followed in `9bab0051` (v43) and independent privacy redaction in `4b73d41a` (v44).
- Date: 2026-12-30
- Deciders: project owner (confirmed in conversation 2026-12-30), AI assistant (drafting)
- Related: `AGENTS.md` §2 / §8, `06-Testing`, ADR-0037, schema v38–v44

## Context

`AGENTS.md` §8 listed four areas that had no design and must not be invented by
an assistant:

1. state transition, checkpointing and handoff when a task budget is exhausted;
2. the message type and flow for an Agent objecting to a human decision;
3. separation between task execution context and project/task group chat;
4. context summaries, role memory and code conventions as a knowledge base.

The design was based on the following v38 source snapshot.

- `Task` carries `Budget` and `Usage` (`types.go`). Budget exhaustion is only a
  derived Attention alert: `attention.go` emits `ReasonBudgetExhausted =
  "budget_exhausted"` when `Budget > 0 && Usage >= Budget`. No state is stored
  for it. `TestRevisionCannotResetExhaustedTaskBudget` already prevents a
  revision from resetting an exhausted budget.
- Workspace budgets exist (`SetWorkspaceBudget`, `changeBudget`, `BudgetEvents`
  in `accounting.go`); there is **no** task-level budget increase command yet.
- `RecoveryEvidencePoint` (`recovery_evidence.go`) and `HandoffExecution`
  (`harness_handoff.go`) exist.
- Message types are a closed set in `messages.go` (`message.send`,
  `request.help`, `request.tool`, `proposal.replan`, `observation`,
  `evidence.submit`, `approval.request`); messages are append-only and do not
  mutate tasks (`TestMessagesAreAppendOnlyAndDoNotMutateTasks`).
- `08-Implementation-Status.md` §3.42 (2026-12-05) recorded that quota
  exhaustion keeps the existing `deferred_until` / `failed_retryable` path.
  That remains the rule for adapter/subscription quota; this ADR adds the
  task-budget rule and does not replace §3.42.
- Owner-approved organisation proposals exist (`org_learning.go`,
  kinds `role_update` / `tenant_policy`); there is no knowledge entry store.

## Decision

All four designs keep §2 intact: no Agent can advance task state, raise its own
budget or permissions, or change system prompts; every new side-effecting
command carries an idempotency key / `operation_id` and is re-checked by the
Policy Engine.

### D1. Budget exhaustion (milestone M1)

- **Keep the existing 13 task states.** Exhaustion is not a new state. It stays a
  derived `budget_exhausted` condition (`Budget > 0 && Usage >= Budget`, or the
  remaining budget cannot cover a revision reservation) surfaced as an
  Attention alert.
- While exhausted, code (not prompts) blocks starting new executions, new
  reservations and revisions for that task. Running work is settled with the
  existing accounting; spent units are never refunded.
- Checkpoint = a reference to an objective `RecoveryEvidencePoint` (artifact
  version/hash, verification and review refs). No free-text Agent summary is
  stored as the checkpoint.
- Only a workspace **owner** may add budget via a new explicit command
  `IncreaseTaskBudget` (idempotency key, optimistic task version, positive
  delta, bounded by the workspace budget, audited as a budget event). It does not
  change task state. Alternatively the owner uses the existing
  `HandoffExecution` flow.

#### M1 implementation decisions confirmed on 2026-12-31

An owner sends `POST /v1/projects/{project}/tasks/{task}/increase-budget`
with an `Idempotency-Key` and a body such as `{"version":4,"delta":3}`.
The transaction checks the resulting total against the existing task creation
policy and reserves the increment from the workspace. A revision reserves only
the uncovered balance. Approval, cancellation or archival releases unused
funds. The increase changes the task version and leaves the state, lease,
spending, attempt count and artifact history intact.

Exhaustion prevents retry, reassignment, claim, start, execution and new
adapter-backed verification work. Rule-only checks and settlement remain
available. An owner can still transfer the assignment, but the new claimant
needs funds. A human with write access may explicitly cancel a rejected task.
Rejection by itself leaves downstream gates pending.

#### M2–M4 implementation decisions implemented on 2026-12-31

- **M2 (schema v40).** `objection.raise` is the eighth message type. Its structured payload is
  `{decision_kind, target_id, decision_version, reason, evidence_refs}`. `target_id` must equal the
  message `task_id`; `evidence_refs` is a required 1–16 item list; `decision_version` is the task
  version produced by the decision (`cc_review_record` reject / `cc_revision_record` /
  `task.reassigned` event / `task.cancel_requested` event). The decision must exist at the supplied version. It can be an earlier decision on the same task.
  A missing match returns `ErrConflict`. The cap counts up to five unredacted objections per task,
  including those with a disposition. Only pending, unredacted objections appear in Attention.
  A human
  owner, reviewer or operator records the single final disposition at
  `POST /v1/projects/{project}/tasks/{task}/objections/{objection}/disposition` with
  `{"version":0,"status":"accepted|rejected","reason":"..."}`; the disposition row is append-only
  (`version` 0 → 1) and a second disposition conflicts. Pending objections appear in Attention as
  `objection_raised` alerts carrying `message_id` and `objection_count`; a redacted objection leaves
  Attention and hides its reason/refs. Read surface: `GET .../objections`, MCP `objections.list`,
  `ccctl objections`.
- **M3 (schema v41).** `cc_task_context_note` stores immutable notes bound to `message_id` and the
  message's append-only `sequence` (`message_version`). Only a human operator or owner
  (`writePermission`) promotes a task-scoped, non-redacted message via
  `POST /v1/projects/{project}/tasks/{task}/context-notes` with `{"message_id","message_version"}`;
  the stored content is `redactExecutionOutput`-scrubbed before storage and truncated to 8,000
  bytes on a rune boundary. Promotion appends a `task.context_note_promoted` event and a governance
  event but never changes task state, version, budget, permissions or verifier spec. Redacting the
  source message clears dependent notes (`redacted_at`, `redaction_reason`) and scrubs the stored
  promotion receipts. Read surface: `GET .../context-notes` (the only task-context read model),
  MCP `task_context.list`, `ccctl task-context`.
- **M4 (schema v42).** `cc_knowledge_entry` plus immutable `cc_knowledge_entry_version` snapshots;
  kinds `task_summary` / `role_playbook` / `code_convention`; statuses
  `draft → published | rejected`, `published → deprecated`, `published | deprecated → revoked`.
  A registered project mock or a human owner or operator submits a draft at `POST /v1/projects/{project}/knowledge` with at least one evidence
  ref; title and content are redacted before storage (content capped at 8,000 bytes). A human
  owner or reviewer decides at `POST /v1/workspaces/{workspace}/knowledge/{entry}/decide`
  (`approve` stores the read-only `version+1` snapshot), deprecates a published entry
  (`.../deprecate`) or redaction-revokes one (`.../revoke` clears title, content and evidence refs
  in the entry and all snapshots). The v43 receipt-redaction correction also clears the same fields from historical mutation receipts scoped by tenant, workspace and entry ID in the revoke transaction. A data-only migration scrubs those receipts for previously revoked entries; idempotency keys, fingerprints and historical decision metadata remain intact. `GET /v1/workspaces/{workspace}/knowledge`,
  `.../versions`, MCP `knowledge.list` and `ccctl knowledge` are read-only; nothing is injected
  into prompts and no role, policy, budget or task state changes.

#### Independent privacy redaction (v44, owner confirmed 2026-12-31)

Owner-only `POST /v1/workspaces/{workspace}/knowledge/{entry}/redact` with an idempotency key, optimistic entry version and bounded `privacy|confidential` reason code may clear a draft, rejected, published or deprecated entry even inside a paused, archived or cancelled workspace. This exception does not enable other writes. Add an independent, immutable privacy fact (`redacted_at`, `redacted_by`, `redaction_reason`) to the entry and snapshots, clear their title/content/evidence refs and mark matching historical command receipts in the same transaction. Business status and original decisions remain unchanged; the optimistic entry version increments, all ordinary subsequent knowledge transitions conflict and old receipts cannot restore content. Already revoked entries are already cleared. All task, workspace, role, budget and policy state stays unchanged. This is logical privacy redaction, not erasure of backups or existing client copies.

### D2. Objections to human decisions (milestone M2)

- New structured message type `objection.raise`. It must bind the target
  decision (kind: review reject / request revision / reassignment / cancel
  request, target id and the decision's version) and objective evidence refs.
- Per-task objection cap enforced in code. Raising an objection creates an
  Attention alert and has **zero state side effects**; it never blocks or
  reverts the original decision.
- A human records an explicit disposition (`accepted` / `rejected`, with reason).
  `accepted` changes nothing by itself; the human then calls existing platform
  commands if they want a change.

### D3. Task context vs group chat (milestone M3)

- **Hard isolation by default.** Group/hall/task chat messages never flow
  automatically into an executor, adapter input or prompt.
- Only a human `operator` / `owner` may explicitly *promote* a specific message
  into an immutable task context note (`cc_task_context_note`) bound to
  `message_id` and the message version, redacted before storage. Promotion is
  audited and cannot change permissions, budget, verifier spec or task state.
  Redacting the source message later marks dependent notes redacted.

### D4. Knowledge entries (milestone M4)

- Versioned `KnowledgeEntry` store with three kinds: `task_summary`,
  `role_playbook`, `code_convention`.
- Agents may only submit **draft proposals**, mandatorily redacted and bound to
  objective evidence refs. A human owner/reviewer approves to publish a
  read-only version; entries can be deprecated and redaction-revoked.
- Published entries are never auto-injected into system prompts and never alter
  permissions, budgets or policies. Reuse of the `org_learning` decision pattern
  is preferred over a new approval mechanism.

### Delivery order

This ADR plus the `AGENTS.md` §8 update land first. Then M1 → M2 → M3 → M4,
each as a separate small TDD change with named tests, docs and status-table
updates. Schema bumps, if needed, are one per milestone.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| New `budget_exhausted` task state | Expands the state machine and every transition table; the derived condition plus code-enforced blocking gives the same guarantee. |
| Automatic budget top-up or Agent-requested increase | Violates §2.7 / §2.12 (Agent self-escalation, budget not code-bound to a human). |
| Objection blocks or suspends the human decision | Lets untrusted Agent output change task flow (§2.10). |
| Free-form objection via `message.send` | Not bindable to a decision version; cannot be capped or dispositioned. |
| Automatically feeding recent chat into the executor | Prompt injection path from untrusted messages (§2.10). |
| Agents writing knowledge or prompts directly | Uncontrolled prompt/permission drift; no human review. |

## Consequences

### Positive

- Closes all four §8 gaps without new task states or §2 relaxations.
- Budget increases, objection dispositions, context promotion and publication require a human. Registered mocks may submit objections and knowledge drafts. Writes are idempotent and auditable.

### Negative / costs

- New tables/commands in M2–M4 add REST/MCP/`ccctl`/SDK/Web surface to keep in
  parity.
- Exhausted tasks require an owner action to continue; no automatic recovery.

### Follow-up

- M1 implementation evidence is recorded in `08-Implementation-Status.md` §3.108.
- M2–M4 implementation evidence is recorded in `08-Implementation-Status.md` §3.109.
- For receipt cleanup, privacy redaction and the scope of verification, see [§3.110–§3.112](../../08-Implementation-Status.md#3112-版本与验证范围).

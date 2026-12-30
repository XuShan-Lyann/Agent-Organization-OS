# ADR-0038: Governance for budget exhaustion, objections, context isolation and knowledge entries

- Status: Accepted (design); implementation pending in four milestones (M1–M4)
- Date: 2026-12-30
- Deciders: project owner (confirmed in conversation 2026-12-30), AI assistant (drafting)
- Related: `AGENTS.md` §2 / §8, `06-Testing`, ADR-0037, schema v38

## Context

`AGENTS.md` §8 listed four areas that had no design and must not be invented by
an assistant:

1. state transition, checkpointing and handoff when a task budget is exhausted;
2. the message type and flow for an Agent objecting to a human decision;
3. separation between task execution context and project/task group chat;
4. context summaries, role memory and code conventions as a knowledge base.

Evidence available in the current tree (schema v38), verified by reading source:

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
- Every new write is human-gated, idempotent and auditable.

### Negative / costs

- New tables/commands in M2–M4 add REST/MCP/`ccctl`/SDK/Web surface to keep in
  parity.
- Exhausted tasks require an owner action to continue; no automatic recovery.

### Follow-up

- M1–M4 are **not implemented** by this ADR. Each milestone must add named tests
  (including denial of Agent self-increase, objection zero side effects, chat
  isolation, and knowledge draft-only for Agents) before being marked complete
  in `08-Implementation-Status.md`.

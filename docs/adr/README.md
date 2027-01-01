# Architecture Decision Records

`03-ADR.md` contains the 32 baseline product and architecture decisions
(ADR-001 through ADR-032). This directory holds the canonical text for decisions
made after that baseline. Numbers are never reused.

| ADR | Title | Status |
| --- | --- | --- |
| [0033](0033-control-plane-benchmark.md) | Benchmark the control plane with a deterministic harness | Accepted |
| [0034](0034-source-distributed-ecosystem-artifacts.md) | Keep ecosystem artifacts source-distributed and reviewable | Accepted |
| [0035](0035-model-connection-benchmark.md) | Benchmark model connections with a protocol-faithful loopback | Accepted |
| [0036](0036-web-pwa-delivery-scope.md) | Deliver Web/PWA as the primary v1 interactive surface with shared APIs and delivery skeletons | Partially superseded (desktop) by ADR-0037 |
| [0037](0037-desktop-client-architecture.md) | Zero-dependency native desktop client architecture (Go companion host + shared surface runtime) | Accepted |
| [0038](0038-budget-objection-context-knowledge-governance.md) | Governance for budget exhaustion, objections, context isolation and knowledge entries | Accepted. M1–M4 implemented in `96dc9902` (v39–v42). See [implementation evidence](../../08-Implementation-Status.md#3112-版本与验证范围) for v43–v44. |

## Format

Use [`0000-template.md`](0000-template.md). Keep one decision per file. An ADR
records the choice, the alternatives and the consequences; it must not claim a
capability that tests or code do not provide. Superseding an ADR means adding a
new record and marking the old one `Superseded by ADR-NNNN`, never editing
history to hide the earlier decision.

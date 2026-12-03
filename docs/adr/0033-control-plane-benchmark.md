# ADR-0033: Benchmark the control plane with a deterministic harness

- Status: Accepted
- Date: 2026-12-01
- Deciders: OpenAgent maintainers
- Related: `07-Roadmap.md` phase 6, `06-Testing.md` §7, `benchmark/`, `docs/benchmark-baseline.md`

## Context

The roadmap asks for a reproducible benchmark and at least three baseline
comparisons, but the repository has no model provider, no stable task corpus and
no scoring oracle. A benchmark that invents model answers would produce numbers
that cannot be reproduced or audited. A benchmark that measures only SQLite
would say nothing about multi-agent execution.

The project needs a baseline that is honest about what it measures, sensitive to
orchestration changes, and cheap enough to run on a laptop before every release.

## Decision

`ccbench` drives the real Command Center store and state machine with the
deterministic mock harness. It fixes three workloads — one agent over independent
tasks, four agents over independent tasks, and four agents over layered
dependency chains — and inserts a configurable, explicitly synthetic harness
delay between `Start` and `SubmitResult`.

The benchmark measures end-to-end control-plane throughput and completion
latency. It reports correctness as state-machine completion, artifact version
and zero errors. It does not measure model quality, token cost, SSH/remote
latency or real artifact validity. Checked-in JSON results and the environment
are part of the report; absolute numbers are only comparable on the same
machine and `-work-ms`.

A model-connected benchmark is a separate future suite with its own corpus,
scorer and cost accounting. It must not reuse these numbers as a quality claim.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Call a real model in the benchmark | No provider, no stable corpus or scorer; results would not be reproducible in CI |
| Measure only raw SQLite operations | Would not exercise leases, state transitions, reviews or DAG release |
| Publish a single “faster multi-agent” number without a report | Hides the simulated work and overstates the result |
| Use production traces | None are available and they would leak customer data |

## Consequences

### Positive

- Reproducible on any machine with Go; no network or model dependency.
- Exercises the same store, version checks, events and review path as production.
- Makes the parallel speed-up and its SQLite single-writer ceiling visible.

### Negative / costs

- A synthetic delay can be mistaken for real agent latency; the README and
  report must repeat the boundary.
- The single-process SQLite design is not representative of a replicated
  control plane.
- Semantic answer quality remains unmeasured until a model-connected suite
  exists.

### Follow-up

- Keep `benchmark/results/` current when the control-plane hot path changes.
- Add a model-connected benchmark only with a versioned corpus, scorer and
  recorded provider/cost metadata.
- Do not gate releases on a single absolute duration; compare on the same host
  and investigate regressions beyond run-to-run spread.

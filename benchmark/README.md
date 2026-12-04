# Command Center benchmark

`ccbench` is a reproducible control-plane benchmark for the OpenAgent Command
Center. It drives the real SQLite store and the deterministic mock harness. It
does **not** call a model, start a shell, open a socket, or verify a real
artifact.

The throughput suites answer one narrow question: for a fixed amount of simulated
harness work per task, how much end-to-end throughput does the control plane
deliver under single-agent, parallel multi-agent and dependency-constrained
execution? The separate `quality-gate` suite compares scripted synthetic
acceptance faults, not model-generated answers.

It does not measure model quality, reasoning accuracy, token cost, SSH or remote
connector latency, or the speed of a real agent. The separate
[`modelconn`](modelconn/) suite covers the model connection layer: it measures
three model wire protocols through their real SDKs without making a
model-quality claim.

## Workloads

| Suite | Agents | Graph | What it measures |
| --- | ---: | --- | --- |
| `sequential` | 1 | 80 independent tasks | Single-harness baseline |
| `parallel` | 4 | 80 independent tasks | Multi-agent fan-out with no dependencies |
| `dag` | 4 | 8 chains × 10 levels | Dependency release and claim contention |
| `quality-gate` | 4 | 40–80 synthetic faulted tasks (`plain_orchestration` vs `contract_evidence_gates`) | Erroneous approval rate, invalid evidence detection, rework, interventions, duplicate side effects, recovery time, budget/event cost and unmeasurable limits |

Every throughput task goes through the authoritative state machine: `CreateTask` → `Claim` →
`Start` → `SubmitResult` → human `Review`. A task counts as correct only when it
ends in `completed`, has artifact version 1, and the run reports zero errors.
The DAG suite also asserts that every chain finishes; claim conflicts are
counted but are not failures because they are the expected consequence of
concurrent ready tasks.

`-work-ms` inserts a fixed sleep between `Start` and `SubmitResult`. This stands
in for external harness work. It is not a model latency claim; it exists so that
parallelism can be compared against a non-zero task duration instead of measuring
SQLite serialization alone.

## Run

From the repository root, with Go on `PATH`:

```powershell
go run ./benchmark -suite all -tasks 80 -workers 4 -work-ms 100
```

Machine-readable output:

```powershell
go run ./benchmark -suite parallel -tasks 200 -workers 4 -work-ms 250 -json
```

Flags:

| Flag | Default | Meaning |
| --- | ---: | --- |
| `-suite` | `all` | `all`, `sequential`, `parallel`, `dag` or `quality-gate` |
| `-tasks` | `80` | Requested tasks; the DAG suite rounds up to fill complete chains |
| `-workers` | `4` | Mock agents for parallel/DAG; sequential always uses one |
| `-work-ms` | `100` | Simulated harness work per task, 0–5000 ms |
| `-json` | `false` | Emit a JSON array instead of a table; `quality-gate` emits a comparison object |

Exit code is non-zero when any suite reports `correct: false`.

## Output

Each suite returns duration, tasks/second, p50/p95/max completion latency
(measured from suite start, so queueing is included), event count, database
bytes, artifact-version sum, claim conflicts, error count, correctness, Go
version, OS/architecture and CPU count. The three files under `results/` are
checked-in runs from the environment described in
[`docs/benchmark-baseline.md`](../docs/benchmark-baseline.md).

## Quality-gate comparison and coverage

Run the two arms against the same deterministic synthetic task plan:

```powershell
go run ./benchmark -suite quality-gate -tasks 40 -workers 4 -work-ms 0 -json
```

The `openagent.quality-gate/v2` quality report includes `workload_digest`, a
SHA-256 of the ordered planned task IDs and scenario names. It identifies the
plan, not the source commit, runtime or timing; compare the report version,
worker count, simulated work and environment as well as the digest. The
existing `-suite all` still runs the three throughput suites.

- `coverage` distinguishes planned, attempted, observed final states and
  evaluated samples, and separately counts errors, skipped samples,
  unexpected states, inconsistent outcomes and expected fixture failures.
  `scenario_results` presents the same coverage and counters per scenario.
- `metrics_complete` requires every planned sample to be evaluated with its
  expected final state and consistent identity. Deliberately unrecoverable
  fixtures are considered evaluated when observed in `failed_terminal`, not
  as benchmark execution errors. `failed_samples[].kind` distinguishes those
  from actual worker/state-read errors and unattempted samples.
- On a complete arm, erroneous-approval rate uses all planned tasks; invalid
  evidence detection rate uses all planned fault cases. On an incomplete arm
  both are JSON `null` / terminal `n/a`, and the run exits nonzero. Partial
  counters are not comparable to complete-arm rates.
- `correct` means the experimental run completed and its checked invariants
  held, not that every synthetic acceptance was correct: the plain arm
  intentionally allows some erroneous approvals. `human_interventions`
  counts additional scripted interventions triggered by detected faults, not
  every human review command or measured human effort. Recovery times and
  budget units are synthetic local measurements, not live-agent labor or
  provider cost. The supplied evidence reports are fixtures, not actual test
  or model outputs.

See [`docs/testing.md`](../docs/testing.md) for reproduction and recorded
results, and the [innovation study](../docs/innovation-reuse-study.md) for
the experiment's limits.

## Model connection benchmark

`modelconn` is a separate command under `modelconn/`. Its default loopback mode
starts one local HTTP server that implements OpenAI Chat Completions, Anthropic
Messages and AWS Bedrock Converse, including each SDK's authentication path. It
runs without credentials and measures client-side SDK and local HTTP overhead:

```powershell
go run ./benchmark/modelconn -requests 500 -warmup 20 -batch 10
```

The checked-in three-run baseline, the method, the limits and the live-mode
environment variables are in
[`docs/model-connection-baseline.md`](../docs/model-connection-baseline.md);
the design decision is
[ADR-0035](../docs/adr/0035-model-connection-benchmark.md).
Loopback token counts are fixed fixtures and loopback answers come from the
corpus; neither is a model-quality result. Live mode is implemented but was not
executed without provider credentials.

## Limits

- One SQLite connection serializes writes; results describe this single-process
  deployment, not a replicated control plane.
- The mock harness returns a hash of a fixture. It cannot detect a wrong answer.
- The benchmark is intentionally small enough to run on a laptop; it is a
  regression baseline, not a load test.
- Windows filesystem and antivirus behaviour can move absolute numbers. Compare
  runs on the same machine and use the checked-in JSON as a reference, not as a
  universal score.

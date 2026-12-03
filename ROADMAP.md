# Roadmap

This is the public summary. The planning detail, exit criteria and risk gates
remain in [`07-Roadmap.md`](07-Roadmap.md); this file records current status and
does not replace evidence in tests or the Command Center README. Per-requirement
status and test evidence live in
[`08-Implementation-Status.md`](08-Implementation-Status.md).

## Status at 2026-12-03

| Phase | Scope | Status |
| --- | --- | --- |
| 0 | Upstream and license reconnaissance | Done — baseline `f2338321`, Apache-2.0, ADR-032 |
| 1 | Control plane minimum loop | Done — task DAG + conditional gates (v27), v28 blocked-task reconciliation, leases, state machine, budget, outbox, audit |
| 2 | Local and SSH runtimes | Core implemented and tested — local cancellation, revocation termination for agents/adapters/verifier checks/roles (FR-052), SSH contract, CLI health and subscription quotas (v24–v25), cross-runtime identity binding/switching (v26); OS-level CLI isolation and live provider/SSH acceptance remain open |
| 3 | Command Center and collaboration | Done — web workbench (including dynamic role CRUD/binding, `max_rounds` 1–100, irreversible cascade-cancel warning), realtime stream, messages, review, takeover, deliverables, dynamic roles (v30) |
| 4 | API-first and composite agents | Done — REST, WS, MCP, A2A, webhooks, CLI, TypeScript/Python SDKs (all aligned on `dependency_gates` and `max_rounds`) |
| 5 | Three surfaces and observability | Protocol/API complete — replay, OTLP, metrics, attention, delivery, remote connector; native shells and real-device rendering remain release gates |
| 6 | Benchmark and open-source ecosystem | Complete at source/test level — control-plane and three-protocol model-connection baselines checked in, adapter SDK, team templates (with Increment A read-only contract boundaries), registry index, governance docs and dependency audit; live provider credentials, package publication and external connector deployment remain release gates |
| 7 | Agent Organization OS | Early read-only foundations A/C and D capability statistics landed 2026-12-03; the full phase, comparative benchmark, write surfaces and dynamic organization remain gated |

“Done” means the stated protocol and automated tests exist. It does not mean a
production deployment, a native client or a model-quality claim.

## Development direction (updated 2026-12-03)

The existing Command Center (now schema v30) is the governance foundation for
the longer-term Agent Organization OS. Development proceeds on two disciplined
tracks without overriding any of the 32 original ADRs, the nine non-negotiable
invariants, or the open Phase 5–6 release gates:

1. **Track 1 — Close Phase 5–6 release gates (P0 priority)**:
   - Run target-branch GitHub Actions CI (`build.yml` Linux `-race`,
     `sdk-conformance.yml` including Python 3.12 wheel build, and
     `command-center-browser.yml` rendered 390/768/1280 Chromium matrix).
   - Establish independent OS user/container isolation, human login recovery,
     and locked-version compatibility before enabling real CLI credentials or
     production SSH hosts.
   - Complete external connector/OTLP deployment verification, package
     publication decisions, and the Web/PWA vs. native shell scope decision.
2. **Track 2 — Evidence-grounded Agent Organization OS increments (read-only first, clean-room Apache-2.0)**:
   - **Increment A (Landed 2026-12-03, read-only)**: Offline/read-only contract
     boundary, acceptance specificity, acyclic graph projection, and
     evidence-to-test mapping diagnostics landed in
     `internal/teamtemplate/contracts.go` and
     `internal/commandcenter/evidence_diagnostics.go` (no schema change, no new
     write surface, non-authoritative relative to `VerifierSpec`/`VerifyTask`;
     see `08-Implementation-Status.md` §3.30 and `docs/testing.md` §3.20).
   - **Increment C (Landed 2026-12-03, independent read-only)**:
     `internal/commandcenter/gitdiagnostics` parses porcelain v1 `-z`, normalizes
     supplied common-directory keys within explicit namespaces, validates full
     object-ID syntax and compares version IDs and exact/nested path scopes.
     The Store-side read-only project diagnostic also reuses the strict status
     parser and ID normalization to compare task/declared-scope/review facts.
    Missing, invalid or incompatible review HEAD observations now produce an
    explicit incomparable-version diagnostic instead of a false clean result.
    Synthetic and real temporary Git worktree tests pass (see
    `08-Implementation-Status.md` §3.31–3.33 and `docs/testing.md` §3.21–3.23).
     No live data acquisition, API, task-graph mutation or merge-safety claim.
   - **Gated — Increment B (P0, blocked on `AGENTS.md` §8 confirmation)**:
     Portable recovery evidence and cross-harness handoff evaluation in
     MockHarness; requires explicit design confirmation on budget-exhausted
     transitions, checkpoint format, and handoff/context rules before coding.
   - **Increment D (Read-only stats & synthetic benchmark landed 2026-12-03)**:
     `Store.ProjectCapabilityStats` (`capability_stats.go`,
     `capability_evidence.go`) reports persisted task, artifact, verifier,
     review and execution counts, source and sample limitations, and strict
     current-artifact objective evidence coverage (see `08-Implementation-Status.md`
     §3.34 and `docs/testing.md` §3.24). `benchmark/quality_bench.go`
     (`-suite quality-gate`) adds a deterministic synthetic comparison between
     `plain_orchestration` and `contract_evidence_gates`, measuring erroneous
     approvals, invalid evidence detection, rework, human interventions,
     zero duplicate business side effects, recovery times, budget/event cost,
     failed samples, and explicit unmeasurable metrics (see §3.36 / `docs/testing.md`
     §3.26). Live-provider attribution, production query/scale acceptance and
     remote CI remain open. Never auto-mutates permissions, budgets, roles or
     prompts.

See the [innovation and reuse study](docs/innovation-reuse-study.md) for the
competitor evidence, internal module inventory, MIT candidates, and licensing
gates (Multica additional license conditions and CodexHost LGPL-3.0 remain
design references only and are excluded from Apache-2.0 modules). New contract,
handoff, and organizational-learning **write surfaces** remain unapproved.

## Phase 6 checklist

- [x] Reproducible control-plane benchmark (`benchmark/`)
- [x] Three baseline comparisons and checked-in results (`docs/benchmark-baseline.md`)
- [x] Adapter SDK for third-party connectors (`sdk/adapter/`, protocol conformance tested)
- [x] Team templates (`templates/teams/`, validated by `tools/teamtemplate`)
- [x] Skill registry index (`skills/registry.json`, generated by `tools/skillregistry`)
- [x] `CONTRIBUTING.md`, `SECURITY.md`, `LICENSE`
- [x] `NOTICE`, `CHANGELOG.md`, `ROADMAP.md`
- [x] `docs/adr/` index and benchmark methodology ADRs (control-plane ADR-0033, model-connection ADR-0035)
- [x] Complete dependency-license matrix and vulnerability scan (`docs/dependency-license-matrix.md`, `docs/dependency-vulnerability-report.md`; 184 modules, 0 unknown, 94 → 3 reachable OSVs, Beego patched to v1.12.14 with path-guard compensation, three exceptions expire 2027-06-30)
- [x] At least three model-connected baseline comparisons (`benchmark/modelconn/`; OpenAI Chat Completions, Anthropic Messages and AWS Bedrock Converse through their real SDKs, with a checked-in three-run loopback baseline in `docs/model-connection-baseline.md`; live mode requires operator credentials)

## Near-term release gates

1. Native desktop/mobile shells or a documented decision to ship Web/PWA only.
2. Real-device responsive and accessibility checks for replay, attention,
   observability and device panels (SSR DOM landmark/ARIA/keyboard contract
   checks exist in `web/tests/command-center-a11y.test.mjs`; the Phase 5
   headings, decorative icons and loading announcements now have source-level
   regression coverage. A synthetic fixture covers all four panels and its
   API contracts pass the real frontend client. `TestCommandCenterResponsivePanelsInBrowser`
   defines a 390/768/1280-pixel rendered check. The dedicated
   `.github/workflows/command-center-browser.yml` integration job requires
   successful run/pass evidence for all three sizes (skips are rejected by
   `web/scripts/check-command-center-browser-evidence.mjs`); local Chromium
   navigation did not complete and target-branch CI has not executed it.
   The observability panel now independently represents pending, failed,
   empty-success, and populated-success metric/trace reads (two additional
   regression tests; 70/70 frontend tests pass, see `docs/testing.md` §3.15).
   Replay now binds displayed results and errors to the current query, with
   accessible invalid-cursor feedback (72/72 frontend tests pass, see
   `docs/testing.md` §3.16).
   The attention panel also binds reads to the current query and renders counts
   only after a successful read, distinguishing unknown from genuine zero
   counts (79/79 frontend tests pass, see `docs/testing.md` §3.25).
   On 2026-12-03, a fresh frontend run again passed all 72 tests and typecheck;
   two independent local Chromium integration runs built the fixture and
   passed the HTTP preflight, but failed to launch the browser before any
   viewport assertions. The local preview browser connection also timed out.
   See `docs/testing.md` §3.8; the dedicated CI run is still outstanding.
   Rendered browser/device and screen reader acceptance remain open).
3. An external third-party connector deployment beyond the repository's own
   out-of-process TLS+SPKI/HMAC interoperability harness
   (`sdk/adapter/cmd/cc-connector`, `TestOutOfProcessRemoteConnectorInterop`).
4. Green CI runs of the configured `.github/workflows/build.yml`
   (`go test -race -timeout 30m -count=1 ./internal/commandcenter`) and
   `.github/workflows/sdk-conformance.yml` jobs on the repository's target branch.
   The SDK gate runs on every PR and on pushes changing SDK or Go source,
   Go dependencies, package legal notices or the workflow itself. Its trigger
   contract has a local regression test (see `docs/testing.md` §3.17);
   target-branch CI acceptance remains open.
5. An external production OTLP collector deployment beyond the local
   out-of-process loopback collector verification
   (`TestOutOfProcessOTLPCollectorInterop`).
6. SDK packaging and publication: the TypeScript npm tarball passes an
   offline install/ESM/declaration test (`sdk/typescript/tests/package.test.mjs`)
   and the Python wheel passes offline installation in an independent virtual
   environment (`sdk/python/tests/package_test.py`). Both are configured in
   `.github/workflows/sdk-conformance.yml`; the npm package remains private.
   The Go adapter additionally passes a standalone local-module consumer
   build with an empty module cache and no network resolution
   (`TestExternalGoAdapterConsumerBuildsOffline`). Green target-branch CI and
   actual npm/PyPI/Go module publication remain open.
7. Independent low-privilege OS user/container isolation for real CLI harnesses,
   actual human login recovery and locked-version compatibility. Process-home
   isolation and synthetic fixtures alone are not sufficient. Retry-attempt
   exemption and task-level subscription limits have v25 source/test evidence;
   real human-controlled quota recovery and deployment acceptance remain open.

See [`internal/commandcenter/README.md`](internal/commandcenter/README.md) for
implemented contracts and [`docs/phase-5-compatibility-report.md`](docs/phase-5-compatibility-report.md)
for the conditional compatibility result.

## Verification snapshot at 2026-12-03

- **Schema v28–v30 + pre-release local regression (`docs/testing.md` §3.19)**:
  `gofmt`, `go build ./...`, `go vet ./...`, `go vet -unsafeptr ./tool/windows_uia`,
  `tools/skillregistry -check` (54 skills), and `tools/teamtemplate` (3 templates)
  all passed. Full Go CI gate (`-vet=... ./... -tags skipCi -count=1 -p 1`)
  exited 0 (**26 ok**, **28 no test files**, **0 SKIP**, **0 FAIL**, including
  `internal/commandcenter` in `99.441s` and `routers` in `8.667s`). Default
  integration layer passed **27 ok / 25 no test files** with **2 FAIL** caused
  by local headless Chromium startup failure (`internal/commandcenter/browsertest`
  and `util/TestChromedpRendersLocalPage`). Web checks passed **77/77** tests,
  `typecheck`, `lint`, and Vite production build (`27.09s`). TypeScript SDK
  passed **23/23** tests, `tsc --noEmit`, and offline tarball install (with
  `web/node_modules/.bin` on `PATH`); Python SDK passed **32/32** unit tests
  (local wheel build failed due to missing `setuptools.build_meta`). On Windows
  `-race`, `routers` passed (`15.825s`) and targeted concurrency/revocation tests
  passed (`3/3`, `10.915s`), while full-package `internal/commandcenter -race`
  hit a Windows TSan runtime address-restore error (`38.030s`).
- **Innovation reuse Increment A (`docs/testing.md` §3.20)**:
  `gofmt`, `go build ./...`, `go vet ./...`, and `tools/teamtemplate` (3/3)
  passed; CI `-vet` package regression passed `internal/teamtemplate` (`1.175s`,
  13/13), `internal/commandcenter` (`96.190s`), and `routers` (`8.870s`); Windows
  `-race` passed `internal/teamtemplate` (`13/13`, `2.558s`) and the 3 new
  `internal/commandcenter` diagnostic tests (`3/3`, `6.439s`).
- **Historical v23–v27 / Phase 5 snapshots**: Preserved in `docs/testing.md`
  §3.6–§3.18. Target-branch remote CI, rendered browser matrix, real CLI/SSH
  OS isolation, external connector/OTLP deployment, and package publication
  remain open release gates.

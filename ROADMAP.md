# Roadmap

This is the public summary. The planning detail, exit criteria and risk gates
remain in [`07-Roadmap.md`](07-Roadmap.md); this file records current status and
does not replace evidence in tests or the Command Center README. Per-requirement
status and test evidence live in
[`08-Implementation-Status.md`](08-Implementation-Status.md).

## Status at 2026-12-31

The local v42 changes cover ADR-0038 M1–M4 (task budget exhaustion, structured
objections, task context isolation and the knowledge store), release of archived
reservations, latest-result verification, explicit cancellation after rejection,
and paged desktop chat. See [implementation evidence](08-Implementation-Status.md#3109-adr-0038-m2m4异议机制上下文隔离与知识库2026-12-31schema-v40v42).
Published CI evidence below is specific to the named v38 candidate.

| Phase | Scope | Status |
| --- | --- | --- |
| 0 | Upstream and license reconnaissance | Done — baseline `f2338321`, Apache-2.0, ADR-032 |
| 1 | Control plane minimum loop | Done — task DAG + conditional gates (v27), v28 blocked-task reconciliation, leases, state machine, budget, outbox, audit |
| 2 | Local and SSH runtimes | Core implemented and tested — local cancellation, revocation termination for agents/adapters/verifier checks/roles (FR-052), SSH contract, CLI health and subscription quotas (v24–v25), cross-runtime identity binding/switching (v26); OS-level CLI isolation and live provider/SSH acceptance remain open |
| 3 | Command Center and collaboration | Done — web workbench (including dynamic role CRUD/binding, `max_rounds` 1–100, irreversible cascade-cancel warning), realtime stream, messages, review, takeover, deliverables, dynamic roles (v30) |
| 4 | API-first and composite agents | Done — REST, WS, MCP, A2A, webhooks, CLI, TypeScript/Python SDKs (all aligned on `dependency_gates` and `max_rounds`) |
| 5 | Three surfaces and observability | Desktop client & shared surface complete — replay, OTLP, metrics, attention, delivery, remote connector; shared surface client (`clients/shared`) + live Go loopback conformance (`clients/conformance`, 10 scenarios) and zero-dependency native desktop client (`clients/desktop` + `cmd/cc-desktop`, `27/27` local JS tests and a zero-skip JSONL CI gate) delivered per [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) and [ADR-0037](docs/adr/0037-desktop-client-architecture.md) (`clients/mobile` retained as pointer-only shared-API skeleton); OS signing/notarization, live macOS/Linux keyring daemon interop and physical screen-reader checks remain release gates |
| 6 | Benchmark and open-source ecosystem | Complete at source/test level — control-plane and three-protocol model-connection baselines checked in, adapter SDK, team templates (with Increment A read-only contract boundaries), registry index, governance docs and dependency audit; live provider credentials, package publication and external connector deployment remain release gates |
| 7 | Agent Organization OS | Source & unit-test complete (local schema v44; knowledge receipt redaction backfill and owner-only privacy overlay) — runtime dependencies & non-authoritative planning team matrix (FR-025), tenant policy governance & owner-approved org learning proposals (v33), governed cross-harness execution handoff (v35), durable execution termination confirmation & `termination_unconfirmed` surface + OCI `CancelExecution` daemon & SSH `SIGKILL` process-group termination re-confirmation (v36), SSH exit status and legacy container confirmation repairs (v37–v38), read-only IDE multi-panel workbench (FR-005), MCP/SDK/`ccctl` parity, SSH cert auth/container hardening + real Linux Docker/`sshd`/`IsolationOSUser` CI isolation suite (FR-051); latest candidate `853e8517` (including P0-1..P0-4, P1-1..P1-5, `cmd/cc-desktop` tracks 1–4 with `26/26` JS + `18/18` Go + zero-skip desktop Chromium JSONL gate, 10-scenario shared surface conformance, SQLite context-cancel race fix with `560` race PASS, verifier `A+1` idempotency reservation, and SHA-256 Git version lookup) passed all 5 workflows + 3-ZIP `v3`/`v2` verification at attempt `1` (`08-Implementation-Status.md` §3.106, `docs/testing.md` §3.98); production multi-host SSH, real CLI login recovery, physical-device a11y, desktop OS signing/notarization, external OTLP/Connector and live-provider evaluation remain release gates |

“Done” means the stated protocol and automated tests exist. It does not mean a
production deployment, a native client or a model-quality claim.

## Development direction (updated 2026-12-06)

The existing Command Center (now schema v35) is the governance foundation for
the longer-term Agent Organization OS. Development proceeds on two disciplined
tracks without overriding any of the 32 original ADRs, the nine non-negotiable
invariants, or the open Phase 5–6 release gates:

1. **Track 1 — Close Phase 5–6 release gates (P0 priority)**:
   - Verify target-branch GitHub Actions CI on the same candidate revision
     (`build.yml` Linux `-race`, `sdk-conformance.yml` including Python 3.12
     wheel build, and `command-center-browser.yml` rendered 390/768/1280
     Chromium matrix, and `dependency-audit.yml` license/vulnerability gate).
     Target-main candidate `a329f7d4` first passed all four on the same SHA.
     Since then `d7af78d6` has also passed all four, and its runner
     race/browser evidence and audit steps have been rechecked locally.
     The local v2 metadata verifier requires all four runs. The dependency
     audit now also has no changed-path filter on target-branch pushes and PRs,
     so documentation-only and Web-only candidates are included in the audit
     trigger contract. `tools/ccrelease-evidence` now combines complete v2
     metadata, exact original ZIP bytes and both JSONL parsers locally, without
     extracting logs to disk or claiming authenticity of supplied input.
     The browser workflow's existing mandatory evidence-parser step now also
     requires all four archive CLI integration subcases (named run/pass
     results, not a possibly empty or skipped Go success).
     The full local regression was completed (§3.47), and target-main
     `af3dd4a0` passed all four workflows using the updated audit and browser
     gates (§3.48). Its actual runner-log evidence was independently checked
     on 2026-12-06: 28/28 required race tests, 437 total test passes, all four
     archive-integration scenarios, and all three rendered viewports.
     The offline `project-command-center-runner-log.mjs` helper provides
     redacted, ordered JSONL projections for the unchanged validators
     (34/34 focused evidence tests, 114/114 Web tests; §3.49).
     Original ZIP-byte verification still requires a successful download;
     runner projections do not replace the archive gate. Every new candidate
     still requires its own remote acceptance.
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
     No live Git-data acquisition, task-graph mutation or merge-safety claim.
     The diagnostics are exposed through the existing authenticated read-only
     HTTP/MCP surfaces (§3.45 and §3.49 of `08-Implementation-Status.md`).
   - **Increment B (Landed 2026-12-05, read-only)**:
     `internal/commandcenter/recovery_evidence.go` provides a non-authoritative
     comparison of portable before/after objective-evidence points. The user
     confirmed the three `AGENTS.md` §8 decisions: keep the existing
     `deferred_until`/`failed_retryable` budget path, persist objective
     references only (no context or file snapshots), and keep the existing
     human single-writer take-control lease without automatic execution
     inheritance. No schema or write surface; MockHarness interruption and
     authenticated read-only API/Web coverage landed, while real cross-Harness
     runtime evaluation remains open (see `08-Implementation-Status.md`
     §3.42 and §3.45, `docs/testing.md` §3.33 and §3.36).
   - **ADR-0038 governance increments (Confirmed 2026-12-30; M1–M4 implemented locally 2026-12-31, schema v39 → v42)**:
     the four former `AGENTS.md` §8 open areas are decided in
     [`docs/adr/0038-budget-objection-context-knowledge-governance.md`](docs/adr/0038-budget-objection-context-knowledge-governance.md):
     task-budget exhaustion keeps the 13 states (derived `budget_exhausted`,
     code-enforced blocking, owner-only `IncreaseTaskBudget` or existing
     `HandoffExecution`); `objection.raise` with zero state side effects;
     hard chat/executor isolation with human-only promotion to immutable
     `cc_task_context_note`; human-approved versioned `KnowledgeEntry`.
     Delivery was M1 → M4 as separate TDD milestones (design
     `08-Implementation-Status.md` §3.107, M1 §3.108, M2–M4 §3.109).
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
     §3.26). The v2 quality report identifies the workload and reconciles
     per-scenario execution/observation coverage; incomplete arms emit null
     rates and fail, and two local 40-task runs reproduced the deterministic
     counts (see §3.38 / `docs/testing.md` §3.28). Live-provider attribution, production query/scale acceptance and
     remote CI remain open. Never auto-mutates permissions, budgets, roles or
     prompts.

See the [innovation and reuse study](docs/innovation-reuse-study.md) for the
competitor evidence, internal module inventory, MIT candidates, and licensing
gates (Multica additional license conditions and CodexHost LGPL-3.0 remain
design references only and are excluded from Apache-2.0 modules). Governed
Phase 7 write surfaces (runtime dependencies, workspace policy governance &
owner-approved organizational-learning proposals, non-authoritative team matrix,
cross-harness handoff checkpoints, and read-only IDE multi-panel workbench)
landed at source/test level on 2026-12-06 while preserving all nine invariants
and excluding autonomous privilege/budget/prompt mutation.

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

1. **Partially superseded for desktop by [ADR-0037](docs/adr/0037-desktop-client-architecture.md)**: Web/PWA remains the primary management workbench ([ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md)), while zero-dependency Go native desktop host `cmd/cc-desktop` (Orca-style 3-pane ADE workbench, read-only Git diff inspector, isolated task group chat, execution cancel/re-confirmation, verified artifact preview, revision/reassign/handoff, multi-profile management with device revocation, stdin-only macOS Keychain / Linux Secret Service adapters with `0600` AES-256-GCM fallback, single-instance/deep-link/install/uninstall/deterministic unsigned packaging, and ARIA/keyboard focus hardening with headless Chromium/Edge acceptance) and `clients/desktop` are delivered sharing `/v1/` APIs and permission model; `clients/mobile` remains a lightweight zero-dependency TypeScript delivery/deep-link skeleton (`3/3` + `tsc`). Cross-OS desktop code signing, notarization, auto-update, live macOS/Linux keyring daemon interop, and physical screen-reader acceptance remain release gates.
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
   navigation did not complete.
   Before rendering, the same required CI parser-validation step now runs
   the archive CLI integration and checks all four named scenario results,
   including a no-tests/skip rejection contract. Existing viewport evidence
   and the browser ZIP remain unchanged (`docs/testing.md` §3.45).
   The observability panel now independently represents pending, failed,
   empty-success, and populated-success metric/trace reads (two additional
   regression tests; 70/70 frontend tests pass, see `docs/testing.md` §3.15).
   Replay now binds displayed results and errors to the current query, with
   accessible invalid-cursor feedback (72/72 frontend tests pass, see
   `docs/testing.md` §3.16).
   The attention panel also binds reads to the current query and renders counts
   only after a successful read, distinguishing unknown from genuine zero
   counts (79/79 frontend tests pass, see `docs/testing.md` §3.25).
   The devices panel now independently binds inventory and delivery reads to
   the workspace, current active device and read generation. Unknown/error
   states cannot render stale or falsely empty pointer counts. The synthetic
   browser fixture adds a populated phone and empty tablet, with a two-way
   selection, acknowledgement-button and layout check at each viewport.
   Three new named regressions pass; the current frontend suite passes 91/91
   (including parallel read-only diagnostics work), typecheck and lint
   (`docs/testing.md` §3.37). The new local Chromium attempt started the
   independent session but all three viewports failed at navigation or
   initialization before DOM assertions; no new rendered pass is claimed.
   On 2026-12-03, a fresh frontend run again passed all 72 tests and typecheck;
   two independent local Chromium integration runs built the fixture and
   passed the HTTP preflight, but failed to launch the browser before any
   viewport assertions. The local preview browser connection also timed out.
   See `docs/testing.md` §3.8. The target-branch browser workflow ran but
   failed at checkout before the viewport assertions (`docs/testing.md`
   §3.27). The later target-branch browser run `47283958098` at
   `92771bb5` is recorded as successful; the subsequent green Build at
   `b88b934a` did not trigger browser acceptance because of its path filter
   (`docs/testing.md` §3.34). SDK and browser workflows now have unfiltered
   push/PR triggers and preserve manual verification; the trigger and
   evidence contract passes the local 86-test frontend suite (§3.35).
   The target-main `a329f7d4` browser run `47333365076` passed the extended
   three-viewport test on the same SHA as Build and SDK. Actual runner
   events were independently rechecked by the browser evidence parser
   (`docs/testing.md` §3.39), with the later `af3dd4a0` evidence independently
   rechecked in §3.49. The compact task navigation now moves focus only after
   the selected detail title is committed, restores the same visible card
   on Back to tasks (named graph fallback if filtered), and preserves desktop
   focus. Two new named accessibility regressions and the full 116-test Web
   suite passed; the existing three-viewport browser test includes the
   keyboard round trip. The local Chromium session still failed before DOM
   assertions during navigation/viewport initialization (§3.50). Attention
   pointers now require a fresh generation-bound graph read, focus only the
   requested detail at every width, and fall back to the named graph with
   no substitute selected task or target-detail fetch if the pointer is absent.
   Six new regressions and 122/122 Web tests passed; the extended Chromium
   test compiles and the opt-in stale-pointer fixture builds (§3.51), but no
   new rendered-browser result is claimed. Workspace notification Open project
   now re-reads both catalogs, checks the original workspace and exact
   project, rejects superseded responses, and focuses the named project
   region with the fresh name or an unavailable announcement. Six named
   regressions, 128/128 Web tests, production/fixture builds and the extended
   three-viewport test compilation passed (§3.52). Device delivery now offers
   a named in-app Open task action, using only the current device generation
   and structured IDs. It re-reads the exact workspace/project catalogs and
   task graph, focuses only the confirmed task (or the named unavailable
   region), and never follows the pointer URL or implicitly acknowledges or
   performs a task action. Seven new named regressions and 136/136 Web tests,
   typecheck/lint, isolated production/fixture builds and the expanded
   three-viewport test compilation passed (§3.57), and pushing `8d74c9b1`
   to `agent-organization-os/main` verified all four same-SHA workflows
   (`Build` `47623248277`, `sdk-conformance` `47623248156`, `Command Center
   browser acceptance` `47623248130` including `?staleDelivery=1`, and
   `dependency-audit` `47623248191`) with `openagent.release-metadata/v2`
   `metadata_consistent: true` (`artifact_contents_verified: false`). The installable Web/PWA
   shell now retains the keyboard-focusable single-offer action through pending
   and settled states, announces installation/copy/device-network feedback in
   persistent live regions, and exposes an accessible install guide and
   44-pixel phone address field. Three new named tests (139/139 Web tests in
   total), typecheck/lint and isolated production/fixture builds passed.
   `TokenPanel` MCP audit reads/exports are now bound to the loaded filter
   snapshot via `tokenAuditViewForQuery` with `AbortController` and polite
   loading announcements, and `CapabilityDiagnosticsPanel` aborts in-flight
   conflict checks on unmount or scope change with polite status announcements
   (two new regressions, **141/141** Web tests, typecheck/lint, isolated
   production/fixture builds, `browsertest` compile/vet, and host asset tests
   pass; `docs/testing.md` §3.59).
   The existing matrix now renders the production shell with `appShell=1`
   and synthetic offer/clipboard/connectivity behavior. The local rendered
   attempt again failed before DOM assertions during Chromium navigation or
   viewport initialization, and the unchanged evidence parser rejected it
   (§3.58). New rendered assertions still require matching candidate CI.
   Actual OS installation, physical devices and screen readers remain open).
3. An external third-party connector deployment beyond the repository's own
   out-of-process TLS+SPKI/HMAC interoperability harness
   (`sdk/adapter/cmd/cc-connector`, `TestOutOfProcessRemoteConnectorInterop`).
4. Green CI runs of the configured `.github/workflows/build.yml`
   (`go test -race -timeout 30m -count=1 -json ./internal/commandcenter`),
   `.github/workflows/sdk-conformance.yml`, browser acceptance and dependency
   audit jobs on the same candidate SHA of the repository's target branch.
   SDK and browser acceptance run on every push and PR, including
   documentation-only, Web-only and Go-only changes, and support manual
   dispatch. Removing path filters preserves existing feature-branch
   checks and prevents changed-file lists from excluding either gate on the
   target branches or `v*` tags. The dependency audit locally removes both
   push and PR path filters, retaining `main`/`master` push scope, all PRs,
   weekly scans and manual dispatch; its scan steps and read-only permissions
   are unchanged. Build's target-branch/tag filters and upstream-only release
   jobs are unchanged (see `docs/testing.md` §3.35 and §3.43). The new
   configuration ran successfully on target-main `af3dd4a0` (§3.48).
   On the fork's `main` commit `4e104a28f38c…`, the SDK and browser
   workflows failed before testing at checkout, while Build did not trigger
   with its `master`-only push filter. The local fix pins the ten ordinary
   CI validation jobs to checkout v7.0.1 with SHA-256 initialization support
   and covers both `master` and `main` in the Build and dependency-audit
   push filters, leaving the upstream-only release jobs unchanged.
   Local regression passed 81/81 tests and all four workflow structures
   were checked against HEAD (`docs/testing.md` §3.27).
   On 2026-12-04 the Linux race step was strengthened to retain its JSONL as
   `command-center-race-evidence` and require run/pass records for a 28-name
   minimum inventory (the nine invariants, concurrency regressions, quota
   declarations, and all ten MockHarness scenarios). The entire package still
   runs with the same 30-minute test timeout. The existing Windows-only
   real-memory attachment test is reported separately when it skips for the
   documented platform reason; missing required records or incomplete, failed
   or unexpectedly skipped observed results reject the evidence. The CPU/memory
   quota test now checks the existing unsupported-platform contract without dropping the Windows
   assertions. See `docs/testing.md` §3.31 for the gate implementation.
   The Go SDK contract job now also runs the existing eight TypeScript/Python
   conformance scenarios against the actual MCP/A2A handlers on a temporary
   loopback server (`sdk/conformance/runner`). Two local runs each verified
   8/8 scenarios per client, a single task/message, task version 1 and only
   two new domain events; the second client caused no additional domain
   writes. See `docs/testing.md` §3.32. The job uses Node 22/Python 3.12;
   the successful local run used Node 24/Python 3.12. Full Beego host
   acceptance remains separate.
   The first fully green target-`main` Build is recorded at `b88b934a`,
   run `47291310649`, including Linux race, Windows smoke, frontend,
   backend and Go-Linter; SDK conformance `47291310698` and dependency
   audit `47291310691` also succeeded at that revision (§3.34).
   Browser run `47283958098` succeeded at the earlier `92771bb5` SHA.
   Following the unfiltered trigger change (`8d8a621e`) and diagnostics/device fixes, target-`main` candidate `a329f7d4` achieved the first **same-SHA green CI across all four workflows** (`Build` `47333364998`, `Command Center browser acceptance` `47333365076`, `sdk-conformance` `47333365037`, `dependency-audit` `47333365473`; `docs/testing.md` §3.38). Subsequent candidates `fdbe443c` (`FR-014` role template export/import + metadata check) and `d7af78d6` (MCP/SDK/`ccctl` read-only diagnostics + live conformance parity; `Build` `47468575583`, `sdk-conformance` `47468575581`, `Command Center browser acceptance` `47468575720`, `dependency-audit` `47468575552`, `metadata_consistent: true`; `docs/testing.md` §3.41) likewise achieved **all four workflows green on the same SHA**. The later candidate `af3dd4a0` (including schema v31–v32 and exact-archive verification tooling) also passed all four (§3.48), with the actual race, integration and browser runner events subsequently rechecked (§3.49). The new local projection helper and any further changes require fresh candidate CI; original ZIP bytes, physical devices and external runtime acceptance remain open.
   The later target-main `8d74c9b1` also passed all four workflows on the
   exact SHA and attempt 1. The complete REST v2 metadata was independently
   checked, as were the actual job logs (28/28 required race tests, 440 total
   test passes, four archive scenarios and three rendered viewports). Original
   ZIP byte transfer remains unverified despite available remote digests.
   The subsequent local `e8f39dec` candidate matches the content fingerprint
   of its 141-test Web run and production/fixture build; the full Go subset,
   SDK/client tests and ecosystem/loopback checks also completed locally.
   Remote `main` subsequently advanced to `e8f39dec`. SDK `47626132521`
   (including the Python wheel), browser `47626132550` and audit `47626132522`
   succeeded on that SHA; its actual browser runner events were independently
   rechecked for all four archive scenarios and all three viewports, now
   including the PWA shell. Build `47626132467` was still running at the latest
   check. The new SHA requires its own completed four-flow v2 metadata and
   original ZIP byte verification (`docs/testing.md` §3.60).
5. An external production OTLP collector deployment beyond the local
   out-of-process loopback collector verification
   (`TestOutOfProcessOTLPCollectorInterop`).
6. SDK packaging and publication: the TypeScript npm tarball passes an
   offline install/ESM/declaration test (`sdk/typescript/tests/package.test.mjs`)
   and the Python wheel passes offline installation in an independent virtual
   environment (`sdk/python/tests/package_test.py`). Both are configured in
   `.github/workflows/sdk-conformance.yml`; the npm package remains private.
   The latest local regression built one wheel with Python 3.14.7 and
   setuptools 83.0.0, then independently installed and verified it with
   Python 3.14 and 3.12; the Python unit suite passed 36/36 on each runtime.
   The Python CI job now also requires 3.9.25 unit and offline wheel-consumer
   checks on `ubuntu-24.04`, using the unchanged 3.12 build backend rather than
   an older setuptools release. The configured 3.9.25/3.12 job is included
   in the recorded successful target-`main` SDK run at `b88b934a`
   (`docs/testing.md` §3.29, §3.34); the local minimum-version interpreter
   was not available in the earlier regression.
   The Go adapter additionally passes a standalone local-module consumer
   build with an empty module cache and no network resolution
   (`TestExternalGoAdapterConsumerBuildsOffline`). Fresh candidate CI and
   actual npm/PyPI/Go module publication remain open.
7. Independent low-privilege OS user/container isolation for real CLI harnesses,
   actual human login recovery and locked-version compatibility. Process-home
   isolation and synthetic fixtures alone are not sufficient. Retry-attempt
   exemption and task-level subscription limits have v25 source/test evidence;
   real human-controlled quota recovery and deployment acceptance remain open.

See [`internal/commandcenter/README.md`](internal/commandcenter/README.md) for
implemented contracts and [`docs/phase-5-compatibility-report.md`](docs/phase-5-compatibility-report.md)
for the conditional compatibility result.

## Verification snapshot at 2026-12-30

- **Candidate `853e8517` 5/5 green remote CI & `v3`/`v2` 3-ZIP verification (`08-Implementation-Status.md` §3.106, `docs/testing.md` §3.98)**:
  `853e8517c4fcf0942bede567649a6099783f5c7c73d80d7c8295674da714ef2f` on `XuShan-Lyann/Agent-Organization-OS/main` (adding `clients/{shared,desktop,mobile}` parity + 10-scenario `clients/conformance`, zero-skip `cmd/cc-desktop` Chromium JSONL CI gate with 6 named browser subtests, and `safeSQLiteDriver` eliminating `modernc.org/sqlite` `interruptOnDone` `(*Rows).awaitDone` nil-pointer panic / dropped writes) passed all five `push` workflows at attempt `1`: `Build` (`52733385760`), `sdk-conformance` (`52733385574`, `go-contract` `163208286701` `Google Chrome 159.0.8154.58` `Desktop browser acceptance: required_passed: 14, passed: 33`), `Command Center browser acceptance` (`52733385570`), `dependency-audit` (`52733385878`), and `Command Center Linux isolation` (`52733385616`). Both `openagent.release-metadata/v3` (`--artifacts-dir`) and `openagent.release-evidence/v2` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` (`28/28` required, **`560`** total PASS, `command-center-race-evidence` `18233744751`, `43152` B, `sha256:7d814401b63790d89b76c01d53da4c890efd60769b6b2f647013b1abbf7e0f66`), Chromium `[390, 768, 1280]` (`command-center-browser-evidence` `18233796325`, `992` B, `sha256:72931dd58d1f5d64f305267dbb88c0caddeff1a9fd7f6581637c4c393f040b66`), and all 3 real Linux isolation tests (`command-center-linux-isolation-evidence` `18233084859`, `1117` B, `sha256:9a78c488543df9e3af4255a098ebf05f63bbc4b0cff36d5d5c4c215e27a7c7d0`, 0 skips). External hardware/production gates remain open.

- **Candidate `a7f4d24f` 5/5 green remote CI & `v3`/`v2` 3-ZIP verification (`08-Implementation-Status.md` §3.105, `docs/testing.md` §3.97)**:
  `a7f4d24fb7950c115e7f9c653e13ee8a45eb0fed924bf2947de0a0d84217495a` on `XuShan-Lyann/Agent-Organization-OS/main` (completing `cmd/cc-desktop` tracks 1–4 following verified desktop milestones `e863089d`, `d20fca4f`, and `544dbdd9`: ADE governance/artifact preview closure, multi-profile management & macOS/Linux native vaults, single-instance/deep-link/install/deterministic unsigned packaging, and ARIA/keyboard focus hardening + headless Edge/Chromium rendered a11y suite) passed all five `push` workflows at attempt `1`: `Build` (`52677266552`), `sdk-conformance` (`52677266384`, `go-contract` `ok github.com/the-open-agent/openagent/cmd/cc-desktop 12.527s` — non-`-v` CI invocation), `Command Center browser acceptance` (`52677266487`), `dependency-audit` (`52677266427`), and `Command Center Linux isolation` (`52677266360`). Both `openagent.release-metadata/v3` (`--artifacts-dir`) and `openagent.release-evidence/v2` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` (`28/28` required, `555` total PASS, `command-center-race-evidence` `18210693636`, `42620` B), Chromium `[390, 768, 1280]` (`command-center-browser-evidence` `18208999742`, `1027` B), and all 3 real Linux isolation tests (`command-center-linux-isolation-evidence` `18210381233`, `1104` B, 0 skips). External hardware/production gates remain open.

## Verification snapshot at 2026-12-29

- **Candidate `7246ca13` 5/5 green remote CI & `v3`/`v2` 3-ZIP verification (`08-Implementation-Status.md` §3.101, `docs/testing.md` §3.93)**:
  `7246ca13c035b33381774282449e2760ebd397a00748a5b116ad2e7d893d36f2` on `XuShan-Lyann/Agent-Organization-OS/main` (covering schema v37–v38, `ADR-0037` native desktop `cmd/cc-desktop` Orca 3-pane ADE + isolated task group chat, P0-1..P0-4, P1-1..P1-5, verifier `A+1` reservation & execution fence, SHA-256 Git version lookup, and license header test isolation) passed all five `push` workflows at attempt `1`: `Build` (`52224041549`), `sdk-conformance` (`52224041412`), `Command Center browser acceptance` (`52224041528`), `dependency-audit` (`52224041490`, plus weekly `schedule` `52283503795`), and `Command Center Linux isolation` (`52224041501`). Both `openagent.release-metadata/v3` (`--artifacts-dir`) and `openagent.release-evidence/v2` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` (`28/28` required, `555` total PASS, `command-center-race-evidence` `18022097406`), Chromium `[390, 768, 1280]` (`command-center-browser-evidence` `18021581365`), and all 3 real Linux isolation tests (`command-center-linux-isolation-evidence` `18020618691`, 0 skips). External hardware/production gates remain open.

- **Local v38 P0 verification, 2026-12-27**. [Development order and follow-up](docs/p0-fix-development-order.md) records the termination, cancellation receipt, desktop selection and migration checks on the working tree based on `968a2be8`. See [implementation status](08-Implementation-Status.md) §3.96 and [test results](docs/testing.md) §3.87. Remote results below apply to their named commits.
- **Candidate `3a605210` 5/5 green remote CI & `v3`/`v2` 3-ZIP verification (`08-Implementation-Status.md` §3.89, `docs/testing.md` §3.80)**:
  Pushing `3a6052109baeb8c3a103d2c8cb94ad033a4f7563bb9820b566d95c4ee3f36b3c` (built on `[upstream-touch]` `8c927a55`) to `XuShan-Lyann/Agent-Organization-OS/main` passed all five workflows at attempt `1`: `Build` (`51891042818`), `sdk-conformance` (`51891042789`), `Command Center browser acceptance` (`51891042783`), `dependency-audit` (`51891042773`), and `Command Center Linux isolation` (`51891042821`). Both `openagent.release-metadata/v3` (`--artifacts-dir`) and `openagent.release-evidence/v2` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` (`28/28` required, `489` total PASS), Chromium `[390, 768, 1280]`, and all 3 real Linux isolation tests (`command-center-linux-isolation-evidence` `17889935872`, 0 skips). External hardware/production gates remain open: multi-host production SSH, live vendor CLI login recovery, physical-device screen readers, external OTLP/Connector deployment, live-provider benchmark, and formal npm/PyPI/Go module publication.
- **CVE remediation, 5-workflow release evidence (`v3`/`v2`) & full local regression (`8c927a55`, `08-Implementation-Status.md` §3.88, `docs/testing.md` §3.79)**:
  Upgraded `golang.org/x/net` (`v0.62.0 -> v0.65.0`), `github.com/gobwas/ws` (`v1.5.0 -> v1.6.1`), and transitive `golang.org/x/*` patches under `GOTOOLCHAIN=go1.26.12` (keeping `go 1.26.0`, no `toolchain` pin), added `check-latest: true` to all 8 `actions/setup-go` steps across all 5 workflows, regenerated the license matrix (`184 modules, 0 unknown`), and verified `govulncheck v1.10.0` (`go1.26.12`, DB `2026-12-16T21:59:06Z`) returns `gate: PASS` (only the 3 allowlisted `github.com/beego/beego v1.12.14` OSVs; 0 imported-only, 0 module-only). Upgraded release verification to `openagent.release-metadata/v3` (5 workflows, 3 artifacts) and `openagent.release-evidence/v2` with the new fail-closed `web/scripts/check-command-center-linux-isolation-evidence.mjs` validator wired into `command-center-linux-isolation.yml`. Compacted `AGENTS.md` to 16,032 bytes (<24 KB) and completed all remaining status table rows. Full local checks passed: Go `-tags skipCi` (`930 PASS / 0 FAIL / 31 pkg ok / 1 SKIP`), interop (`RemoteConnector`, `OTLPCollector`), Edge 3-viewport (`21.01s`), Web (`161/161` + build), desktop/mobile (`2/2` each), TS SDK (`25/25` + tarball), Python SDK (`38/38` + 3.12 wheel), `sdk/adapter`, and live loopback conformance (`8+8`, `idempotent: true`). Remote 5-workflow CI run and 3-ZIP verification pending push.

## Verification snapshot at 2026-12-12

- **Candidate `0fd57c31` / tag `v0.3` remote CI, raw ZIP evidence & real Linux OpenSSH `SIGKILL` escalation (`docs/testing.md` §3.78)**:
  Added fail-closed SSH process-group termination re-confirmation (`Store.confirmSSHTermination`, preserving `.cc-exec-<id>.pid` on unconfirmed exits and running `kill -KILL -pgid` / `kill -0` / isolated-stdout challenge verification before clearing `termination_unconfirmed`). Pushing `0fd57c31529800625aec973420f39f8b8fcfc94be38efe9384fa9b3d930cdbd0` to `XuShan-Lyann/Agent-Organization-OS/main` and annotated tag `v0.3` passed `Build` (`main` `48946517526`, `v0.3` `48946517432`), `sdk-conformance` (`48946517472`, `48946517420`), `Command Center browser acceptance` (`48946517442`, `48946517485`), and `Command Center Linux isolation` (`48946517482`, `48946517507`) at attempt `1`. Downloaded `main` ZIP artifacts matched GitHub SHA-256 digests and passed local parsers (`command-center-race-evidence` `16604832324`: `28/28` required, `489` total PASS; `command-center-browser-evidence` `16605156260`: `[390, 768, 1280]` PASS; `command-center-linux-isolation-evidence` `16605330973`: `TestRealDockerContainerIsolationAndCancellation` `3.62s`, `TestRealOpenSSHUserCertAndProcessGroupCancellation` `0.75s` including `spawn-trap-term` `SIGKILL` unblock, `TestRealLinuxOSUserIsolationAndCancellation` `0.20s`, 0 skips). However, `main` `dependency-audit` (`48946517515`) failed with `7 blocking` un-allowlisted reachable CVEs disclosed on `2026-12-11` (`GO-2026-7037`, `GO-2026-7039`, `GO-2026-7049`, `GO-2026-7051`, `GO-2026-7052` fixed in Go `v1.26.12` and `golang.org/x/net v0.64.0`), so `f4983869` remains the latest 5/5 green baseline until the toolchain/dependency upgrade.
- **Candidate `f4983869` 5-workflow CI, raw ZIP evidence & OCI termination re-confirmation (`docs/testing.md` §3.76)**:
  Added fail-closed OCI daemon termination re-confirmation (`Store.confirmContainerTermination`, running `rm -f`, `ps -a`, and `inspect --type container` in an isolated environment on subsequent `CancelExecution` calls while keeping initial running cancellations `termination_unconfirmed: true`) so operators can safely release fenced container tasks after verifying container removal. Pushing `f4983869be95ad4bcf10ac17c8fe86d1003df1b67ea86ae775543327a044000f` to `XuShan-Lyann/Agent-Organization-OS/main` passed all five `push` workflows at attempt `1`: `Build` (`47795025781`), `sdk-conformance` (`47795025909`), `Command Center browser acceptance` (`47795026109`), `dependency-audit` (`47795025997`), and `Command Center Linux isolation` (`47795026094`). Both `openagent.release-metadata/v2` (`--artifacts-dir`) and `openagent.release-evidence/v1` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` `internal/commandcenter` `28/28` required and `488` total passes and Chromium `[390, 768, 1280]` viewport acceptance; `command-center-linux-isolation-evidence` (`16048493415`, verified SHA-256) passed `TestRealDockerContainerIsolationAndCancellation` (`3.07s`, including real `dockerd` fence release and follow-up execution), `TestRealOpenSSHUserCertAndProcessGroupCancellation` (`0.67s`), and `TestRealLinuxOSUserIsolationAndCancellation` (`0.31s`) with 0 skips. Production multi-host SSH, real CLI login recovery, physical-device a11y, external OTLP/Connector, live-provider benchmark, and package publication remain open release gates.
- **Candidate `6be6c3f5` 5-workflow CI, raw ZIP evidence & full real Linux Docker/`IsolationOSUser`/OpenSSH isolation (`docs/testing.md` §3.75)**:
  Fixed ephemeral `runtime_home` ownership/permissions for `IsolationOSUser` and `IsolationContainer` (`prepareIsolatedRuntimeHomeOwnership`, keeping outer container parent `0o700`), fixed `applyOSUserIsolation` (`Groups: []uint32{}, NoSetGroups: false` so Go invokes `setgroups(0, NULL)` to drop inherited root supplementary groups), and added real Linux `IsolationOSUser` kernel testing (`TestRealLinuxOSUserIsolationAndCancellation`) alongside Docker/`sshd` in `internal/commandcenter/isolationtest` (`Command Center Linux isolation`). Pushing `6be6c3f533db5e192ffa1fa301ae09c0921577c3fa369a0bb1d897aa342b8be8` to `XuShan-Lyann/Agent-Organization-OS/main` passed all five `push` workflows at attempt `1`: `Build` (`47790389753`), `sdk-conformance` (`47790389815`), `Command Center browser acceptance` (`47790389707`), `dependency-audit` (`47790389848`), and `Command Center Linux isolation` (`47790389865`). Both `openagent.release-metadata/v2` (`--artifacts-dir`) and `openagent.release-evidence/v1` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` `internal/commandcenter` `28/28` required and `487` total passes and Chromium `[390, 768, 1280]` viewport acceptance; `command-center-linux-isolation-evidence` (`16045822898`, verified SHA-256) passed `TestRealDockerContainerIsolationAndCancellation` (`3.62s`), `TestRealOpenSSHUserCertAndProcessGroupCancellation` (`0.59s`), and `TestRealLinuxOSUserIsolationAndCancellation` (`0.29s` via `sudo`, `GROUPS=0`, `EACCES` on root-only file, `-pgid` `ESRCH` cancellation) with 0 skips. Production multi-host SSH, real CLI login recovery, physical-device a11y, external OTLP/Connector, live-provider benchmark, and package publication remain open release gates.
- **Candidate `94adc877` 5-workflow CI, raw ZIP evidence & real Linux Docker/OpenSSH isolation (`docs/testing.md` §3.74)**:
  Pushing `94adc877af156cc674f0a2a66afd1e4b4ab27f67e157cce6612b9702248c8ea4` (covering FR-051 OCI named cleanup `4b36e3be`, 3-viewport `termination_unconfirmed` checks, and real Linux integration suite `internal/commandcenter/isolationtest`) to `XuShan-Lyann/Agent-Organization-OS/main` passed all five `push` workflows at attempt `1`: `Build` (`47786372561`), `sdk-conformance` (`47786372783`), `Command Center browser acceptance` (`47786372641`), `dependency-audit` (`47786372793`), and `Command Center Linux isolation` (`47786372938`). `openagent.release-metadata/v2` (`--artifacts-dir`) and `openagent.release-evidence/v1` (`tools/ccrelease-evidence`) passed on exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` `internal/commandcenter` `28/28` required and `486` total passes and Chromium `[390, 768, 1280]` viewport acceptance; `command-center-linux-isolation-evidence` (`16045520028`, verified SHA-256) passed both `TestRealDockerContainerIsolationAndCancellation` (`7.11s` against real `dockerd`) and `TestRealOpenSSHUserCertAndProcessGroupCancellation` (`0.41s` against real `/usr/sbin/sshd`, 0 skips). Host `IsolationOSUser` UID drop, multi-host production SSH, real CLI login recovery, physical-device a11y, external OTLP/Connector, live-provider benchmark, and package publication remain open release gates.
- **Candidate `b626b26a` same-SHA 4-workflow CI & raw ZIP evidence (`docs/testing.md` §3.72)**:
  Pushing `b626b26aa53836663bb802e5fa9d9ae983465df2157681999da37df8f3213d39` (schema v36, `termination_unconfirmed`, FR-051 SSH certificate/container hardening, and Phase 7 MCP/SDK/`ccctl` parity) to `XuShan-Lyann/Agent-Organization-OS/main` passed all four `push` workflows (`Build` `47777629737` attempt `1`, `sdk-conformance` `47777629726` attempt `2`, `Command Center browser acceptance` `47777629834` attempt `1`, `dependency-audit` `47777629709` attempt `1`). Both `check-command-center-release-metadata.mjs --artifacts-dir` (`openagent.release-metadata/v2`) and `go run ./tools/ccrelease-evidence` (`openagent.release-evidence/v1`) passed on the exact downloaded ZIP bytes (`metadata_consistent: true`, `artifact_contents_verified: true`, `runner_evidence_verified: true`, `input_authenticity_verified: false`), confirming Linux `-race` `internal/commandcenter` `28/28` required and `485` total passes (1 Windows-only skip) and Chromium `[390, 768, 1280]` viewport acceptance. Real Linux container daemon/OS UID/SSH host integration, physical-device a11y, external OTLP/Connector deployment, live-provider benchmark, and package publication remain open release gates.
- **Governance & notification panel accessibility & ecosystem checks (`docs/testing.md` §3.56)**:
  Aligned decorative `aria-hidden="true"` icons and `role="status" aria-live="polite"` loading
  announcements across `MessageGovernancePanel`, `LiveProject`, `WebhookPanel`, `TokenPanel`,
  `WorkspaceRolesPanel`, and `NotificationPanel`; Web passes **129/129** tests, `typecheck`/`lint`,
  and isolated production Vite build (`22.37s`), alongside current checks for `skills/registry.json` (54),
  dependency license matrix (184), team templates (3), and loopback `sdk/conformance/runner` (`8+8`, `idempotent:true`).
- **Verifier `AdapterCheck` `execution.start` policy enforcement (`docs/testing.md` §3.55)**:
  `VerifyTask` (`internal/commandcenter/verifier.go`) now evaluates `PolicyActionExecutionStart`
  against task budget, adapter kind, deny, and cross-replica rate quota before
  launching external `AdapterCheck` processes and commits `precheck` unconditionally
  so rate quotas persist for non-subscription adapters (`TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy`,
  `13/13 PASS`, plus full Go `build`/`vet`/`unsafeptr`/`-tags skipCi` regression with
  `internal/commandcenter` `129.434s`). Pushing `03a37bd4` to `agent-organization-os/main`
  verified `Command Center browser acceptance` (`47604313022`), `sdk-conformance`
  (`47604313043`), and `dependency-audit` (`47604313024`) as `success` (`Build` `47604313026`
  still `in_progress` at latest check).
- **Draft edit/publish policy re-validation (`docs/testing.md` §3.54)**:
  `EditDraftTask` and `PublishDraftTask` now re-check `PolicyActionTaskCreate`
  (`deny` and `MaxBudgetCents`, using `PolicyEvalContext.SkipRate` so edits and
  publication do not double-charge creation rate limits), backed by
  `TestDraftEditAndPublishEnforceTaskCreateTenantPolicy` (`6/6 PASS`) and full
  Go `build`/`vet`/`unsafeptr`/`-tags skipCi` regression (`internal/commandcenter`
  `129.137s`). Pushing `37068d37` to `agent-organization-os/main` verified
  `Command Center browser acceptance` (`47602973440`), `sdk-conformance`
  (`47602973538`), and `dependency-audit` (`47602973518`) as `success`; final `Build`
  (`47602973396`) status was not retrieved due to unauthenticated GitHub REST rate limits.
- **Webhook delivery tenant policy enforcement (`docs/testing.md` §3.53)**:
  Based on `2c52a4d0`, `PolicyActionWebhookDeliver` (`webhook.deliver`) is enforced
  in `beginWebhookDelivery` (`enforceWebhookPolicyTx`), checking workspace/tenant
  `deny` and cross-replica `max_rate_per_minute` rules while keeping completed `"ok"`
  idempotent replays unaffected. Targeted 14/14 policy/webhook tests and full Go
  `build`/`vet`/`unsafeptr`/`-tags skipCi` regression passed, and candidate `ed56713f`
  passed all four remote same-SHA workflows on `agent-organization-os/main`
  (`Build` `47599551045`, `sdk-conformance` `47599550862`, `Command Center browser acceptance`
  `47599550854`, `dependency-audit` `47599550891`; `openagent.release-metadata/v2`
  `metadata_consistent: true`, `artifact_contents_verified: false`).
- **Workspace notification navigation (`docs/testing.md` §3.52)**:
  Based on `45eed297`, exact project/workspace catalog reads and one-shot
  accessible destination focus pass **128/128** Web tests, typecheck/lint,
  isolated production and fixture builds, and browser-test compilation.
  Pushing `2c52a4d0` to `agent-organization-os/main` verified `Command Center browser acceptance`
  (`47598409083`, covering `?staleNotification=1` across 390/768/1280 Chromium),
  `sdk-conformance` (`47598409100`), and `dependency-audit` (`47598409140`) as `success`;
  final `Build` (`47598409176`) and `v2` metadata verification could not complete due to
  unauthenticated GitHub REST rate limits.
- **Compact task & attention navigation (`docs/testing.md` §3.50–§3.51)**: Compact task-card focus round-trip plus generation-bound Attention -> Task navigation (graph re-read, one-shot detail focus, and zero-substitute unavailable fallback) pass **122/122** Web tests, `typecheck`/`lint`, isolated production Vite build, `gofmt`, `go build ./...`, `go vet ./...`, `-unsafeptr` vet, full `-tags skipCi` Go package tests, and the four-scenario archive integration test. After pushing `45eed297` to `agent-organization-os/main`, all four same-SHA workflows passed (`Build` `47596442523`, `sdk-conformance` `47596442521`, `Command Center browser acceptance` `47596442637`, `dependency-audit` `47596442610`; `openagent.release-metadata/v2` `metadata_consistent: true`, `artifact_contents_verified: false`), covering Linux 390/768/1280 Chromium rendering of the compact focus and `?staleAttention=1` checks.
- **Latest target-main candidate**: `af3dd4a0` passed all four workflows on the same SHA (`Build` `47531169053`, `sdk-conformance` `47531168983`, `Command Center browser acceptance` `47531169013`, `dependency-audit` `47531169063`; v2 metadata consistent, archive bytes not verified; `docs/testing.md` §3.48). On 2026-12-06 the remote branch was still at this SHA, and actual job-log projections passed all three existing validators (28/28 required race, 437 total passes, one documented platform skip, four archive-integration scenarios and three viewports; §3.49). The two original ZIP transfers still failed. The local projection helper passes 34/34 focused and 114/114 Web tests; it is not yet a new remote candidate. Entries below describe earlier snapshots.
- **Target-main release gates (`docs/testing.md` §3.34–§3.46)**:
  Candidate `d7af78d6` passed all four remote workflows on `agent-organization-os/main` (`Build` `47468575583`, `sdk-conformance` `47468575581`, `Command Center browser acceptance` `47468575720`, `dependency-audit` `47468575552`; `metadata_consistent: true`, `artifact_contents_verified: false`), following `a329f7d4` and `fdbe443c`. Post-`d7af78d6` local additions (`--artifacts-dir` archive SHA-256 verification, full `ccctl` MCP read parity, schema v31 subscription admission ledger, role-template pagination, and recovery-evidence envelope alignment) pass Go (`internal/commandcenter` `107.660s`, `routers` `11.233s`, `sdk/conformance/runner` `0.942s`), Web (`101/101 PASS`, typecheck/lint), TypeScript SDK (`24/24 PASS`, `test:package` `1/1 PASS`), Python SDK (`37/37 OK`), and `go run ./sdk/conformance/runner` (`typescript_steps:8`, `python_steps:8`, `idempotent:true`) and await remote rerun once pushed; physical devices, screen readers, low-privilege OS/CLI/SSH isolation, external Connector/OTLP, and formal package publication remain open.
  The historical v1 verifier matched three runs, nine required jobs and
  two artifacts; local v2 now requires all four runs and ten required jobs
  (22/22 focused tests, 102/102 Web tests passed; §3.42). Rechecked actual
  `d7af78d6` runner JSON event projections with the existing parsers:
  28/28 required race tests, 415 total passes and one explained
  Windows-specific skip; 390/768/1280 browser passes. The dependency-audit
  job confirmed the 184-module license matrix and allowlist gate, not zero
  vulnerabilities. Full live v2 metadata reconciliation requires complete
  REST fields; the available projected response is insufficient. Raw ZIP
  byte/digest and archive evidence verification remain open (local file
  transfer failed), separately from the runner-log projections.
  The subsequent local audit-trigger regression confirms target-branch pushes
  and PRs have no changed-path filters (23/23 focused tests, 103/103 Web tests;
  §3.43); a fresh remote run is still required.
  The offline `go run ./tools/ccrelease-evidence <manifest.json> <artifacts-dir>`
  command verifies metadata, exact archive bytes and both JSONL parsers as
  one report (four synthetic integration scenarios passed; 24/24 evidence and
  104/104 Web tests; §3.44). It cannot authenticate metadata or supply missing
  remote ZIPs; the real archive verification gate remains open.
  The new local browser workflow gate requires the actual four-scenario
  integration JSONL before rendering (29/29 evidence, 109/109 Web tests;
  §3.45). The positive real Go/Node pipeline passed; an intentionally
  excluded integration suite returned Go exit 0 but was rejected by the
  evidence parser. This source change still needs remote validation.
  A fresh regression on the 54-file uncommitted candidate then passed Web
  109/109, production Vite build, TS 24/24 and the pinned 5.7.2 offline npm
  consumer, Python 37/37 on both 3.12.10 and 3.14.7 plus offline wheel
  consumption on both, 8+8 live loopback scenarios, the archive integration
  and all three ecosystem metadata checks. The one observed gofumpt layout
  difference was corrected. Full Go tests/build did not complete in the host
  (module stat-cache access denied); post-format Go tests, local/Linux race,
  browser/device and fresh remote acceptance are still open (§3.46).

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
  §3.6–§3.18. Fresh same-revision remote CI, real-device checks, real CLI/SSH
  OS isolation, external connector/OTLP deployment, and package publication
  remain open release gates.

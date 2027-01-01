# Changelog

All notable changes to this repository are documented here. The format follows
Keep a Changelog; versions are not yet tagged, so changes accumulate under
Unreleased. The upstream baseline is `the-open-agent/openagent` commit
`f2338321f65ad7dd65d0749ad0bd95efa7c2c881`.

## Unreleased — 2026-12-31

### Fixed

- Knowledge revocation now scrubs historical mutation receipts in the same transaction, scoped by tenant, workspace and entry ID, retaining idempotency keys, fingerprints and historical metadata. Schema v43 is a data-only backfill for entries previously revoked under v42 (`9bab0051`).

### Added

- Organization owners can redact knowledge entries without changing their business status (schema v44, `4b73d41a`). Redaction clears the title, body and evidence references in the entry, snapshots and matching command receipts. It preserves the original decision and blocks later transitions, including after a paused workspace resumes. See [the privacy contract](04-Protocol.md#42-知识条目与隐私脱敏).

- ADR-0038 governance milestones M1–M4 (local schema v39 → v42; `08-Implementation-Status.md` §3.108–§3.109, `docs/testing.md` §3.99–§3.100):
  - **M1 budget exhaustion (v39):** derived `budget_exhausted` blocks retry, reassign, claim, start, execution and adapter-backed verification in code; owner-only `IncreaseTaskBudget` (`POST /v1/projects/{project}/tasks/{task}/increase-budget`); archived reservations release only unspent funds (`TestExhaustedBudgetBlocksRetryReassignAndAutoRecovery`, `TestIncreaseTaskBudgetHTTPAndHost`, `TestArchiveReleasesOnlyUnspentReservationsAndPreservesTasks`).
  - **M2 objections (v40):** eighth message type `objection.raise` bound to a decision kind/target/version with required evidence refs, cap of five unredacted objections per task (including resolved ones), zero task side effects, `objection_raised` Attention alert, one final human disposition (`accepted`/`rejected`), `GET .../objections`, MCP `objections.list`, `ccctl objections` (`TestObjectionBindsDecisionWithoutSideEffectsAndCap`, `TestObjectionDispositionRequiresHumanAndIsFinal`, `TestObjectionAttentionAlertAndRedaction`).
  - **M3 context isolation (v41):** chat never enters execution context; human operator/owner promotion to immutable redacted `cc_task_context_note` bound to message id/sequence, redaction propagation to notes and receipts, `GET/POST .../context-notes`, MCP `task_context.list`, `ccctl task-context` (`TestTaskChatIsolationAndContextNotePromotion`, `TestContextNoteHTTPHostAndMCPReadSurface`).
  - **M4 knowledge entries (v42):** versioned `KnowledgeEntry` (`task_summary`/`role_playbook`/`code_convention`) with redacted evidence-bound agent drafts, human owner/reviewer publish/deprecate/revoke, immutable version snapshots, `POST /v1/projects/{project}/knowledge`, `/v1/workspaces/{workspace}/knowledge*`, MCP `knowledge.list`, `ccctl knowledge` (`TestKnowledgeDraftRedactionAndPublicationLifecycle`, `TestKnowledgeSubmissionAndRejectionBoundaries`).
  - Web workbench: task objections/disposition and context-note panels, message "Promote to task context", workspace knowledge panel, `objection.raise` message type and `objection_raised` attention reason; backend contract tests in `web/tests/command-center.test.mjs` (70 at v42, 72 at v44).

## Unreleased — 2026-12-30

### Fixed / Added / Changed

- Verified `853e8517` (`853e8517c4fcf0942bede567649a6099783f5c7c73d80d7c8295674da714ef2f`, completing tracks 1–3 with zero dependency changes) **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` (`08-Implementation-Status.md` §3.106, `docs/testing.md` §3.98): `Build` `52733385760`, `sdk-conformance` `52733385574` (`go-contract` `163208286701` `Google Chrome 159.0.8154.58` `Desktop browser acceptance: required_passed: 14, passed: 33`, `clients/conformance` 10 scenarios `2.657s`, `# pass 42`), `Command Center browser acceptance` `52733385570`, `dependency-audit` `52733385878`, and `Command Center Linux isolation` `52733385616`, with all 3 raw ZIP archives passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`race` `18233744751`: `43152` B / `sha256:7d814401b63790d89b76c01d53da4c890efd60769b6b2f647013b1abbf7e0f66` / `28/28` required / **`560` PASS**; `browser` `18233796325`: `992` B / `sha256:72931dd58d1f5d64f305267dbb88c0caddeff1a9fd7f6581637c4c393f040b66` / `[390, 768, 1280]`; `linux-isolation` `18233084859`: `1117` B / `sha256:9a78c488543df9e3af4255a098ebf05f63bbc4b0cff36d5d5c4c215e27a7c7d0` / 3/3 PASS):
  - `82d024d9`: Added `summarizeTerminationFacts`, `listWorkspaceAgents`, `requestRevision`, objective-only `handoffTaskExecution`/`listHarnessHandoffs`, isolated task group chat & private read cursors, and Bearer-only execution inspection/cancellation across `clients/shared` (`8/8` + `tsc`), `clients/desktop` (`7/7` + `tsc`), and pointer-only `clients/mobile` (`4/4` + `tsc`); expanded `clients/conformance` to **10** live Go loopback scenarios (`secret_leaks=0`).
  - `3715ebd4`: Split `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser` into 6 named subtests, added fail-closed `web/scripts/check-desktop-browser-evidence.mjs` (`42/42` Web evidence tests), and wired the zero-skip JSONL gate into `.github/workflows/sdk-conformance.yml` (preserving the `openagent.release-metadata/v3` step name).
  - `476007d8`: Wrapped `modernc.org/sqlite` in `internal/commandcenter/driver_sqlite.go` (`openSQLiteDB`) to prevent the `interruptOnDone` context-cancel race from returning `(nil, nil)` `driver.Rows` (panicking `database/sql.(*Rows).awaitDone`) or silently skipping `ExecContext` writes; verified by `TestSQLiteQueryAndExecContextCancellationRace` (3× standard, 2× Windows `-race`, full `internal/commandcenter -tags skipCi` `229.449s`).
- Verified `a7f4d24f` (`a7f4d24fb7950c115e7f9c653e13ee8a45eb0fed924bf2947de0a0d84217495a`, completing `cmd/cc-desktop` tracks 1–4) **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` (`08-Implementation-Status.md` §3.105, `docs/testing.md` §3.97): `Build` `52677266552`, `sdk-conformance` `52677266384` (`go-contract` `163022527050` `ok github.com/the-open-agent/openagent/cmd/cc-desktop 12.527s`), `Command Center browser acceptance` `52677266487`, `dependency-audit` `52677266427`, and `Command Center Linux isolation` `52677266360`, with all 3 raw ZIP archives passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`race` `18210693636`: `42620` B / `28/28` required / `555` PASS; `browser` `18208999742`: `1027` B / `[390, 768, 1280]`; `linux-isolation` `18210381233`: `1104` B / 3/3 PASS).

## Unreleased — 2026-12-29

### Fixed / Added / Changed

- Added desktop accessibility hardening and real Chromium/Edge rendered acceptance suite (`cmd/cc-desktop`, zero changes to `internal/commandcenter/*`, `web/`, or dependencies; `08-Implementation-Status.md` §3.105, `docs/testing.md` §3.97):
  - Added skip-link (`#pane-center`), `:focus-visible` outlines, `role="alert"` on `#termination-warning`, `aria-label` on all unlabeled inputs, WAI-ARIA `role="tablist"`/`tabpanel` keyboard navigation (`ArrowLeft`/`ArrowRight`/`Home`/`End`, roving `tabindex`), synced `aria-expanded`/`aria-pressed` states, and cyclic `Tab`/`Shift+Tab` modal focus trapping with `Escape` focus restoration.
  - Added `cmd/cc-desktop/browser_a11y_test.go` (`//go:build !skipCi`, `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`) exercising live loopback `1440x900` 3-pane geometry, zero inline `[style]`, 100% accessible names, `Tab`/`Enter` skip-link, `Ctrl+B` collapse/expand, center mode & split-ratio geometry, keyboard tab preview of verified SHA-256 artifacts, modal focus trap/restoration, `Ctrl+K` command palette, `900x800` responsive vertical stacking, and zero JS/CSP errors (`26/26` JS, `18/18` Go, Windows `-race` `40.037s`).
- Verified `544dbdd9` (with `DefaultInstallDirFor` target-OS separator fix after `aa542646` failed `sdk-conformance` on Linux) **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** (`Build` `52558360150` `run_attempt: 2` after transient `Windows smoke` `database/sql.(*Rows).awaitDone` panic, `sdk-conformance` `52558360156`, `Command Center browser acceptance` `52558360204`, `dependency-audit` `52558360187`, `Command Center Linux isolation` `52558360189`) with all 3 raw ZIP archives passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`race` `18160894479`: `28/28` required / `555` PASS; `browser` `18161170919`: `[390, 768, 1280]`; `linux-isolation` `18158494356`: 3/3 PASS).
- Added single-instance guard, deep-link wakeup, local `install`/`uninstall`, and deterministic unsigned multi-OS release packaging (`cmd/cc-desktop`, zero changes to `internal/commandcenter/*`, `web/`, or dependencies; `08-Implementation-Status.md` §3.104, `docs/testing.md` §3.96):
  - Added `0600` `instance.json` discovery with literal-loopback pre-dial validation, browser-isolated `/api/instance` and `/api/instance/shutdown` endpoints (rejecting `Origin`/`Sec-Fetch-Site` and verifying `X-Desktop-Instance-Token` in constant time), zero-token `doctor` reporting, safe `?project=<id>&task=<id>` deep-link validation on both host and renderer, and `open`/`stop` subcommands reusing a healthy running companion.
  - Added user-scoped atomic `install`/`uninstall` (`openagent.desktop-install/v1`, running-instance refusal unless `-stop-running`, `os.SameFile` self-install safety, preserving unrelated files and `configDir` by default) and `package` emitting byte-for-byte deterministic `.zip`/`.tar.gz` archives (`openagent.desktop-package/v1`, explicitly `code_signed: false`, `notarized: false`, `auto_update: false`) plus fail-closed `SHA256SUMS` verification (`-verify-only`). Verified by `TestDesktopSingleInstanceReuseDeepLinkAndShutdown`, `TestDesktopInstallUninstallAndReproducibleReleasePackaging`, `25/25` JS tests, Windows `-race`, and 3-OS build + POSIX `go vet`.
- Verified `d20fca4f` **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` with all 3 raw ZIP archives passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`Build` `52508053455`, `sdk-conformance` `52508053509`, `Command Center browser acceptance` `52508053722`, `dependency-audit` `52508053548`, `Command Center Linux isolation` `52508053636`; `race` `18139044594`: `28/28` required / `555` PASS; `browser` `18139885525`: `[390, 768, 1280]`; `linux-isolation` `18139975368`: 3/3 PASS).
- Added multi-connection profile management and zero-dependency cross-platform native credential vaults (`cmd/cc-desktop`, zero changes to `internal/commandcenter/*`, `web/`, or dependencies; `08-Implementation-Status.md` §3.103, `docs/testing.md` §3.95):
  - Added `active_profile.json` persistence, `POST /api/profile/select` (device-registration-gated switching), `POST /api/profile/delete` (optional idempotent server device revocation and unreferenced vault cleanup), strict cross-profile `credentialRef`/origin isolation in `handleSaveProfile`, saved-profiles UI with dirty-form refresh protection, and `Ctrl+K` quick profile switching.
  - Added stdin-only `macos-keychain` (`/usr/bin/security -i`) and `linux-secret-service` (`secret-tool`) adapters using `oa1_` base64url envelopes, minimal allowlisted environment, stderr fail-closed handling, legacy file-vault fallback/migration cleanup, and automatic `posix-aes256gcm-0600` fallback on headless hosts (`TestCrossPlatformKeyringAdaptersAndFallback`, `TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation`, `23/23` JS tests, Windows `-race`, and 3-OS build + POSIX `go vet`).
- Verified `e863089d` **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` with all 3 raw ZIP archives passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`Build` `52501789670`, `sdk-conformance` `52501789527`, `Command Center browser acceptance` `52501789476`, `dependency-audit` `52501789539`, `Command Center Linux isolation` `52501789567`).
- Completed the native desktop ADE governance and artifact review loop (`cmd/cc-desktop`, zero changes to `internal/commandcenter/*`, `web/`, or dependencies; `08-Implementation-Status.md` §3.102, `docs/testing.md` §3.94):
  - Added `POST /api/executions/cancel` with inline `停止执行` / `重新确认终止` console controls (reusing idempotency keys only on failed retries, issuing fresh keys after settled HTTP 200, and explaining `session`-mode `HostRoutes()` `/executions` exclusion) plus jump action from `#termination-warning`.
  - Added `GET /api/artifacts/content` host-verified SHA-256 read-only artifact preview (UTF-8 redaction, binary detection, and out-of-order response/project-switch fences) in the `Deliverables` tab.
  - Added `Revision`, `Reassign`, and objective-only `Handoff` (`#transfer-modal` with active `workspace_agents`/`adapters`, automatic `control_lease_id` attachment, forbidden `context_text`/`file_snapshot`/`agent_claim_in_objective` rejection, and `409 execution_busy` `hint` surfacing), verified by `TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback`, `20/20` JS tests, and Windows `-race`.
- Verified candidate `7246ca13` (`7246ca13c035b33381774282449e2760ebd397a00748a5b116ad2e7d893d36f2`) **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` (`08-Implementation-Status.md` §3.101, `docs/testing.md` §3.93): `Build` `52224041549`, `sdk-conformance` `52224041412`, `Command Center browser acceptance` `52224041528`, `dependency-audit` `52224041490` (plus weekly `schedule` `52283503795`), and `Command Center Linux isolation` `52224041501`, with all 3 raw ZIP artifacts passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`race` `18022097406`: `28/28` required, `555` PASS; `browser` `18021581365`: `[390, 768, 1280]`; `linux-isolation` `18020618691`: 3/3 real Docker/OpenSSH/OSUser tests, 0 skips).
- Fixed verifier concurrent duplicate execution and remaining live-execution fence (`13e1d5b5`): Phase 1 of `VerifyTask` now persists `{"pending_verification_id":"<id>"}` in `cc_command` before running `AdapterCheck`, coalescing concurrent same-key requests in-process and failing closed with `409 conflict` on payload mismatches, interruptions, or crash recovery; fenced `VerifyTask` with `stageLocalTerminations` + `requireTaskExecutionIdle`.
- Added SHA-256 Git version lookup fallback in `util` (`[upstream-touch]` `6e68aef1`) and isolated `TestUpdateAllHeaders` to temporary directories (`[upstream-touch]` `387675a5`).
- Delivered Orca-style three-pane native desktop ADE workbench with read-only Git worktree/diff inspector (`968a2be8`), native desktop isolated task group chat rooms with 7 structured collaboration message types and read cursors (`908f5a23`, `06775a0f`), schema v38 P0-1..P0-4 fixes (`44e33ba5`, `93a4a0c3`, `cb8164d4`), and P1-1..P1-5 fixes (`cbe77480`, `a2fee365`, `73501b72`, `8077a5f5`, `a3c2b526`).

## Unreleased — 2026-12-26

### Fixed / Added / Changed

- Delivered zero-new-dependency shared surface client capabilities (`clients/shared`, `clients/desktop`, `clients/mobile`, `clients/conformance`, commit `2643da48`) and native desktop client architecture ([ADR-0037](docs/adr/0037-desktop-client-architecture.md), partially superseding [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) for desktop):
  - `clients/shared`: `SecretStorageBridge` / `InMemorySecretStorage` with redacted serialization, dual `"bearer"` (`NewHTTPHandler`) and `"session"` (`NewHostHTTPHandler` `/api/command-center` with `Origin` + `X-Command-Center-Organization`, forbidding `Authorization`) auth modes, cursor-resumable WebSocket `/stream` (`connectProjectEventStream`) with `event_id` deduplication and `1008` permanent revocation halt, 4 MiB response cap, fail-closed `TaskFactModel` and `getIDEWorkspace` (`FR-005`), and 1-to-1 governed human triage commands carrying `Idempotency-Key` and optimistic `version` (fixed missing `Idempotency-Key` on `registerDevice`/`revokeDevice` caught by live Go loopback conformance).
  - `clients/desktop`: non-secret profile validator (`validateDesktopProfile`, rejecting forbidden secret fields and `ccpat_` literals), strict same-origin navigation guard (`resolveAllowedWorkbenchUrl`), workspace companion helpers (`validateLocalWorkspacePath`, env-only `buildGovernedCcctlInvocation`, `redactSecretOutput`), `DesktopShell.fromProfile`, `openDeliveryPointer`, and deduplicated `startLiveAttentionWatcher`.
  - `cmd/cc-desktop`: literal-loopback-only Go desktop companion host hardened with exact `Host`, strict CSP, `Origin`, and constant-time `X-CSRF-Token`, Windows DPAPI (`CryptProtectData` / `CRYPTPROTECT_UI_FORBIDDEN`) and POSIX `0600` AES-256-GCM credential vaults, isolated Edge/Chrome/Chromium `--app=` window launcher, background Gorilla WebSocket `/stream` watcher halting permanently on `1008`, 1-to-1 `/v1/` triage proxy, read-only local workspace metadata inspector, and in-process `commandcenter.RunCLI` `ccctl` diagnostic bridge with output redaction.
  - Wired `clients/{shared,desktop,mobile}` unit tests + TypeScript typecheck, `clients/conformance`, and `cmd/cc-desktop` into `.github/workflows/sdk-conformance.yml`, `web/scripts/check-command-center-release-metadata.mjs`, `web/tests/command-center-browser-evidence.test.mjs`, and `tools/ccrelease-evidence/cli_integration_test.go`. Zero new Go or npm dependencies added.
- Verified `3a605210` (`3a6052109baeb8c3a103d2c8cb94ad033a4f7563bb9820b566d95c4ee3f36b3c`) **5/5 green on `XuShan-Lyann/Agent-Organization-OS/main`** at attempt `1` (`08-Implementation-Status.md` §3.89, `docs/testing.md` §3.80): `Build` `51891042818`, `sdk-conformance` `51891042789`, `Command Center browser acceptance` `51891042783`, `dependency-audit` `51891042773`, and `Command Center Linux isolation` `51891042821`, with all 3 raw ZIP artifacts passing `openagent.release-metadata/v3` and `openagent.release-evidence/v2` (`race` `17890845060`: `28/28` required, `489` PASS; `browser` `17888599513`: `[390, 768, 1280]`; `linux-isolation` `17889935872`: 3/3 real Docker/OpenSSH/OSUser tests, 0 skips).
- Resolved all blocking Go stdlib and dependency OSVs (`GO-2026-7037`, `GO-2026-7038`, `GO-2026-7039`, `GO-2026-7049`, `GO-2026-7051`, `GO-2026-7052`, `GO-2026-7150`) under `[upstream-touch]` commit `8c927a55` (`08-Implementation-Status.md` §3.88, `docs/testing.md` §3.79):
  - Upgraded `golang.org/x/net` (`v0.62.0 -> v0.65.0`), `github.com/gobwas/ws` (`v1.5.0 -> v1.6.1`), and transitive `golang.org/x/*` patches under `GOTOOLCHAIN=go1.26.12` (keeping `go 1.26.0` unchanged with no `toolchain` pin); regenerated `docs/dependency-license-matrix.{md,json}` (`184 modules, 0 unknown`) and verified `govulncheck v1.10.0` `gate: PASS` (only the 3 allowlisted `github.com/beego/beego` OSVs).
  - Added `check-latest: true` to all 8 `actions/setup-go` steps across all 5 CI workflows so runners resolve fresh `1.26.x` security patches.
- Upgraded release verification across all 5 workflows and 3 raw evidence ZIPs:
  - Added fail-closed `web/scripts/check-command-center-linux-isolation-evidence.mjs` (`--stdin-json` + file args), wired it into `.github/workflows/command-center-linux-isolation.yml` with Node 22, and extended `web/scripts/project-command-center-runner-log.mjs` for `linux-isolation` / `linux-osuser-isolation`.
  - Upgraded `web/scripts/check-command-center-release-metadata.mjs` to `openagent.release-metadata/v3`, `web/scripts/check-command-center-release-integration-evidence.mjs` to 5 scenarios, and `tools/ccrelease-evidence` to `openagent.release-evidence/v2` with exact multi-member ZIP verification and zero disk extraction (`web/tests/command-center-browser-evidence.test.mjs` `39/39 PASS`).
- Compacted `AGENTS.md` to 16,032 bytes (<24 KB rule cap) and completed all 10 remaining capability status rows with verified test names.

## Unreleased — 2026-12-12

### Added / Changed

- Recorded remote CI and SHA-256 raw-artifact verification for commit `0fd57c31` / tag `v0.3` on `XuShan-Lyann/Agent-Organization-OS` (`08-Implementation-Status.md` §3.87, `docs/testing.md` §3.78):
  - `Build` (`48946517526` / `48946517432`), `sdk-conformance` (`48946517472` / `48946517420`), `Command Center browser acceptance` (`48946517442` / `48946517485`), and `Command Center Linux isolation` (`48946517482` / `48946517507`) succeeded on both `main` and `v0.3`, with real Linux `/usr/sbin/sshd` `spawn-trap-term` `SIGKILL` escalation and task unblock passing (`0.75s`) alongside `TestRealDockerContainerIsolationAndCancellation` (`3.62s`) and `TestRealLinuxOSUserIsolationAndCancellation` (`0.20s`), Linux `-race` (`28/28` required, `489` total PASS), and `[390, 768, 1280]` Chromium rendering.
  - `dependency-audit` on `main` (`48946517515`) failed due to 7 newly disclosed un-allowlisted OSVs (`GO-2026-7037`, `GO-2026-7039`, `GO-2026-7049`, `GO-2026-7051`, `GO-2026-7052` fixed in Go `v1.26.12` and `golang.org/x/net v0.64.0`); `f4983869` remains the latest 5/5 green baseline pending dependency/toolchain upgrade.

## Unreleased — 2026-12-10

### Added / Changed

- Added fail-closed SSH process-group termination re-confirmation and `SIGKILL` escalation on `CancelExecution` to unblock `termination_unconfirmed` tasks (`08-Implementation-Status.md` §3.86, `docs/testing.md` §3.77):
  - Retained remote `.cc-exec-<id>.pid` (while cleaning the one-time nonce marker and skipping post-exit `cleanupSSHProcessGroup`) when `runSSH` exits with `TerminationUnknown`, added `sshConfirmTerminationCommand` + `Store.confirmSSHTermination` in `internal/commandcenter/runtime_ssh.go`, and wired `!wasRunning` SSH confirmation into `CancelExecution` (`runtime_store.go`) using bounded retry probes (`SIGKILL -pgid`, `kill -0` check, isolated stdout random-challenge verification, and marker cleanup) before setting `termination_confirmed=1`.
  - Added `TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask` in `internal/commandcenter/runtime_ssh_test.go` covering fail-closed rejection (`pid-missing`, `pid-invalid`, `still-alive`, `rm-failed`, `spoof-ok`, `wrong-token`, `missing-secret`), retry confirmation, `TaskFacts`, and follow-up unblock, and extended `TestRealOpenSSHUserCertAndProcessGroupCancellation` in `internal/commandcenter/isolationtest/isolation_linux_test.go` with `spawn-trap-term` `SIGTERM`-ignoring process-group `SIGKILL` escalation checks (`48946517482` real Linux OpenSSH CI verified).

## Unreleased — 2026-12-07

### Added / Changed

- Added fail-closed OCI container termination re-confirmation on `CancelExecution` to unblock `termination_unconfirmed` tasks (`08-Implementation-Status.md` §3.85, `docs/testing.md` §3.76):
  - Added `Store.confirmContainerTermination` in `internal/commandcenter/runtime_container.go` and wired `!wasRunning` container checks into `CancelExecution` (`runtime_store.go`), requiring isolated `rm -f`, empty `ps -a`, and absent `inspect --type container` before setting `termination_confirmed=1` (`TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask`, plus real `dockerd` unblock flow in `TestRealDockerContainerIsolationAndCancellation`, `f4983869` 5-workflow CI & raw ZIP verified).
- Hardened `FR-051` Unix `IsolationOSUser`/`IsolationContainer` runtime isolation and added real Linux CI verification (`08-Implementation-Status.md` §3.83–§3.84, `docs/testing.md` §3.74–§3.75):
  - Fixed `applyOSUserIsolation` in `internal/commandcenter/runtime_isolation_unix.go` (`Groups: []uint32{}, NoSetGroups: false`) so Go executes `setgroups(0, NULL)` before `setgid`/`setuid` and drops inherited root supplementary groups (`TestApplyOSUserIsolationClearsSupplementaryGroups`).
  - Added `prepareIsolatedRuntimeHomeOwnership` in `cli_isolation.go` and `runtime_isolation_unix.go` so ephemeral `runtime_home` directories are writable by dropped `IsolationOSUser` (`os.Lchown`) and `IsolationContainer` (`home` subdir under `0o700` outer dir, `TestPrepareIsolatedRuntimeHomeContainerAndCleanup`).
  - Added `internal/commandcenter/isolationtest` (`//go:build linux && !skipCi`) and `.github/workflows/command-center-linux-isolation.yml` verifying real `dockerd` container hardening + `docker rm -f`, real `/usr/sbin/sshd` user-cert + `setsid` process-group cancellation, and real kernel `IsolationOSUser` UID/GID/`setgroups(0)` drop + DAC `EACCES` + `-pgid` cancellation (`6be6c3f5` 5-workflow CI & raw ZIP verified).
- Hardened `FR-051` OCI container lifecycle cleanup and extended 3-viewport browser acceptance for `termination_unconfirmed` (`08-Implementation-Status.md` §3.82, `docs/testing.md` §3.73):
  - Added deterministic sanitized `--name cc-exec-<24-hex>` naming (`containerExecutionName`, `validContainerName`) and isolated `<binary> rm -f <name>` forced daemon cleanup (`cleanupContainerExecution`) in `internal/commandcenter/runtime_container.go` and `runtime_local.go` whenever container attachment fails or exits with `TerminationUnknown` (while preserving fail-closed `termination_unconfirmed` fences).
  - Populated `termination_unconfirmed: true` in `web/tests/command-center-responsive-fixture.ts` and asserted its rendered warnings across `390px`/`768px`/`1280px` viewports in `internal/commandcenter/browsertest/responsive_test.go` (`Task details` and `IDE Workspace` `Runtime console`).
- Surfaced schema v36 `termination_unconfirmed` across `TaskFacts`, Web workbench, and TypeScript/Python SDKs (`08-Implementation-Status.md` §3.80, `docs/testing.md` §3.71):
  - Added `TerminationUnconfirmed` (`json:"termination_unconfirmed,omitempty"`) to `HarnessExecutionFact` in `internal/commandcenter/types.go` and `facts.go` (`readHarnessEvents`).
  - Enforced strict boolean validation on `termination_unconfirmed` in `sdk/typescript`, `sdk/python`, and `web/src/backend/CommandCenterBackend.ts`, and rendered accessible `role="status"` warnings in `IDEWorkbenchPanel` (`Runtime console`) and `Dashboard` task details (`Three-tier fact model`).
- Hardened `FR-051` execution-plane security (`08-Implementation-Status.md` §3.79, `docs/testing.md` §3.70):
  - Added OpenSSH user-certificate authentication (`Secret.Certificate`, `DirectorySecretResolver` JSON `certificate` loading, strict `UserCert`/validity-window/principal/key-binding verification in `runtime_ssh.go`, and `[REDACTED:ssh_certificate]` output redaction in `runtime_redaction.go`).
  - Hardened `IsolationContainer` in `runtime_container.go`, `runtime_types.go`, and `cli_contract.go` with `--pids-limit=256`, `CpuRatePercent` → `--cpus` enforcement (including Linux container registration), and fail-closed container binary liveness checks during `CheckAdapterHealth` (`HealthUnhealthy` when removed or denied).
- Aligned Phase 7 read-only governance and IDE projections across MCP, `ccctl` CLI, TypeScript/Python SDKs, and live conformance without schema or write-surface changes (`08-Implementation-Status.md` §3.78, `docs/testing.md` §3.69):
  - Added 5 `ScopeRead` MCP tools in `internal/commandcenter/mcp.go` (`ide_workspace.get`, `team_matrix.get`, `policies.list`, `org_proposals.list`, `harness_handoffs.list`; 21 governed MCP tools total: 19 read, 2 write), strict `decodeToolArgs` unknown-field rejection, `projectGuard` cross-workspace `not_found`/audit isolation, and zero domain events.
  - Added matching `ccctl` subcommands (`ide-workspace`, `team-matrix`, `policies`, `org-proposals`, `harness-handoffs`) in `internal/commandcenter/client.go` (`TestMCPPhase7ReadOnlyToolsAndCLI`).
  - Added fail-closed client methods in `sdk/typescript` (`ideWorkspace`, `teamMatrix`, `policies`, `orgProposals`, `harnessHandoffs`) and `sdk/python` (`ide_workspace`, `team_matrix`, `policies`, `org_proposals`, `harness_handoffs`), validating `side_effects: false`, non-authoritative matrix authority, adapter `credential_ref` absence, and handoff checkpoint snapshot/lease exclusion, and included all 5 tools in `sdk/conformance` (`18` `required_tools`, `8+8` loopback `idempotent: true`).

## Unreleased — 2026-12-06

### Added / Changed

- Bound `TokenPanel` MCP audit views and JSON exports to the loaded query
  generation/filter snapshot (`tokenAuditViewForQuery`, `AbortController`,
  isolated audit errors, polite `Loading MCP audit…` status) and added
  `AbortController` cancellation/scope reset plus polite status announcements
  to `CapabilityDiagnosticsPanel` conflict checks (`docs/testing.md` §3.59;
  two new regressions, **141/141** Web tests, typecheck/lint, isolated
  production/fixture builds, `browsertest` compile/vet, and host asset tests
  pass).
- Retained a stable focusable PWA install action after its single browser
  offer is consumed (`aria-disabled`, guarded handler); added persistent
  installation/copy/device-network live regions, accessible guide disclosure
  and a 44-pixel phone address field. Three new shell regressions bring the
  app suite to 9 and Web suite to 139/139 PASS, with typecheck/lint and isolated
  production/fixture builds. The expanded `?appShell=1` three-viewport
  keyboard checks use synthetic browser/clipboard events; the local rendered
  attempt failed at navigation/initialization before DOM assertions, so fresh
  matching-SHA browser CI remains required (`docs/testing.md` §3.58).
- Added read-only in-app Open task navigation for cross-device delivery
  pointers. Current device-read generations and structured IDs are matched
  through fresh workspace/project catalogs and the task graph; unavailable
  destinations never select a substitute. Opening does not follow the pointer
  URL or acknowledge/approve/take over work. Seven named regressions pass
  (136/136 Web tests), typecheck/lint, isolated production/fixture builds and
  browser-test compilation; `?staleDelivery=1` adds exact focus, fresh-read
  and zero-write checks to the three-viewport matrix, pending rendered CI
  acceptance (`docs/testing.md` §3.57).
- Marked decorative icons (`aria-hidden="true"`) and live loading announcements
  (`role="status" aria-live="polite"`) consistently across governance and
  notification panels (`MessageGovernancePanel`, `LiveProject`, `WebhookPanel`,
  `TokenPanel`, `WorkspaceRolesPanel`, `NotificationPanel` in `web/src/pages/CommandCenterPage.tsx`),
  verified by a new regression test (`web/tests/command-center-a11y.test.mjs`,
  **129/129** Web tests, `typecheck`/`lint`, isolated production Vite build,
  and local skill/dependency/teamtemplate/SDK conformance checks; `docs/testing.md` §3.56).
- Enforced `PolicyActionExecutionStart` (`execution.start`) tenant policies
  (budget ceiling, allowed adapter kinds, deny, and cross-replica rate quota)
  in `VerifyTask` before `AdapterCheck` execution (`internal/commandcenter/verifier.go`),
  committing `precheck` unconditionally after validation so shared rate quotas
  persist even for non-subscription adapters while keeping completed replays
  unaffected (`TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy`, 13/13
  targeted and full `-tags skipCi` Go regression PASS; `docs/testing.md` §3.55).
- Enforced `PolicyActionTaskCreate` (`deny` and `MaxBudgetCents`) during both
  `EditDraftTask` and `PublishDraftTask` before budget reservation via shared
  `evaluateTaskCreatePolicyTx` and `PolicyEvalContext.SkipRate` (`internal/commandcenter/task_draft.go`,
  `policy_engine.go`, `store.go`), preventing draft edits or late policy changes
  from bypassing tenant ceilings while keeping one `task.create` rate charge per
  draft (`TestDraftEditAndPublishEnforceTaskCreateTenantPolicy`, 6/6 targeted and
  full `-tags skipCi` Go regression PASS; `docs/testing.md` §3.54).
- Wired `PolicyActionWebhookDeliver` (`webhook.deliver`) enforcement into
  `beginWebhookDelivery` (`internal/commandcenter/webhook.go`) after
  completed `"ok"` idempotent replay checks, enforcing workspace/tenant
  deny and cross-replica `max_rate_per_minute` policies in-transaction
  before starting or re-arming deliveries (`TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay`,
  14/14 targeted tests and full `-tags skipCi` Go regression PASS;
  `docs/testing.md` §3.53).
- Fixed workspace notification project navigation: fresh workspace/project
  catalogs and generation checks select only the exact in-scope project;
  missing pointers retain an explicit empty selection and focus a named
  project region with an accessible unavailable notice. Six additional
  regressions pass (128/128 Web tests), plus isolated production/fixture
  builds and browser-test compilation. The `?staleNotification=1` opt-in
  fixture extends the required three-viewport keyboard matrix; rendered
  acceptance remains pending (`docs/testing.md` §3.52).
- Added generation-bound Attention -> Task keyboard navigation (`web/src/lib/command-center-attention-navigation.ts`),
  re-reading the project graph before switching to Tasks across all widths,
  focusing only the requested task details on match or the named task graph
  with an accessible live notice without issuing task detail fetches when the
  pointer is missing/stale, and extended the `?staleAttention=1` responsive
  fixture and 390/768/1280 browser matrix checks (Web tests 122/122 PASS;
  browser test compiled and fixture built, rendered acceptance pending;
  `docs/testing.md` §3.51).
- Fixed compact task-card keyboard navigation: focus moves to the committed
  selected detail title, Back to tasks restores the visible selected card
  or falls back to the named dependency graph, and wide layouts preserve
  card focus. Two new accessibility regressions pass (116/116 Web tests);
  the required three-viewport browser test now includes the keyboard round
  trip, with local navigation blocked before DOM checks (`docs/testing.md` §3.50).
- Added an offline, redacting runner-log projector for the existing race,
  archive-integration and browser validators. It rejects interrupted,
  duplicate, incomplete and unexpected package streams without treating
  projected job logs as original ZIPs. Independently rechecked the actual
  `af3dd4a0` runner events (28/28 required race tests, 437 total passes, one
  documented skip, four integration scenarios and three rendered viewports).
  34/34 release-evidence and 114/114 Web tests passed locally; original ZIP
  transfer remains open (`docs/testing.md` §3.49).

## Unreleased — 2026-12-05

### Added / Changed

- Recorded the first same-SHA green CI on `af3dd4a0` (`Build` `47531169053`, `sdk-conformance` `47531168983`, `Command Center browser acceptance` `47531169013`, `dependency-audit` `47531169063`; v2 metadata `metadata_consistent: true`, `artifact_contents_verified: false`) and reconciled schema v32 documentation: `cc_shared_rate_quota`, `cc_tenant_policy` (enforced on `task.create`, `adapter.register`, `execution.start`; no REST/Web admin surface yet), draft task edit/publish, runtime dependency replacement (REST only), OS isolation validation, and `clients/*` TypeScript skeletons (not native apps; scope pending user confirmation against `AGENTS.md` §7). See `08-Implementation-Status.md` §3.57.

- Recorded the current uncommitted-candidate regression: Web/production build, both SDKs and offline consumers, 8+8 loopback, archive integration and ecosystem metadata checks passed; corrected a gofumpt-only struct-literal layout in `facts_test.go`. Full Go/build/race verification remains open due to the local module stat-cache write permission blocker (`docs/testing.md` §3.46).
- Made the browser workflow's required evidence-parser step run the archive CLI integration and verify four exact named Go scenario results before rendering, so missing or skipped tests cannot produce a green gate. Preserved the v2 metadata step name and original browser artifact contract; 29/29 evidence, 109/109 Web tests and actual positive/negative integration evidence passed locally (`docs/testing.md` §3.45).
- Added the offline `tools/ccrelease-evidence` command to bind the complete v2 metadata report, exact ZIP sizes/SHA-256 and the original race/browser JSONL parsers to one release-evidence report without extracting files. Four synthetic cross-process scenarios passed; remote archive authenticity and fresh candidate CI remain open (`docs/testing.md` §3.44).
- Removed changed-path filters from dependency-audit target-branch pushes and PRs so Web/documentation-only candidates receive their own audit run. Retained `main`/`master` push scope, weekly/manual scans and the existing audit gate steps and permissions; 23/23 evidence and 103/103 Web tests passed locally, with remote acceptance pending (`docs/testing.md` §3.43).
- Upgraded release metadata verification to `openagent.release-metadata/v2`: requires the dependency-audit run and mandatory gate steps on the same candidate SHA in addition to Build, SDK and browser; three-run v1 manifests are rejected. Rechecked `d7af78d6` runner logs (28/28 required race tests, 415 total passes, three Chromium viewports and dependency-audit gate steps); raw ZIP transfer and full live v2 metadata remain open (`docs/testing.md` §3.42).
- Verified `d7af78d6` achieving same-SHA green CI across all 4 workflows on `agent-organization-os/main` (`Build` `47468575583`, `sdk-conformance` `47468575581`, `Command Center browser acceptance` `47468575720`, `dependency-audit` `47468575552`) with `metadata_consistent: true` (`08-Implementation-Status.md` §3.50).
- Added offline `--artifacts-dir <dir>` archive byte-size and SHA-256 digest verification to `web/scripts/check-command-center-release-metadata.mjs` (setting `artifact_contents_verified: true` and `verified_from_file: true` only when every required regular archive file matches).
- Completed `ccctl` CLI read parity (`internal/commandcenter/client.go`) across all remaining governed MCP read tools: `deliverables`, `messages`, `replay`, `traces`, `metrics`, and `attention` (`TestCCCTLReadMCPParity`).
- Hardened schema v31 (`cc_subscription_admission` durable reservation/settlement ledger & per-run budget timeout clamping) and `RecoveryEvidencePoint` identity/authority envelopes (`schema_version`, `project_id`, `task_id`, `side_effects`, `authority`, `verification_id`, `reviewer_id`), plus fail-closed `PROTOCOL_VERSION = "1.0"` alignment in `sdk/typescript` and Windows subprocess timing stability in `TestSubscriptionPerTaskCallAndDurationQuotas`.
- Verified `fdbe443c` achieving same-SHA green CI across all 4 workflows on `agent-organization-os/main` (`Build` `47337879550`, `sdk-conformance` `47337879379`, `Command Center browser acceptance` `47337879478`, `dependency-audit` `47337879466`) and reconciled its REST/job/artifact metadata with `check-command-center-release-metadata.mjs` (`metadata_consistent: true`, `artifact_contents_verified: false`; `08-Implementation-Status.md` §3.49).
- Extended read-only governance & diagnostics parity across MCP, `ccctl` CLI, TypeScript SDK, and Python SDK without adding schema tables, write permissions, or state transitions:
  - Added `task.facts`, `capability_stats.get`, and `recovery_evidence.get` read-only (`ScopeRead`) tools in `internal/commandcenter/mcp.go` (16 governed MCP tools total: 14 read, 2 write), inheriting `projectGuard`, human authorization, and zero side effects.
  - Added `facts`, `capability-stats`, and `recovery-evidence` subcommands to `ccctl` (`internal/commandcenter/client.go`).
  - Added fail-closed read-only SDK methods (`taskFacts`/`capabilityStats`/`recoveryEvidence` in `sdk/typescript` and `task_facts`/`capability_stats`/`recovery_evidence` in `sdk/python`), enforced `side_effects: false` / `diagnostic_only_non_authoritative` / forbidden snapshot field guards, and integrated live checks into `sdk/conformance` (`required_tools` + `live.mjs` / `live.py` with zero extra domain events).

## Unreleased — 2026-12-04

### Added / Changed

- Release evidence reconciliation (`08-Implementation-Status.md` §3.48):
  added the offline `check-command-center-release-metadata.mjs` validator
  for full candidate SHA, target repository/branch, latest-attempt jobs,
  successful required steps and matching non-expired artifact metadata.
  Six new tests bring the evidence suite to 20/20. Rechecked the actual
  `a329f7d4` runner event records (28/28 required race tests, 413 total
  passes, three browser viewports) against the original parsers. The
  metadata report never claims raw archive-byte verification.
- Target-branch same-SHA remote CI green record at `a329f7d4` and `FR-014` workspace role template export/import (`08-Implementation-Status.md` §3.47):
  - Recorded `a329f7d4` passing `Build` (`47333364998`, Linux `-race` + `Go-Linter`), `Command Center browser acceptance` (`47333365076`), `sdk-conformance` (`47333365037`), and `dependency-audit` (`47333365473`) on the same candidate SHA.
  - Added `Store.ExportRoleTemplates`, `Store.ImportRoleTemplates` (`RoleTemplateSchema = "openagent.role-templates/v1"`, atomic zero-partial-write validation & idempotency), REST + `HostRoutes()` (`GET /v1/workspaces/{workspace}/role-templates`, `POST .../role-templates/import`), and fail-closed Web client helpers `exportRoleTemplates` / `importRoleTemplates` (`TestRoleTemplateExportImportAndHostRoutes`).
- Increment B MockHarness interruption/cross-harness recovery E2E tests and read-only A/B/C/D HTTP / `HostRoutes()` / Web integration (`08-Implementation-Status.md` §3.45):
  - Added MockHarness E2E recovery tests (`TestMockHarnessCrossHarnessRecoveryPreservesPortableObjectiveReferences`, `TestMockHarnessQuotaDeferralAndCancellationRecoveryBoundaries`) verifying portable objective references across `BindAgentRuntime`/`SwitchAgentRuntime`, single-writer `TakeControl`/`ReleaseControl` lease blocking, rework artifact/review drift, quota deferral retry exemptions, and `cancellation_unknown` boundaries.
  - Exposed five authenticated human-only read-only routes in `http.go` and `HostRoutes()` (`GET /v1/projects/{project}/capability-stats`, `GET /v1/projects/{project}/tasks/{task}/recovery-evidence`, `POST .../recovery-evidence/compare`, `POST .../diagnostics/evidence`, `POST .../diagnostics/conflicts`) with zero DB/state side effects and `authority: "diagnostic_only_non_authoritative"` while keeping `/adapters` excluded.
  - Added fail-closed Web client validators in `web/src/lib/command-center.ts` and `web/src/backend/CommandCenterBackend.ts` plus read-only inspection views (`CapabilityDiagnosticsPanel` and task objective recovery snapshot) in `web/src/pages/CommandCenterPage.tsx`.
- Increment D read-only capability stats & synthetic quality-gate benchmark:
  - Added read-only `Store.ProjectCapabilityStats` (`capability_stats.go`,
    `capability_evidence.go`) aggregating objective task outcomes, SHA-256
    verified artifact bytes, objective verifier records, human reviews, and
    executions while excluding untrusted agent claims and reporting missing
    evidence and small-sample advisories (`TestCapability*` 8/8 PASS).
  - Extended `ccbench` (`benchmark/quality_bench.go`, `quality_observations.go`,
    `-suite quality-gate`, report format `openagent.quality-gate/v2`) with a
    deterministic comparison between `plain_orchestration` and
    `contract_evidence_gates`, `WorkloadDigest`, per-scenario coverage, failed
    and unattempted sample classification, and nullable incomplete rates
    (`TestQualityGateBenchmarkComparison`, `TestQualityObservation*`), preserving
    full backward compatibility for `-suite all`.
- CI workflow compatibility (`08-Implementation-Status.md` §3.37): pinned
  standard CI validation jobs across `build.yml`, `sdk-conformance.yml`,
  `command-center-browser.yml`, and `dependency-audit.yml` to `actions/checkout`
  v7.0.1 (`3d3c42e5aac5ba805825da76410c181273ba90b1`) for SHA-256 repository
  compatibility and expanded `build.yml`/`dependency-audit.yml` push triggers to
  cover both `main` and `master`.
- Linux race acceptance evidence (`08-Implementation-Status.md` §3.40):
  `tools/ccrace-evidence` checks complete, named Go test results and separately
  accounts for the existing Windows-specific memory-attachment skip. The
  Build job retains the JSONL evidence even on ordinary test failure. The
  quota declaration regression now also asserts rejection of unsupported
  CPU caps on non-Windows platforms, while preserving real Windows checks.
  No change to the runtime quota policy or platform governance.
- Cross-language SDK loopback gate (`08-Implementation-Status.md` §3.41):
  `sdk/conformance/runner` executes the existing eight scenarios in both
  TypeScript and Python against the real Go MCP/A2A handlers, verifies
  matching reports and persisted idempotency/event counts, and fails if
  either runtime or scenario result is missing. The dedicated SDK CI job
  now runs the isolated fixture. No external host or real credential is used.
- Schema v28–v30:
  - v28: transactional startup reconciliation (`reconcileBlockedTasksInTx`) for
    historical `blocked` tasks in `active`/`paused` projects and
    `active`/`paused` workspaces under `platform:state-machine` (`m1` fix),
    with deterministic `failure_reason` context and guarded budget/workspace
    table checks.
  - v29: `cc_task.max_rounds` per-task collaboration message round limit
    (1–100, default 100) and `Mock` unattached project message ceiling (500),
    enforced atomically in `SendMessage` (`countActiveTaskMessagesInTx`) and
    exposed in the Web workbench task creation form.
  - v30: workspace-scoped dynamic agent roles (`cc_role`, `cc_agent_role`) with
    goal, tool allowlist (matching both POSIX `path.Base` and OS
    `filepath.Base`), budget ceiling, and input/output term contracts (`FR-012`),
    enforced in `Claim`, `Start`, `ReassignTask`, `beginExecution`,
    `SubmitResult`, and `SendMessage`, with REST, `HostRoutes()`, and Web
    workbench CRUD/binding (`WorkspaceRolesPanel`, `AgentRoleControl`) support.
- FR-052 in-flight execution termination on `DisableAgent`, `DisableAdapter`
  (including active `VerifyTask` adapter checks via `runVerifierPlan`), and
  `UpdateRole(active=false)` (`cancel_execution_test.go`, `agent_role_test.go`),
  plus `platform:state-machine` audit attribution and structured derived
  `failure_reason` for dependency transitions (`M1` fix).
- Global review closure (`M2`, `M3`, `m1`, `m2`, `m4`, `m5`, `m6`):
  - `M2`/`m4`: CI `-race` `-timeout 30m -count=1`; `requireAgentRuntimeMutable`
    blocks runtime/role switching across any active `control_owner`/`control_lease_id`.
  - `M3`: `TestSubscriptionPerTaskCallAndDurationQuotas` deterministically
    validated via synthetic execution settlement (`-count=5`).
  - `m2`: `dependency_gates` and `max_rounds` exposed and validated across MCP
    `task.create`, A2A `POST /v1/a2a/tasks`, Go `Client.CreateCompositeTask`,
    TypeScript SDK, and Python SDK.
  - `m5`: Web workbench (`countCascadeCancelDependents`) warns before
    requesting or forcing cancellation when downstream `blocked` tasks will be
    irreversibly cascade-cancelled.
  - `m6`: `gofmt` alignment across `internal/commandcenter`, `.tmp-*` added to
    `.gitignore`, and obsolete `.tmp-*` scratch files cleaned up.
- `docs/innovation-reuse-study.md`: added competitor/module reuse study and
  proposed Agent Organization OS differentiation framing (collaboration contracts,
  recoverable cross-harness delivery, evidence-informed organization improvement),
  aligned across `01-PRD.md`, `02-Architecture.md`, `03-ADR.md`, `06-Testing.md`,
  `07-Roadmap.md`, `08-Implementation-Status.md`, `ROADMAP.md`, `README.md`, and
  `README_zh.md` as **proposed** research (not approved/shipped features).
- Innovation reuse Increment A (clean-room Apache-2.0 read-only diagnostics, no
  schema/write-surface changes, no third-party dependencies):
  - `internal/teamtemplate/contracts.go`: typed `Produces`/`Consumes` three-state
    boundaries (omitted vs `[]` vs explicit `null`), `DiagnoseContractBoundaries`,
    `DiagnoseReviewBoundaryConflicts`, `DiagnoseAcceptance` specificity check,
    and fail-closed acyclic `ProjectGraph` waves/closures.
  - `internal/commandcenter/evidence_diagnostics.go`: strict integer
    `StrictExitCode`, offline `DiagnoseEvidenceBundle`, and read-only
    `(*Store).DiagnoseTaskEvidence` checking source identity, review protocol/flags,
    acceptance-to-test mapping, objective artifact/verification readiness, and
    stale review detection with `SideEffects: false`.
- Innovation reuse Increment C (clean-room Apache-2.0 read-only Git and
  conflict diagnostics, no `os/exec`, no schema/write-surface changes, no
  third-party dependencies):
  - `internal/commandcenter/conflict_diagnostics.go`: NUL-delimited
    `ParsePorcelainV1Records` (including `R`/`C` origin paths and unmerged XY
    detection), `ReadGitCommonDir` with local/WSL namespace isolation and
    bounded `RepoKeyCache` (512-entry LRU skipping unverified/cancelled lookups),
    strict 40/64-char `IsFullGitObjectID`, offline `DiagnoseWorkspaceConflicts`,
    and read-only `(*Store).DiagnoseProjectConflicts` with `SideEffects: false`.
- Global code review recorded in `CODE_REVIEW_Command_Center_2026-12-02-global.md`
  (no Critical findings; resolved Major and Minor items updated inline with test evidence).
- Release-gate Go-Linter closure (`08-Implementation-Status.md` §3.43): gofumpt
  formatting across 13 Command Center files (`6a726e8a` for 10 files plus
  `b88b934a` for the remaining 3; 48 insertions / 27 deletions), verified with
  the CI-pinned golangci-lint v2.11.4 on a Linux LF checkout
  (`--max-same-issues=0 ./...` → 0 issues). With this push the target `main`
  Build run `47291310649` went fully green for the first time (Linux `-race`
  tests, Windows smoke, Back-end, Front-end, Go-Linter), alongside success for
  `dependency-audit` `47291310691` and `sdk-conformance` `47291310698`. The
  browser acceptance workflow was not re-triggered for this SHA (path filter);
  its latest run `47283958098` on `92771bb5` is still green.
- Same-revision CI acceptance (`08-Implementation-Status.md` §3.44):
  removed path filters from SDK and browser push/PR events, preserving
  feature-branch and manual coverage, existing test commands, timeouts, and
  upstream-only release restrictions. Workflow regressions require both
  unfiltered events, the triggering checkout revision, and fail-closed
  viewport evidence with retained logs (14/14 checks, 86/86 frontend tests).
  A fresh target candidate still needs matching-SHA Build, SDK and browser
  success before the remote gate is closed.
- Device/delivery read feedback (`08-Implementation-Status.md` §3.46):
  separate inventory and delivery query generations suppress stale results
  and errors, distinguish pending/failed/empty/populated reads, and bind
  existing acknowledgement controls to the selected device's settled
  pointers. Three named regressions and the two-device synthetic fixture
  passed; current frontend suite 91/91, typecheck and lint passed. The
  expanded rendered viewport switch checks are not yet verified because
  local browser navigation failed.

## Unreleased — 2026-12-02

### Added

- Schema v22–v27:
  - v22–v24: independent artifact verification (`cc_task_verifier`,
    `cc_verification_record`), read-only three-tier task facts, bounded task
    retries and human reassignment, CLI contract fixtures, process-home
    isolation, authentication/quotas health states, and workspace subscription
    usage controls.
  - v25: per-task cumulative call/duration subscription caps
    (`max_calls_per_task`, `max_duration_ms_per_task`), evidence-backed
    single-use attempt deferral (`quota_deferred`, `deferred_until`,
    `FailTask` rejecting quota/auth errors as business failures), out-of-tx
    adapter slot waiting, `VerifyTask` quota charging, and Web `defer-quota`
    controls.
  - v26: `cc_agent_runtime` workspace-scoped agent runtime allowlists and
    versioned runtime switching (`FR-010`, REST + host allowlist + Web
    `AgentRuntimeSwitch`, keeping `/adapters` excluded from host routes).
  - v27: conditional DAG dependency gates (`cc_dependency.condition`:
    `on_completed`, `on_failed_terminal`, `on_cancelled`, `on_any_terminal`),
    deterministic terminal evaluation, dead-branch auto-cancellation with
    reserved budget release, dead-on-arrival conflict rejection, and Web
    workbench support (`FR-020`).
- Three-protocol model-connection loopback baseline (`benchmark/modelconn/`,
  ADR-0035, `docs/model-connection-baseline.md`), out-of-process remote
  connector (`sdk/adapter/cmd/cc-connector`, `TestOutOfProcessRemoteConnectorInterop`),
  and out-of-process OTLP collector verification (`TestOutOfProcessOTLPCollectorInterop`).
- Phase 5 accessibility hardening, synthetic responsive preview fixture, and
  dedicated `.github/workflows/command-center-browser.yml` with strict
  non-skipped evidence validation (`web/scripts/check-command-center-browser-evidence.mjs`).
- Offline SDK packaging conformance: TypeScript npm tarball build & offline
  consumer test, Python wheel offline venv install test, and Go `sdk/adapter`
  offline external-consumer build test in `.github/workflows/sdk-conformance.yml`.
- Windows/offline regression fixes for read-only OpenClaw SQLite imports,
  Bedrock dry-run accounting, Markdown splitting when tokenizer data is
  unavailable, and fixed-format translated error strings. See `docs/testing.md`
  §3.1.1 for snapshot-specific evidence.

- `08-Implementation-Status.md`: per-requirement implementation status keyed to
  the test that proves it, plus corrected status headers across the design
  documents and ADR-032's verification scope.
- Project and workspace lifecycle admission: versioned `active` / `paused` /
  `archived` / `cancelled` states (schema v20), pause/resume/archive/cancel REST
  routes, drain-safe archive policy and migration coverage. Cancellation is a
  terminal, audit-preserving stop: it cascades non-terminal tasks to `cancelled`,
  releases reserved budget, terminates running executions and rejects new work;
  archived projects inside a cancelled workspace remain archived.
- Cancel semantics documented in `08-Implementation-Status.md` §3.3 and
  `01-PRD.md` FR-001: cancel means "terminate mid-flight and keep the audit",
  distinct from archive's "read-only after normal completion".
- Audit retention (schema v21): `cc_mcp_call` keeps 180 days hot, older rows
  move in 1000-row batches to `cc_mcp_call_archive` with a retained token hint,
  and revoked/expired token metadata is removed after 365 days once no hot audit
  row references it. Retention runs at most once per 24 hours from the MCP call
  path; the migration creates the archive without moving or deleting rows.
- Webhook creator lifecycle: schema v19 stores the creator's host-account
  provenance on `cc_webhook`, backfills it from access-token history, and
  re-checks the account on every delivery so disabling or deleting the creator
  immediately returns 401 instead of accepting new tasks/messages.
- Command Center control plane: organizations, workspaces, projects, task DAG,
  claim leases, versioned state machine, budgets, transactional outbox, audit
  events, structured messages and human review/takeover controls.
- Runtime adapters: local process execution with process-tree termination,
  SSH execution with scoped credential resolution, and an outbound remote
  connector with pinned TLS, HMAC request/response signatures, nonce replay
  protection, idempotent execution and signed recovery.
- Web workbench: task graph, timeline, messages, approvals, manual control,
  replay, observability, attention, token management, webhooks and devices.
- API surface: REST, WebSocket event stream, MCP JSON-RPC tools, A2A composite
  team endpoints, webhooks, CLI, and TypeScript/Python client SDKs.
- Read-only state/session replay with zero side effects, OTLP/JSON trace export,
  cost/resource metrics, attention projection, and cross-device delivery
  pointers with explicit acknowledgement.
- Reproducible `ccbench` control-plane benchmark with sequential, parallel and
  DAG suites; checked-in baseline results and `docs/benchmark-baseline.md`.
- Server-side remote connector SDK (`sdk/adapter`) with manifest negotiation,
  request/response HMAC signing, nonce replay rejection, idempotent execution,
  recovery reads, cancellation and a conformance test against the real client.
- Portable team templates (`openagent.team/v1`) with a strict validator and
  three examples: research delivery, incident response and content review.
- Generated skill registry (`skills/registry.json`, `openagent.skills/v1`) with
  a `-check` mode that rejects a stale index.
- Open-source governance files: `NOTICE`, `ROADMAP.md`, `CHANGELOG.md` and
  `docs/adr/` (ADR-0033 benchmark method, ADR-0034 ecosystem artifact boundary).

### Changed

- Schema advanced through v17: delivery devices/acknowledgements and a rebuilt
  `cc_adapter` table that permits the `remote` kind.
- Access tokens gained rotation, expiry warnings and filtered MCP audit export.
- Frontend workbench gained fail-closed response validators for every new API
  surface; all new calls reuse the same session and workspace permissions.

### Fixed

- Direct `NewHTTPHandler` WebSocket upgrades now enforce a same-origin check by
  default; the host adapter still owns the configured public-origin check.
- REST pagination rejects repeated `after`/`limit` parameters, and JSON command
  bodies reject empty or `null` payloads instead of silently accepting zero
  values.
- Only SQLite UNIQUE violations map to `execution_busy`; FK, CHECK and NOT NULL
  failures are no longer disguised as a busy execution.
- Execution timeout validation compares the second count with the maximum
  before converting it to `time.Duration`, closing an integer-overflow bypass.
- A2A task-create validation now runs before the audit insert, so a rejected
  project id is not persisted in `cc_mcp_call`.
- `CancelExecution` reads the committed row back with a detached bounded
  context, so a client disconnect cannot turn a successful cancellation into an
  error.
- Local adapter registration now records `resolved_root` alongside the declared
  lexical `root`, so a symlinked workspace is displayed honestly without
  changing the program allowlist or execution boundary.
- Webhook delivery retries clear the previous attempt's action, target, error
  and response, and finalization only transitions a row that is still
  `started`; a late writer can no longer overwrite a completed delivery.
- GitHub webhook events are checked against the closed
  `ping`/`issues`/`workflow_run`/`check_run` allowlist before parsing.
- Artifact content upload now rejects cancelled or rejected tasks with
  `lifecycle` instead of accepting late deliverables; stored content remains
  readable as audit evidence.
- Read-only adapter listings hide `health_detail` as well as `credential_ref`,
  so resolver and filesystem diagnostics are not exposed without write access.
- Text validation rejects C0 control characters (except newline, carriage
  return and tab) and DEL; `storeTask` distinguishes a missing row
  (`ErrNotFound`) from an optimistic-version conflict (`ErrConflict`).
- Replay states and the task graph are bounded: `states_truncated` with
  `next_state_after`, and `truncated` with `next_after` for graph pages, so a
  large project cannot force an unbounded snapshot.
- Execution history now returns an `ExecutionPage` envelope with `executions`,
  `next_after` and `truncated`; `after` is the last execution id and `limit` is
  capped at 200. A final page omits `next_after`.
- The workbench marks the previous token revoked and records its grace deadline
  immediately after rotation, then re-reads the server clock.
- TypeScript and Python SDKs classify 501 as a non-retryable runtime failure,
  cap response bodies at 4 MiB with an explicit error, and reject URL userinfo
  and non-loopback plaintext HTTP. The Go client has the same response-size and
  URL checks.
- The workbench rejects malformed event envelopes (protocol, sequence, ids,
  actor, type, task id/version and state), failing closed instead of feeding
  them into the state machine.
- Latest-execution selection now uses `created_at DESC, rowid DESC`, preventing
  a same-second retry from surfacing a stale failure alert.
- Local adapter registration now persists `memory_limit_bytes`; previously the
  validated quota was dropped from the stored config, so the Windows Job Object
  cap was never applied.
- SDK tests normalize fixture header casing so deprecation callbacks fire
  consistently.
- Remote connector test signing uses the full request URI, matching the server
  canonical string.

### Security

- Credentials are resolved per call through a scoped `SecretResolver`; tokens
  are never persisted in task, event or audit records.
- Local and SSH output passes through deterministic redaction before persistence
  or return.
- Remote connector requires TLS 1.2+, SPKI pinning, a per-call token of at least
  16 bytes, a 60-second timestamp window and a 512 KiB response cap.

### Known limitations

- Native desktop and mobile shells, real-device/browser rendering (`browsertest`
  navigation did not complete locally), Windows `-race`, independent OS-level
  CLI isolation / live SSH host acceptance, non-httptest external connector
  deployment, production OTLP collector deployment, npm/PyPI/Go module
  publication, distributed realtime delivery, and open items in
  `CODE_REVIEW_Command_Center_2026-12-02-global.md` remain open.
- The control-plane and model-connection benchmarks measure orchestration and
  client/loopback overhead over deterministic fixtures, not model quality,
  real provider latency, or live connector latency.
- Proposed Agent Organization OS directions in `docs/innovation-reuse-study.md`
  are research proposals only and are not implemented or approved.

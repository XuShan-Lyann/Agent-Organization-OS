# ADR-0037: Zero-dependency native desktop client architecture (Go companion host + shared surface runtime)

- Status: Accepted
- Date: 2026-12-26
- Deciders: OpenAgent maintainers (per user direction on ADR-025 and `AGENTS.md` §5.5)
- Related: `01-PRD.md` FR-045 / FR-005, `03-ADR.md` ADR-025, [ADR-0036](0036-web-pwa-delivery-scope.md), `clients/desktop/`, `clients/shared/`, `cmd/cc-desktop/`

## Context

In [ADR-0036](0036-web-pwa-delivery-scope.md), OpenAgent scoped v1 to Web/PWA
while deferring packaged native desktop/mobile wrappers until a new ADR defined
their architecture, security boundaries, and CI verification gates. With the
shared `/v1/` surface client (`clients/shared`) and cross-platform loopback
conformance (`clients/conformance`) completed, the next step per `ADR-025`
(*"桌面优先本地/SSH 工作区集成，Web 提供完整管理能力"*) is a desktop client.

Constraints verified in this repository and workstation:

1. `AGENTS.md` §5.5 prohibits introducing new third-party dependencies without
   explicit approval. The existing `go.mod` already includes `golang.org/x/sys`
   and `github.com/gorilla/websocket`; `clients/` uses zero npm dependencies.
2. Rust/Cargo (`rustc`, `cargo`, `tauri`, `wails`) and MSVC (`cl`) are not
   installed in the local Windows development environment; Go `1.26.12` and Node
   `24.20` are installed, and CI runs Linux/Windows Go builds and Node 22.
3. All `AGENTS.md` §2 invariants remain absolute: the desktop client must not
   implement a local task state machine, store plaintext credentials on disk/in
   URLs/in logs, bypass `PolicyEngine` or human approval/lease rules, or widen
   WebView navigation beyond the configured Command Center origin.

## Decision

Implement the desktop client as a **two-layer, zero-new-dependency architecture**
that partially supersedes ADR-0036 for the desktop surface (Web/PWA remains the
primary full-management workbench and `clients/mobile` remains a shared-API
skeleton):

1. **TypeScript desktop controller (`clients/desktop/`)**:
   - Reuses `clients/shared` (`SurfaceClient`, `SecretStorageBridge`,
     cursor-resumable `connectProjectEventStream`, 4 MiB response cap,
     fail-closed `TaskFactModel` checks, and `getIDEWorkspace` for FR-005).
   - Enforces non-secret profile persistence (`validateDesktopProfile` rejects
     forbidden secret keys and `ccpat_` literals), strict same-origin workbench
     navigation (`resolveAllowedWorkbenchUrl` allowing only `/command-center`
     and `/command-center/app` with zero credential query parameters), local
     workspace path validation (`validateLocalWorkspacePath`), allowlisted
     `ccctl` diagnostic invocation (`buildGovernedCcctlInvocation` passing
     tokens via environment only), and secret output redaction.
   - Provides `startLiveAttentionWatcher` with serialized delivery polling,
     bounded FIFO `delivery.id` deduplication, and permanent halt on WebSocket
     `1008` policy/auth revocation.
2. **Go single-binary native desktop host (`cmd/cc-desktop/`)**:
   - Runs a literal-loopback-only (`ip.IsLoopback()`) companion HTTP server
     hardened with exact `Host` equality, strict CSP, `Origin` validation,
     constant-time `X-CSRF-Token` verification on every `POST`, `64 KiB` body
     cap, and `4 MiB` upstream response cap.
   - Seals credentials using OS-native DPAPI (`CryptProtectData` /
     `CryptUnprotectData` with `CRYPTPROTECT_UI_FORBIDDEN`) on Windows,
     macOS Keychain (`/usr/bin/security -i` stdin-only with `oa1_` envelope) on
     macOS, Linux Secret Service (`secret-tool` stdin-only with `oa1_` envelope)
     on Linux desktop sessions, and automatic fallback to permission-checked
     `0600` AES-256-GCM (`vault.key` + per-ref AAD) on headless POSIX hosts or
     when `OPENAGENT_DESKTOP_VAULT=file`. Manages multiple isolated connection
     profiles (`profiles.json` + `active_profile.json`), registration-gated
     switching (`POST /api/profile/select`), and deletion with optional server
     device revocation (`POST /api/profile/delete`).
   - Manages single-instance discovery via `0600` `instance.json` (literal
     loopback validation before dialing, constant-time `X-Desktop-Instance-Token`
     on `/api/instance` and `/api/instance/shutdown`, rejecting any `Origin` or
     `Sec-Fetch-Site` browser header), safe non-secret `?project=<id>&task=<id>`
     deep-link startup (`serve`/`open`, fail-closed validation on both host and
     renderer), graceful `stop`, user-scoped atomic `install`/`uninstall`
     (`openagent.desktop-install/v1`, non-destructive by default), and
     deterministic unsigned multi-OS release packaging (`package` emitting
     `.zip`/`.tar.gz`, `openagent.desktop-package/v1` with
     `code_signed: false` / `notarized: false` / `auto_update: false`, and
     fail-closed `SHA256SUMS` verification).
   - Launches the shared Web workbench in an isolated system Edge/Chrome/Chromium
     `--app=` window with zero credentials in command-line arguments.
   - Watches project events via Gorilla WebSocket `/stream` (closing permanently
     with status `revoked` on `1008`), exposes 1-to-1 governed triage proxies
     forwarding `Idempotency-Key` and optimistic `version` to `/v1/`, provides a
     read-only local workspace directory inspector that masks sensitive
     filenames without reading file bytes, and runs allowlisted `ccctl`
     diagnostics in-process via `commandcenter.RunCLI` with output redaction.
   - Closes the ADE governance and artifact review loop strictly over existing
     `/v1/` APIs without widening `HostRoutes()`: `POST /api/executions/cancel`
     for stopping running executions and re-confirming `termination_unconfirmed`
     (fresh idempotency key per re-probe, explicit guidance when `session` mode
     encounters excluded `/executions`), `GET /api/artifacts/content` for
     host-verified SHA-256 read-only artifact preview with binary detection and
     secret redaction, and `revision` / `reassign` / objective-only
     `harness-handoff` (rejecting `context_text`, `file_snapshot`, and
     `agent_claim_in_objective`, surfacing `execution_busy` hints) in
     `/api/triage`.
   - Provides task-scoped group chat rooms (`# 任务群聊` / `# 项目大厅` / `全部动态`)
     backed by existing `/v1/projects/{project}/messages`, `/messages/read-state`,
     and `/v1/workspaces/{workspace}/agents` APIs: strict discussion isolation
     (`isolated_discussion_only`, messages never auto-enter Agent execution
     context or mutate tasks/budgets/approvals), permissive project-registered
     Agent speaking bounded by `max_rounds` (1–100), participant roster with
     `@mention`, reply-to (`causation_id`), private read cursors
     (`POST /api/chat/read`), and mutually-exclusive structured payloads for all
     7 message types (`message.send`, `request.help`, `request.tool`,
     `proposal.replan`, `observation`, `evidence.submit`, `approval.request`).
3. **CI verification gates**:
   - `.github/workflows/sdk-conformance.yml` runs `clients/shared`,
     `clients/desktop`, and `clients/mobile` unit tests + TypeScript type checks,
     `go test ./clients/conformance` (both `-tags skipCi` and live loopback),
     and `go test ./cmd/cc-desktop` (including
     `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser` under `!skipCi`
     when a Chromium-family browser is installed, explicitly skipping if absent).

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Electron (`MIT`) | Duplicates Chromium (~100+ MB per bundle) and adds new npm runtime/build dependencies |
| Tauri v2 (`Apache-2.0 OR MIT`) | Requires Rust/Cargo toolchain and OS WebKit build dependencies absent on this host and adds a new dependency tree |
| Client-side cached orchestration state | Violates single-authority server state machine and `AGENTS.md` §2 invariants #1/#7/#8 |

## Consequences

### Positive

- Zero new Go or npm dependencies; `go.mod`, `go.sum`, and the dependency
  license matrix remain unchanged.
- Single static binary compiles cleanly on Windows, Linux, and macOS in
  existing CI and reuses the production Web workbench without duplicating UI
  governance logic.
- Live end-to-end loopback tests verify DPAPI/GCM vault secrecy, CSRF/Host/Origin
  hardening, Gorilla WebSocket `1008` revocation halt, governed triage proxy,
  `ccctl` `ide-workspace` diagnostics, and local workspace traversal protection.

### Negative / costs

- Relies on an installed Chromium-family browser (Edge/Chrome/Chromium) for the
  isolated `--app=` window shell rather than bundling one.
- POSIX hosts without a desktop keychain daemon fall back to a permission-checked
  `0600` local AES-256-GCM vault key file (`vault.key`).

### Follow-up

- OS code signing/notarization, auto-update distribution, real-device tray/UX
  accessibility checks, and live macOS/Linux desktop keyring daemon
  interoperability verification remain open post-v1 release gates (zero-dependency
  `security -i` and `secret-tool` stdin adapters with `posix-aes256gcm-0600`
  fallback are implemented and mock-tested).

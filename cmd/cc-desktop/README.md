# OpenAgent Command Center — Native Desktop ADE (`cc-desktop`)

`cmd/cc-desktop` is the zero-new-dependency Go desktop companion host and Orca-inspired three-pane ADE workbench specified by [ADR-0037](../../docs/adr/0037-desktop-client-architecture.md) and `ADR-025`.

## Three-Pane ADE Workbench Features
- **Top IDE Bar**: Project switcher, active Git worktree/branch pill, `Ctrl+K` command palette, WebSocket `/stream` status badge, OS vault badge, workspace budget summary, pane mode toggles (`Chat` / `Split` / `Term`), split ratio presets (`50/50` · `65/35` · `35/65`), dark/light theme switch, connection profile modal, and validated link to the full Web workbench.
- **Left Pane**: Read-only linked Git worktrees (`git worktree list --porcelain`), filterable DAG/agent tasks (`全部` / `运行` / `待审` / `告警`) with `+ 新建` modal, and cross-device attention pointers (`定位` / `Ack`).
- **Center Dual-Mode Split Pane**:
  - *Collaboration & Governance*: task header, `termination_unconfirmed` alert banner (with jump button to the execution console), three-tier fact trust pills (`Agent 自述` / `平台事件` / `客观验证`), inline governed action bar (`Verify`, `Approve`, `Reject`, `Revision`, `Reassign`, `Handoff`, `Take Control`, `Release`, `Retry`, `Cancel`), `#transfer-modal` for human reassignment and objective-only cross-harness handoff (`control_lease_id` attached automatically when held), task-scoped group chat rooms (`# 任务群聊` / `# 项目大厅` / `全部动态`) with participant `@mention` roster, per-task `max_rounds` meter, private read cursors (`POST /api/chat/read`), reply-to (`causation_id`), and structured composer for all 7 message types (`/api/messages/send`). Chat messages stay strictly isolated from Agent execution context and never mutate task state, budget, permissions, or approvals.
  - *Runtime Terminal Console*: tabs for `Executions & Logs` (with inline `停止执行` / `重新确认终止` wired to `POST /api/executions/cancel`, fresh idempotency key on re-confirmation after HTTP 200, and explicit `session`-mode `HostRoutes()` guidance), `Live WS Stream` frames, and allowlisted in-process `ccctl` diagnostics (`ide-workspace`, `facts`, `attention`, `handoffs`, `matrix`, `policies`, `recovery`).
- **Right Pane**:
  - *Changes & Diff*: strictly read-only `git status --porcelain=v1 -z` parsed by `internal/commandcenter/gitdiagnostics`, `Working` / `Staged` toggle, unified diff viewer with line highlighting, automatic redaction of tokens/keys/PEM blocks, and protected-file lockout (`.env*`, `*.pem`, `*.key`, `*secret*`, `*credential*`, `id_rsa*`, `id_ed25519*`).
  - *Deliverables*: immutable `ArtifactVersion` list with SHA-256 hashes, verification/review badges, and read-only `预览正文` preview (`GET /api/artifacts/content`, host-verified SHA-256, binary detection, and secret redaction).
  - *Files*: read-only local directory metadata browser.

## Security & Architectural Boundaries
- **Loopback only & strict CSP**: Refuses non-literal-loopback listen addresses; enforces exact `Host` equality, `Content-Security-Policy: default-src 'self'; style-src 'self'; script-src 'self'`, zero inline styles/handlers, `Origin` checks, constant-time `X-CSRF-Token` validation on every `POST`, `64 KiB` request body cap, and `4 MiB` upstream response cap.
- **OS-sealed credentials & multi-profile management**: Uses Windows DPAPI (`CryptProtectData` / `CryptUnprotectData` with `CRYPTPROTECT_UI_FORBIDDEN`) on Windows, macOS Keychain (`security -i` stdin-only with `oa1_` base64url envelope) on macOS, Linux Secret Service (`secret-tool` stdin-only with `oa1_` envelope) on Linux desktop sessions, and automatic fallback to permission-checked `0600` AES-256-GCM (`vault.key` + per-ref AAD) on headless POSIX hosts or when `OPENAGENT_DESKTOP_VAULT=file`. Legacy file-vault entries remain readable on keyring miss and are purged on `Set`/`Delete`. Supports multiple saved profiles (`profiles.json` + `active_profile.json`), strict cross-profile `credentialRef`/origin isolation, device-registration-gated switching (`POST /api/profile/select`), and profile deletion with optional server device revocation (`POST /api/profile/delete`). Non-secret `profiles.json` rejects raw tokens and `ccpat_` literals.
- **Single-instance companion & safe deep links**: `serve` publishes `0600` `instance.json` containing the loopback host, PID, and a 256-bit `wakeup_token` (never exposed in `doctor`, `/api/state`, `/api/instance`, or CLI arguments). `/api/instance` and `/api/instance/shutdown` reject any request carrying `Origin` or `Sec-Fetch-Site` headers and verify `X-Desktop-Instance-Token` in constant time. `ProbeRunningInstance` validates literal loopback before dialing any socket. `serve` and `open` reuse an already-running healthy companion and pass optional non-secret `?project=<id>&task=<id>` deep-link parameters (`GET /desktop` rejects credential query params, `ccpat_` literals, invalid IDs, and orphan `task`).
- **Local install/uninstall & deterministic unsigned packaging**: `install` / `uninstall` manage user-scoped binaries (`%LOCALAPPDATA%\Programs\OpenAgentDesktop` on Windows; `~/.local/share/openagent-desktop/bin` on POSIX) and `install-manifest.json` (`openagent.desktop-install/v1`) atomically, refusing overwrite while running unless `-stop-running` is passed, and preserving unrelated files and `configDir` unless `-purge-config` is passed. `package` produces byte-for-byte deterministic `.zip` (Windows) and `.tar.gz` (POSIX) archives with `package-metadata.json` (`openagent.desktop-package/v1`, explicitly `code_signed: false`, `notarized: false`, `auto_update: false`) and a fail-closed `SHA256SUMS` manifest (`-verify-only`).
- **Accessibility & keyboard navigation**: Includes a keyboard skip-link (`#pane-center`), semantic landmarks (`header`/`aside`/`main`/`footer`), live regions (`role="status"` / `role="log"` / `role="alert"`), `:focus-visible` outlines, WAI-ARIA `role="tablist"` / `role="tabpanel"` keyboard navigation (`ArrowLeft` / `ArrowRight` / `Home` / `End`, roving `tabindex`), synced `aria-expanded` / `aria-pressed` states, and modal `Tab` / `Shift+Tab` focus trapping with `Escape` focus restoration.
- **Isolated app window**: Launches via Edge/Chrome/Chromium `--app=` mode with zero credentials in argv. Only strictly same-origin `/command-center` and `/command-center/app` URLs (without credential query params) are permitted.
- **Read-only local Git & no local orchestration**: All Git commands run with `GIT_OPTIONAL_LOCKS=0`, `LC_ALL=C`, `--no-ext-diff`, `--no-color`, and 5s timeout. Governed writes proxy 1-to-1 to `/v1/` with `Idempotency-Key` and optimistic `version`.
- **Project and task selection**. Changing projects, tasks or profiles immediately clears the displayed task, facts and artifacts. The renderer ignores late responses and holds governed actions until the selected context has loaded. A failed refresh also invalidates an existing selection. A successful empty project can still receive project messages and new tasks. The action bar locks during submission and snapshots the project, task, task version, artifact version, hash and control lease before sending the request.
- **Consistent bootstrap**. When the request omits a task, the host selects the first available task and refetches its scoped IDE. A scoped request failure returns an error. Both host and renderer check IDE project, task, graph membership, fact version, artifact references and the latest deliverable against the selected task. A revision can retain version history after its current hash has been cleared. Budget and attention remain optional. If a task changes during loading, refresh to get a consistent snapshot.
- **Profile changes**. The host registers the device before replacing a stored credential or activating the new profile. Registration failure preserves the previous local profile and credential. Saving a profile without a default project clears the old watcher. The UI requires a fresh bootstrap before submitting further actions.

- **Task creation**. Supply a task ID of 1–100 ASCII letters, digits, underscores, dots or hyphens. The names `.` and `..` are reserved. Retrying an unchanged submission in the same context reuses its idempotency key.

- **Reminder acknowledgements**. A validated device acknowledgement removes only the submitted delivery IDs, including on an idempotent retry. Failed acknowledgements can be retried. Earlier poll and state responses cannot restore acknowledged items.

## Usage
```bash
go run ./cmd/cc-desktop doctor -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop serve -listen 127.0.0.1:14002 -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop open -project alpha -task t-1 -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop stop -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop install -bin-dir ~/.local/bin
go run ./cmd/cc-desktop uninstall -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop package -out-dir ./dist/cc-desktop -version 0.4.0 -targets linux/amd64=./cc-desktop-linux,windows/amd64=./OpenAgentDesktop.exe
go run ./cmd/cc-desktop package -out-dir ./dist/cc-desktop -verify-only
```

## Verification
```bash
# Runs all Go tests including TestDesktopJSContextIsolationAndRaceRegression,
# which executes cmd/cc-desktop/desktop.test.mjs via Node.
# The wrapper requires at least 26 passes, zero failures and zero skips.
# A missing Node executable causes an explicit Go skip.
# Without -tags skipCi, also runs TestDesktopWorkbenchRenderedAndAccessibilityInBrowser
# (6 named subtests) on an installed Chrome/Chromium/Edge binary (explicit skip if unavailable).
go test -v ./cmd/cc-desktop -count=1 -timeout 2m

# Fail-closed zero-skip JSONL evidence gate used by sdk-conformance CI:
go test -json ./cmd/cc-desktop -count=1 -v -timeout 3m | tee /tmp/cc-desktop-evidence.jsonl
node web/scripts/check-desktop-browser-evidence.mjs /tmp/cc-desktop-evidence.jsonl

# Direct JS run (zero npm dependencies; parses real desktop.html in a mock DOM):
node --test cmd/cc-desktop/desktop.test.mjs

GOOS=linux GOARCH=amd64 go build ./cmd/cc-desktop
GOOS=darwin GOARCH=arm64 go build ./cmd/cc-desktop
GOOS=windows GOARCH=amd64 go build ./cmd/cc-desktop
```
CI runs `go test ./cmd/cc-desktop -count=1 -timeout 2m` in `.github/workflows/sdk-conformance.yml` (after `actions/setup-node@v4`) and `go test ... -tags skipCi` in `.github/workflows/build.yml` without modifying workflow files.

See the [v38 development and verification notes](../../docs/p0-fix-development-order.md) for the regression scenarios and remaining follow-up work.

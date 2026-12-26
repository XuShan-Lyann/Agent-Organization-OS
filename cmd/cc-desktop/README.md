# OpenAgent Command Center — Native Desktop ADE (`cc-desktop`)

`cmd/cc-desktop` is the zero-new-dependency Go desktop companion host and Orca-inspired three-pane ADE workbench specified by [ADR-0037](../../docs/adr/0037-desktop-client-architecture.md) and `ADR-025`.

## Three-Pane ADE Workbench Features
- **Top IDE Bar**: Project switcher, active Git worktree/branch pill, `Ctrl+K` command palette, WebSocket `/stream` status badge, OS vault badge, workspace budget summary, pane mode toggles (`Chat` / `Split` / `Term`), split ratio presets (`50/50` · `65/35` · `35/65`), dark/light theme switch, connection profile modal, and validated link to the full Web workbench.
- **Left Pane**: Read-only linked Git worktrees (`git worktree list --porcelain`), filterable DAG/agent tasks (`全部` / `运行` / `待审` / `告警`) with `+ 新建` modal, and cross-device attention pointers (`定位` / `Ack`).
- **Center Dual-Mode Split Pane**:
  - *Collaboration & Governance*: task header, `termination_unconfirmed` alert banner, three-tier fact trust pills (`Agent 自述` / `平台事件` / `客观验证`), inline governed action bar (`Verify`, `Approve`, `Reject`, `Take Control`, `Release`, `Retry`, `Cancel`), collaboration timeline, and structured message composer (`/api/messages/send`).
  - *Runtime Terminal Console*: tabs for `Executions & Logs`, `Live WS Stream` frames, and allowlisted in-process `ccctl` diagnostics (`ide-workspace`, `facts`, `attention`, `handoffs`, `matrix`, `policies`, `recovery`).
- **Right Pane**:
  - *Changes & Diff*: strictly read-only `git status --porcelain=v1 -z` parsed by `internal/commandcenter/gitdiagnostics`, `Working` / `Staged` toggle, unified diff viewer with line highlighting, automatic redaction of tokens/keys/PEM blocks, and protected-file lockout (`.env*`, `*.pem`, `*.key`, `*secret*`, `*credential*`, `id_rsa*`, `id_ed25519*`).
  - *Deliverables*: immutable `ArtifactVersion` list with SHA-256 hashes.
  - *Files*: read-only local directory metadata browser.

## Security & Architectural Boundaries
- **Loopback only & strict CSP**: Refuses non-literal-loopback listen addresses; enforces exact `Host` equality, `Content-Security-Policy: default-src 'self'; style-src 'self'; script-src 'self'`, zero inline styles/handlers, `Origin` checks, constant-time `X-CSRF-Token` validation on every `POST`, `64 KiB` request body cap, and `4 MiB` upstream response cap.
- **OS-sealed credentials**: Uses Windows DPAPI (`CryptProtectData` / `CryptUnprotectData` with `CRYPTPROTECT_UI_FORBIDDEN`) on Windows and permission-checked `0600` AES-256-GCM (`vault.key` + per-ref AAD) on POSIX. Non-secret `profiles.json` rejects raw tokens and `ccpat_` literals.
- **Isolated app window**: Launches via Edge/Chrome/Chromium `--app=` mode with zero credentials in argv. Only strictly same-origin `/command-center` and `/command-center/app` URLs (without credential query params) are permitted.
- **Read-only local Git & no local orchestration**: All Git commands run with `GIT_OPTIONAL_LOCKS=0`, `LC_ALL=C`, `--no-ext-diff`, `--no-color`, and 5s timeout. Governed writes proxy 1-to-1 to `/v1/` with `Idempotency-Key` and optimistic `version`.

## Usage
```bash
go run ./cmd/cc-desktop doctor -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop serve -listen 127.0.0.1:14002 -config-dir ~/.openagent-desktop
```

## Verification
```bash
go test -v ./cmd/cc-desktop -count=1 -timeout 2m
GOOS=linux GOARCH=amd64 go build ./cmd/cc-desktop
GOOS=darwin GOARCH=arm64 go build ./cmd/cc-desktop
GOOS=windows GOARCH=amd64 go build ./cmd/cc-desktop
```

# OpenAgent Command Center — Native Desktop Companion (`cc-desktop`)

`cmd/cc-desktop` is the zero-new-dependency Go desktop companion host specified by [ADR-0037](../../docs/adr/0037-desktop-client-architecture.md) and `ADR-025`.

## Security & Architectural Boundaries
- **Loopback only**: Refuses any listen address that is not a literal loopback IP (`127.0.0.1` or `::1`). Enforces exact `Host` equality, strict CSP, `Origin` checks, constant-time `X-CSRF-Token` validation on every `POST`, `64 KiB` request body cap, and `4 MiB` upstream response cap.
- **OS-sealed credentials**: Uses Windows DPAPI (`CryptProtectData` / `CryptUnprotectData` with `CRYPTPROTECT_UI_FORBIDDEN`) on Windows and permission-checked `0600` AES-256-GCM (`vault.key` + per-ref AAD) on POSIX. Non-secret `profiles.json` rejects raw tokens and `ccpat_` literals.
- **Isolated app window**: Launches the shared Web workbench via an installed Edge/Chrome/Chromium binary in `--app=` mode with zero credentials in argv. Only strictly same-origin `/command-center` and `/command-center/app` URLs (without credential query params) are permitted.
- **No local orchestration**: Proxies governed human commands (`verify`, `review`, `take-control`, `release-control`, `cancel-request`, `retry`) 1-to-1 to `/v1/` with `Idempotency-Key` and optimistic `version`.
- **Live stream revocation halt**: Background Gorilla WebSocket `/stream` watcher permanently halts and transitions to `revoked` on close code `1008`.
- **Read-only workspace & `ccctl` bridge**: Lists local workspace directory metadata (protecting `.env*`, `*.pem`, `*.key`, `*secret*`, `*credential*`, `id_rsa*`, `id_ed25519*`) without reading file bytes, and runs allowlisted `ccctl` diagnostics in-process via `commandcenter.RunCLI` with output redaction.

## Usage
```bash
go run ./cmd/cc-desktop doctor -config-dir ~/.openagent-desktop
go run ./cmd/cc-desktop serve -listen 127.0.0.1:0 -config-dir ~/.openagent-desktop
```

## Verification
```bash
go test -v ./cmd/cc-desktop -count=1 -timeout 2m
GOOS=linux GOARCH=amd64 go build ./cmd/cc-desktop
GOOS=darwin GOARCH=arm64 go build ./cmd/cc-desktop
GOOS=windows GOARCH=amd64 go build ./cmd/cc-desktop
```

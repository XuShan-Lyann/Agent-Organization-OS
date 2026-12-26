# OpenAgent Command Center — Native Desktop Shell Skeleton

`clients/desktop` is the native desktop wrapper skeleton for FR-045.

## Architectural Boundaries
- Shares the exact `/v1/` REST and WebSocket contracts and authorization model with `web/` and `clients/shared/`.
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- Embeds the shared Web workbench (`/command-center`) via `DesktopHostBridge.navigateWebView` and handles desktop device registration (`platform: "desktop"`), attention pointer polling, `SecretStorageBridge` credential references, cursor-resumable `watchProjectStream`, 1-to-1 governed human triage commands, and idempotent delivery acknowledgements.
- Rejects insecure remote `http://` base URLs and never exposes credentials in `describe()` or workbench URLs.

## Verification
```bash
npm test
npm run typecheck
go test -v ./clients/conformance -count=1 -timeout 2m
```

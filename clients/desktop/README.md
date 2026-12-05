# OpenAgent Command Center — Native Desktop Shell Skeleton

`clients/desktop` is the native desktop wrapper skeleton for FR-045.

## Architectural Boundaries
- Shares the exact `/v1/` REST and WebSocket contracts and authorization model with `web/`.
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- Embeds the shared Web workbench (`/command-center`) via `DesktopHostBridge.navigateWebView` and handles desktop device registration (`platform: "desktop"`), attention pointer polling, and idempotent delivery acknowledgements.
- Rejects insecure remote `http://` base URLs and never exposes credentials in `describe()`.

## Verification
```bash
npm test
```

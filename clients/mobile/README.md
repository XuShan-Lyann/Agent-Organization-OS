# OpenAgent Command Center — Native Mobile Shell Skeleton

`clients/mobile` is the native mobile wrapper skeleton (iOS/Android WebView + push pointer routing) for FR-045.

## Architectural Boundaries
- Shares the exact `/v1/` REST and WebSocket contracts and authorization model with `web/` and `clients/desktop/`.
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- Registers with `platform: "mobile"`, polls pointer-only deliveries on foreground, validates internal deep-link paths (`sanitizeDeepLinkPath`), and acknowledges pointers idempotently.

## Verification
```bash
npm test
```

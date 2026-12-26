# OpenAgent Command Center — Native Mobile Shell Skeleton

`clients/mobile` is the native mobile wrapper skeleton (iOS/Android WebView + push pointer routing) for FR-045.

## Architectural Boundaries
- Shares the exact `/v1/` REST and WebSocket contracts and authorization model with `web/`, `clients/shared/`, and `clients/desktop/`.
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- Registers with `platform: "mobile"`, polls pointer-only deliveries on foreground, validates internal deep-link paths (`sanitizeDeepLinkPath`), inspects live pointers with `inspectDeliveryPointer`, supports `SecretStorageBridge` and cursor-resumable `watchProjectStream`, delegates 1-to-1 governed human triage commands, and acknowledges pointers idempotently.

## Verification
```bash
npm test
npm run typecheck
go test -v ./clients/conformance -count=1 -timeout 2m
```

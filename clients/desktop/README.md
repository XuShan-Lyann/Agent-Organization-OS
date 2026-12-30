# OpenAgent Command Center — Native Desktop Client (`clients/desktop`)

`clients/desktop` pairs with [`cmd/cc-desktop`](../../cmd/cc-desktop/README.md) to deliver the zero-new-dependency native desktop client defined by [ADR-0037](../../docs/adr/0037-desktop-client-architecture.md) and `ADR-025`.

## Architectural Boundaries
- Shares the exact `/v1/` REST and WebSocket contracts and authorization model with `web/` and `clients/shared/`.
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- Non-secret connection profiles (`validateDesktopProfile` / `parseDesktopProfileList` / `serializeDesktopProfileList`) reject forbidden secret fields and `ccpat_` literals.
- Navigation guard (`resolveAllowedWorkbenchUrl`) permits only strictly same-origin `/command-center` and `/command-center/app` routes (or canonical `/projects/{p}[/tasks/{t}]` pointers) with zero credential query parameters.
- Live attention watcher (`startLiveAttentionWatcher`) serializes delivery polling across `watchProjectStream`, deduplicates `delivery.id`, and halts permanently on WebSocket `1008` policy/auth revocation.
- Companion helpers (`validateLocalWorkspacePath`, `buildGovernedCcctlInvocation`, `redactSecretOutput`) validate local workspace paths without filesystem access and pass `ccctl` tokens via environment variables only.
- Pairs with `cmd/cc-desktop` for OS-sealed credentials (Windows DPAPI / POSIX `0600` AES-256-GCM), isolated Edge/Chrome/Chromium `--app=` window launch, read-only local workspace metadata inspection, and in-process `ccctl` diagnostics.
- Exposes 1-to-1 governed parity helpers (`requestTaskRevision`, `handoffTaskHarness`, `listTaskHarnessHandoffs`, `listWorkspaceAgents`, isolated task group chat & read cursors, `inspectTaskTerminationFacts`, and Bearer-only `listTaskExecutions` / `cancelTaskExecution`) verified against 10 live Go loopback scenarios in `clients/conformance`.

## Verification
```bash
npm test
npm run typecheck
go test -v ./clients/conformance -count=1 -timeout 2m
go test -v ./cmd/cc-desktop -count=1 -timeout 2m
```

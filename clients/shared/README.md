# OpenAgent Command Center — Shared Surface Client

`clients/shared` provides the zero-dependency TypeScript client library shared by `clients/desktop/` and `clients/mobile/` for FR-045.

## Capabilities
- **Dual Auth Modes**:
  - `"bearer"` mode targets `NewHTTPHandler` (`/v1/...`) using `Authorization: Bearer <token>`.
  - `"session"` mode targets `NewHostHTTPHandler` (`/api/command-center/v1/...`) using session `Cookie`, `Origin` (on `POST` and WebSocket handshakes), and `X-Command-Center-Organization` (or `?organization=` on `/stream`), and never sends an `Authorization` header.
- **Secret Storage Abstraction**: `SecretStorageBridge` and `InMemorySecretStorage` validate credential references (`requireSecretRef`), support secret rotation and deletion, and redact `toJSON()` / `toString()` / `describe()` output so raw secrets never appear in logs or workbench URLs.
- **Resumable Event Stream**: `connectProjectEventStream` implements cursor-resumable WebSocket `/stream` reconnection with fresh credential resolution, bounded `event_id` deduplication, `ready`/`idle` watchdogs (`4000`), permanent halt on protocol violations (`4002`), and permanent halt with `onAuthRevoked` on policy/auth revocation (`1008`).
- **Fail-Closed Reads & Governed Triage**: Enforces a 4 MiB response cap, three-tier `TaskFactModel` trust checks, `summarizeTerminationFacts`, and 1-to-1 governed human commands (`verifyTask`, `reviewTask`, `requestRevision`, `takeControl`, `releaseControl`, `requestCancelTask`, `forceCancelTask`, `retryTask`, `reassignTask`, objective-only `handoffTaskExecution` / `listHarnessHandoffs`) plus `listWorkspaceAgents`, isolated collaboration messages & private read cursors (`listMessages`, `sendMessage`, `getMessageReadState`, `markMessagesRead`), and Bearer-only execution controls (`listTaskExecutions`, `cancelTaskExecution`) carrying `Idempotency-Key` and optimistic `version`.

## Architectural Boundaries
- Contains **no** independent task state machine, budget engine, or orchestration logic.
- All non-loopback `baseUrl` values must use `https://` and must not embed userinfo, query parameters, or fragments.

## Verification
```bash
npm test
npm run typecheck
go test -v ./clients/conformance -tags skipCi -count=1 -timeout 2m
go test -v ./clients/conformance -count=1 -timeout 2m
```

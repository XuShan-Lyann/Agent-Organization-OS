# ADR-0036: Deliver Web/PWA as the primary v1 interactive surface with shared APIs and delivery skeletons

- Status: Partially superseded for desktop by [ADR-0037](0037-desktop-client-architecture.md) (Web/PWA primary workbench, mobile skeleton, and external OS store signing gates remain in force)
- Date: 2026-12-06
- Deciders: OpenAgent maintainers (per user direction on FR-045 and `AGENTS.md` §7)
- Related: `01-PRD.md` FR-045, `ROADMAP.md` near-term release gate #1, `08-Implementation-Status.md` §1.5 / §3.66–§3.67, `clients/desktop/`, `clients/mobile/`, `web/src/lib/command-center-app-shell.tsx`

## Context

FR-045 requires Web, desktop, and mobile surfaces to share the same versioned
`/v1/` API and server-enforced permission model without duplicating orchestration
or governance authority on clients. The repository already implements:

1. The responsive Web/PWA workbench (`web/src/pages/CommandCenterPage.tsx`,
   `web/src/lib/command-center-app-shell.tsx`, manifest/icon host serving tested
   in `routers/` and `embedsupport/`, and 390/768/1280 Chromium acceptance in
   `internal/commandcenter/browsertest/responsive_test.go`);
2. Cross-device delivery pointers (`GET/POST /v1/workspaces/{workspace}/devices*`,
   `delivery_test.go`, and in-app pointer navigation in
   `web/src/lib/command-center-device-navigation.ts`);
3. Zero-dependency TypeScript client skeletons (`clients/desktop/`, `clients/mobile/`)
   that share `/v1/` device registration, delivery pointer polling, explicit
   acknowledgement, and sanitized deep-link URL generation without host-side
   orchestration or packaging.

At the same time, `AGENTS.md` §7 explicitly defers packaged native desktop and
mobile WebView shells (Electron/Tauri/Swift/Kotlin, code signing, OS store
distribution) while `ROADMAP.md` release gate #1 required either packaged native
shells or a documented decision to ship Web/PWA only for v1.

## Decision

For v1 (Phase 5–7), OpenAgent delivers **Web/PWA as the sole interactive UI
surface**, backed by the single versioned `/v1/` REST/WebSocket API and
server-side RBAC/policy model:

1. Users on desktop and mobile devices interact through the responsive Web
   workbench and installable PWA shell (`/command-center/app` + web manifest).
2. `clients/desktop` and `clients/mobile` remain lightweight, non-authoritative
   TypeScript reference/client skeletons for shared `/v1/` device registration,
   pointer polling, acknowledgement, and sanitized deep-link handoff into the
   Web/PWA route. They are **not** packaged or signed native applications in v1.
3. Clients must never implement independent task orchestration, lease/approval
   shortcuts, or bypass server-side authorization and policy checks.
4. Packaged native desktop/mobile wrappers remain deferred to a post-v1 ADR once
   external deployment demand justifies cross-OS signing, auto-update, and
   WebView maintenance costs.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Build and sign native Electron/Tauri + iOS/Android shells in v1 | High cross-OS packaging, WebView security, signing, and store-review overhead without blocking core governance or cross-device pointer handoff |
| Delete `clients/desktop` and `clients/mobile` skeletons | Keeping the zero-dependency skeletons preserves compile-time and unit-test verification of shared `/v1/` device/delivery contracts |
| Allow mobile/desktop clients to cache local state as orchestration authority | Violates the single-authority server state machine and invariant #1/#7 |

## Consequences

### Positive

- Closes `ROADMAP.md` near-term release gate #1 with an explicit, verifiable
  v1 delivery scope aligned with `AGENTS.md` §7.
- Avoids fragmenting Web/PWA accessibility, keyboard, and responsive fixes
  across unmaintained native wrappers.
- Preserves full REST/WebSocket API and permission parity across desktop/mobile
  browsers, PWA installs, and `clients/desktop`/`clients/mobile` client skeletons.

### Negative / costs

- OS-level native capabilities outside browser/PWA APIs (background push when
  browser/PWA is terminated, system tray daemons, native keychain integration)
  are unavailable in v1.

### Follow-up

- Real-device responsive/screen-reader checks (`ROADMAP.md` gate #2) and real
  OS PWA installation verification remain open release gates.
- Any future decision to ship packaged native wrappers must supersede this ADR
  with a new ADR and corresponding packaging/signing CI checks.

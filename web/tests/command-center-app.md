# Installable Command Center Web App

The dedicated application entry is `/command-center/app`. It uses the same OpenAgent session, organization, workspace and project permissions as the normal Command Center page. Opening the entry does not connect real records automatically or start work; the existing Demo / Connect records choice remains explicit.

## Desktop and mobile access

1. Open the authenticated OpenAgent server and its `/command-center` page.
2. Select **Open app view**. The dedicated entry has its own manifest, local launcher icon, compact shell and installation instructions.
3. When a supporting browser offers installation, choose **Install app** or the browser's own install menu. On compatible mobile browsers, use the menu or Share → Add to Home Screen. Availability depends on the platform/browser.
4. For another device, use **Copy app link**. This shares only the fixed same-origin entry, never account identifiers, query parameters, project selections or credentials. The device must be able to access the deployment through its authorized HTTPS address; a localhost address is local to the original device.
5. Use **Full console** to return to the normal interface, or the existing **Sign out** control to end the host session.

HTTPS, localhost and loopback are the supported secure installation contexts. See [MDN's installability guide](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Guides/Making_PWAs_installable) and [browser install prompt behavior](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/How_to/Trigger_install_prompt). Browser installation is progressively enhanced; a missing install prompt does not prevent ordinary Web access. This is not an Electron/Tauri package or a native Android/iOS application.

The installation action keeps the same focusable button once an offer has been
captured, through the browser's pending and settled outcomes. Its announced
status and `aria-disabled` state distinguish a ready offer from an unavailable
or consumed one; pressing it again cannot invoke the consumed offer. Tab moves
to **Install options**, which controls a labeled, hideable guide, and then to
**Copy app link**. If the clipboard is unavailable, the live result explains
how to select the read-only app address. On phones, the address field and
visible shell controls have at least 44 CSS-pixel height. Installation, copy
and device connectivity updates have persistent polite live regions. The
network message describes device connectivity, not backend health.

## Privacy and launch contract

- The manifest identity and start URL are fixed to `/command-center/app`; its same-origin root scope permits the existing sign-in and callback routes. Neither manifest nor launcher icon contains user data.
- No app service worker, offline record cache, background synchronization, native command bridge or extra session token is introduced. Already-rendered records are not an offline database. The online indicator is a device/network hint, not proof that the server is healthy.
- The install prompt exists only in transient browser memory. The app calls it on an explicit click, at most once per captured offer. It does not persist a prompt, auto-install, or override the normal OpenAgent manifest outside the dedicated app flow.
- Icons are generated reproducibly with `node scripts/generate-command-center-icons.mjs` from `web/`; the generated PNGs are included in the production build.

## Validation

Run `npm.cmd run test:command-center-app`, `npm.cmd run typecheck`, `npm.cmd run lint` and `npm.cmd run build` from `web/`. The nine client tests cover fixed URL, manifest and real icon dimensions, launch/sign-in metadata, route login gate, single-use install prompt behavior, and the production shell's accessible install, disclosure, copy and network states. From the repository root, `go test ./routers -run TestCommandCenterManifestStaticContentType` verifies the static manifest MIME type with and without gzip; `go test ./embedsupport -run TestCommandCenterEmbeddedWebAppAssets` verifies embedded manifest serving and the SPA app-entry fallback. These checks passed locally, and the production output contains the manifest, both PNGs and the dedicated app chunk.

The existing 390/768/1280 responsive matrix now enables the real shell in
development-only `?preview=1&appShell=1` mode. It uses a synthetic single-use
offer to exercise Enter, waiting/dismissal and preserved focus; simulates
offline/online status changes; and checks keyboard disclosure, selection of
the fixed address, synthetic clipboard failure/success and mobile sizing. It
does not invoke actual OS installation, clipboard or sign-out operations. See
[`command-center-responsive.md`](command-center-responsive.md) for the required
rendered acceptance job; building or compiling it is not a rendered pass.

Manual device acceptance remains separate: confirm sign-in from a new launcher, install/dismiss behavior in a browser that offers it, normal fallback when it does not, mobile safe-area layout, sign-out, and reopening in the expected standalone window. The tests do not prove that every OS or browser will offer installation.

# Command Center cross-screen browser checks

The responsive fixture imports the production `CommandCenterPage` component and, in `?preview=1&appShell=1` mode, its production application shell. It displays synthetic data only, including a simulated read-only viewer session. Every fetch is handled locally by the fixture; mutations and runtime WebSockets are blocked. The page is development-only and is not included in `web/build`.

From `web/` in PowerShell:

```powershell
$env:OPENAGENT_BACKEND = 'http://127.0.0.1:1'
npm.cmd run dev -- --host 127.0.0.1 --port 13141 --strictPort
```

Open http://127.0.0.1:13141/tests/command-center-responsive.html in a local browser. Select **390 px**, **768 px** or **1280 px**. The iframe uses the selected CSS viewport width rather than merely scaling an image.

## Automated browser check

From the repository root, with Node/Yarn frontend dependencies and Chrome,
Chromium or Edge installed (optionally set `CHROME_PATH` to its executable):

```powershell
go test ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v
```

The test builds just this fixture in a temporary directory, serves it on a
loopback-only test server, and uses the existing chromedp dependency with an
independent temporary browser profile. It checks the 390/768/1280 CSS-pixel
viewports, task layer orientation, page overflow, mobile control sizing, and
keyboard focus/pressed state. At each width the `appShell=1` automated
scenario first exercises the production application shell with a synthetic
single-use install offer. Enter invokes it once; the same focusable button
and described live region remain through pending and dismissed states,
including a second Enter that cannot re-invoke it. Synthetic device offline
and online events update one live region but do not steal focus or claim
server health. Tab and Enter reach the controlled install guide and Copy app
link; synthetic clipboard failure leaves a labeled read-only fixed address
that is selected on keyboard focus, and a subsequent synthetic success
updates the same live copy region. The guide can then be closed, and the
phone checks also require at least 44-pixel shell controls/address and
16-pixel input text. Actual browser install, clipboard and sign-out are not
invoked in the fixture. The synthetic task-card keyboard round trip
requires Enter to select the requested task and, below 1280 px, focus its
detail region only after the selected title is committed. Tab reaches Back
to tasks, which returns focus to the same visible selected card. Reopening
that card works without a selection change; filtering it out instead returns
focus to the named task-graph region and preserves the search. At 1280 px,
selection leaves focus on the card. The same matrix also activates the
Attention panel's named Open task buttons with Enter at every width: a fresh
graph read must select and focus Editorial review; a pointer absent from the
graph must instead focus the named graph with an unavailable notice, no
selected card and no task-specific request for the missing ID. The latter is
provided only when the fixture URL opts in to `?preview=1&staleAttention=1`.
Workspace notification Open project similarly re-reads both catalogs even
for the currently selected cached project, then focuses the named project
region with the fresh project name. A missing notification project must leave
the original workspace selected but the project empty and announce the
unavailable notice, without mounting another project or requesting the
missing project's details. This synthetic pointer is opt-in via
`?preview=1&staleNotification=1`.
In connected synthetic mode the test requires actual
attention, replay, metrics/trace and device delivery records to be rendered.
It switches between a populated fixture phone and an empty fixture tablet
and back, checking the pressed device button, current pointer content,
acknowledgement availability and layout at each viewport.
The same matrix uses Enter on the device's named Open task button. It requires
fresh workspace and project catalogs and a fresh graph even for the currently
cached project. Opening Editorial review focuses that exact detail; opening
Unavailable delivery task focuses the named graph and announces the unavailable
result, leaves all cards unselected and makes no task-specific request for the
missing ID. The opt-in `?preview=1&staleDelivery=1` adds only the unavailable
phone pointer, not a task record. The automated matrix enables all three stale
pointer flags and verifies that delivery navigation performs no non-GET request,
including acknowledgement.
No application database, provider account or agent runtime is involved. The
`skipCi` build tag excludes this external-browser test; a missing dependency is
a named skip, not evidence of a successful browser run.

The `responsive fixture serves populated Phase 5 records through the real client and stays read-only`
and `responsive fixture serves populated Phase 7 governance, team matrix, and IDE workspace records and stays read-only`
tests in `npm run test:command-center` verify the fixture's API responses and
denial of mutations or off-origin reads independently of browser availability.

### Required rendered acceptance job

`.github/workflows/command-center-browser.yml` is a separate integration job,
not part of the dependency-free `skipCi` subset. It runs on every push and
pull request (no path filter, including documentation/Go-only changes) and
can be started manually. The SDK workflow has the same three triggers so
target-branch and release-tag Build candidates can gather both acceptance
results at the triggering revision. The browser job requires a detected
Chromium-family browser, installs the locked frontend
dependencies, and invokes the same Go browser test with `-count=1 -json`.
The job retains the structured test log, including on failure.

The command's exit status alone is not sufficient because Go can exit zero
when a test is skipped. `web/scripts/check-command-center-browser-evidence.mjs`
requires a package pass plus `run` and `pass` events for the exact parent test
and all three viewport subtests. Missing, skipped, failed, duplicated, or
malformed evidence fails the job. The five parser/CLI tests are included in
`npm run test:command-center`. To collect and validate equivalent evidence
locally from the repository root (PowerShell 7):

```powershell
$evidenceLog = Join-Path $env:TEMP 'command-center-browser.jsonl'
go test -json ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v | Tee-Object -FilePath $evidenceLog
if ($LASTEXITCODE -ne 0) { throw 'Rendered browser test failed' }
node web/scripts/check-command-center-browser-evidence.mjs $evidenceLog
```

The recorded target-branch browser run `47283958098` on `92771bb5` was
successful. The first entirely green Build/SDK commit `b88b934a` did not
re-trigger the browser job under the previous path filters. After the trigger
fix, browser run `47333365076` on `a329f7d4` passed all three viewports on
the same SHA as Build and SDK. The rendered test includes the extended
fixture's device switching; the actual viewport JSON events were rechecked locally
(`docs/testing.md` §3.38–3.39). Future candidates still require fresh
matching-SHA evidence.
Linux emulated viewport evidence cannot substitute for real devices or
assistive technology tests.

## Checklist

| Check | Expected |
|---|---|
| 390 px / phone | No page-wide horizontal overflow; task layers stack vertically; primary controls use comfortable tap targets. |
| 768 px / tablet | Layer cards scroll horizontally inside their card; selectors and navigation remain reachable. |
| 1280 px / desktop | Task graph and task details appear side by side; the graph scrolls within its own panel if needed. |
| Installable app shell | With `?preview=1&appShell=1`, the shell presents a synthetic install offer. The automated check uses Enter to request it once and retains focus and announced pending/dismissed state. Install options is a named disclosure; Copy app link reports synthetic failure and success, and focusing the read-only address selects the fixed `/command-center/app` URL. Shell controls and the address field meet the phone touch-size check. Actual OS installation remains a separate manual check. |
| Search | Search `handover` and verify that the record remains in layer 3, rather than being relabeled layer 1. |
| Status filter | Filter `Completed`, then switch sections and back. The selected task and filter should remain unchanged. |
| Compact task detail | Below 1280 px, focus a card and press Enter. Task details receives focus after the selected title is rendered; its accessible description names that title. Tab to Back to tasks and press Enter: focus returns to the same visible selected card, including when reopened. If a filter removes that card, Back to tasks focuses the named task graph without changing the filter. At 1280 px, task selection keeps focus on the card. |
| Attention opens tasks | In connected synthetic mode, use Needs me, focus Open task for Editorial review and press Enter. The fresh graph opens that exact task, with its detail title described on focus at every width. To exercise the unavailable pointer, open the fixture directly with `?preview=1&staleAttention=1`; Open task for Unavailable fixture task must focus the named graph and announce the unavailable result, leave every card unselected, and not request details for the missing ID. |
| Project sections | Tasks, IDE Workspace, Messages, Activity and Overview show one section at a time; hidden sections preserve their local component state. With **Connect records**, IDE Workspace renders populated Context & DAG (including cross-harness handoff checkpoints), Scoped files & artifacts (64-hex SHA-256), Session transcript, and Runtime console records plus pane filtering; Needs me, Replay and Observability contain the synthetic review, history and OTLP records. |
| Workspace sections | Select Connect records to use the mock viewer session; Project, Notifications and Settings remain accessible. Settings renders populated Planning team matrix (`Core planning`, `Available for planning`) and Tenant policy & org learning governance (`cap-create`, `prop-cap-1`). In Notifications, focus Open project for Research brief · sample and press Enter. Fresh workspace and project reads must confirm that exact project, then focus the Project workspace region with its name described. Open the fixture directly with `?preview=1&staleNotification=1` to exercise Unavailable fixture project: the named region announces the unavailable notice, project selection remains empty, and no substitute or missing-project detail is opened. |
| Devices | Settings initially renders `Fixture phone` and the `Editorial review` pointer. Select `Fixture tablet`: its loading state must not display the phone's content; on success the zero-count/empty result appears and acknowledgement is disabled. Select the phone again to restore its pointer and available acknowledgement. This is sample data only; device registration and acknowledgement cannot mutate the fixture. |
| Delivery opens tasks | In Settings, focus Open task for the phone's Editorial review pointer and press Enter. Fresh workspace/project/graph reads must select and focus that exact detail. Open the fixture directly with `?preview=1&staleDelivery=1` and activate Unavailable delivery task: focus the named graph, announce that the task is unavailable, leave all task cards unselected and issue no missing-task detail request. Opening must not acknowledge or write any record. |
| Keyboard | Tab reaches mode and section buttons, search and status controls. Each pressed button exposes its state and controlled section. |
| Isolation | No real account or project data is loaded; fixture mutations are rejected. |

Browser visual verification is distinct from API integration tests. This fixture does not verify authentication, a real WebSocket session, operating-system-native packaging, or external notification delivery. It does not simulate real execution.

Stop the dev server with Ctrl+C when finished.

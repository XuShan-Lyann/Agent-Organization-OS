// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !skipCi

package browsertest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/the-open-agent/openagent/internal/testenv"
)

// TestCommandCenterResponsivePanelsInBrowser builds only the development
// fixture into a temporary directory, then renders the real React component
// in an independent, temporary browser profile. It never contacts a backend.
func TestCommandCenterResponsivePanelsInBrowser(t *testing.T) {
	browser := testenv.RequireChromium(t)
	node := testenv.RequireBinary(t, "node")
	web, err := filepath.Abs(filepath.Join("..", "..", "..", "web"))
	if err != nil {
		t.Fatal(err)
	}
	testenv.RequirePath(t, filepath.Join(web, "node_modules", "vite", "package.json"))
	output := t.TempDir()
	buildCtx, cancelBuild := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancelBuild()
	build := exec.CommandContext(buildCtx, node, "--input-type=module", "-e", `
import {build} from "vite";
await build({logLevel:"error", build:{outDir:process.argv[1], emptyOutDir:false, rollupOptions:{input:"tests/command-center-responsive.html"}}});`, output)
	build.Dir = web
	if log, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build synthetic responsive fixture: %v\n%s", err, log)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(output)))
	defer server.Close()
	fixtureURL := server.URL + "/tests/command-center-responsive.html?preview=1&appShell=1&staleAttention=1&staleNotification=1&staleDelivery=1"
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(fixtureURL)
	if err != nil {
		t.Fatalf("serve built fixture: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("serve built fixture: HTTP %d", response.StatusCode)
	}
	allocatorOptions := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	allocatorOptions = append(allocatorOptions, chromedp.ExecPath(browser))
	allocator, cancelAllocator := chromedp.NewExecAllocator(context.Background(), allocatorOptions...)
	defer cancelAllocator()
	root, cancelRoot := chromedp.NewContext(allocator)
	defer cancelRoot()
	root, cancelTimeout := context.WithTimeout(root, 120*time.Second)
	defer cancelTimeout()
	if err := chromedp.Run(root); err != nil {
		t.Fatalf("start independent Chromium session: %v", err)
	}

	for _, width := range []int64{390, 768, 1280} {
		t.Run(fmt.Sprintf("%dpx", width), func(t *testing.T) {
			// Each size begins with fresh component state; navigation below uses
			// real keyboard events, not calls to a React state setter.
			tab, closeTab := chromedp.NewContext(root)
			defer closeTab()
			tab, cancelTab := context.WithTimeout(tab, 35*time.Second)
			defer cancelTab()
			run := func(actions ...chromedp.Action) {
				t.Helper()
				if err := chromedp.Run(tab, actions...); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(expr string) {
				t.Helper()
				var reached bool
				if err := chromedp.Run(tab, chromedp.Poll(expr, &reached, chromedp.WithPollingTimeout(12*time.Second))); err != nil {
					var visible string
					_ = chromedp.Run(tab, chromedp.Evaluate(`document.body.innerText.slice(0, 1500)`, &visible))
					t.Fatalf("browser condition %s: %v\nvisible: %s", expr, err, visible)
				}
			}
			check := func(expr string) {
				t.Helper()
				var ok bool
				run(chromedp.Evaluate(expr, &ok))
				if !ok {
					t.Errorf("rendered assertion failed: %s", expr)
				}
			}
			checkLayout := func() {
				t.Helper()
				check(fmt.Sprintf(`innerWidth === %d && document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1`, width))
				if width < 640 {
					check(`Array.from(document.querySelectorAll('[data-command-center] button')).filter(b => b.getClientRects().length).every(b => b.getBoundingClientRect().height >= 44)`)
					check(`Array.from(document.querySelectorAll('[data-command-center] input:not([type=checkbox]):not([type=radio]), [data-command-center] select')).filter(e => e.getClientRects().length).every(e => parseFloat(getComputedStyle(e).fontSize) >= 16)`)
					check(`Array.from(document.querySelectorAll('[data-command-center-app-shell] button, [data-command-center-app-shell] a.inline-flex')).filter(b => b.getClientRects().length).every(b => b.getBoundingClientRect().height >= 44)`)
					check(`Array.from(document.querySelectorAll('[data-command-center-app-shell] > div > section input')).filter(e => e.getClientRects().length).every(e => e.getBoundingClientRect().height >= 44 && parseFloat(getComputedStyle(e).fontSize) >= 16)`)
				}
			}
			run(chromedp.EmulateViewport(width, 900))
			// Wait for the real React DOM, not an incidental browser load-event
			// sequence that varies across Chromium/CDP versions.
			run(chromedp.ActionFunc(func(ctx context.Context) error {
				_, _, errorText, err := page.Navigate(fixtureURL).Do(ctx)
				if err != nil {
					return err
				}
				if errorText != "" {
					return fmt.Errorf("navigate fixture: %s", errorText)
				}
				return nil
			}))
			// Use the production PWA shell with a synthetic browser offer. Its
			// stable action/live regions must survive prompting and dismissal;
			// no real browser install, clipboard or account operation is used.
			const appInstall = `[data-command-center-app-shell] > div > section button[aria-disabled]`
			const appGuide = `[data-command-center-app-shell] > div > section button[aria-controls]`
			const appCopy = `[data-command-center-app-shell] > div > section button[aria-describedby]:not([aria-disabled])`
			const appAddress = `[data-command-center-app-shell] > div > section input[readonly]`
			const appNetwork = `[data-command-center-app-shell] > div > div[role="status"]`
			run(chromedp.WaitVisible(appInstall, chromedp.ByQuery))
			var appProbeInstalled bool
			run(chromedp.Evaluate(`(() => {
				window.fixtureInstallAction = document.querySelector('`+appInstall+`');
				window.fixtureInstallStatus = document.getElementById(window.fixtureInstallAction.getAttribute('aria-describedby'));
				window.fixtureNetworkStatus = document.querySelector('`+appNetwork+`');
				window.fixtureCopyStatus = document.getElementById(document.querySelector('`+appCopy+`').getAttribute('aria-describedby'));
				window.fixtureInstallRequests = 0;
				window.addEventListener('fixture-install-prompted', () => window.fixtureInstallRequests++);
				return true;
			})()`, &appProbeInstalled))
			check(`window.fixtureInstallAction.getAttribute('aria-disabled') === 'false' && window.fixtureInstallStatus.getAttribute('role') === 'status' && window.fixtureInstallStatus.getAttribute('aria-live') === 'polite'`)
			run(chromedp.Focus(appInstall, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`window.fixtureInstallStatus.textContent === 'Waiting for the browser…' && window.fixtureInstallAction.getAttribute('aria-disabled') === 'true'`)
			check(`document.querySelector('` + appInstall + `') === window.fixtureInstallAction && document.activeElement === window.fixtureInstallAction && !window.fixtureInstallAction.disabled && window.fixtureInstallRequests === 1`)
			run(chromedp.KeyEvent(kb.Enter))
			var appFixtureEvent bool
			run(chromedp.Evaluate(`window.dispatchEvent(new Event('fixture-install-dismissed'))`, &appFixtureEvent))
			wait(`window.fixtureInstallStatus.textContent === 'Installation dismissed'`)
			check(`document.querySelector('` + appInstall + `') === window.fixtureInstallAction && document.getElementById(window.fixtureInstallAction.getAttribute('aria-describedby')) === window.fixtureInstallStatus && document.activeElement === window.fixtureInstallAction && window.fixtureInstallRequests === 1`)
			run(chromedp.Evaluate(`window.dispatchEvent(new Event('fixture-network-offline'))`, &appFixtureEvent))
			wait(`window.fixtureNetworkStatus.textContent.includes('Device is offline.')`)
			check(`document.querySelector('` + appNetwork + `') === window.fixtureNetworkStatus && document.activeElement === window.fixtureInstallAction`)
			run(chromedp.Evaluate(`window.dispatchEvent(new Event('fixture-network-online'))`, &appFixtureEvent))
			wait(`window.fixtureNetworkStatus.textContent.includes('Server availability is checked separately.')`)
			run(chromedp.KeyEvent(kb.Tab))
			wait(`document.activeElement === document.querySelector('` + appGuide + `')`)
			run(chromedp.KeyEvent(kb.Enter))
			wait(`(() => {const button = document.querySelector('` + appGuide + `'); return button.getAttribute('aria-expanded') === 'true' && !document.getElementById(button.getAttribute('aria-controls')).hidden;})()`)
			run(chromedp.KeyEvent(kb.Tab))
			wait(`document.activeElement === document.querySelector('` + appCopy + `')`)
			run(chromedp.KeyEvent(kb.Enter))
			wait(`window.fixtureCopyStatus.textContent.includes('Clipboard unavailable.')`)
			check(`document.getElementById(document.querySelector('` + appCopy + `').getAttribute('aria-describedby')) === window.fixtureCopyStatus && document.activeElement === document.querySelector('` + appCopy + `')`)
			run(chromedp.KeyEvent(kb.Tab))
			wait(`document.activeElement === document.querySelector('` + appAddress + `')`)
			check(`(() => {const input = document.querySelector('` + appAddress + `'); return input.readOnly && input.value === location.origin + '/command-center/app' && input.selectionStart === 0 && input.selectionEnd === input.value.length;})()`)
			checkLayout()
			run(chromedp.Focus(appCopy, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`window.fixtureCopyStatus.textContent === 'App link copied.'`)
			check(`document.getElementById(document.querySelector('` + appCopy + `').getAttribute('aria-describedby')) === window.fixtureCopyStatus && document.activeElement === document.querySelector('` + appCopy + `')`)
			run(chromedp.Focus(appGuide, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`(() => {const button = document.querySelector('` + appGuide + `'); return button.getAttribute('aria-expanded') === 'false' && document.getElementById(button.getAttribute('aria-controls')).hidden;})()`)
			run(chromedp.WaitVisible(`[data-command-center] > header button:nth-of-type(2)`, chromedp.ByQuery))
			run(chromedp.Click(`[data-command-center] > header button:nth-of-type(2)`, chromedp.ByQuery))
			wait(`!!document.querySelector('nav[aria-label="Project sections"]')`)
			checkLayout()
			if width < 768 {
				check(`getComputedStyle(document.querySelector('[data-testid="task-layers"]')).flexDirection === 'column'`)
			} else {
				check(`getComputedStyle(document.querySelector('[data-testid="task-layers"]')).flexDirection === 'row'`)
			}
			// A compact keyboard round trip must focus the newly rendered task,
			// then return to the same card. A filtered-away card has a named
			// list-region fallback. Wide layouts keep the keyboard on the card.
			const researchCard = `button[data-task-card="research"]`
			const taskGraph = `[role="region"][aria-label="Task dependency graph"]`
			const taskDetail = `[role="region"][aria-label="Task details"]`
			run(chromedp.WaitVisible(researchCard, chromedp.ByQuery))
			var focusProbeInstalled bool
			run(chromedp.Evaluate(`(() => {
				window.fixtureTaskFocusDescription = "";
				document.addEventListener("focusin", event => {
					if (event.target.matches?.('[role="region"][aria-label="Task details"]')) {
						window.fixtureTaskFocusDescription = document.getElementById(event.target.getAttribute('aria-describedby'))?.textContent || "";
					}
				});
				return true;
			})()`, &focusProbeInstalled))
			check(`document.querySelector('` + researchCard + `').getAttribute('aria-pressed') === 'false'`)
			run(chromedp.Focus(researchCard, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.querySelector('` + researchCard + `')?.getAttribute('aria-pressed') === 'true' && document.querySelector('` + taskDetail + ` h3')?.textContent === 'Summarize supporting notes'`)
			if width < 1280 {
				wait(`document.activeElement === document.querySelector('` + taskDetail + `')`)
				check(`window.fixtureTaskFocusDescription === 'Summarize supporting notes'`)
				run(chromedp.KeyEvent(kb.Tab))
				wait(`document.activeElement?.textContent.trim() === 'Back to tasks'`)
				run(chromedp.KeyEvent(kb.Enter))
				wait(`document.activeElement === document.querySelector('` + researchCard + `') && document.activeElement.getAttribute('aria-pressed') === 'true'`)
				// Reopening the already-selected card must work without depending
				// on a changed selected task ID.
				run(chromedp.KeyEvent(kb.Enter))
				wait(`document.activeElement === document.querySelector('` + taskDetail + `')`)
				run(chromedp.SendKeys(`input[placeholder="Title, ID or objective"]`, "editorial", chromedp.ByQuery))
				wait(`!document.querySelector('` + researchCard + `') && document.querySelector('` + taskDetail + ` h3')?.textContent === 'Summarize supporting notes'`)
				run(chromedp.Focus(`//div[@role='region' and @aria-label='Task details']//button[normalize-space(.)='Back to tasks']`, chromedp.BySearch), chromedp.KeyEvent(kb.Enter))
				wait(`document.activeElement === document.querySelector('` + taskGraph + `')`)
				check(`document.querySelector('input[placeholder="Title, ID or objective"]').value === 'editorial'`)
			} else {
				check(`document.activeElement === document.querySelector('` + researchCard + `') && window.fixtureTaskFocusDescription === ''`)
			}
			// Validate keyboard focus, pressed state and the controlled section.
			const tasks = `nav[aria-label="Project sections"] button[aria-controls$="-tasks"]`
			run(chromedp.Focus(tasks, chromedp.ByQuery), chromedp.KeyEvent(kb.Home))
			wait(`document.activeElement?.textContent === 'Needs me' && document.activeElement.getAttribute('aria-pressed') === 'true'`)
			check(`!document.querySelector('section[id$="-attention"]').hidden && document.querySelector('section[id$="-tasks"]').hidden`)
			wait(`document.querySelector('section[id$="-attention"]').innerText.includes('Editorial review')`)
			checkLayout()
			run(chromedp.KeyEvent(kb.ArrowRight))
			wait(`document.activeElement?.textContent === 'Tasks' && document.activeElement.getAttribute('aria-pressed') === 'true'`)
			run(chromedp.KeyEvent(kb.ArrowLeft))
			wait(`document.activeElement?.textContent === 'Needs me' && document.activeElement.getAttribute('aria-pressed') === 'true'`)
			// Attention navigation must read a fresh graph once more, focus the
			// exact task at every width, and never open a substitute for a stale
			// pointer. The fixture opt-in exposes a pointer absent from its graph.
			var attentionProbeInstalled bool
			run(chromedp.Evaluate(`(() => {
				const originalFetch = window.fetch;
				window.fixtureAttentionGraphReads = 0;
				window.fixtureUnavailableDetailReads = 0;
				window.fetch = (input, init) => {
					const path = new URL(input instanceof Request ? input.url : String(input), location.origin).pathname;
					if (path.endsWith('/projects/sample-project/graph')) window.fixtureAttentionGraphReads++;
					if (path.includes('/tasks/unavailable-fixture-task/')) window.fixtureUnavailableDetailReads++;
					return originalFetch(input, init);
				};
				return true;
			})()`, &attentionProbeInstalled))
			const openReview = `section[id$="-attention"] button[aria-label="Open task: Editorial review"]`
			run(chromedp.WaitVisible(openReview, chromedp.ByQuery), chromedp.Focus(openReview, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + taskDetail + `') && document.querySelector('button[data-task-card="review"]')?.getAttribute('aria-pressed') === 'true' && document.querySelector('` + taskDetail + ` h3')?.textContent === 'Editorial review'`)
			wait(`document.querySelector('` + taskDetail + `')?.innerText.includes('1 unconfirmed execution termination(s); retries and new runs stay blocked until confirmed.')`)
			check(`window.fixtureTaskFocusDescription === 'Editorial review' && window.fixtureAttentionGraphReads >= 1`)
			check(`!document.querySelector('section[id$="-tasks"]').hidden && document.querySelector('section[id$="-attention"]').hidden`)
			run(chromedp.Focus(tasks, chromedp.ByQuery), chromedp.KeyEvent(kb.Home))
			const openUnavailable = `section[id$="-attention"] button[aria-label="Open task: Unavailable fixture task"]`
			run(chromedp.WaitVisible(openUnavailable, chromedp.ByQuery), chromedp.Focus(openUnavailable, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + taskGraph + `') && document.querySelector('` + taskGraph + `').innerText.includes('The requested task is unavailable') && !document.querySelector('button[data-task-card][aria-pressed="true"]')`)
			check(`document.querySelector('` + taskDetail + `').innerText.includes('Select a task to inspect its records.') && !document.querySelector('` + taskDetail + `').hasAttribute('aria-describedby')`)
			check(`window.fixtureAttentionGraphReads >= 2 && window.fixtureUnavailableDetailReads === 0`)
			checkLayout()
			// These sections are hydrated through the production REST client and
			// must render populated synthetic content, not just empty cards.
			for _, panel := range []struct{ suffix, content string }{{"workspace", "IDE multi-panel workbench"}, {"replay", "Reconstructed task states"}, {"observability", "fixture.execution"}} {
				panelBtn := `nav[aria-label="Project sections"] button[aria-controls$="-` + panel.suffix + `"]`
				run(chromedp.WaitVisible(panelBtn, chromedp.ByQuery), chromedp.Focus(panelBtn, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
				wait(fmt.Sprintf(`document.querySelector('section[id$="-%s"]:not([hidden])')?.innerText.includes(%q)`, panel.suffix, panel.content))
				switch panel.suffix {
				case "workspace":
					wait(`(() => { const s = document.querySelector('section[id$="-workspace"]:not([hidden])'); return !!s && s.innerText.includes('Synthetic read-only handoff checkpoint') && s.innerText.includes('mock-local') && s.innerText.includes('fixture verification output line 1') && s.innerText.includes('33333333') && s.innerText.includes('Termination unconfirmed') && s.innerText.includes('Execution termination is unconfirmed; retries and new runs stay blocked until confirmed.'); })()`)
					checkLayout()
					scopedBtn := `//section[contains(@id, '-workspace') and not(@hidden)]//div[@role='group' and @aria-label='IDE panel filter']//button[normalize-space(.)='Scoped files & artifacts']`
					run(chromedp.WaitVisible(scopedBtn, chromedp.BySearch), chromedp.Focus(scopedBtn, chromedp.BySearch), chromedp.KeyEvent(kb.Enter))
					wait(`(() => { const s = document.querySelector('section[id$="-workspace"]:not([hidden])'); return !!s && !!s.querySelector('section[aria-label="Scoped files & artifacts"]') && !s.querySelector('section[aria-label="Runtime console"]'); })()`)
					checkLayout()
					allPanesBtn := `//section[contains(@id, '-workspace') and not(@hidden)]//div[@role='group' and @aria-label='IDE panel filter']//button[normalize-space(.)='All panes']`
					run(chromedp.WaitVisible(allPanesBtn, chromedp.BySearch), chromedp.Focus(allPanesBtn, chromedp.BySearch), chromedp.KeyEvent(kb.Enter))
					wait(`(() => { const s = document.querySelector('section[id$="-workspace"]:not([hidden])'); return !!s && !!s.querySelector('section[aria-label="Runtime console"]'); })()`)
				case "replay":
					wait(`document.querySelector('section[id$="-replay"]').innerText.includes('Editorial review')`)
				default:
					wait(`document.querySelector('section[id$="-observability"]').innerText.includes('fixture.cost') && document.querySelector('section[id$="-observability"]').innerText.includes('Capability & read-only diagnostics')`)
				}
				checkLayout()
			}
			run(chromedp.KeyEvent(kb.End))
			wait(`document.activeElement?.textContent === 'Overview' && document.activeElement.getAttribute('aria-pressed') === 'true'`)
			settingsBtn := `nav[aria-label="Workspace sections"] button[aria-controls$="-settings"]`
			run(chromedp.WaitVisible(settingsBtn, chromedp.ByQuery), chromedp.Focus(settingsBtn, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`(() => { const s = document.querySelector('section[id$="-settings"]:not([hidden])'); return !!s && s.innerText.includes('Fixture phone') && s.innerText.includes('Editorial review') && s.innerText.includes('Planning team matrix (FR-025)') && s.innerText.includes('Core planning') && s.innerText.includes('Available for planning') && s.innerText.includes('cap-create') && s.innerText.includes('prop-cap-1'); })()`)
			checkLayout()
			// Switch between a populated and a genuinely empty device. The
			// current selection and confirmation control must agree with its
			// own pointer result at every viewport.
			run(chromedp.Click(`//section[contains(@id, '-settings') and not(@hidden)]//button[span[normalize-space(.)='Fixture tablet']]`, chromedp.BySearch))
			wait(`(() => {const s = document.querySelector('section[id$="-settings"]:not([hidden])'); return !!s && s.innerText.includes('Nothing pending for this device.') && !s.innerText.includes('Editorial review');})()`)
			check(`Array.from(document.querySelectorAll('section[id$="-settings"] button')).find(b => b.textContent.includes('Fixture tablet'))?.getAttribute('aria-pressed') === 'true'`)
			check(`Array.from(document.querySelectorAll('section[id$="-settings"] button')).find(b => b.textContent.trim() === 'Acknowledge shown')?.disabled === true`)
			checkLayout()
			run(chromedp.Click(`//section[contains(@id, '-settings') and not(@hidden)]//button[span[normalize-space(.)='Fixture phone']]`, chromedp.BySearch))
			wait(`(() => {const s = document.querySelector('section[id$="-settings"]:not([hidden])'); return !!s && s.innerText.includes('Editorial review') && !s.innerText.includes('Nothing pending for this device.');})()`)
			check(`Array.from(document.querySelectorAll('section[id$="-settings"] button')).find(b => b.textContent.includes('Fixture phone'))?.getAttribute('aria-pressed') === 'true'`)
			check(`Array.from(document.querySelectorAll('section[id$="-settings"] button')).find(b => b.textContent.trim() === 'Acknowledge shown')?.disabled === false`)
			checkLayout()
			check(`Array.from(document.querySelectorAll('nav[aria-label="Workspace sections"] button')).every(b => !!document.getElementById(b.getAttribute('aria-controls')))`)
			// A device pointer is a routing hint, not a command. Confirm both
			// catalogs and the task graph again before focusing the exact task.
			// An unavailable pointer leaves the graph unselected, with no writes.
			var deliveryProbeInstalled bool
			run(chromedp.Evaluate(`(() => {
				const fetchBefore = window.fetch;
				window.fixtureDeliveryWorkspaceReads = 0;
				window.fixtureDeliveryProjectReads = 0;
				window.fixtureDeliveryGraphReads = 0;
				window.fixtureUnavailableDeliveryReads = 0;
				window.fixtureDeliveryWrites = 0;
				window.fixtureTaskFocusDescription = '';
				window.fetch = (input, init) => {
					const path = new URL(input instanceof Request ? input.url : String(input), location.origin).pathname;
					const method = (init?.method || (input instanceof Request ? input.method : 'GET')).toUpperCase();
					if (path.endsWith('/v1/workspaces')) window.fixtureDeliveryWorkspaceReads++;
					if (path.endsWith('/v1/projects')) window.fixtureDeliveryProjectReads++;
					if (path.endsWith('/projects/sample-project/graph')) window.fixtureDeliveryGraphReads++;
					if (path.includes('/tasks/unavailable-delivery-task/')) window.fixtureUnavailableDeliveryReads++;
					if (method !== 'GET') window.fixtureDeliveryWrites++;
					return fetchBefore(input, init);
				};
				return true;
			})()`, &deliveryProbeInstalled))
			const openDeliveryReview = `section[id$="-settings"] button[aria-label="Open delivery task: Editorial review"]`
			run(chromedp.WaitVisible(openDeliveryReview, chromedp.ByQuery), chromedp.Focus(openDeliveryReview, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + taskDetail + `') && document.querySelector('button[data-task-card="review"]')?.getAttribute('aria-pressed') === 'true' && document.querySelector('` + taskDetail + ` h3')?.textContent === 'Editorial review'`)
			check(`window.fixtureTaskFocusDescription === 'Editorial review' && window.fixtureDeliveryWorkspaceReads >= 1 && window.fixtureDeliveryProjectReads >= 1 && window.fixtureDeliveryGraphReads >= 1 && window.fixtureDeliveryWrites === 0`)
			checkLayout()
			const settingsSection = `nav[aria-label="Workspace sections"] button[aria-controls$="-settings"]`
			run(chromedp.Focus(settingsSection, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			const openUnavailableDelivery = `section[id$="-settings"] button[aria-label="Open delivery task: Unavailable delivery task"]`
			run(chromedp.WaitVisible(openUnavailableDelivery, chromedp.ByQuery), chromedp.Focus(openUnavailableDelivery, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + taskGraph + `') && document.querySelector('` + taskGraph + `').innerText.includes('The requested task is unavailable') && !document.querySelector('button[data-task-card][aria-pressed="true"]')`)
			check(`document.querySelector('` + taskDetail + `').innerText.includes('Select a task to inspect its records.') && !document.querySelector('` + taskDetail + `').hasAttribute('aria-describedby')`)
			check(`window.fixtureDeliveryWorkspaceReads >= 2 && window.fixtureDeliveryProjectReads >= 2 && window.fixtureDeliveryGraphReads >= 2 && window.fixtureUnavailableDeliveryReads === 0 && window.fixtureDeliveryWrites === 0`)
			checkLayout()
			// The current project is already cached. Opening it from a workspace
			// notification still requires fresh catalogs and committed focus.
			// A second, opt-in stale pointer must never open another project.
			const notificationSection = `nav[aria-label="Workspace sections"] button[aria-controls$="-notifications"]`
			const projectRegion = `section[id$="-project"][aria-label="Project workspace"]`
			run(chromedp.Focus(notificationSection, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			var notificationProbeInstalled bool
			run(chromedp.Evaluate(`(() => {
				const fetchBefore = window.fetch;
				window.fixtureNotificationWorkspaceReads = 0;
				window.fixtureNotificationProjectReads = 0;
				window.fixtureUnavailableProjectReads = 0;
				window.fixtureProjectFocusDescription = "";
				window.fetch = (input, init) => {
					const path = new URL(input instanceof Request ? input.url : String(input), location.origin).pathname;
					if (path.endsWith('/v1/workspaces')) window.fixtureNotificationWorkspaceReads++;
					if (path.endsWith('/v1/projects')) window.fixtureNotificationProjectReads++;
					if (path.includes('/projects/unavailable-fixture-project/')) window.fixtureUnavailableProjectReads++;
					return fetchBefore(input, init);
				};
				document.addEventListener('focusin', event => {
					if (event.target.matches?.('section[id$="-project"][aria-label="Project workspace"]')) {
						window.fixtureProjectFocusDescription = document.getElementById(event.target.getAttribute('aria-describedby'))?.textContent || "";
					}
				});
				return true;
			})()`, &notificationProbeInstalled))
			const openCurrentProject = `section[id$="-notifications"] button[aria-label="Open project: Research brief · sample"]`
			run(chromedp.WaitVisible(openCurrentProject, chromedp.ByQuery), chromedp.Focus(openCurrentProject, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + projectRegion + `') && window.fixtureProjectFocusDescription.includes('Research brief · sample')`)
			wait(`!!document.querySelector('` + projectRegion + ` nav[aria-label="Project sections"]')`)
			check(`window.fixtureNotificationWorkspaceReads >= 1 && window.fixtureNotificationProjectReads >= 1 && !document.querySelector('` + projectRegion + `').hidden`)
			run(chromedp.Focus(notificationSection, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			const openMissingProject = `section[id$="-notifications"] button[aria-label="Open project: Unavailable fixture project"]`
			run(chromedp.WaitVisible(openMissingProject, chromedp.ByQuery), chromedp.Focus(openMissingProject, chromedp.ByQuery), chromedp.KeyEvent(kb.Enter))
			wait(`document.activeElement === document.querySelector('` + projectRegion + `') && window.fixtureProjectFocusDescription.includes('The requested project is unavailable') && !document.querySelector('` + projectRegion + ` nav[aria-label="Project sections"]')`)
			check(`window.fixtureNotificationWorkspaceReads >= 2 && window.fixtureNotificationProjectReads >= 2 && window.fixtureUnavailableProjectReads === 0`)
			check(`document.querySelector('select:has(option[value="sample-workspace"])')?.value === 'sample-workspace' && document.querySelector('select:has(option[value="sample-project"])')?.value === ''`)
			checkLayout()
		})
	}
}

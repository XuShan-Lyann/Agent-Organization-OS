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
	fixtureURL := server.URL + "/tests/command-center-responsive.html?preview=1"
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
			run(chromedp.WaitVisible(`[data-command-center] > header button:nth-of-type(2)`, chromedp.ByQuery))
			run(chromedp.Click(`[data-command-center] > header button:nth-of-type(2)`, chromedp.ByQuery))
			wait(`!!document.querySelector('nav[aria-label="Project sections"]')`)
			checkLayout()
			if width < 768 {
				check(`getComputedStyle(document.querySelector('[data-testid="task-layers"]')).flexDirection === 'column'`)
			} else {
				check(`getComputedStyle(document.querySelector('[data-testid="task-layers"]')).flexDirection === 'row'`)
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
			// These sections are hydrated through the production REST client and
			// must render populated synthetic content, not just empty cards.
			for _, panel := range []struct{ suffix, content string }{{"replay", "Reconstructed task states"}, {"observability", "fixture.execution"}} {
				run(chromedp.Click(`nav[aria-label="Project sections"] button[aria-controls$="-`+panel.suffix+`"]`, chromedp.ByQuery))
				wait(fmt.Sprintf(`document.querySelector('section[id$="-%s"]:not([hidden])')?.innerText.includes(%q)`, panel.suffix, panel.content))
				if panel.suffix == "replay" {
					wait(`document.querySelector('section[id$="-replay"]').innerText.includes('Editorial review')`)
				} else {
					wait(`document.querySelector('section[id$="-observability"]').innerText.includes('fixture.cost') && document.querySelector('section[id$="-observability"]').innerText.includes('Capability & read-only diagnostics')`)
				}
				checkLayout()
			}
			run(chromedp.KeyEvent(kb.End))
			wait(`document.activeElement?.textContent === 'Overview' && document.activeElement.getAttribute('aria-pressed') === 'true'`)
			run(chromedp.Click(`nav[aria-label="Workspace sections"] button[aria-controls$="-settings"]`, chromedp.ByQuery))
			wait(`document.querySelector('section[id$="-settings"]:not([hidden])')?.innerText.includes('Fixture phone') && document.querySelector('section[id$="-settings"]').innerText.includes('Editorial review')`)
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
		})
	}
}

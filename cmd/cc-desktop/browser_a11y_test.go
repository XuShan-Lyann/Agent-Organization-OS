// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !skipCi

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	cc "github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/internal/testenv"
)

func dispatchCtrlKey(key, code string, keyCode int64) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		const modCtrl = 2
		if err := input.DispatchKeyEvent(input.KeyDown).
			WithModifiers(modCtrl).
			WithKey(key).
			WithCode(code).
			WithWindowsVirtualKeyCode(keyCode).
			WithNativeVirtualKeyCode(keyCode).
			Do(ctx); err != nil {
			return err
		}
		return input.DispatchKeyEvent(input.KeyUp).
			WithModifiers(modCtrl).
			WithKey(key).
			WithCode(code).
			WithWindowsVirtualKeyCode(keyCode).
			WithNativeVirtualKeyCode(keyCode).
			Do(ctx)
	})
}

func TestDesktopWorkbenchRenderedAndAccessibilityInBrowser(t *testing.T) {
	browser := testenv.RequireChromium(t)

	ctx := context.Background()
	store, err := cc.Open(filepath.Join(t.TempDir(), "browser-a11y.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	owner := cc.Principal{TenantID: "org-ba11y", ActorID: "owner-1", Kind: cc.Human}
	mock1 := cc.Principal{TenantID: "org-ba11y", ActorID: "mock-1", Kind: cc.Mock}
	org, err := store.CreateOrganization(ctx, owner, "ba11y-org", "Browser A11y Org")
	if err != nil {
		t.Fatal(err)
	}
	owner.TenantID = org.ID
	mock1.TenantID = org.ID

	for _, proj := range []struct{ key, id, name string }{
		{"ba11y-pa", "alpha", "Alpha Project"},
		{"ba11y-pb", "beta", "Beta Project"},
	} {
		if _, err := store.CreateProject(ctx, owner, proj.key, proj.id, proj.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateAgent(ctx, owner, "ba11y-ag-1", cc.DefaultWorkspace, mock1.ActorID, "Mock Worker"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterMock(ctx, owner, "ba11y-rm-1", "alpha", mock1.ActorID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTask(ctx, owner, "ba11y-t1", "alpha", cc.NewTask{
		ID: "a-1", Title: "Running task a-1", Objective: "Run background job", Acceptance: "done", Budget: 20,
	}); err != nil {
		t.Fatal(err)
	}
	t2, err := store.CreateTask(ctx, owner, "ba11y-t2", "alpha", cc.NewTask{
		ID: "a-2", Title: "Review task a-2", Objective: "Inspect verified deliverable", Acceptance: "preview matches", Budget: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	cl2, err := store.Claim(ctx, mock1, "ba11y-cl2", "alpha", t2.ID, cc.Claim{Version: t2.Version, LeaseSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := store.Start(ctx, mock1, "ba11y-st2", "alpha", t2.ID, cc.LeaseCommand{Version: cl2.Version, LeaseID: cl2.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	const previewText = "verified desktop browser preview\n"
	sum := sha256.Sum256([]byte(previewText))
	artHash := hex.EncodeToString(sum[:])
	if _, err := store.SubmitResult(ctx, mock1, "ba11y-sub2", "alpha", t2.ID, cc.Result{
		LeaseCommand: cc.LeaseCommand{Version: st2.Version, LeaseID: st2.LeaseID},
		ArtifactHash: artHash, Evidence: "rendered preview fixture", Usage: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AttachArtifactContent(ctx, mock1, "ba11y-att2", "alpha", t2.ID, 1, cc.ArtifactContentUpload{
		Hash: artHash, Content: []byte(previewText),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SendMessage(ctx, owner, "ba11y-msg1", "alpha", cc.NewMessage{
		Type: cc.MessageSend, TaskID: t2.ID, Text: "Browser accessibility check room message",
	}); err != nil {
		t.Fatal(err)
	}

	const ownerSecret = "ccpat_synthetic_browser_a11y_token_1234"
	ccSrv := httptest.NewServer(cc.NewHTTPHandler(store, func(r *http.Request) (cc.Principal, error) {
		if r.Header.Get("Authorization") != "Bearer "+ownerSecret {
			return cc.Principal{}, cc.ErrDenied
		}
		return owner, nil
	}))
	defer ccSrv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	app, err := newDesktopApp(host, t.TempDir(), true, ccSrv.Client())
	if err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.vault.Set("ba11y-cred", ownerSecret); err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	prof := Profile{
		ID: "prof-main", Label: "Browser A11y Server", BaseURL: ccSrv.URL, WorkspaceID: cc.DefaultWorkspace,
		AuthMode: "bearer", CredentialRef: "ba11y-cred", DeviceID: "desk-ba11y", DeviceLabel: "Desktop A11y",
		DefaultProjectID: "alpha",
	}
	if _, err := app.profiles.Upsert(prof); err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	app.activeProfile = &prof

	srv := &http.Server{Handler: app}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	targetURL := "http://" + host + "/desktop?project=alpha&task=a-2"

	allocOpts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	allocOpts = append(allocOpts, chromedp.ExecPath(browser))
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()

	tabCtx, cancelTab := chromedp.NewContext(allocCtx)
	defer cancelTab()
	tabCtx, cancelTimeout := context.WithTimeout(tabCtx, 90*time.Second)
	defer cancelTimeout()

	var (
		errMu     sync.Mutex
		jsErrors  []string
		cspErrors []string
	)
	chromedp.ListenTarget(tabCtx, func(ev any) {
		switch e := ev.(type) {
		case *cdpruntime.EventExceptionThrown:
			errMu.Lock()
			jsErrors = append(jsErrors, e.ExceptionDetails.Error())
			errMu.Unlock()
		case *cdpruntime.EventConsoleAPICalled:
			if e.Type == cdpruntime.APITypeError {
				var parts []string
				for _, arg := range e.Args {
					if arg.Value != nil {
						parts = append(parts, string(arg.Value))
					} else if arg.Description != "" {
						parts = append(parts, arg.Description)
					}
				}
				joined := strings.Join(parts, " ")
				if strings.Contains(strings.ToLower(joined), "content security policy") || strings.Contains(strings.ToLower(joined), "csp") {
					errMu.Lock()
					cspErrors = append(cspErrors, joined)
					errMu.Unlock()
				}
			}
		}
	})

	run := func(t *testing.T, actions ...chromedp.Action) {
		t.Helper()
		if err := chromedp.Run(tabCtx, actions...); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(t *testing.T, expr string) {
		t.Helper()
		var ok bool
		if err := chromedp.Run(tabCtx, chromedp.Poll(expr, &ok, chromedp.WithPollingTimeout(12*time.Second))); err != nil {
			var title string
			_ = chromedp.Run(tabCtx, chromedp.Evaluate(`document.getElementById("active-task-title")?.textContent || ""`, &title))
			t.Fatalf("condition %s failed: %v (active-task-title=%q)", expr, err, title)
		}
	}
	check := func(t *testing.T, expr string) {
		t.Helper()
		var ok bool
		run(t, chromedp.Evaluate(expr, &ok))
		if !ok {
			t.Fatalf("rendered assertion failed: %s", expr)
		}
	}

	// Desktop 3-pane viewport: 1440x900
	run(t, chromedp.EmulateViewport(1440, 900))
	run(t, emulation.SetFocusEmulationEnabled(true))
	run(t, chromedp.ActionFunc(func(ctx context.Context) error {
		_, _, errorText, err := page.Navigate(targetURL).Do(ctx)
		if err != nil {
			return err
		}
		if errorText != "" {
			return fmt.Errorf("navigate desktop: %s", errorText)
		}
		return nil
	}))

	wait(t, `document.getElementById("active-task-title")?.textContent.includes("a-2") && document.getElementById("governance-bar")?.getAttribute("data-context-state") === "ready"`)

	// Zero horizontal overflow, side-by-side 3-pane geometry, landmarks, live regions, single h1, zero inline styles, and 100% accessible names.
	t.Run("three_pane_landmarks_and_accessible_names", func(t *testing.T) {
		check(t, `document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1`)
		check(t, `(() => {
			const l = document.getElementById("pane-left").getBoundingClientRect();
			const c = document.getElementById("pane-center").getBoundingClientRect();
			const r = document.getElementById("pane-right").getBoundingClientRect();
			return l.width >= 250 && c.width >= 400 && r.width >= 350 && l.right <= c.left + 2 && c.right <= r.left + 2;
		})()`)
		check(t, `Boolean(document.querySelector("header") && document.querySelector("main#pane-center") && document.querySelector("aside#pane-left") && document.querySelector("aside#pane-right") && document.querySelector("footer") && document.querySelector("a.skip-link") && document.querySelectorAll("h1").length === 1 && document.querySelector('[role="status"][aria-live="polite"]') && document.querySelector('[role="log"][aria-live="polite"]'))`)
		check(t, `document.querySelectorAll("[style]").length === 0`)
		check(t, `(() => {
			const controls = Array.from(document.querySelectorAll("button, input, select, textarea")).filter((el) => !el.hidden && el.getClientRects().length > 0);
			return controls.length > 0 && controls.every((el) => {
				if (el.getAttribute("aria-label")?.trim()) return true;
				const labelledBy = el.getAttribute("aria-labelledby")?.trim();
				if (labelledBy && labelledBy.split(/\s+/).some((id) => document.getElementById(id)?.textContent?.trim())) return true;
				if (el.id && document.querySelector('label[for="' + el.id + '"]')?.textContent?.trim()) return true;
				if (el.closest("label")?.textContent?.trim()) return true;
				if ((el.tagName === "BUTTON") && el.textContent?.trim()) return true;
				return false;
			});
		})()`)
	})

	// Skip-link becomes visible with focus outline on real keyboard Tab, Enter focuses #pane-center, and Ctrl+B toggles left pane.
	t.Run("skip_link_and_pane_toggle_shortcuts", func(t *testing.T) {
		var blurred bool
		run(t, chromedp.Evaluate(`(() => { document.activeElement?.blur?.(); return true; })()`, &blurred))
		run(t, chromedp.KeyEvent(kb.Tab))
		wait(t, `document.activeElement === document.querySelector("a.skip-link")`)
		check(t, `(() => {
			const s = document.querySelector("a.skip-link");
			const rect = s.getBoundingClientRect();
			const cs = getComputedStyle(s);
			return rect.top >= 0 && rect.height >= 20 && cs.outlineStyle !== "none";
		})()`)
		run(t, chromedp.KeyEvent(kb.Enter))
		wait(t, `document.activeElement?.id === "pane-center"`)

		run(t, dispatchCtrlKey("b", "KeyB", 66))
		wait(t, `document.getElementById("toggle-left-btn").getAttribute("aria-expanded") === "false"`)
		check(t, `document.getElementById("pane-left").getBoundingClientRect().width === 0`)
		run(t, dispatchCtrlKey("b", "KeyB", 66))
		wait(t, `document.getElementById("toggle-left-btn").getAttribute("aria-expanded") === "true"`)
		check(t, `document.getElementById("pane-left").getBoundingClientRect().width >= 250`)
	})

	// Center mode toggles (Chat / Term / Split) and split ratio presets change real geometry.
	t.Run("center_modes_and_split_ratios", func(t *testing.T) {
		run(t, chromedp.Click(`[data-center-set="chat"]`, chromedp.ByQuery))
		check(t, `document.querySelector('[data-center-set="chat"]').getAttribute("aria-pressed") === "true" && document.getElementById("center-console-pane").getBoundingClientRect().height === 0`)
		run(t, chromedp.Click(`[data-center-set="console"]`, chromedp.ByQuery))
		check(t, `document.querySelector('[data-center-set="console"]').getAttribute("aria-pressed") === "true" && document.getElementById("center-chat-pane").getBoundingClientRect().height === 0`)
		run(t, chromedp.Click(`[data-center-set="split"]`, chromedp.ByQuery))
		var ratio50, ratio65 float64
		run(t, chromedp.Evaluate(`document.getElementById("center-chat-pane").getBoundingClientRect().height / Math.max(1, document.getElementById("center-console-pane").getBoundingClientRect().height)`, &ratio50))
		run(t, chromedp.Click(`#cycle-split-btn`, chromedp.ByQuery))
		run(t, chromedp.Evaluate(`document.getElementById("center-chat-pane").getBoundingClientRect().height / Math.max(1, document.getElementById("center-console-pane").getBoundingClientRect().height)`, &ratio65))
		if ratio65 <= ratio50+0.3 {
			t.Fatalf("expected 65/35 split ratio (%.2f) to exceed 50/50 ratio (%.2f)", ratio65, ratio50)
		}
	})

	// WAI-ARIA right tablist keyboard ArrowRight -> Deliverables + verified SHA-256 artifact preview, and console tablist End -> ccctl.
	t.Run("aria_tabs_and_verified_artifact_preview", func(t *testing.T) {
		run(t, chromedp.Focus(`#right-tab-diff`, chromedp.ByQuery))
		run(t, chromedp.KeyEvent(kb.ArrowRight))
		wait(t, `document.activeElement?.id === "right-tab-artifacts" && document.getElementById("right-tab-artifacts").getAttribute("aria-selected") === "true" && !document.getElementById("right-artifacts-panel").hidden`)
		run(t, chromedp.Click(`[data-preview-artifact="1"]`, chromedp.ByQuery))
		wait(t, `document.getElementById("artifact-viewer")?.textContent.includes("verified desktop browser preview")`)

		run(t, chromedp.Focus(`#console-tab-executions`, chromedp.ByQuery))
		run(t, chromedp.KeyEvent(kb.End))
		wait(t, `document.activeElement?.id === "console-tab-ccctl" && !document.getElementById("console-ccctl").hidden`)
	})

	// Task modal initial focus, cyclic Tab trap, Escape focus restoration, and Ctrl+K command palette.
	t.Run("modal_focus_trap_and_escape_restore", func(t *testing.T) {
		run(t, chromedp.Focus(`#new-task-btn`, chromedp.ByQuery))
		run(t, chromedp.Click(`#new-task-btn`, chromedp.ByQuery))
		wait(t, `!document.getElementById("task-modal").hidden && document.getElementById("task-modal").contains(document.activeElement)`)
		var focusCount int
		run(t, chromedp.Evaluate(`Array.from(document.querySelectorAll('#task-modal button, #task-modal input, #task-modal select, #task-modal textarea')).filter(e => !e.disabled && !e.hidden && e.getClientRects().length > 0).length`, &focusCount))
		if focusCount < 4 {
			t.Fatalf("expected >= 4 focusable controls inside #task-modal, got %d", focusCount)
		}
		for i := 0; i < focusCount+2; i++ {
			run(t, chromedp.KeyEvent(kb.Tab))
			check(t, `document.getElementById("task-modal").contains(document.activeElement)`)
		}
		run(t, chromedp.KeyEvent(kb.Escape))
		wait(t, `document.getElementById("task-modal").hidden && document.activeElement?.id === "new-task-btn"`)

		run(t, dispatchCtrlKey("k", "KeyK", 75))
		wait(t, `!document.getElementById("cmdk-modal").hidden && document.activeElement?.id === "cmdk-input"`)
		run(t, chromedp.KeyEvent(kb.Escape))
		wait(t, `document.getElementById("cmdk-modal").hidden && document.activeElement?.id === "new-task-btn"`)
	})

	// Responsive <=960px single-column vertical stacking viewport: 900x800.
	t.Run("responsive_900px_vertical_stack", func(t *testing.T) {
		run(t, chromedp.EmulateViewport(900, 800))
		check(t, `document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1`)
		check(t, `(() => {
			const l = document.getElementById("pane-left").getBoundingClientRect();
			const c = document.getElementById("pane-center").getBoundingClientRect();
			const r = document.getElementById("pane-right").getBoundingClientRect();
			return l.bottom <= c.top + 2 && c.bottom <= r.top + 2;
		})()`)
	})

	errMu.Lock()
	defer errMu.Unlock()
	if len(jsErrors) > 0 {
		t.Fatalf("uncaught JS exceptions: %v", jsErrors)
	}
	if len(cspErrors) > 0 {
		t.Fatalf("CSP violation console errors: %v", cspErrors)
	}
}

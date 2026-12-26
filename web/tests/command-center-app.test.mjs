// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import {readFileSync, realpathSync} from "node:fs";
import {createRequire} from "node:module";
import {resolve} from "node:path";
import test from "node:test";
import {fileURLToPath} from "node:url";
import {runInNewContext} from "node:vm";
import {createServer} from "vite";

const canonicalWebRoot = realpathSync.native(fileURLToPath(new URL("..", import.meta.url)));
const canonicalRequire = createRequire(resolve(canonicalWebRoot, "package.json"));
const React = canonicalRequire("react");
const {renderToStaticMarkup} = canonicalRequire("react-dom/server");
const createSSRServer = () => createServer({root: canonicalWebRoot, server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
import {commandCenterAppPath, commandCenterManifest, commandCenterAppPresentation, commandCenterLaunchURL, commandCenterInstallPrompt, createInstallPromptController, isCommandCenterAppPath, isStandaloneDisplay, registerCommandCenterInstallEvents, syncCommandCenterAppMetadata} from "../src/lib/command-center-app.ts";

test("app path and shared address are fixed and contain no session or project data", () => {
  assert.equal(isCommandCenterAppPath("/command-center/app"), true);
  assert.equal(isCommandCenterAppPath("/command-center/app/"), true);
  assert.equal(isCommandCenterAppPath("/command-center/application"), false);
  assert.equal(isCommandCenterAppPath("/command-center"), false);
  assert.equal(commandCenterLaunchURL("https://example.test/project?token=fixture#detail"), "https://example.test/command-center/app");
  assert.equal(commandCenterLaunchURL("http://127.0.0.1:14000"), "http://127.0.0.1:14000/command-center/app");
  assert.throws(() => commandCenterLaunchURL("file:///test.html"));
  assert.equal(commandCenterAppPresentation("/signin", "/command-center/app"), true);
  assert.equal(commandCenterAppPresentation("/callback", "/command-center/app?sample=1"), true);
  assert.equal(commandCenterAppPresentation("/signin", "https://example.test/command-center/app"), false);
  assert.equal(commandCenterAppPresentation("/tasks", "/command-center/app"), false);
});

test("manifest has independent identity, same-origin start URL and real launcher icons", () => {
  const manifest = JSON.parse(readFileSync(new URL(`../public${commandCenterManifest}`, import.meta.url), "utf8"));
  assert.equal(manifest.id, commandCenterAppPath);
  assert.equal(manifest.start_url, commandCenterAppPath);
  assert.equal(manifest.scope, "/");
  assert.equal(manifest.display, "standalone");
  assert.equal(manifest.prefer_related_applications, false);
  assert.equal(manifest.icons.length, 2);
  for (const icon of manifest.icons) {
    const size = Number(icon.sizes.split("x")[0]);
    assert.equal(icon.src, `/command-center-icon-${size}.png`);
    const png = readFileSync(new URL(`../public${icon.src}`, import.meta.url));
    assert.deepEqual([...png.subarray(0, 8)], [137, 80, 78, 71, 13, 10, 26, 10]);
    assert.equal(png.readUInt32BE(16), size);
    assert.equal(png.readUInt32BE(20), size);
  }
  assert.deepEqual(manifest.icons.map((icon) => icon.sizes), ["192x192", "512x512"]);
});

function fakeDocument() {
  const values = new Map();
  return {values, title: "OpenAgent", getElementById(id) {return {setAttribute(attribute, value) {values.set(`${id}:${attribute}`, value);}};}};
}

test("initial HTML and SPA metadata select the same manifest for launch and sign-in", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const bootstrap = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((match) => match[1]).find((script) => script.includes("openagent-manifest"));
  assert.ok(bootstrap);
  for (const [path, from, dedicated] of [["/command-center/app", null, true], ["/command-center/app/", null, true], ["/signin", "/command-center/app", true], ["/command-center", null, false], ["/tasks", "/command-center/app", false], ["/signin", "https://example.test/command-center/app", false]]) {
    const initial = fakeDocument();
    runInNewContext(bootstrap, {window: {location: {pathname: path}}, document: initial, sessionStorage: {getItem: () => from}});
    assert.equal(initial.values.get("openagent-manifest:href"), dedicated ? commandCenterManifest : "/manifest.json");
    const spa = fakeDocument();
    syncCommandCenterAppMetadata(commandCenterAppPresentation(path, from), spa);
    assert.equal(spa.values.get("openagent-manifest:href"), initial.values.get("openagent-manifest:href"));
    assert.equal(spa.values.get("openagent-favicon:href"), initial.values.get("openagent-favicon:href"));
  }
  const routeSource = readFileSync(new URL("../src/App.tsx", import.meta.url), "utf8");
  assert.match(routeSource, /path=\{commandCenterAppPath\}\s+element=\{<RequireAuth>\{page\("CommandCenterAppPage"\)\}<\/RequireAuth>\}/);
});

test("install prompts are user-triggered once and report acceptance or dismissal", async () => {
  const controller = createInstallPromptController();
  let prevented = 0, called = 0, resolveChoice;
  const statuses = [];
  const unsubscribe = controller.subscribe(() => statuses.push(controller.getSnapshot()));
  controller.capture({preventDefault: () => prevented++, prompt: async () => {called++;}, userChoice: new Promise((resolve) => {resolveChoice = resolve;})});
  assert.equal(prevented, 1);
  assert.equal(called, 0);
  const attempt = controller.request();
  assert.equal(controller.getSnapshot(), "prompting");
  assert.equal(await controller.request(), "prompting");
  assert.equal(called, 1);
  resolveChoice({outcome: "accepted"});
  assert.equal(await attempt, "accepted");
  controller.markInstalled();
  assert.equal(controller.getSnapshot(), "installed");
  assert.deepEqual(statuses, ["ready", "prompting", "accepted", "installed"]);
  unsubscribe();
  controller.reset();
  controller.capture({preventDefault() {}, prompt: async () => {}, userChoice: Promise.resolve({outcome: "dismissed"})});
  assert.equal(await controller.request(), "dismissed");
});

test("late install results cannot resurrect a discarded route prompt", async () => {
  const controller = createInstallPromptController();
  let resolveChoice;
  controller.capture({preventDefault() {}, prompt: async () => {}, userChoice: new Promise((resolve) => {resolveChoice = resolve;})});
  const attempt = controller.request();
  controller.reset();
  resolveChoice({outcome: "accepted"});
  assert.equal(await attempt, "unavailable");
  controller.capture({preventDefault() {}, prompt: async () => {throw new Error("fixture");}, userChoice: Promise.resolve({outcome: "dismissed"})});
  assert.equal(await controller.request(), "failed");
});

test("only the dedicated route captures browser installation events", () => {
  const target = new EventTarget();
  target.location = {pathname: "/command-center"};
  const cleanup = registerCommandCenterInstallEvents(target);
  try {
    const offer = () => Object.assign(new Event("beforeinstallprompt", {cancelable: true}), {prompt: async () => {}, userChoice: Promise.resolve({outcome: "dismissed"})});
    const regular = offer(); target.dispatchEvent(regular);
    assert.equal(regular.defaultPrevented, false);
    assert.equal(commandCenterInstallPrompt.getSnapshot(), "unavailable");
    target.location.pathname = commandCenterAppPath;
    const dedicated = offer(); target.dispatchEvent(dedicated);
    assert.equal(dedicated.defaultPrevented, true);
    assert.equal(commandCenterInstallPrompt.getSnapshot(), "ready");
    target.dispatchEvent(new Event("appinstalled"));
    assert.equal(commandCenterInstallPrompt.getSnapshot(), "installed");
  } finally {cleanup();}
  assert.equal(commandCenterInstallPrompt.getSnapshot(), "unavailable");
  assert.equal(isStandaloneDisplay({matchMedia: () => ({matches: true}), navigator: {}}), true);
  assert.equal(isStandaloneDisplay({matchMedia: () => ({matches: false}), navigator: {standalone: true}}), true);
  assert.equal(isStandaloneDisplay({matchMedia: () => ({matches: false}), navigator: {}}), false);
});

const fixtureShellProps = {
  online: true, standalone: false, secure: true, installStatus: "ready",
  launchURL: "https://fixture.invalid/command-center/app", accountName: "Fixture reader",
  onInstall: () => {}, onCopyAddress: async () => {}, onSignOut: () => {}, l: (english) => english,
};
const shellButton = (html, text) => [...html.matchAll(/<button\b[^>]*>[\s\S]*?<\/button>/g)].map((match) => match[0]).find((button) => button.includes(`>${text}</button>`));
const tagAttribute = (markup, name) => markup?.match(new RegExp(`\\b${name}="([^"]+)"`))?.[1];
const booleanDisabled = /\sdisabled(?:=""|(?=[\s>]))/;

test("PWA shell keeps the browser install action focusable through a single offer and announces its outcome", async () => {
  const server = await createSSRServer();
  try {
    const {CommandCenterAppShell} = await server.ssrLoadModule("/src/lib/command-center-app-shell.tsx");
    const render = (props) => renderToStaticMarkup(React.createElement(CommandCenterAppShell, {...fixtureShellProps, ...props}, React.createElement("main", null, React.createElement("h1", null, "Command Center"))));
    for (const [status, label] of [["ready", "Ready to install"], ["prompting", "Waiting for the browser…"], ["accepted", "Installation accepted by browser"], ["dismissed", "Installation dismissed"], ["installed", "Installed"], ["failed", "Use the browser install menu"]]) {
      const html = render({installStatus: status});
      const action = shellButton(html, "Install app");
      assert.ok(action, `install action disappeared for ${status}`);
      assert.match(action, /type="button"/);
      assert.equal(tagAttribute(action, "aria-disabled"), status === "ready" ? "false" : "true");
      assert.doesNotMatch(action, booleanDisabled, "a consumed prompt must not remove keyboard focus from the button");
      const statusID = tagAttribute(action, "aria-describedby");
      assert.ok(statusID);
      const region = [...html.matchAll(/<span\b[^>]*>[^<]*<\/span>/g)].map((match) => match[0]).find((markup) => tagAttribute(markup, "id") === statusID);
      assert.ok(region);
      assert.match(region, /role="status"/);
      assert.match(region, /aria-live="polite"/);
      assert.match(region, /aria-atomic="true"/);
      assert.ok(region.includes(`>${label}</span>`));
    }
    assert.equal(shellButton(render({installStatus: "unavailable"}), "Install app"), undefined);
    assert.equal(shellButton(render({secure: false}), "Install app"), undefined);
    assert.equal(tagAttribute(shellButton(render({standalone: true, installStatus: "installed"}), "Install app"), "aria-disabled"), "true");
  } finally {await server.close();}
});

test("PWA shell discloses a labeled read-only address and exposes persistent network and copy status regions", async () => {
  const server = await createSSRServer();
  try {
    const {CommandCenterAppShell} = await server.ssrLoadModule("/src/lib/command-center-app-shell.tsx");
    const render = (online) => renderToStaticMarkup(React.createElement(CommandCenterAppShell, {...fixtureShellProps, online}, React.createElement("main", null, React.createElement("h1", null, "Command Center"))));
    const html = render(false);
    const guide = shellButton(html, "Install options");
    assert.match(guide, /aria-expanded="false"/);
    const guideID = tagAttribute(guide, "aria-controls");
    assert.ok(guideID);
    const controlled = [...html.matchAll(/<div\b[^>]*>/g)].map((match) => match[0]).find((markup) => tagAttribute(markup, "id") === guideID);
    assert.match(controlled, /\shidden(?:=""|(?=[\s>]))/);
    assert.match(html, /<label\b[^>]*>App address<input\b[^>]*readonly=""[^>]*>/i);
    const input = html.match(/<input\b[^>]*>/)?.[0];
    assert.equal(tagAttribute(input, "value"), fixtureShellProps.launchURL);
    assert.match(input, /\bh-11\b/);
    assert.match(input, /\btext-base\b/);
    const copy = shellButton(html, "Copy app link");
    const copyID = tagAttribute(copy, "aria-describedby");
    assert.ok(copyID);
    const copyRegion = [...html.matchAll(/<p\b[^>]*>[^<]*<\/p>/g)].map((match) => match[0]).find((markup) => tagAttribute(markup, "id") === copyID);
    assert.ok(copyRegion);
    assert.match(copyRegion, /role="status"/);
    assert.match(copyRegion, /aria-live="polite"/);
    assert.match(copyRegion, /aria-atomic="true"/);
    for (const markup of [html, render(true)]) {
      const network = [...markup.matchAll(/<div\b[^>]*>[^<]*<\/div>/g)].map((match) => match[0]).find((region) => region.includes("Device is offline.") || region.includes("Device network connection is available."));
      assert.ok(network);
      assert.match(network, /role="status"/);
      assert.match(network, /aria-live="polite"/);
      assert.match(network, /aria-atomic="true"/);
    }
    assert.match(render(true), /Device network connection is available\. Server availability is checked separately\./);
    assert.match(html, /No project or session records are saved for offline use/);
    assert.equal([...html.matchAll(/<h([1-6])\b/g)].map((match) => match[1])[0], "1", "the install section must not precede the workbench h1 with an orphan h2");
    for (const icon of [...html.matchAll(/<svg\b[^>]*>/g)]) {assert.match(icon[0], /aria-hidden="true"/);}
  } finally {await server.close();}
});

test("PWA shell remains a presentation of the existing install controller and fixed application address", () => {
  const page = readFileSync(new URL("../src/pages/CommandCenterAppPage.tsx", import.meta.url), "utf8");
  const shell = readFileSync(new URL("../src/lib/command-center-app-shell.tsx", import.meta.url), "utf8");
  assert.match(page, /commandCenterLaunchURL\(location\.origin\)/);
  assert.match(page, /<CommandCenterAppShell\b/);
  assert.match(page, /onInstall=\{\(\) => \{void commandCenterInstallPrompt\.request\(\);\}\}/);
  assert.match(page, /<CommandCenterPage\s*\/>/);
  assert.match(shell, /if \(canInstall\) \{onInstall\(\);\}/);
  assert.match(shell, /await onCopyAddress\(launchURL\)/);
  assert.doesNotMatch(shell, /\bfetch\(|localStorage|sessionStorage|\.prompt\(|serviceWorker/);
});

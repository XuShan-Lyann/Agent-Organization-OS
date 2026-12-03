import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import test from "node:test";
import {runInNewContext} from "node:vm";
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

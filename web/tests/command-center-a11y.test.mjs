// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import test from "node:test";
import React from "react";
import {renderToStaticMarkup} from "react-dom/server";
import {createServer} from "vite";

function collectMatches(text, regex) {
  return [...text.matchAll(regex)];
}

test("CommandCenterPage renders valid landmarks, heading hierarchy, ARIA tabs, and labeled controls", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  let html = "";
  try {
    const mod = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    html = renderToStaticMarkup(React.createElement(mod.default));
  } finally {
    await server.close();
  }

  assert.match(html, /<main[^>]*data-command-center="true"/);
  assert.match(html, /<a[^>]*href="#command-center-workspace"/);
  assert.match(html, /id="command-center-workspace"[^>]*tabindex="-1"/);
  assert.match(html, /<header\b/);
  assert.match(html, /<nav[^>]*aria-label="[^"]+"/);

  // Heading hierarchy must never skip a level (e.g. h1 -> h3 without h2).
  const headings = collectMatches(html, /<h([1-6])\b/g).map((match) => Number(match[1]));
  assert.ok(headings.length >= 3, `expected >= 3 headings, got ${headings.length}`);
  assert.equal(headings[0], 1, "first heading must be h1");
  let maxSeen = 1;
  for (const level of headings) {
    assert.ok(level <= maxSeen + 1, `skipped heading level: saw h${level} before h${maxSeen + 1} in [${headings.join(", ")}]`);
    if (level > maxSeen) {maxSeen = level;}
  }

  // Every nav section button must control an existing section id, and inactive sections stay hidden.
  const navMatch = html.match(/<nav\b[\s\S]*?<\/nav>/);
  assert.ok(navMatch, "missing <nav>");
  const navButtons = collectMatches(navMatch[0], /<button\b([^>]*)>/g).map((match) => match[1]);
  assert.ok(navButtons.length >= 4, `expected >= 4 section buttons, got ${navButtons.length}`);
  for (const attrs of navButtons) {
    assert.match(attrs, /\btype="button"/);
    const pressed = attrs.match(/\baria-pressed="(true|false)"/);
    assert.ok(pressed, `nav button missing aria-pressed: ${attrs}`);
    const controls = attrs.match(/\baria-controls="([^"]+)"/);
    assert.ok(controls, `nav button missing aria-controls: ${attrs}`);
    const sectionPattern = new RegExp(`<section\\b[^>]*\\bid="${controls[1]}"[^>]*>`);
    const sectionMatch = html.match(sectionPattern);
    assert.ok(sectionMatch, `missing controlled section #${controls[1]}`);
    assert.match(sectionMatch[0], /\baria-label="[^"]+"/);
    if (pressed[1] === "false") {
      assert.match(sectionMatch[0], /\bhidden(?:=""|\b)/, `inactive section #${controls[1]} must be hidden`);
    }
  }

  // Every rendered input/select/textarea must have a wrapping <label> or explicit aria-label.
  const withoutLabels = html.replace(/<label\b[\s\S]*?<\/label>/g, "");
  const orphanControls = collectMatches(withoutLabels, /<(input|select|textarea)\b([^>]*)>/g);
  for (const match of orphanControls) {
    assert.match(match[2], /\baria-label(?:ledby)?="[^"]+"/, `form control without label: <${match[1]} ${match[2]}>`);
  }

  // Decorative icons in buttons/headings must be hidden from assistive tech.
  assert.match(html, /<svg[^>]*aria-hidden="true"/);
});

test("CommandCenterPage source preserves keyboard navigation, live status, and responsive touch guards", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  for (const keyName of ["ArrowRight", "ArrowLeft", "Home", "End"]) {
    assert.ok(source.includes(`"${keyName}"`), `missing keyboard navigation handler for ${keyName}`);
  }
  assert.match(source, /role="alert"/);
  assert.match(source, /role="status"\s+aria-live="polite"/);
  assert.match(source, /role="group"\s+aria-label=\{l\("Allowed webhook actions"/);
  assert.match(source, /role="group"\s+aria-label=\{l\("Token scopes"/);
  assert.match(source, /aria-pressed=\{selected === device\.id\}/);
  assert.match(source, /min-h-11/);
});

test("Phase 5 panels expose semantic headings, decorative icons, and announced loading states", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panels = [
    ["AttentionPanel", "DevicePanel", 3, "Bell", "Loading attention"],
    ["DevicePanel", "ReplayPanel", 2, "Radio", "Loading devices"],
    ["ReplayPanel", "ObservabilityPanel", 3, "History", "Loading replay"],
    ["ObservabilityPanel", "LiveProject", 3, "Gauge", "Loading gauges"],
  ];
  for (const [name, next, level, icon, loadingText] of panels) {
    const start = source.indexOf(`function ${name}(`);
    const end = source.indexOf(`function ${next}(`, start + 1);
    assert.ok(start >= 0 && end > start, `missing ${name}`);
    const panel = source.slice(start, end);
    assert.match(panel, new RegExp(`<h${level}\\b[^>]*>[\\s\\S]*?<${icon}\\b[^>]*aria-hidden="true"`), `${name}: semantic panel heading and decorative icon`);
    const headings = collectMatches(panel, /<h([1-6])\b/g).map((match) => Number(match[1]));
    assert.equal(headings[0], level, `${name}: top-level panel heading`);
    assert.ok(headings.slice(1).every((heading) => heading === level + 1), `${name}: subsections must be exactly one level deeper`);
    if (name === "ObservabilityPanel") {
      assert.match(panel, /loadingMessage=\{l\("Loading gauges…"/, "announce gauge loading through the shared result view");
      assert.match(panel, /loadingMessage=\{l\("Loading spans…"/, "announce span loading through the shared result view");
    } else {
      assert.match(panel, new RegExp(`<p\\b[^>]*role="status"\\s+aria-live="polite"[^>]*>[^<]*${loadingText}`), `${name}: announce loading to assistive technology`);
    }
    if (name === "DevicePanel") {
      assert.match(panel, /<p\b[^>]*role="status"\s+aria-live="polite"[^>]*>[^<]*Loading delivery pointers/, "deliveries announce their own pending state");
    }
  }
});

test("Attention counters reflect only successful results from the current query", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  try {
    const {attentionViewForQuery, AttentionCountBadges} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const key = "synthetic-current";
    const success = {queryKey: key, status: "success", data: {counts: {approval: 2, takeover: 1, alert: 0, total: 3}, items: [], truncated: true}};
    const empty = {queryKey: key, status: "success", data: {counts: {approval: 0, takeover: 0, alert: 0, total: 0}, items: [], truncated: false}};
    const failure = {queryKey: key, status: "error", error: new Error("synthetic failure")};
    const render = (view) => renderToStaticMarkup(React.createElement(AttentionCountBadges, {view, l: (english) => english})).replace(/<!--.*?-->/g, "");

    assert.deepEqual(attentionViewForQuery(key, undefined), {status: "loading"});
    assert.deepEqual(attentionViewForQuery(key, success), success);
    assert.deepEqual(attentionViewForQuery(key, failure), failure);
    for (const stale of [success, failure]) {
      assert.deepEqual(attentionViewForQuery("synthetic-new-project", stale), {status: "loading"});
      assert.equal(render(attentionViewForQuery("synthetic-new-project", stale)), "");
    }
    assert.equal(render(attentionViewForQuery(key, undefined)), "");
    assert.equal(render(attentionViewForQuery(key, failure)), "");
    const populated = render(attentionViewForQuery(key, success));
    assert.match(populated, /Approval 2/);
    assert.match(populated, /Takeover 1/);
    assert.match(populated, /Alert 0/);
    const noItems = render(attentionViewForQuery(key, empty));
    assert.match(noItems, /Approval 0/);
    assert.match(noItems, /Takeover 0/);
    assert.match(noItems, /Alert 0/);
  } finally {
    await server.close();
  }
});

test("Attention panel binds displayed data and errors to the current organization and project", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panel = source.slice(source.indexOf("function AttentionPanel("), source.indexOf("function DevicePanel("));
  assert.match(panel, /const queryKey = JSON\.stringify\(\[organization, project\.id, revision\]\)/);
  assert.match(panel, /const view = attentionViewForQuery\(queryKey, result\)/);
  assert.match(panel, /const data = view\.status === "success" \? view\.data : undefined/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setResult\(\{queryKey, status: "success", data: value\}\);\}/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setResult\(\{queryKey, status: "error", error: reason\}\);\}/);
  assert.match(panel, /<AttentionCountBadges view=\{view\} l=\{l\}/);
  assert.match(panel, /\{view\.status === "error" && <ErrorNotice error=\{view\.error\}/);
  assert.match(panel, /disabled=\{loading\}/);
});

const fixtureDevice = (id, label, revoked = false) => ({
  id, label, workspace_id: "synthetic-workspace", actor_id: "synthetic-human", platform: "web",
  created_at: 1, last_seen_at: 1, ...(revoked ? {revoked_at: 2} : {}),
});

const fixtureDelivery = (device, title) => ({
  workspace_id: "synthetic-workspace", device_id: device.id, generated_at: 1, side_effects: false,
  truncated: false, counts: {approval: title ? 1 : 0, takeover: 0, alert: 0, total: title ? 1 : 0},
  items: title ? [{
    id: "approval:synthetic-project:synthetic-review:1", project_id: "synthetic-project",
    kind: "approval", reason: "awaiting_review", task_id: "synthetic-review", title,
    state: "awaiting_review", version: 1, updated_at: 1, actions: ["approve"],
    path: "/command-center?project=synthetic-project&task=synthetic-review",
  }] : [],
});

test("Device read views bind inventory and delivery results to the active query generation", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  try {
    const {deviceViewsForQuery} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const phone = fixtureDevice("synthetic-phone", "Fixture phone");
    const tablet = fixtureDevice("synthetic-tablet", "Fixture tablet");
    const retired = fixtureDevice("synthetic-retired", "Fixture retired", true);
    const view = (preferred, revision, deliveryRevision, inventory, delivery, organization = "synthetic-org", workspace = "synthetic-workspace") =>
      deviceViewsForQuery(organization, workspace, preferred, revision, deliveryRevision, inventory, delivery);
    const initial = view(phone.id, 0, 0);
    assert.deepEqual(initial.inventoryView, {status: "loading"});
    assert.deepEqual(initial.deliveryView, {status: "idle"});
    assert.equal(initial.selected, "");
    assert.equal(initial.deliveryKey, undefined);

    const listed = {queryKey: initial.inventoryKey, status: "success", data: [phone, tablet, retired]};
    const listedView = view("", 0, 0, listed);
    assert.equal(listedView.selected, phone.id);
    assert.equal(listedView.inventoryView, listed);
    assert.deepEqual(listedView.deliveryView, {status: "loading"});
    const phoneResult = {queryKey: listedView.deliveryKey, status: "success", data: fixtureDelivery(phone, "Phone pointer")};
    const phoneError = {queryKey: listedView.deliveryKey, status: "error", error: new Error("synthetic phone failure")};
    assert.equal(view(phone.id, 0, 0, listed, phoneResult).deliveryView, phoneResult);
    assert.equal(view(phone.id, 0, 0, listed, phoneError).deliveryView, phoneError);

    for (const previous of [phoneResult, phoneError]) {
      const switched = view(tablet.id, 0, 1, listed, previous);
      assert.equal(switched.selected, tablet.id);
      assert.equal(switched.inventoryView, listed, "delivery loading must not invalidate the device inventory");
      assert.notEqual(switched.deliveryKey, listedView.deliveryKey);
      assert.deepEqual(switched.deliveryView, {status: "loading"});
    }
    const tabletView = view(tablet.id, 0, 1, listed);
    const tabletResult = {queryKey: tabletView.deliveryKey, status: "success", data: fixtureDelivery(tablet, "Tablet pointer")};
    const tabletError = {queryKey: tabletView.deliveryKey, status: "error", error: new Error("synthetic tablet failure")};
    assert.equal(view(tablet.id, 0, 1, listed, tabletResult).deliveryView, tabletResult);
    assert.equal(view(tablet.id, 0, 1, listed, tabletError).deliveryView, tabletError);
    assert.deepEqual(view(phone.id, 0, 2, listed, phoneResult).deliveryView, {status: "loading"}, "A→B→A must not resurrect an older A response");
    assert.deepEqual(view(tablet.id, 0, 2, listed, tabletError).deliveryView, {status: "loading"}, "retry hides the previous delivery error");

    for (const stale of [
      view(tablet.id, 1, 1, listed, tabletResult),
      view(tablet.id, 0, 1, listed, tabletResult, "other-org"),
      view(tablet.id, 0, 1, listed, tabletResult, "synthetic-org", "other-workspace"),
    ]) {
      assert.deepEqual(stale.inventoryView, {status: "loading"});
      assert.deepEqual(stale.deliveryView, {status: "idle"});
      assert.equal(stale.selected, "");
    }
    const failedInventory = {queryKey: initial.inventoryKey, status: "error", error: new Error("synthetic inventory failure")};
    const failed = view(tablet.id, 0, 1, failedInventory, tabletResult);
    assert.equal(failed.inventoryView, failedInventory);
    assert.deepEqual(failed.deliveryView, {status: "idle"});
    const onlyRevoked = {queryKey: initial.inventoryKey, status: "success", data: [retired]};
    assert.equal(view(retired.id, 0, 0, listed).selected, phone.id, "revoked selections fall back to an active device");
    assert.deepEqual(view(retired.id, 0, 0, onlyRevoked, phoneResult).deliveryView, {status: "idle"});
    const empty = {queryKey: initial.inventoryKey, status: "success", data: []};
    assert.equal(view(phone.id, 0, 0, empty, phoneResult).selected, "");
    assert.deepEqual(view(phone.id, 0, 0, empty, phoneResult).deliveryView, {status: "idle"});
  } finally {
    await server.close();
  }
});

test("Device inventory and delivery feedback distinguish pending, error, empty and populated results", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  try {
    const {DeviceInventoryResult, DeviceDeliveryResult} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const phone = fixtureDevice("synthetic-phone", "Fixture phone");
    const retired = fixtureDevice("synthetic-retired", "Fixture retired", true);
    const error = {status: "error", queryKey: "fixture-query", error: new Error("synthetic private detail")};
    const success = (data) => ({status: "success", queryKey: "fixture-query", data});
    const props = {l: (english) => english, retry: () => {}, onSelect: () => {}, onRevoke: () => {}, onAcknowledge: () => {}};
    const inventory = (view, selected = "", busy = false) => renderToStaticMarkup(React.createElement(DeviceInventoryResult, {...props, view, selected, busy}));
    const delivery = (view, busy = false) => renderToStaticMarkup(React.createElement(DeviceDeliveryResult, {...props, view, busy}));
    const buttonWithText = (html, label) => {
      const button = collectMatches(html, /<button\b[^>]*>[\s\S]*?<\/button>/g).map((match) => match[0]).find((markup) => markup.includes(label));
      assert.ok(button, `missing button: ${label}`);
      return button;
    };
    const ackButton = (html) => buttonWithText(html, "Acknowledge shown");
    // Match the HTML boolean attribute, not Tailwind's disabled: classes.
    const disabled = /\sdisabled(?:=""|(?=[\s>]))/;

    const inventoryLoading = inventory({status: "loading"});
    assert.match(inventoryLoading, /role="status" aria-live="polite"/);
    assert.match(inventoryLoading, /Loading devices…/);
    assert.doesNotMatch(inventoryLoading, /No registered devices|Fixture phone|role="alert"/);
    const inventoryError = inventory(error);
    assert.match(inventoryError, /role="alert"/);
    assert.match(inventoryError, /Retry/);
    assert.doesNotMatch(inventoryError, /No registered devices|Fixture phone|Loading devices|synthetic private detail/);
    const inventoryEmpty = inventory(success([]));
    assert.match(inventoryEmpty, /No registered devices/);
    assert.doesNotMatch(inventoryEmpty, /Loading devices|role="alert"/);
    const populated = inventory(success([phone, retired]), phone.id);
    assert.match(buttonWithText(populated, "Fixture phone"), /aria-pressed="true"/);
    assert.doesNotMatch(buttonWithText(populated, "Fixture phone"), disabled);
    assert.match(buttonWithText(populated, "Fixture retired"), disabled);
    assert.match(buttonWithText(inventory(success([phone]), phone.id, true), "Fixture phone"), disabled);
    assert.doesNotMatch(populated, /No registered devices|Loading devices|role="alert"/);

    assert.equal(delivery({status: "idle"}), "");
    const deliveryLoading = delivery({status: "loading"});
    assert.match(deliveryLoading, /role="status" aria-live="polite"/);
    assert.match(deliveryLoading, /Loading delivery pointers…/);
    assert.match(ackButton(deliveryLoading), disabled);
    assert.doesNotMatch(deliveryLoading, /Nothing pending|Phone pointer|role="alert"/);
    const deliveryError = delivery(error);
    assert.match(deliveryError, /role="alert"/);
    assert.match(deliveryError, /Retry/);
    assert.match(ackButton(deliveryError), disabled);
    assert.doesNotMatch(deliveryError, /Nothing pending|Phone pointer|Loading delivery pointers|synthetic private detail/);
    const deliveryEmpty = delivery(success(fixtureDelivery(phone)));
    assert.match(deliveryEmpty, /Nothing pending for this device/);
    assert.match(deliveryEmpty, />0<\//);
    assert.match(ackButton(deliveryEmpty), disabled);
    const truncatedEmpty = delivery(success({...fixtureDelivery(phone), truncated: true, counts: {approval: 1, takeover: 0, alert: 0, total: 1}}));
    assert.match(truncatedEmpty, /No pointers in this page/);
    assert.match(truncatedEmpty, /List truncated/);
    assert.doesNotMatch(truncatedEmpty, /Nothing pending for this device/);
    assert.match(ackButton(truncatedEmpty), disabled);
    const deliveryReady = delivery(success(fixtureDelivery(phone, "Phone pointer")));
    assert.match(deliveryReady, /Phone pointer/);
    assert.match(deliveryReady, />1<\//);
    assert.doesNotMatch(ackButton(deliveryReady), disabled);
    assert.doesNotMatch(deliveryReady, /Nothing pending|Loading delivery pointers|role="alert"/);
    assert.match(ackButton(delivery(success(fixtureDelivery(phone, "Phone pointer")), true)), disabled);
  } finally {
    await server.close();
  }
});

test("Device panel consumes only query-scoped read states and refreshes the appropriate read", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panel = source.slice(source.indexOf("function DevicePanel("), source.indexOf("export function DeviceInventoryResult("));
  assert.match(panel, /const \{inventoryKey, inventoryView, selected, deliveryKey, deliveryView\} = deviceViewsForQuery\(/);
  assert.match(panel, /Backend\.devices\([\s\S]*?if \(!controller\.signal\.aborted\) \{\s*setInventoryResult\(\{queryKey: inventoryKey, status: "success", data: items\}\);\s*setPreferred\(\(current\) => activeDeviceID\(items, current\)\);\s*\}[\s\S]*?return \(\) => controller\.abort\(\);/);
  assert.match(panel, /Backend\.deliveries\([\s\S]*?if \(!controller\.signal\.aborted\) \{setDeliveryResult\(\{queryKey: deliveryKey, status: "success", data: value\}\);\}[\s\S]*?return \(\) => controller\.abort\(\);/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setInventoryResult\(\{queryKey: inventoryKey, status: "error", error: reason\}\);\}/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setDeliveryResult\(\{queryKey: deliveryKey, status: "error", error: reason\}\);\}/);
  assert.match(panel, /if \(!selected \|\| !deliveryKey\) \{setDeliveryResult\(undefined\); return;\}/);
  assert.match(panel, /<DeviceInventoryResult\s+view=\{inventoryView\}/);
  assert.match(panel, /<DeviceDeliveryResult\s+view=\{deliveryView\}/);
  assert.match(panel, /if \(!selected \|\| busy \|\| deliveryView\.status !== "success" \|\| !deliveryView\.data\.items\.length\) \{return;\}/);
  assert.match(panel, /Backend\.acknowledgeDeliveries\(organization, workspace\.id, selected, deliveryView\.data\.items\.map\(\(item\) => item\.id\), key\("ack"\)\)/);
  assert.match(panel, /refreshDelivery\(\(value\) => value \+ 1\)/);
  const acknowledge = panel.slice(panel.indexOf("const acknowledge ="), panel.indexOf("return <Card"));
  assert.match(acknowledge, /reloadDelivery\(\)/);
  assert.doesNotMatch(acknowledge, /reloadInventory\(\)/);
});

test("Replay view only presents settled results belonging to the current query", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  try {
    const {replayViewForQuery} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const success = {queryKey: "fixture-query-1", status: "success", data: {through: 6, frames: []}};
    const failure = {queryKey: "fixture-query-1", status: "error", error: new Error("synthetic failure")};
    assert.deepEqual(replayViewForQuery(true, "fixture-query-1", undefined), {status: "loading"});
    assert.deepEqual(replayViewForQuery(true, "fixture-query-1", success), success);
    assert.deepEqual(replayViewForQuery(true, "fixture-query-1", failure), failure);
    for (const returned of [success, failure]) {
      assert.deepEqual(replayViewForQuery(true, "fixture-query-2", returned), {status: "loading"});
      assert.deepEqual(replayViewForQuery(false, "fixture-query-1", returned), {status: "invalid"});
    }
  } finally {
    await server.close();
  }
});

test("Replay cursor feedback is associated with the input and invalid queries hide stale content", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panel = source.slice(source.indexOf("function ReplayPanel("), source.indexOf("function ObservabilityPanel("));
  assert.match(panel, /const queryKey = JSON\.stringify\(\[organization, project\.id, scope, after, parsed, messageAfter, revision\]\)/);
  assert.match(panel, /const view = replayViewForQuery\(valid, queryKey, result\)/);
  assert.match(panel, /const data = view\.status === "success" \? view\.data : undefined/);
  assert.match(panel, /if \(!valid\) \{setResult\(undefined\); return;\}/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setResult\(\{queryKey, status: "success", data: value\}\);\}/);
  assert.match(panel, /if \(!controller\.signal\.aborted\) \{setResult\(\{queryKey, status: "error", error: reason\}\);\}/);
  assert.match(panel, /const cursorErrorID = React\.useId\(\)/);
  assert.match(panel, /<input[^>]*type="number"[^>]*max=\{Number\.MAX_SAFE_INTEGER\}[^>]*aria-invalid=\{!valid\}[^>]*aria-describedby=\{!valid \? cursorErrorID : undefined\}/);
  assert.match(panel, /!valid && <p[^>]*id=\{cursorErrorID\}[^>]*role="alert"/);
  assert.match(panel, /\{view\.status === "error" && <ErrorNotice error=\{view\.error\}/);
  assert.match(panel, /disabled=\{loading \|\| !valid\}/);
});

test("Observability results distinguish loading, failure, empty success, and populated success", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  try {
    const {ObservabilityResult} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const render = (state, empty) => renderToStaticMarkup(React.createElement(ObservabilityResult, {
      state,
      empty,
      loadingMessage: "Loading gauges…",
      emptyMessage: "No gauges exported",
      l: (english) => english,
      retry: () => {},
    }, React.createElement("div", null, "fixture.cost")));

    const loading = render({status: "loading"}, true);
    assert.match(loading, /role="status" aria-live="polite"/);
    assert.match(loading, /Loading gauges…/);
    assert.doesNotMatch(loading, /No gauges exported|fixture\.cost|role="alert"/);

    const failed = render({status: "error", error: new Error("synthetic failure")}, true);
    assert.match(failed, /role="alert"/);
    assert.match(failed, /Retry/);
    assert.doesNotMatch(failed, /No gauges exported|fixture\.cost|Loading gauges…|synthetic failure/);

    const empty = render({status: "success", data: {}}, true);
    assert.match(empty, /No gauges exported/);
    assert.doesNotMatch(empty, /fixture\.cost|role="alert"|Loading gauges…/);

    const populated = render({status: "success", data: {}}, false);
    assert.match(populated, /fixture\.cost/);
    assert.doesNotMatch(populated, /No gauges exported|role="alert"|Loading gauges…/);
  } finally {
    await server.close();
  }
});

test("Observability tracks independent requests and keeps reload pending until both settle", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panel = source.slice(source.indexOf("function ObservabilityPanel("), source.indexOf("function LiveProject("));
  assert.match(panel, /const \[metricsState, setMetricsState\] = React\.useState<ObservabilityReadState<MetricExport>>\(\{status: "loading"\}\)/);
  assert.match(panel, /const \[tracesState, setTracesState\] = React\.useState<ObservabilityReadState<TraceExport>>\(\{status: "loading"\}\)/);
  assert.match(panel, /const loading = metricsState\.status === "loading" \|\| tracesState\.status === "loading"/);
  for (const [request, setter] of [["metrics", "setMetricsState"], ["traces", "setTracesState"]]) {
    assert.match(panel, new RegExp(`${setter}\\(\\{status: "loading"\\}\\)`));
    assert.match(panel, new RegExp(`Backend\\.${request}\\([\\s\\S]*?\\.then\\([\\s\\S]*?if \\(!controller\\.signal\\.aborted\\) \\{${setter}\\(\\{status: "success", data: value\\}\\);\\}[\\s\\S]*?\\.catch\\([\\s\\S]*?if \\(!controller\\.signal\\.aborted\\) \\{${setter}\\(\\{status: "error", error: reason\\}\\);\\}`));
    assert.match(panel, new RegExp(`<ObservabilityResult state=\\{${request}State\\}`));
  }
  assert.match(panel, /Backend\.metrics\([\s\S]*?return \(\) => controller\.abort\(\);\s*\}, \[organization, project\.id, revision\]\)/, "trace pagination must not reload metrics");
  assert.match(panel, /Backend\.traces\([\s\S]*?return \(\) => controller\.abort\(\);\s*\}, \[organization, project\.id, tracePage, revision\]\)/, "trace pagination must reload the trace window");
  assert.match(panel, /disabled=\{loading\}[^>]*onClick=\{\(\) => refresh/);
});

test("responsive fixture serves populated Phase 5 records through the real client and stays read-only", async () => {
  const server = await createServer({server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});
  const originalFetch = globalThis.fetch;
  try {
    const {createReadOnlyFixtureFetch} = await server.ssrLoadModule("/tests/command-center-responsive-fixture.ts");
    const Backend = await server.ssrLoadModule("/src/backend/CommandCenterBackend.ts");
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid");
    const viewer = await Backend.me();
    assert.deepEqual(viewer, {actor_id: "sample-viewer", organization_id: "sample-org"});
    assert.equal((await Backend.capabilities()).secret_store, false);
    const org = viewer.organization_id;
    const [workspace] = await Backend.workspaces(org);
    const [project] = await Backend.projects(org);
    assert.equal(workspace.role, "viewer");
    assert.equal((await Backend.snapshot(org, project)).graph.tasks.length, 5);
    assert.equal((await Backend.attention(org, project.id)).items[0].title, "Editorial review");
    const replay = await Backend.replay(org, project.id, {through: 6});
    assert.equal(replay.through, 6);
    assert.ok(replay.states.some((state) => state.task_id === "review"));
    assert.equal(replay.messages, undefined);
    assert.equal(replay.side_effects, false);
    const session = await Backend.replay(org, project.id, {task: "review"});
    assert.equal(session.messages.length, 1);
    assert.equal(session.messages[0].task_id, "review");
    const [device, tablet] = await Backend.devices(org, workspace.id);
    assert.equal(device.label, "Fixture phone");
    assert.equal(tablet.label, "Fixture tablet");
    const deliveries = await Backend.deliveries(org, workspace.id, device.id);
    assert.equal(deliveries.items[0].title, "Editorial review");
    assert.equal(deliveries.side_effects, false);
    const emptyTablet = await Backend.deliveries(org, workspace.id, tablet.id);
    assert.equal(emptyTablet.device_id, tablet.id);
    assert.deepEqual(emptyTablet.items, []);
    assert.equal(emptyTablet.counts.total, 0);
    assert.equal(emptyTablet.side_effects, false);
    assert.equal((await Backend.metrics(org, project.id)).otlp.resourceMetrics[0].scopeMetrics[0].metrics[0].name, "fixture.cost");
    assert.equal((await Backend.traces(org, project.id)).otlp.resourceSpans[0].scopeSpans[0].spans[0].name, "fixture.execution");
    assert.equal((await Backend.taskFacts(org, project.id, "review")).side_effects, false);
    const capStats = await Backend.capabilityStats(org, project.id);
    assert.equal(capStats.side_effects, false);
    assert.equal(capStats.authority, "diagnostic_only_non_authoritative");
    assert.equal((await Backend.taskRecoveryEvidence(org, project.id, "review")).task_id, "review");
    assert.deepEqual(await Backend.roles(org, workspace.id), []);
    assert.equal((await Backend.exportRoleTemplates(org, workspace.id)).side_effects, false);
    assert.equal((await fetch("/api/command-center/v1/projects", {method: "POST"})).status, 403);
    assert.equal((await fetch("https://outside.invalid/api/command-center/v1/projects")).status, 403);
    assert.equal((await fetch("/api/command-center/v1/unimplemented")).status, 404);
    assert.equal((await Backend.snapshot(org, project)).graph.tasks.length, 5);
  } finally {
    globalThis.fetch = originalFetch;
    await server.close();
  }
});

test("CapabilityDiagnosticsPanel exposes semantic headings, decorative icon, and announced loading state", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function CapabilityDiagnosticsPanel(");
  const end = source.indexOf("const webhookActionLabels", start + 1);
  assert.ok(start >= 0 && end > start, "missing CapabilityDiagnosticsPanel");
  const panel = source.slice(start, end);
  assert.match(panel, /<h3\b[^>]*>[\s\S]*?<ShieldCheck\b[^>]*aria-hidden="true"/, "CapabilityDiagnosticsPanel: semantic heading and decorative icon");
  const headings = collectMatches(panel, /<h([1-6])\b/g).map((match) => Number(match[1]));
  assert.equal(headings[0], 3, "CapabilityDiagnosticsPanel: top-level panel heading");
  assert.ok(headings.slice(1).every((heading) => heading === 4), "CapabilityDiagnosticsPanel: subsections must be one level deeper");
  assert.match(panel, /loadingMessage=\{l\("Loading capability stats…"/, "announce capability loading");
  assert.match(panel, /Read-only · diagnostic only/, "explicit non-authoritative read-only badge");
});

test("WorkspaceRolesPanel exposes labeled role template export and atomic import controls", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function WorkspaceRolesPanel(");
  const end = source.indexOf("function NotificationPanel(", start + 1);
  assert.ok(start >= 0 && end > start, "missing WorkspaceRolesPanel");
  const panel = source.slice(start, end);
  assert.match(panel, /Export role templates/, "missing export role templates action");
  assert.match(panel, /aria-label=\{l\("Role template bundle JSON"/, "missing accessible label on role template bundle textarea");
  assert.match(panel, /Import role templates/, "missing import role templates action");
});

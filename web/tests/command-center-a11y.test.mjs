// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import {readFileSync, realpathSync} from "node:fs";
import {createRequire} from "node:module";
import {resolve} from "node:path";
import test from "node:test";
import {fileURLToPath} from "node:url";
import {createServer} from "vite";

// Canonicalize the Vite root and CJS React/ReactDOM resolutions to native path
// casing (e.g. C:\ vs c:\ on Windows) so SSR-loaded modules share one React
// instance even when tests start from a lowercase drive-letter cwd.
const canonicalWebRoot = realpathSync.native(fileURLToPath(new URL("..", import.meta.url)));
const canonicalRequire = createRequire(resolve(canonicalWebRoot, "package.json"));
const React = canonicalRequire("react");
const {renderToStaticMarkup} = canonicalRequire("react-dom/server");
const createSSRServer = () => createServer({root: canonicalWebRoot, server: {middlewareMode: true}, appType: "custom", logLevel: "silent"});

function collectMatches(text, regex) {
  return [...text.matchAll(regex)];
}

test("CommandCenterPage renders valid landmarks, heading hierarchy, ARIA tabs, and labeled controls", async () => {
  const server = await createSSRServer();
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

test("Compact task navigation exposes the current detail title and a named task-list focus fallback", async () => {
  const server = await createSSRServer();
  try {
    const {default: Page} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const html = renderToStaticMarkup(React.createElement(Page));
    const regions = collectMatches(html, /<div\b([^>]*)>/g).map((match) => match[1]);
    const graph = regions.find((attrs) => attrs.includes('role="region"') && attrs.includes('aria-label="Task dependency graph"'));
    assert.ok(graph, "the fallback list region needs an accessible name");
    assert.match(graph, /\btabindex="-1"/);
    const detail = regions.find((attrs) => attrs.includes('role="region"') && attrs.includes('aria-label="Task details"'));
    assert.ok(detail);
    assert.match(detail, /\btabindex="-1"/);
    const description = detail.match(/\baria-describedby="([^"]+)"/)?.[1];
    assert.ok(description, "focus must announce the selected task title");
    const heading = collectMatches(html, /<h3\b([^>]*)>([^<]*)<\/h3>/g).find((match) => match[1].includes(`id="${description}"`));
    assert.equal(heading?.[2], "Editorial review");
    const cards = collectMatches(html, /<button\b([^>]*)>/g).map((match) => match[1]).filter((attrs) => attrs.includes('data-task-card="'));
    assert.equal(cards.length, 5);
    const selected = cards.filter((attrs) => attrs.includes('aria-pressed="true"'));
    assert.equal(selected.length, 1);
    assert.match(selected[0], /\bdata-task-card="review"/);
  } finally {
    await server.close();
  }
});

test("Task-list return focus prefers the visible selected card and falls back when the card is filtered out", async () => {
  const server = await createSSRServer();
  try {
    const {taskGraphReturnTarget} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const visible = {disabled: false, getClientRects: () => [{height: 64}]};
    const hidden = {disabled: false, getClientRects: () => []};
    const disabled = {...visible, disabled: true};
    const graphFor = (card) => ({querySelector: (selector) => {
      assert.equal(selector, 'button[data-task-card][aria-pressed="true"]');
      return card;
    }});
    assert.equal(taskGraphReturnTarget(graphFor(visible)), visible);
    for (const card of [null, hidden, disabled]) {
      const graph = graphFor(card);
      assert.equal(taskGraphReturnTarget(graph), graph);
    }
    assert.equal(taskGraphReturnTarget(null), null);
  } finally {
    await server.close();
  }
});

const loadAttentionNavigation = () => import("../src/lib/command-center-attention-navigation.ts");
const navigationTasks = [{id: "outline"}, {id: "review"}];

test("Attention task selection waits for the current snapshot and never substitutes another task", async () => {
  const {createProjectTaskViewLoads, reconcileProjectTaskSelection} = await loadAttentionNavigation();
  const loads = createProjectTaskViewLoads();
  const initial = loads.current();
  assert.equal(reconcileProjectTaskSelection(navigationTasks, undefined), "outline");
  assert.equal(reconcileProjectTaskSelection([], undefined), undefined);
  assert.equal(reconcileProjectTaskSelection(navigationTasks, "review"), "review");
  assert.equal(reconcileProjectTaskSelection(navigationTasks, "gone"), "");
  assert.equal(reconcileProjectTaskSelection(navigationTasks, ""), "", "an explicit no-selection survives subsequent reads");
  const request = loads.begin("review");
  assert.equal(loads.isAwaitingAttention(request), true);
  assert.equal(loads.acceptSnapshot(initial, navigationTasks), undefined);
  assert.equal(loads.deferLiveRefresh(initial), true, "a superseded read must not publish or defer work for the new generation");
  assert.equal(loads.deferLiveRefresh(request), true);
  assert.deepEqual(loads.acceptSnapshot(request, navigationTasks), {
    navigation: {revision: request.revision, taskID: "review", status: "found", focusPending: true}, followupLiveRefresh: true,
  });
  assert.equal(loads.isAwaitingAttention(request), false);
  assert.equal(loads.deferLiveRefresh(request), false);
  assert.deepEqual(loads.acceptSnapshot(request, navigationTasks), {navigation: undefined, followupLiveRefresh: false}, "the same request cannot navigate twice");
  const missing = loads.begin("unavailable-fixture-task");
  assert.deepEqual(loads.acceptSnapshot(missing, navigationTasks), {
    navigation: {revision: missing.revision, taskID: "unavailable-fixture-task", status: "missing", focusPending: true}, followupLiveRefresh: false,
  });
  assert.equal(reconcileProjectTaskSelection(navigationTasks, ""), "");
});

test("Attention navigation cancels superseded or rejected reads and coalesces live invalidation", async () => {
  const {createProjectTaskViewLoads} = await loadAttentionNavigation();
  const loads = createProjectTaskViewLoads();
  const abandoned = loads.begin("review");
  assert.equal(loads.deferLiveRefresh(), true);
  assert.equal(loads.deferLiveRefresh(), true);
  const latest = loads.begin("outline");
  loads.invalidateRead(abandoned);
  assert.equal(loads.isCurrent(latest), true);
  assert.equal(loads.acceptSnapshot(abandoned, navigationTasks), undefined);
  assert.equal(loads.deferLiveRefresh(), true);
  assert.equal(loads.acceptSnapshot(latest, navigationTasks).followupLiveRefresh, true);
  assert.equal(loads.acceptSnapshot(latest, navigationTasks).followupLiveRefresh, false);
  const rejected = loads.begin("review");
  loads.deferLiveRefresh(rejected);
  loads.invalidateRead(rejected);
  assert.equal(loads.isCurrent(rejected), false);
  assert.equal(loads.acceptSnapshot(rejected, navigationTasks), undefined);
  assert.equal(loads.deferLiveRefresh(rejected), true);
  const retry = loads.begin();
  assert.deepEqual(loads.acceptSnapshot(retry, navigationTasks), {navigation: undefined, followupLiveRefresh: false});
  assert.equal(loads.isAwaitingAttention(retry), false);
  const reopened = loads.begin("review");
  assert.equal(loads.deferLiveRefresh(rejected), true);
  assert.equal(loads.acceptSnapshot(reopened, navigationTasks).followupLiveRefresh, false, "a stale scheduler must not create a follow-up for the new request");
});

test("Attention focus is one-shot, generation-bound and targets only the requested task", async () => {
  const {attentionTaskFocusTarget, consumeAttentionTaskFocus} = await loadAttentionNavigation();
  const route = {revision: 4, taskID: "review", status: "found", focusPending: true};
  assert.equal(attentionTaskFocusTarget(route, "review"), "detail");
  assert.equal(attentionTaskFocusTarget(route, "outline"), "graph");
  assert.equal(attentionTaskFocusTarget(route, undefined), "graph");
  const missing = {...route, status: "missing"};
  assert.equal(attentionTaskFocusTarget(missing, "review"), "graph");
  assert.equal(consumeAttentionTaskFocus(route, 3), route);
  const consumed = consumeAttentionTaskFocus(route, 4);
  assert.deepEqual(consumed, {...route, focusPending: false});
  assert.equal(attentionTaskFocusTarget(consumed, "review"), undefined);
  assert.equal(attentionTaskFocusTarget({...route, revision: 5}, "review"), "detail", "a new click may reopen the same ID");
  assert.equal(attentionTaskFocusTarget(undefined, "review"), undefined);
});

test("Unavailable attention destination names the task graph and renders no unrelated task details", async () => {
  const server = await createSSRServer();
  try {
    const {Dashboard} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const {demoProject, demoWorkspace, demoSnapshot} = await server.ssrLoadModule("/src/lib/command-center-demo.ts");
    const props = {project: demoProject, workspace: demoWorkspace, snapshot: demoSnapshot, onSelect: () => {}, l: (english) => english};
    const route = {revision: 1, taskID: "unavailable-fixture-task", status: "missing", focusPending: false};
    const html = renderToStaticMarkup(React.createElement(Dashboard, {...props, selected: "", attentionNavigation: route}));
    const regions = collectMatches(html, /<div\b([^>]*)>/g).map((match) => match[1]);
    const graph = regions.find((attrs) => attrs.includes('role="region"') && attrs.includes('aria-label="Task dependency graph"'));
    const detail = regions.find((attrs) => attrs.includes('role="region"') && attrs.includes('aria-label="Task details"'));
    const description = graph?.match(/\baria-describedby="([^"]+)"/)?.[1];
    assert.ok(description);
    const notice = collectMatches(html, /<p\b([^>]*)>([^<]*)<\/p>/g).find((match) => match[1].includes(`id="${description}"`));
    assert.ok(notice);
    assert.match(notice[1], /role="status"/);
    assert.match(notice[1], /aria-live="polite"/);
    assert.match(notice[2], /requested task is unavailable/i);
    assert.doesNotMatch(detail, /aria-describedby/);
    assert.match(html, /Select a task to inspect its records/);
    const cards = collectMatches(html, /<button\b([^>]*)>/g).map((match) => match[1]).filter((attrs) => attrs.includes('data-task-card="'));
    assert.equal(cards.length, 5);
    assert.ok(cards.every((attrs) => attrs.includes('aria-pressed="false"')));
    const found = renderToStaticMarkup(React.createElement(Dashboard, {...props, selected: "review", attentionNavigation: {...route, taskID: "review", status: "found"}}));
    assert.doesNotMatch(found, /requested task is unavailable/i);
    assert.match(found, /data-task-card="review"[^>]*aria-pressed="true"/);
    const mismatched = renderToStaticMarkup(React.createElement(Dashboard, {...props, selected: "outline", attentionNavigation: {...route, taskID: "review", status: "found"}}));
    assert.match(mismatched, /requested task is unavailable/i);
    assert.doesNotMatch(mismatched, /data-task-card="[^"]+"[^>]*aria-pressed="true"/);
    assert.match(mismatched, /Select a task to inspect its records/);
  } finally {
    await server.close();
  }
});

test("LiveProject opens attention through a new graph read before requesting task-specific records", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const live = source.slice(source.indexOf("function LiveProject("), source.indexOf("function CapabilityDiagnosticsPanel("));
  const opener = live.slice(live.indexOf("const openAttentionTask ="), live.indexOf("const selectTask ="));
  assert.match(opener, /viewLoads\.begin\(id\)/);
  assert.match(opener, /setSelected\(""\)/);
  assert.match(opener, /setSnapshot\(null\)/);
  assert.doesNotMatch(opener, /setSelected\(id\)/);
  assert.match(live, /<AttentionPanel[^>]*onSelect=\{openAttentionTask\}/);
  assert.match(live, /const accepted = viewLoads\.acceptSnapshot\(reload, data\.graph\.tasks\);\s*if \(!accepted\) \{return;\}/);
  assert.match(live, /setSelected\(accepted\.navigation\.status === "found" \? accepted\.navigation\.taskID : ""\)/);
  assert.match(live, /if \(selected && acceptRead\(\) && !viewLoads\.isAwaitingAttention\(reload\)\) \{\s*Backend\.deliverables/);
  assert.match(live, /if \(viewLoads\.deferLiveRefresh\(reload\)\) \{return;\}/);
  assert.match(live, /if \(accepted\.followupLiveRefresh\) \{reloadScheduler\.current\?\.request\(\);\}/);
});

const loadWorkspaceNavigation = () => import("../src/lib/command-center-notification-navigation.ts");
const catalogWorkspaces = [{id: "workspace-a"}, {id: "workspace-b"}];
const catalogProjects = [{id: "first", workspace_id: "workspace-a"}, {id: "target", workspace_id: "workspace-a"}, {id: "other", workspace_id: "workspace-b"}];

test("Notification project selection requires the exact fresh workspace and never substitutes a project", async () => {
  const {createWorkspaceProjectLoads, reconcileWorkspaceProjectSelection} = await loadWorkspaceNavigation();
  const loads = createWorkspaceProjectLoads();
  const request = loads.beginNotification("workspace-a", "workspace-a", "target");
  assert.deepEqual(loads.acceptCatalog(request, catalogWorkspaces, catalogProjects, {}), {
    workspaceID: "workspace-a", projectID: "target", preferred: {workspace: "workspace-a", project: "target"},
    navigation: {revision: request.revision, workspaceID: "workspace-a", projectID: "target", status: "found", focusPending: true},
  });
  const absent = loads.beginNotification("workspace-a", "workspace-a", "target");
  const foreignCatalog = [{id: "first", workspace_id: "workspace-a"}, {id: "target", workspace_id: "workspace-b"}];
  const missing = loads.acceptCatalog(absent, catalogWorkspaces, foreignCatalog, {});
  assert.deepEqual(missing, {
    workspaceID: "workspace-a", projectID: "", preferred: {workspace: "workspace-a", project: ""},
    navigation: {revision: absent.revision, workspaceID: "workspace-a", projectID: "target", status: "project-missing", focusPending: true},
  });
  assert.equal(reconcileWorkspaceProjectSelection(catalogWorkspaces, catalogProjects, missing.preferred).projectID, "", "a later read cannot auto-select a different project or resurrect the pointer");
  const revoked = loads.beginNotification("workspace-a", "workspace-a", "target");
  const missingWorkspace = loads.acceptCatalog(revoked, [{id: "workspace-b"}], catalogProjects, {});
  assert.deepEqual(missingWorkspace, {
    workspaceID: "", projectID: "", preferred: {workspace: "", project: ""},
    navigation: {revision: revoked.revision, workspaceID: "workspace-a", projectID: "target", status: "workspace-missing", focusPending: true},
  });
  assert.equal(reconcileWorkspaceProjectSelection(catalogWorkspaces, catalogProjects, missingWorkspace.preferred).workspaceID, "");
  assert.deepEqual(reconcileWorkspaceProjectSelection(catalogWorkspaces, catalogProjects, {}), {workspaceID: "workspace-a", projectID: "first", preferred: {workspace: "workspace-a", project: "first"}});
  assert.equal(reconcileWorkspaceProjectSelection(catalogWorkspaces, catalogProjects, {workspace: "workspace-a", project: "deleted"}).projectID, "");
  const initiallyEmpty = reconcileWorkspaceProjectSelection(catalogWorkspaces, [], {workspace: "workspace-a"});
  assert.deepEqual(initiallyEmpty.preferred, {workspace: "workspace-a"});
  assert.equal(reconcileWorkspaceProjectSelection(catalogWorkspaces, catalogProjects, initiallyEmpty.preferred).projectID, "first");
});

test("Notification catalog generations reject stale workspace pointers and superseded responses", async () => {
  const {createWorkspaceProjectLoads} = await loadWorkspaceNavigation();
  const loads = createWorkspaceProjectLoads();
  const initial = loads.current();
  assert.equal(loads.beginNotification("workspace-b", "workspace-a", "target"), undefined);
  assert.equal(loads.current(), initial);
  assert.equal(loads.beginNotification("workspace-a", "workspace-a", ""), undefined);
  const old = loads.beginNotification("workspace-a", "workspace-a", "target");
  assert.equal(loads.isPending(old), true);
  const switched = loads.begin();
  assert.equal(loads.acceptCatalog(old, catalogWorkspaces, catalogProjects, {}), undefined);
  assert.equal(loads.fail(old), false);
  assert.deepEqual(loads.acceptCatalog(switched, catalogWorkspaces, catalogProjects, {workspace: "workspace-b", project: "other"}), {
    workspaceID: "workspace-b", projectID: "other", preferred: {workspace: "workspace-b", project: "other"}, navigation: undefined,
  });
  assert.equal(loads.acceptCatalog(switched, catalogWorkspaces, catalogProjects, {}), undefined);
  const rejected = loads.beginNotification("workspace-a", "workspace-a", "target");
  assert.equal(loads.fail(rejected), true);
  assert.equal(loads.isPending(rejected), false);
  assert.equal(loads.acceptCatalog(rejected, catalogWorkspaces, catalogProjects, {}), undefined);
  const reopened = loads.beginNotification("workspace-a", "workspace-a", "target");
  assert.ok(reopened.revision > rejected.revision);
  assert.equal(loads.acceptCatalog(reopened, catalogWorkspaces, catalogProjects, {}).navigation.focusPending, true);
  const malformed = loads.beginNotification("workspace-a", "workspace-a", "target");
  assert.throws(() => loads.acceptCatalog(malformed, [null], catalogProjects, {}));
  assert.equal(loads.fail(malformed), true, "malformed input must still reach current-generation error handling");
});

test("Notification focus and description remain bound to the exact project and generation", async () => {
  const {notificationProjectUnavailable, consumeNotificationProjectFocus} = await loadWorkspaceNavigation();
  const route = {revision: 7, workspaceID: "workspace-a", projectID: "target", status: "found", focusPending: true};
  const target = catalogProjects[1];
  assert.equal(notificationProjectUnavailable(route, "workspace-a", target), undefined);
  assert.equal(notificationProjectUnavailable(route, "workspace-a", catalogProjects[0]), "project-missing");
  assert.equal(notificationProjectUnavailable(route, "workspace-b", {...target, workspace_id: "workspace-b"}), "workspace-missing");
  assert.equal(notificationProjectUnavailable({...route, status: "project-missing"}, "workspace-a", target), "project-missing");
  assert.equal(consumeNotificationProjectFocus(route, 6), route);
  assert.deepEqual(consumeNotificationProjectFocus(route, 7), {...route, focusPending: false});
});

test("Notification destination region describes the confirmed project or an unavailable notice without substitute content", async () => {
  const server = await createSSRServer();
  try {
    const {ProjectWorkspaceRegion} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const navigation = {revision: 3, workspaceID: "workspace-a", projectID: "target", status: "found", focusPending: true};
    const props = {id: "fixture-project-region", active: true, workspaceID: "workspace-a", navigation, l: (english) => english, emptyContent: React.createElement("p", {}, "Choose from the list"), children: React.createElement("p", {}, "Confirmed project content")};
    const confirmed = renderToStaticMarkup(React.createElement(ProjectWorkspaceRegion, {...props, project: {...catalogProjects[1], name: "Target fixture project"}}));
    const tag = confirmed.match(/<section\b([^>]*)>/)?.[1];
    assert.match(tag, /tabindex="-1"/);
    assert.match(tag, /aria-label="Project workspace"/);
    const description = tag.match(/aria-describedby="([^"]+)"/)?.[1];
    assert.ok(description);
    assert.ok(collectMatches(confirmed, /<span\b([^>]*)>([^<]*)<\/span>/g).some((match) => match[1].includes(`id="${description}"`) && match[2].includes("Target fixture project")));
    assert.match(confirmed, /Confirmed project content/);
    const missing = renderToStaticMarkup(React.createElement(ProjectWorkspaceRegion, {...props, project: {...catalogProjects[0], name: "Unrelated project"}, navigation: {...navigation, status: "project-missing"}}));
    assert.doesNotMatch(missing, /Confirmed project content|Unrelated project/);
    assert.match(missing, /Choose from the list/);
    const missingTag = missing.match(/<section\b([^>]*)>/)?.[1];
    const noticeID = missingTag.match(/aria-describedby="([^"]+)"/)?.[1];
    const notice = collectMatches(missing, /<p\b([^>]*)>([^<]*)<\/p>/g).find((match) => match[1].includes(`id="${noticeID}"`));
    assert.match(notice?.[1], /role="status"/);
    assert.match(notice?.[1], /aria-live="polite"/);
    assert.match(notice?.[2], /requested project is unavailable/i);
    const wrongWorkspace = renderToStaticMarkup(React.createElement(ProjectWorkspaceRegion, {...props, workspaceID: "workspace-b", project: {...catalogProjects[2], name: "Unrelated workspace project"}}));
    assert.match(wrongWorkspace, /requested workspace is unavailable/i);
    assert.doesNotMatch(wrongWorkspace, /Confirmed project content/);
  } finally {
    await server.close();
  }
});

test("OrganizationWorkbench opens notifications by refreshing both catalogs before mounting a project", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const organization = source.slice(source.indexOf("function OrganizationWorkbench("), source.indexOf("function LiveWorkbench("));
  assert.match(organization, /catalogLoads\.beginNotification\(preferred\.current\.workspace[^,]*, sourceWorkspaceID, id\)/);
  assert.match(organization, /Promise\.all\(\[Backend\.workspaces\(organization, controller\.signal\), Backend\.projects\(organization, controller\.signal\)\]\)/);
  assert.match(organization, /catalogLoads\.acceptCatalog\(reload, ws, ps, preferred\.current\)/);
  assert.match(organization, /onSelect=\{\(id\) => openNotificationProject\(workspace\.id, id\)\}/);
  assert.match(organization, /setProjectID\(accepted\.projectID\)/);
  assert.match(organization, /<ProjectWorkspaceRegion/);
  assert.doesNotMatch(organization, /if \(projects\.some\(\(item\) => item\.id === id/);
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
  const server = await createSSRServer();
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

test("Delivery task pointers resolve only from the committed device query and scope", async () => {
  const {deliveryTaskPointerForView} = await import("../src/lib/command-center-device-navigation.ts");
  const phone = fixtureDevice("synthetic-phone", "Fixture phone");
  const data = fixtureDelivery(phone, "Phone pointer");
  const id = data.items[0].id;
  const key = JSON.stringify(["synthetic-org", data.workspace_id, phone.id, 0, 2]);
  const resolve = (committed, query, result = data, pointer = id, workspace = data.workspace_id, device = phone.id) =>
    deliveryTaskPointerForView(committed, query, workspace, device, result, pointer);
  const exact = {projectID: "synthetic-project", taskID: "synthetic-review"};
  assert.deepEqual(resolve(key, key), exact);
  const conflictingPath = {...data, items: [{...data.items[0], path: "/command-center?project=another-project&task=another-task"}]};
  assert.deepEqual(resolve(key, key, conflictingPath), exact, "navigation uses the structured IDs, never a URL from the pointer");
  assert.equal(resolve(undefined, key), undefined);
  assert.equal(resolve(key, undefined), undefined);
  assert.equal(resolve(key, key.replace(",2]", ",0]")), undefined, "an older A query cannot reopen a task after A-to-B-to-A");
  assert.equal(resolve(key, key, null), undefined);
  assert.equal(resolve(key, key, data, "unknown-pointer"), undefined);
  assert.equal(resolve(key, key, data, id, "other-workspace"), undefined);
  assert.equal(resolve(key, key, data, id, "other-device"), undefined);
  assert.equal(resolve(key, key, {...data, side_effects: true}), undefined);
  assert.equal(resolve(key, key, {...data, items: [{...data.items[0], project_id: ""}]}), undefined);
  assert.equal(resolve(key, key, {...data, items: [{...data.items[0], task_id: ""}]}), undefined);
});

test("Delivery catalog reads carry the exact task only within the current workspace", async () => {
  const {createWorkspaceProjectLoads} = await loadWorkspaceNavigation();
  const loads = createWorkspaceProjectLoads();
  const initial = loads.current();
  assert.equal(loads.beginDelivery("workspace-b", "workspace-a", "target", "review"), undefined);
  assert.equal(loads.beginDelivery("workspace-a", "workspace-a", "target", ""), undefined);
  assert.equal(loads.current(), initial);
  const abandoned = loads.beginDelivery("workspace-a", "workspace-a", "first", "outline");
  const current = loads.beginDelivery("workspace-a", "workspace-a", "target", "review");
  assert.equal(loads.acceptCatalog(abandoned, catalogWorkspaces, catalogProjects, {}), undefined);
  assert.deepEqual(loads.acceptCatalog(current, catalogWorkspaces, catalogProjects, {}), {
    workspaceID: "workspace-a", projectID: "target", preferred: {workspace: "workspace-a", project: "target"},
    navigation: {revision: current.revision, workspaceID: "workspace-a", projectID: "target", taskID: "review", status: "found", focusPending: true},
  });
  const foreign = loads.beginDelivery("workspace-a", "workspace-a", "other", "review");
  const missing = loads.acceptCatalog(foreign, catalogWorkspaces, catalogProjects, {});
  assert.equal(missing.projectID, "");
  assert.equal(missing.navigation.status, "project-missing");
  const revoked = loads.beginDelivery("workspace-a", "workspace-a", "target", "review");
  const unavailable = loads.acceptCatalog(revoked, [{id: "workspace-b"}], catalogProjects, {});
  assert.equal(unavailable.workspaceID, "");
  assert.equal(unavailable.projectID, "");
  assert.equal(unavailable.navigation.status, "workspace-missing");
  const rejected = loads.beginDelivery("workspace-a", "workspace-a", "target", "review");
  assert.equal(loads.fail(rejected), true);
  assert.equal(loads.acceptCatalog(rejected, catalogWorkspaces, catalogProjects, {}), undefined);
});

test("Delivery initial task reads wait for an exact fresh graph without a default task", async () => {
  const {createProjectTaskViewLoads, reconcileProjectTaskSelection} = await loadAttentionNavigation();
  const loads = createProjectTaskViewLoads("review");
  const initial = loads.current();
  assert.equal(loads.isAwaitingAttention(initial), true);
  assert.equal(loads.deferLiveRefresh(initial), true);
  assert.deepEqual(loads.acceptSnapshot(initial, navigationTasks), {
    navigation: {revision: 0, taskID: "review", status: "found", focusPending: true}, followupLiveRefresh: true,
  });
  const missing = createProjectTaskViewLoads("unavailable-delivery-task");
  assert.deepEqual(missing.acceptSnapshot(missing.current(), navigationTasks), {
    navigation: {revision: 0, taskID: "unavailable-delivery-task", status: "missing", focusPending: true}, followupLiveRefresh: false,
  });
  assert.equal(reconcileProjectTaskSelection(navigationTasks, ""), "");
  const superseded = createProjectTaskViewLoads("review");
  const older = superseded.current();
  const later = superseded.begin("outline");
  assert.equal(superseded.acceptSnapshot(older, navigationTasks), undefined);
  assert.equal(superseded.acceptSnapshot(later, navigationTasks).navigation.taskID, "outline");
});

test("Delivery project focus delegates only confirmed task routes to the fresh task view", async () => {
  const {notificationProjectFocusTarget, consumeNotificationProjectFocus} = await loadWorkspaceNavigation();
  const route = {revision: 2, workspaceID: "workspace-a", projectID: "target", status: "found", focusPending: true};
  const delivery = {...route, taskID: "review"};
  assert.equal(notificationProjectFocusTarget(route, "workspace-a", catalogProjects[1]), "project");
  assert.equal(notificationProjectFocusTarget(delivery, "workspace-a", catalogProjects[1]), "task");
  assert.equal(notificationProjectFocusTarget(delivery, "workspace-a", catalogProjects[0]), "project");
  assert.equal(notificationProjectFocusTarget({...delivery, status: "project-missing"}, "workspace-a", undefined), "project");
  assert.equal(notificationProjectFocusTarget({...delivery, status: "workspace-missing"}, "", undefined), "project");
  const consumed = consumeNotificationProjectFocus(delivery, 2);
  assert.equal(consumed.taskID, "review", "the task pointer survives consumption of the outer focus request");
  assert.equal(notificationProjectFocusTarget(consumed, "workspace-a", catalogProjects[1]), undefined);
});

test("Delivery task buttons are named, available only for populated reads, and independent of acknowledgement", async () => {
  const server = await createSSRServer();
  try {
    const {DeviceDeliveryResult} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const phone = fixtureDevice("synthetic-phone", "Fixture phone");
    const data = fixtureDelivery(phone, "Phone pointer");
    const success = (value) => ({status: "success", queryKey: "fixture-query", data: value});
    const props = {l: (english) => english, retry: () => {}, onAcknowledge: () => {}, onOpenTask: () => {}};
    const render = (view, busy = false) => renderToStaticMarkup(React.createElement(DeviceDeliveryResult, {...props, view, busy}));
    const named = (html) => collectMatches(html, /<button\b([^>]*)>/g).map((match) => match[1]).find((attrs) => attrs.includes('aria-label="Open delivery task: Phone pointer"'));
    const disabled = /\sdisabled(?:=""|(?=[\s>]))/;
    const populated = render(success(data));
    assert.match(named(populated), /type="button"/);
    assert.doesNotMatch(named(populated), disabled);
    assert.match(populated, /Acknowledge shown/);
    assert.doesNotMatch(populated, /<a\b[^>]*href=/);
    assert.match(named(render(success(data), true)), disabled);
    for (const view of [{status: "idle"}, {status: "loading"}, {status: "error", queryKey: "fixture-query", error: new Error("fixture")}, success(fixtureDelivery(phone))]) {
      const html = render(view);
      assert.doesNotMatch(html, /Open delivery task|Phone pointer/);
    }
  } finally {
    await server.close();
  }
});

test("Device panel opens structured delivery pointers through fresh catalogs and task reads without a write", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const panel = source.slice(source.indexOf("function DevicePanel("), source.indexOf("export function DeviceInventoryResult("));
  const opener = panel.slice(panel.indexOf("const openTask ="), panel.indexOf("return <Card"));
  assert.match(opener, /deliveryTaskPointerForView\(openGeneration\.current, deliveryKey, workspace\.id, selected, deliveryView\.data, id\)/);
  assert.match(opener, /if \(!pointer\) \{return;\}/);
  assert.match(opener, /openGeneration\.current = undefined;\s*onOpenTask\(pointer\)/);
  assert.doesNotMatch(opener, /Backend\.|\.path\b|location\.|window\.open/);
  assert.match(panel, /<DeviceDeliveryResult[^>]*onOpenTask=\{openTask\}/);
  const organization = source.slice(source.indexOf("function OrganizationWorkbench("), source.indexOf("function LiveWorkbench("));
  assert.match(organization, /catalogLoads\.beginDelivery\(preferred\.current\.workspace[^,]*, sourceWorkspaceID, pointer\.projectID, pointer\.taskID\)/);
  assert.match(organization, /onOpenTask=\{\(pointer\) => openDeliveryTask\(workspace\.id, pointer\)\}/);
  assert.match(organization, /<LiveProject[^>]*initialTaskID=\{deliveryTaskID\}/);
  const region = source.slice(source.indexOf("export function ProjectWorkspaceRegion("), source.indexOf("function OrganizationWorkbench("));
  assert.match(region, /notificationProjectFocusTarget\(navigation, workspaceID, project\)/);
  assert.match(region, /if \(focusTarget === "project"\) \{scrollToWorkbenchSection\(ref\.current\);\}/);
  const live = source.slice(source.indexOf("function LiveProject("), source.indexOf("function CapabilityDiagnosticsPanel("));
  assert.match(live, /createProjectTaskViewLoads\(initialTaskID\)/);
  assert.match(live, /React\.useState<string \| undefined>\(initialTaskID !== undefined \? "" : undefined\)/);
});

test("Device read views bind inventory and delivery results to the active query generation", async () => {
  const server = await createSSRServer();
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
  const server = await createSSRServer();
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
  const server = await createSSRServer();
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
  const server = await createSSRServer();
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
  const server = await createSSRServer();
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

test("responsive fixture serves populated Phase 7 governance, team matrix, and IDE workspace records and stays read-only", async () => {
  const server = await createSSRServer();
  const originalFetch = globalThis.fetch;
  try {
    const {createReadOnlyFixtureFetch} = await server.ssrLoadModule("/tests/command-center-responsive-fixture.ts");
    const Backend = await server.ssrLoadModule("/src/backend/CommandCenterBackend.ts");
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid");
    const org = "sample-org";
    const [workspace] = await Backend.workspaces(org);
    const [project] = await Backend.projects(org);
    const policies = await Backend.tenantPolicies(org, workspace.id);
    assert.equal(policies.length, 1);
    assert.equal(policies[0].id, "cap-create");
    assert.equal(policies[0].action, "task.create");
    const proposals = await Backend.orgProposals(org, workspace.id);
    assert.equal(proposals.length, 1);
    assert.equal(proposals[0].id, "prop-cap-1");
    assert.equal(proposals[0].status, "pending");
    const matrix = await Backend.teamMatrix(org, workspace.id);
    assert.equal(matrix.authority, "human_planning_non_authoritative");
    assert.equal(matrix.side_effects, false);
    assert.equal(matrix.teams[0].id, "core-team");
    assert.equal(matrix.assignments[0].available_for_planning, true);
    const ide = await Backend.ideWorkspace(org, project.id, "review");
    assert.equal(ide.side_effects, false);
    assert.equal(ide.task_id, "review");
    assert.equal(ide.scoped_artifacts.length, 1);
    assert.equal(ide.scoped_artifacts[0].hash.length, 64);
    assert.equal(ide.adapters.length, 1);
    assert.equal(ide.adapters[0].id, "mock-local");
    assert.equal(ide.executions.length, 2);
    assert.equal(ide.executions[0].task_id, "review");
    assert.equal(ide.executions[1].termination_unconfirmed, true);
    assert.equal((await Backend.taskFacts(org, project.id, "review")).harness_events.executions[0].termination_unconfirmed, true);
    assert.equal(ide.harness_handoffs.length, 1);
    assert.equal(ide.harness_handoffs[0].id, "handoff-1");
    assert.equal((await fetch(`/api/command-center/v1/workspaces/${workspace.id}/policies`, {method: "POST"})).status, 403);
    assert.equal((await fetch(`/api/command-center/v1/workspaces/${workspace.id}/proposals`, {method: "POST"})).status, 403);
    assert.equal((await fetch(`/api/command-center/v1/workspaces/${workspace.id}/teams`, {method: "POST"})).status, 403);
    assert.equal((await fetch(`/api/command-center/v1/projects/${project.id}/tasks/review/harness-handoff`, {method: "POST"})).status, 403);
  } finally {
    globalThis.fetch = originalFetch;
    await server.close();
  }
});

test("Opt-in attention fixture exposes an unavailable pointer without inventing a task record", async () => {
  const server = await createSSRServer();
  const originalFetch = globalThis.fetch;
  try {
    const {createReadOnlyFixtureFetch} = await server.ssrLoadModule("/tests/command-center-responsive-fixture.ts");
    const Backend = await server.ssrLoadModule("/src/backend/CommandCenterBackend.ts");
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid");
    const org = "sample-org";
    const [project] = await Backend.projects(org);
    assert.equal((await Backend.attention(org, project.id)).items.length, 1);
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid", {staleAttention: true});
    const feed = await Backend.attention(org, project.id);
    assert.equal(feed.counts.total, 2);
    assert.ok(feed.items.some((item) => item.task_id === "unavailable-fixture-task"));
    assert.ok(!(await Backend.snapshot(org, project)).graph.tasks.some((item) => item.id === "unavailable-fixture-task"));
    assert.equal(feed.side_effects, false);
    assert.equal((await fetch("/api/command-center/v1/projects", {method: "POST"})).status, 403);
  } finally {
    globalThis.fetch = originalFetch;
    await server.close();
  }
});

test("Opt-in notification fixture exposes an unavailable project pointer without inventing a catalog entry", async () => {
  const server = await createSSRServer();
  const originalFetch = globalThis.fetch;
  try {
    const {createReadOnlyFixtureFetch} = await server.ssrLoadModule("/tests/command-center-responsive-fixture.ts");
    const Backend = await server.ssrLoadModule("/src/backend/CommandCenterBackend.ts");
    const org = "sample-org", workspace = "sample-workspace";
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid");
    assert.equal((await Backend.workspaceNotifications(org, workspace)).items.length, 1);
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid", {staleNotification: true});
    const feed = await Backend.workspaceNotifications(org, workspace);
    assert.equal(feed.items.length, 2);
    assert.ok(feed.items.some((item) => item.project_id === "unavailable-fixture-project"));
    assert.ok(!(await Backend.projects(org)).some((item) => item.id === "unavailable-fixture-project"));
    assert.equal((await Backend.workspaces(org)).length, 1);
    assert.equal((await fetch("/api/command-center/v1/projects", {method: "POST"})).status, 403);
  } finally {
    globalThis.fetch = originalFetch;
    await server.close();
  }
});

test("Opt-in delivery fixture exposes an unavailable task pointer without inventing task records or writes", async () => {
  const server = await createSSRServer();
  const originalFetch = globalThis.fetch;
  try {
    const {createReadOnlyFixtureFetch} = await server.ssrLoadModule("/tests/command-center-responsive-fixture.ts");
    const Backend = await server.ssrLoadModule("/src/backend/CommandCenterBackend.ts");
    const org = "sample-org", workspace = "sample-workspace";
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid");
    const [phone, tablet] = await Backend.devices(org, workspace);
    assert.equal((await Backend.deliveries(org, workspace, phone.id)).items.length, 1);
    globalThis.fetch = createReadOnlyFixtureFetch("http://fixture.invalid", {staleDelivery: true});
    const feed = await Backend.deliveries(org, workspace, phone.id);
    assert.equal(feed.side_effects, false);
    assert.equal(feed.counts.total, 2);
    assert.ok(feed.items.some((item) => item.task_id === "unavailable-delivery-task"));
    const [project] = await Backend.projects(org);
    assert.ok(!(await Backend.snapshot(org, project)).graph.tasks.some((item) => item.id === "unavailable-delivery-task"));
    assert.deepEqual((await Backend.deliveries(org, workspace, tablet.id)).items, []);
    assert.equal((await fetch(`/api/command-center/v1/workspaces/${workspace}/devices/${phone.id}/deliveries/ack`, {method: "POST"})).status, 403);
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

test("Governance and notification panels hide decorative icons and announce loading states", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const sections = [
    ["MessageGovernancePanel", "attentionViewForQuery", "ShieldCheck", "Loading retention review"],
    ["WebhookPanel", "TokenPanel", "Link2", "Loading webhooks"],
    ["TokenPanel", "WorkspaceRolesPanel", "KeyRound", "Loading tokens"],
    ["WorkspaceRolesPanel", "NotificationPanel", "ShieldCheck", "Loading roles"],
    ["NotificationPanel", "ProjectWorkspaceRegion", "Bell", "Loading notification summary"],
  ];
  for (const [name, next, icon, loadingText] of sections) {
    const start = source.indexOf(`function ${name}(`);
    const end = next === "attentionViewForQuery"
      ? source.indexOf("export function attentionViewForQuery", start + 1)
      : next === "ProjectWorkspaceRegion"
        ? source.indexOf("export function ProjectWorkspaceRegion", start + 1)
        : source.indexOf(`function ${next}(`, start + 1);
    assert.ok(start >= 0 && end > start, `missing ${name}`);
    const panel = source.slice(start, end);
    assert.match(panel, new RegExp(`<${icon}\\b[^>]*aria-hidden="true"`), `${name}: decorative ${icon} must have aria-hidden="true"`);
    assert.match(panel, new RegExp(`<p\\b[^>]*role="status"\\s+aria-live="polite"[^>]*>[^<]*${loadingText}`), `${name}: loading status must use polite live region`);
  }
  const liveStart = source.indexOf("function LiveProject(");
  const liveEnd = source.indexOf("function CapabilityDiagnosticsPanel(", liveStart + 1);
  assert.ok(liveStart >= 0 && liveEnd > liveStart, "missing LiveProject");
  const liveSection = source.slice(liveStart, liveEnd);
  assert.match(liveSection, /<Radio\b[^>]*aria-hidden="true"/, "LiveProject: Radio icon must have aria-hidden=\"true\"");
  assert.match(liveSection, /<RefreshCw\b[^>]*aria-hidden="true"/, "LiveProject: RefreshCw icon must have aria-hidden=\"true\"");
  const notifStart = source.indexOf("function NotificationPanel(");
  const notifEnd = source.indexOf("export function ProjectWorkspaceRegion", notifStart + 1);
  assert.match(source.slice(notifStart, notifEnd), /<RefreshCw\b[^>]*aria-hidden="true"/, "NotificationPanel: RefreshCw icon must have aria-hidden=\"true\"");
});

test("TokenPanel binds MCP audit results and JSON exports to the loaded filter with polite loading announcements", async () => {
  const server = await createSSRServer();
  try {
    const {tokenAuditViewForQuery} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    assert.equal(typeof tokenAuditViewForQuery, "function", "missing tokenAuditViewForQuery");
    const filterA = {tool: "task.create", outcome: "ok", limit: 50};
    const keyA = JSON.stringify(["org-a", "ws-a", filterA.tool, filterA.outcome, filterA.limit]);
    const keyB = JSON.stringify(["org-a", "ws-a", "task.review", "ok", 50]);
    const callsA = [{sequence: 1, tool: "task.create", outcome: "ok", created_at: 100}];
    assert.deepEqual(tokenAuditViewForQuery(keyA, false), {status: "idle"});
    assert.deepEqual(tokenAuditViewForQuery(keyA, true), {status: "loading"});
    const settledA = {queryKey: keyA, filter: filterA, status: "success", data: callsA};
    assert.deepEqual(tokenAuditViewForQuery(keyA, false, settledA), settledA);
    assert.deepEqual(tokenAuditViewForQuery(keyB, false, settledA), {status: "idle"}, "changing the filter must not display or export stale audit rows");
    const errA = {queryKey: keyA, filter: filterA, status: "error", error: new Error("audit failed")};
    assert.deepEqual(tokenAuditViewForQuery(keyA, false, errA), errA);
    assert.deepEqual(tokenAuditViewForQuery(keyB, false, errA), {status: "idle"});
  } finally {
    await server.close();
  }
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function TokenPanel(");
  const end = source.indexOf("function WorkspaceRolesPanel(", start + 1);
  assert.ok(start >= 0 && end > start, "missing TokenPanel");
  const panel = source.slice(start, end);
  assert.match(panel, /auditController\.current\?\.abort\(\)/, "TokenPanel must abort superseded or unmounted MCP audit fetches");
  assert.match(panel, /Backend\.mcpCalls\(organization,\s*workspace\.id,\s*filterSnapshot,\s*controller\.signal\)/, "TokenPanel must pass AbortSignal and a frozen filter snapshot to Backend.mcpCalls");
  assert.match(panel, /filter:\s*auditResult\.filter,\s*calls:\s*auditResult\.data/, "TokenPanel exportAudit must export the filter that produced the settled rows");
  assert.match(panel, /<p\b[^>]*role="status"\s+aria-live="polite"[^>]*>[^<]*Loading MCP audit/, "TokenPanel must announce MCP audit loading politely");
});

test("CapabilityDiagnosticsPanel cancels in-flight conflict checks on unmount or scope change and announces progress", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function CapabilityDiagnosticsPanel(");
  const end = source.indexOf("const webhookActionLabels", start + 1);
  assert.ok(start >= 0 && end > start, "missing CapabilityDiagnosticsPanel");
  const panel = source.slice(start, end);
  assert.match(panel, /conflictController\.current\?\.abort\(\)/, "CapabilityDiagnosticsPanel must abort in-flight conflict checks on re-run or cleanup");
  assert.match(panel, /Backend\.diagnoseProjectConflicts\(organization,\s*project\.id,\s*\{snapshots:\s*\[\]\},\s*controller\.signal\)/, "CapabilityDiagnosticsPanel must pass AbortSignal to diagnoseProjectConflicts");
  assert.match(panel, /<p\b[^>]*role="status"\s+aria-live="polite"[^>]*>[^<]*Checking conflicts/, "CapabilityDiagnosticsPanel must announce conflict checking via polite live region");
});

test("TaskIntervention exposes runtime dependency editor for ready and blocked tasks", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function TaskIntervention(");
  const end = source.indexOf("function BudgetPanel(", start + 1);
  assert.ok(start >= 0 && end > start, "missing TaskIntervention");
  const section = source.slice(start, end);
  assert.match(section, /Backend\.updateTaskDependencies\(/, "TaskIntervention must call Backend.updateTaskDependencies");
  assert.match(section, /Runtime dependencies/, "TaskIntervention must label runtime dependency controls");
  assert.match(section, /task\.state === "ready" \|\| task\.state === "blocked"/, "Runtime dependency editor must target only ready or blocked tasks");
});

test("WorkspaceGovernancePanel exposes semantic headings, decorative icon, and owner-approved policy/proposal controls", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function WorkspaceGovernancePanel(");
  const end = source.indexOf("function NotificationPanel(", start + 1);
  assert.ok(start >= 0 && end > start, "missing WorkspaceGovernancePanel");
  const panel = source.slice(start, end);
  assert.match(panel, /<ShieldCheck\b[^>]*aria-hidden="true"/, "WorkspaceGovernancePanel decorative icon must be hidden");
  assert.match(panel, /<p\b[^>]*role="status"\s+aria-live="polite"[^>]*>[^<]*Loading governance/, "WorkspaceGovernancePanel must announce loading state");
  assert.match(panel, /Backend\.upsertTenantPolicy\(/, "WorkspaceGovernancePanel must support tenant policy upsert");
  assert.match(panel, /Backend\.createOrgProposal\(/, "WorkspaceGovernancePanel must support org learning proposal creation");
  assert.match(panel, /Backend\.decideOrgProposal\(/, "WorkspaceGovernancePanel must support explicit owner approval/rejection");
  assert.match(panel, /version: editingPolicy\?\.version/, "Policy edits must retain their original version");
  assert.match(panel, /active: !active, version/, "Enable/disable must submit the displayed policy version");
  assert.match(panel, /disabled=\{busy \|\| !policyID\.trim\(\) \|\| stalePolicyDraft\}/, "A stale policy version cannot silently overwrite refreshed state");
  assert.match(panel, /<ProposalChangeDetails proposal=\{prop\} l=\{l\} \/>[\s\S]*?l\("Approve",/, "Proposal changes must be displayed before the approval action");
});

test("TaskIntervention exposes governed cross-harness execution handoff controls", () => {
  const source = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  const start = source.indexOf("function TaskIntervention(");
  const end = source.indexOf("function BudgetPanel(", start + 1);
  assert.ok(start >= 0 && end > start, "missing TaskIntervention");
  const section = source.slice(start, end);
  assert.match(section, /Backend\.handoffExecution\(/, "TaskIntervention must call Backend.handoffExecution");
  assert.match(section, /Cross-harness execution handoff/, "TaskIntervention must label cross-harness execution handoff");
  assert.doesNotMatch(section, /Atomically stops active execution|原子停止运行中执行/);
  assert.match(section, /ccctl execution-cancel/);
  assert.match(section, /确认退出/);
  assert.match(source, /code === "execution_busy"/);
});

test("IDEWorkbenchPanel exposes multi-panel regions, aria-hidden icons, and Dashboard mounts IDE Workspace tab", () => {
  const ideSource = readFileSync(new URL("../src/lib/command-center-ide-workbench.tsx", import.meta.url), "utf8");
  for (const label of ["Context & DAG", "Scoped files & artifacts", "Session transcript", "Runtime console"]) {
    assert.ok(ideSource.includes(label), `IDE workbench must define ${label} panel`);
  }
  assert.match(ideSource, /aria-hidden="true"/, "IDE workbench decorative icons must be hidden");
  const pageSource = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  assert.match(pageSource, /IDEWorkbenchPanel/, "CommandCenterPage must mount IDEWorkbenchPanel");
  assert.match(pageSource, /value:\s*"workspace"/, "Dashboard SectionNavigation must include workspace IDE tab");
});

test("TeamMatrixPanel exposes semantic headings, decorative icon, live status, non-authoritative notice, and min-w-0 responsive grids", () => {
  const matrixSource = readFileSync(new URL("../src/lib/command-center-team-matrix.tsx", import.meta.url), "utf8");
  assert.match(matrixSource, /aria-hidden="true"/, "TeamMatrixPanel decorative icon must be hidden");
  assert.match(matrixSource, /role="status"\s+aria-live="polite"/, "TeamMatrixPanel must announce loading state politely");
  assert.match(matrixSource, /Backend\.teamMatrix\(/, "TeamMatrixPanel must read team matrix via Backend.teamMatrix");
  assert.match(matrixSource, /Backend\.createTeam\(/, "TeamMatrixPanel must support Backend.createTeam");
  assert.match(matrixSource, /Backend\.updateTeam\(/, "TeamMatrixPanel must support Backend.updateTeam");
  assert.match(matrixSource, /Backend\.setTeamAssignment\(/, "TeamMatrixPanel must support Backend.setTeamAssignment");
  assert.match(matrixSource, /\[load, roleCatalogRevision\]/, "TeamMatrixPanel must reload the workspace role catalog after role mutations");
  assert.match(matrixSource, /cell\.active && canRetire\(cell\.project_id\)/, "Retirement must respect workspace and project lifecycle");
  assert.match(matrixSource, /min-w-0/, "TeamMatrixPanel grids must constrain narrow viewport width");
  const pageSource = readFileSync(new URL("../src/pages/CommandCenterPage.tsx", import.meta.url), "utf8");
  assert.match(pageSource, /TeamMatrixPanel/, "CommandCenterPage must mount TeamMatrixPanel");
});

test("IDEWorkbenchPanel and Task details surface accessible warnings for unconfirmed execution termination", async () => {
  const server = await createSSRServer();
  try {
    const {IDEWorkbenchPanel} = await server.ssrLoadModule("/src/lib/command-center-ide-workbench.tsx");
    const {Dashboard} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const {demoProject, demoWorkspace, demoSnapshot} = await server.ssrLoadModule("/src/lib/command-center-demo.ts");
    const l = (english) => english;

    const baseView = {
      protocol_version: "1.0",
      workspace_id: demoWorkspace.id,
      project: demoProject,
      task_id: "review",
      graph: demoSnapshot.graph,
      scoped_artifacts: [],
      transcripts: [],
      adapters: [],
      executions: [{id: "ex-unconfirmed", task_id: "review", adapter_id: "ctr-1", state: "cancelled", termination_unconfirmed: true, created_at: 10}],
      harness_handoffs: [],
      side_effects: false,
    };
    const ideUnconfirmed = renderToStaticMarkup(React.createElement(IDEWorkbenchPanel, {
      organization: "org-one",
      workspace: demoWorkspace,
      project: demoProject,
      selectedTask: demoSnapshot.graph.tasks[0],
      snapshot: demoSnapshot,
      initialView: baseView,
      onSelectTask: () => {},
      onReload: () => {},
      l,
    }));
    assert.match(ideUnconfirmed, /Termination unconfirmed/);
    assert.match(ideUnconfirmed, /role="status"[^>]*>[^<]*Execution termination is unconfirmed/);

    const ideConfirmed = renderToStaticMarkup(React.createElement(IDEWorkbenchPanel, {
      organization: "org-one",
      workspace: demoWorkspace,
      project: demoProject,
      selectedTask: demoSnapshot.graph.tasks[0],
      snapshot: demoSnapshot,
      initialView: {...baseView, executions: [{id: "ex-ok", task_id: "review", adapter_id: "ctr-1", state: "succeeded", termination_unconfirmed: false, created_at: 10}]},
      onSelectTask: () => {},
      onReload: () => {},
      l,
    }));
    assert.doesNotMatch(ideConfirmed, /Termination unconfirmed/);

    const baseFacts = {
      project_id: demoProject.id,
      task_id: "review",
      task_state: "failed_retryable",
      task_version: 3,
      generated_at: 100,
      side_effects: false,
      agent_claims: {trust: "untrusted_agent_claim", artifact_claims: [], message_claims: []},
      harness_events: {
        trust: "platform_harness_event",
        events: [],
        executions: [{id: "ex-unconfirmed", adapter_id: "ctr-1", state: "cancelled", termination_unconfirmed: true, exit_code: -1, duration_ms: 50, requested_by: "mock_harness:mock-1", trust: "platform_harness_event", created_at: 10, started_at: 10}],
      },
      objective_evidence: {trust: "verified_objective_evidence", verified_artifacts: [], verifications: [], reviews: []},
    };
    const dashUnconfirmed = renderToStaticMarkup(React.createElement(Dashboard, {
      project: demoProject,
      workspace: demoWorkspace,
      snapshot: demoSnapshot,
      selected: "review",
      facts: baseFacts,
      onSelect: () => {},
      l,
    }));
    assert.match(dashUnconfirmed, /role="status"[^>]*>[^<]*1 unconfirmed execution termination/);

    const dashConfirmed = renderToStaticMarkup(React.createElement(Dashboard, {
      project: demoProject,
      workspace: demoWorkspace,
      snapshot: demoSnapshot,
      selected: "review",
      facts: {
        ...baseFacts,
        harness_events: {
          ...baseFacts.harness_events,
          executions: [{...baseFacts.harness_events.executions[0], termination_unconfirmed: false, state: "succeeded"}],
        },
      },
      onSelect: () => {},
      l,
    }));
    assert.doesNotMatch(dashConfirmed, /unconfirmed execution termination/);
  } finally {
    await server.close();
  }
});

test("TaskIntervention limits budget controls to owners and keeps cancellation available after rejection", async () => {
  const server = await createSSRServer();
  try {
    const {TaskIntervention} = await server.ssrLoadModule("/src/pages/CommandCenterPage.tsx");
    const {demoProject, demoSnapshot} = await server.ssrLoadModule("/src/lib/command-center-demo.ts");
    const task = {...demoSnapshot.graph.tasks[0], state: "failed_retryable", budget: 10, usage: 10, idempotent: true, attempt_no: 1, max_attempts: 2};
    const props = {organization: "org", project: demoProject, task, agents: [{id: "fixture", active: true}], owner: true, available: 5, onDone: () => {}, l: (english) => english};
    const render = (overrides = {}) => renderToStaticMarkup(React.createElement(TaskIntervention, {...props, ...overrides}));
    const exhausted = render();
    assert.match(exhausted, /Increase task budget/);
    assert.match(exhausted, /Additional units/);
    assert.match(exhausted, /<button[^>]*disabled[^>]*>Confirm increase<\/button>/);
    assert.match(exhausted, /Cross-harness execution handoff/);
    assert.doesNotMatch(exhausted, /Retry task|>Reassign</);
    assert.doesNotMatch(render({owner: false}), /Increase task budget|Cross-harness execution handoff|Retry task|>Reassign</);
    assert.doesNotMatch(render({available: undefined}), /Increase task budget/);
    assert.match(render({owner: false, task: {...task, state: "rejected"}}), /Confirm cancellation/);
    assert.match(render({task: {...task, budget: 11}}), /Retry task/);
    assert.equal(render({disabled: true}), "");
    assert.equal(render({task: {...task, state: "completed"}}), "");
  } finally {
    await server.close();
  }
});

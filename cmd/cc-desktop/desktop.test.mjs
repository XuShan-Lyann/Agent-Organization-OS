// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

const htmlSource = readFileSync(new URL("./desktop.html", import.meta.url), "utf8");
const scriptSource = readFileSync(new URL("./desktop.js", import.meta.url), "utf8");

const VOID_TAGS = new Set(["area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr"]);

function decodeEntities(text) {
  return text.replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"');
}

class MockElement {
  constructor(tagName, ownerDocument) {
    this.nodeType = 1;
    this.tagName = tagName.toUpperCase();
    this.ownerDocument = ownerDocument;
    this.parentNode = null;
    this.children = [];
    this.attributes = new Map();
    this.listeners = new Map();
    this.className = "";
    this.hidden = false;
    this.disabled = false;
    this.selected = false;
    this.type = this.tagName === "BUTTON" ? "submit" : "";
    this._value = undefined;
    this._explicitValue = undefined;
  }

  get id() {
    return this.attributes.get("id") || "";
  }

  set id(value) {
    this.attributes.set("id", String(value));
  }

  get value() {
    if (this.tagName === "SELECT") {
      const opts = this._options();
      if (this._explicitValue !== undefined && opts.some((o) => o.value === this._explicitValue)) {
        return this._explicitValue;
      }
      const selected = opts.filter((o) => o.selected);
      if (selected.length) return selected[selected.length - 1].value;
      return opts[0]?.value ?? "";
    }
    return this._value ?? "";
  }

  set value(v) {
    if (this.tagName === "SELECT") {
      this._explicitValue = String(v);
      for (const o of this._options()) o.selected = o.value === String(v);
      return;
    }
    this._value = String(v);
  }

  get textContent() {
    return this.children.map((c) => (c.nodeType === 3 ? c.text : c.textContent)).join("");
  }

  set textContent(v) {
    this.replaceChildren();
    if (v !== "" && v !== null && v !== undefined) {
      this.children.push({ nodeType: 3, text: String(v), parentNode: this });
    }
  }

  get classList() {
    const self = this;
    const parts = () => self.className.split(/\s+/).filter(Boolean);
    return {
      add(...tokens) {
        const s = new Set(parts());
        for (const t of tokens) s.add(t);
        self.className = [...s].join(" ");
      },
      remove(...tokens) {
        const s = new Set(parts());
        for (const t of tokens) s.delete(t);
        self.className = [...s].join(" ");
      },
      toggle(token, force) {
        const s = new Set(parts());
        const want = force === undefined ? !s.has(token) : Boolean(force);
        if (want) s.add(token);
        else s.delete(token);
        self.className = [...s].join(" ");
        return want;
      },
      contains(token) {
        return parts().includes(token);
      },
    };
  }

  get elements() {
    const fields = collectElements(this).filter((e) => e.nameAttribute && e.tagName !== "BUTTON");
    return {
      namedItem(name) {
        return fields.find((f) => f.nameAttribute === name) ?? null;
      },
    };
  }

  get nameAttribute() {
    return this.attributes.get("name") || "";
  }

  _options() {
    return collectElements(this).filter((e) => e.tagName === "OPTION");
  }

  setAttribute(name, value) {
    const str = String(value);
    this.attributes.set(name, str);
    if (name === "class") this.className = str;
    if (name === "id") this.id = str;
    if (name === "type") this.type = str;
    if (name === "value") {
      this._value = str;
      if (this.tagName === "SELECT") this._explicitValue = str;
    }
    if (name === "hidden") this.hidden = true;
    if (name === "disabled") this.disabled = true;
    if (name === "selected") this.selected = true;
  }

  getAttribute(name) {
    if (name === "class") return this.className;
    return this.attributes.has(name) ? this.attributes.get(name) : null;
  }

  hasAttribute(name) {
    if (name === "class") return this.className !== "";
    return this.attributes.has(name);
  }

  append(...nodes) {
    for (const node of nodes) {
      if (node === null || node === undefined) continue;
      const child = typeof node === "string" || typeof node === "number"
        ? { nodeType: 3, text: String(node), parentNode: this }
        : node;
      if (child.parentNode && child.parentNode.children) {
        child.parentNode.children = child.parentNode.children.filter((c) => c !== child);
      }
      child.parentNode = this;
      this.children.push(child);
    }
  }

  replaceChildren(...nodes) {
    for (const old of this.children) {
      if (old && old.nodeType === 1) old.parentNode = null;
    }
    this.children = [];
    this.append(...nodes);
  }

  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }

  click() {
    if (this.disabled) return { blockedByDisabled: true, done: Promise.resolve([]) };
    return fireEvent(this, "click");
  }

  focus() {
    if (!this.disabled && !this.hidden && this.ownerDocument) {
      this.ownerDocument.activeElement = this;
    }
  }

  querySelectorAll(sel) {
    return collectElements(this).filter((el) => matchesSelector(el, sel));
  }

  querySelector(sel) {
    return this.querySelectorAll(sel)[0] ?? null;
  }

  reset() {
    for (const el of collectElements(this)) {
      if (el.tagName === "SELECT") {
        el._explicitValue = undefined;
        el.selected = el.hasAttribute("selected");
      } else if ("_value" in el) {
        el._value = el.attributes.get("value") ?? "";
      }
    }
  }
}

function collectElements(root) {
  const out = [];
  const stack = [...root.children].reverse();
  while (stack.length) {
    const cur = stack.pop();
    if (!cur || cur.nodeType !== 1) continue;
    out.push(cur);
    for (let i = cur.children.length - 1; i >= 0; i--) stack.push(cur.children[i]);
  }
  return out;
}

function matchesSimple(el, selector) {
  const sel = selector.trim();
  if (!sel) return false;
  if (sel.startsWith("[")) {
    const inner = sel.slice(1, -1);
    const eq = inner.indexOf("=");
    if (eq === -1) return el.hasAttribute(inner.trim());
    const key = inner.slice(0, eq).trim();
    const val = inner.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
    return el.getAttribute(key) === val;
  }
  const m = sel.match(/^([a-zA-Z0-9-]+)(?:\[([^\]=]+)="([^"]*)"\])?$/);
  if (!m) return false;
  if (el.tagName !== m[1].toUpperCase()) return false;
  if (m[2]) return el.getAttribute(m[2]) === m[3];
  return true;
}

function matchesSelector(el, selector) {
  return selector.split(",").some((part) => matchesSimple(el, part));
}

function fireEvent(target, type, extra = {}) {
  const event = {
    type,
    target,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    ...extra,
  };
  const listeners = target.listeners?.get(type) || [];
  const results = [];
  for (const fn of listeners) {
    try {
      results.push(Promise.resolve(fn(event)));
    } catch (err) {
      results.push(Promise.reject(err));
    }
  }
  return { event, done: Promise.all(results) };
}

function parseHTML(source) {
  const doc = {
    activeElement: null,
    listeners: new Map(),
    addEventListener(type, fn) {
      if (!this.listeners.has(type)) this.listeners.set(type, []);
      this.listeners.get(type).push(fn);
    },
    createElement(tag) {
      return new MockElement(tag, doc);
    },
    querySelectorAll(sel) {
      return collectElements(doc.documentElement).filter((el) => matchesSelector(el, sel));
    },
    querySelector(sel) {
      return this.querySelectorAll(sel)[0] ?? null;
    },
    getElementById(id) {
      return collectElements(doc.documentElement).find((el) => el.id === id) ?? null;
    },
  };
  const root = new MockElement("#document", doc);
  doc.root = root;
  const stack = [root];
  const tokenRe = /<!--[\s\S]*?-->|<![^>]*>|<\/?[a-zA-Z][^>]*>|[^<]+/g;
  let match;
  while ((match = tokenRe.exec(source)) !== null) {
    const token = match[0];
    if (token.startsWith("<!--") || token.startsWith("<!")) continue;
    if (token.startsWith("</")) {
      const name = token.slice(2, -1).trim().toLowerCase();
      for (let i = stack.length - 1; i > 0; i--) {
        if (stack[i].tagName.toLowerCase() === name) {
          stack.length = i;
          break;
        }
      }
      continue;
    }
    if (token.startsWith("<")) {
      const inner = token.slice(1, token.endsWith("/>") ? -2 : -1).trim();
      const spaceIdx = inner.search(/\s/);
      const tagName = (spaceIdx === -1 ? inner : inner.slice(0, spaceIdx)).toLowerCase();
      const el = new MockElement(tagName, doc);
      const attrText = spaceIdx === -1 ? "" : inner.slice(spaceIdx);
      const attrRe = /([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
      let am;
      while ((am = attrRe.exec(attrText)) !== null) {
        const name = am[1];
        const val = am[2] ?? am[3] ?? am[4] ?? "";
        el.setAttribute(name, decodeEntities(val));
      }
      if (el.type === "" && tagName !== "button") el.type = el.getAttribute("type") || "";
      if (tagName === "button") el.type = el.getAttribute("type") || "submit";
      stack[stack.length - 1].append(el);
      if (tagName === "html") doc.documentElement = el;
      if (!VOID_TAGS.has(tagName)) stack.push(el);
      continue;
    }
    const text = decodeEntities(token);
    if (text.trim()) {
      const cur = stack[stack.length - 1];
      cur.children.push({ nodeType: 3, text, parentNode: cur });
    }
  }
  if (!doc.documentElement) throw new Error("HTML fixture is missing <html>");
  return doc;
}

class MockFormData {
  constructor(form) {
    this._entries = [];
    if (form) {
      for (const el of collectElements(form)) {
        const name = el.getAttribute("name");
        if (!name || el.tagName === "BUTTON") continue;
        this._entries.push([name, el.value]);
      }
    }
  }

  *entries() {
    yield* this._entries;
  }
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

async function settle(turns = 15) {
  for (let i = 0; i < turns; i++) {
    await new Promise((resolve) => setImmediate(resolve));
  }
}

function jsonResponse(data, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    async text() {
      return JSON.stringify(data);
    },
  };
}

const DEFAULT_PROJECTS = [
  { id: "alpha", name: "Alpha", workspace_id: "default" },
  { id: "beta", name: "Beta", workspace_id: "default" },
];

function makeTask(id, version, overrides = {}) {
  return {
    id,
    title: `${id} title`,
    objective: `${id} objective`,
    acceptance: "pass tests",
    version,
    state: "running",
    claimant: "mock-1",
    ...overrides,
  };
}

function bootstrapPayload({ projectId, taskId = "", tasks = [], artifacts = [], facts = null, transcripts = [], executions = [] }) {
  const task = tasks.find((item) => item.id === taskId);
  const latest = artifacts.at(-1);
  return {
    configured: true,
    project_id: projectId,
    task_id: taskId,
    projects: DEFAULT_PROJECTS,
    budget: { spent: 3, limit: 100 },
    ide_workspace: {
      protocol_version: "1.0",
      project: { id: projectId, workspace_id: "default" },
      workspace_id: "default",
      task_id: taskId || undefined,
      graph: {
        tasks: tasks.map((item) => ({
          project_id: projectId, artifact_version: item === task && latest ? latest.version : 0,
          artifact_hash: item === task ? latest?.hash : undefined, ...item,
        })),
        dependencies: [],
      },
      scoped_artifacts: taskId ? artifacts.map((a) => ({ task_id: taskId, version: a.version, hash: a.hash, size: 12 })) : [],
      transcripts,
      adapters: [],
      executions,
      side_effects: false,
    },
    attention: { items: [] },
    task_facts: task ? { project_id: projectId, task_id: task.id, task_version: task.version, side_effects: false, ...(facts ?? defaultFacts(0)) } : null,
    deliverables: taskId ? { artifacts, reviews: [], revisions: [], verifications: [] } : null,
  };
}

function defaultFacts(count = 1) {
  return {
    agent_claims: { artifact_claims: [], message_claims: [] },
    harness_events: { events: Array.from({ length: count }, (_, i) => ({ id: `ev-${i}` })), executions: [] },
    objective_evidence: { verifications: [] },
  };
}

async function createHarness(routeHandlers = [], options = {}) {
  const doc = parseHTML(htmlSource);
  const calls = [];
  const routes = [...routeHandlers];
  const intervals = [];

  const route = (when, respond) => {
    routes.unshift({ when, respond });
  };

  const fetchMock = (url, options = {}) => {
    const method = (options.method || "GET").toUpperCase();
    const parsed = new URL(url, "http://127.0.0.1:14002");
    let body = null;
    if (typeof options.body === "string" && options.body !== "") {
      try { body = JSON.parse(options.body); } catch { body = options.body; }
    }
    const req = { url: parsed.pathname + parsed.search, path: parsed.pathname, query: parsed.searchParams, method, body, headers: options.headers || {} };
    calls.push(req);

    for (const r of routes) {
      if (r.when(req)) {
        return Promise.resolve().then(() => r.respond(req)).then(toResponse);
      }
    }
    if (req.path === "/api/state") {
      return Promise.resolve(jsonResponse({
        vault_backend: "mock-vault",
        stream_status: "ready",
        stream_cursor: 0,
        deliveries: [],
        local_entries: [],
        recent_events: [],
        active_profile: null,
      }));
    }
    if (req.path === "/api/git/status") {
      return Promise.resolve(jsonResponse({ configured: false, is_git_repo: false, worktrees: [], changes: [] }));
    }
    if (req.path === "/api/git/diff") {
      return Promise.resolve(jsonResponse({ path: "", staged: false, diff: "" }));
    }
    if (req.path === "/api/stream/select" || req.path === "/api/deliveries/poll" || req.path === "/api/deliveries/ack" || req.path === "/api/chat/read") {
      return Promise.resolve(jsonResponse({ ok: true, stream_status: "connecting" }));
    }
    return Promise.resolve(jsonResponse({ error: `unmocked route ${req.path}` }, 404));
  };

  function toResponse(value) {
    if (value && typeof value.text === "function") return value;
    if (value && typeof value === "object" && "status" in value && "data" in value) {
      return jsonResponse(value.data, value.status);
    }
    return jsonResponse(value ?? {});
  }

  const sandbox = {
    document: doc,
    location: { search: typeof options.search === "string" ? options.search : "" },
    fetch: fetchMock,
    FormData: MockFormData,
    URL,
    URLSearchParams,
    console: { log() {}, warn() {}, error() {} },
    crypto: globalThis.crypto,
    setTimeout,
    clearTimeout,
    setInterval(fn) {
      intervals.push(fn);
      return intervals.length;
    },
    clearInterval() {},
  };
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(scriptSource, sandbox, { filename: "desktop.js" });

  const $ = (id) => {
    const found = doc.getElementById(id);
    if (!found) throw new Error(`missing element #${id}`);
    return found;
  };
  const actionButtons = () => doc.querySelectorAll("[data-action]");
  const actionButton = (action) => {
    const found = actionButtons().find((b) => b.getAttribute("data-action") === action);
    if (!found) throw new Error(`missing [data-action=${action}]`);
    return found;
  };
  const triagePosts = () => calls.filter((c) => c.path === "/api/triage" && c.method === "POST");
  const assertAllGovernanceDisabled = (message) => {
    for (const btn of actionButtons()) {
      assert.equal(btn.disabled, true, `${message}: button ${btn.getAttribute("data-action")} must be disabled`);
    }
  };
  const assertAllGovernanceEnabled = (message) => {
    for (const btn of actionButtons()) {
      assert.equal(btn.disabled, false, `${message}: button ${btn.getAttribute("data-action")} should be enabled`);
    }
  };
  const boot = async () => {
    await settle(20);
  };

  return {
    doc,
    calls,
    route,
    intervals,
    $,
    actionButtons,
    actionButton,
    triagePosts,
    assertAllGovernanceDisabled,
    assertAllGovernanceEnabled,
    boot,
    settle,
    fire: fireEvent,
  };
}

test("a late Working response cannot overwrite the selected Staged diff", async () => {
  const late = deferred();
  const base = { worktree: "fixture", path: "app.txt" };
  const h = await createHarness([
    { when: (r) => r.path === "/api/ade/bootstrap", respond: () => bootstrapPayload({ projectId: "alpha" }) },
    { when: (r) => r.path === "/api/git/status", respond: () => ({
      configured: true, is_git_repo: true, active_worktree: base.worktree, worktrees: [],
      changes: [{ path: base.path, status: "M ", staged: true }],
    }) },
    { when: (r) => r.path === "/api/git/diff", respond: (r) => r.query.get("staged") === "1"
      ? { ...base, staged: true, diff: "-base\n+indexed" } : late.promise },
  ]);
  await h.boot();
  collectElements(h.$("changes-list")).find((e) => e.tagName === "BUTTON").click();
  await h.settle();
  h.doc.querySelectorAll("[data-diff-staged]").find((b) => b.getAttribute("data-diff-staged") === "1").click();
  await h.settle();
  assert.match(h.$("diff-active-file").textContent, /app\.txt \(staged\)/);
  late.resolve({ ...base, staged: false, diff: "" });
  await h.settle();
  assert.match(h.$("diff-active-file").textContent, /app\.txt \(staged\)/);
  assert.match(h.$("diff-viewer").textContent, /\+indexed/);
});

test("failed ACK stays retryable and late state cannot restore a confirmed reminder", async () => {
  const late = deferred();
  const item = { id: "alert-1", kind: "alert", title: "Review", project_id: "alpha", task_id: "work" };
  let reads = 0, acks = 0;
  const h = await createHarness([
    { when: (r) => r.path === "/api/ade/bootstrap", respond: () => bootstrapPayload({ projectId: "alpha" }) },
    { when: (r) => r.path === "/api/state", respond: () => {
      if (++reads === 1) return { deliveries: [item] };
      if (reads === 2) return late.promise;
      return { status: 503, data: { error: "unavailable" } };
    } },
    { when: (r) => r.path === "/api/deliveries/ack", respond: () => ++acks === 1
      ? { status: 503, data: { error: "unavailable" } } : { device_id: "desktop", acknowledged: 1 } },
  ]);
  await h.boot();
  const ack = () => collectElements(h.$("deliveries-list")).find((b) => b.textContent === "Ack");
  ack().click();
  await h.settle();
  assert.ok(ack() && !ack().disabled);
  h.intervals[0]();
  await h.settle();
  ack().click();
  await h.settle();
  assert.ok(!ack(), "acknowledged item must disappear even if state refresh fails");
  late.resolve({ deliveries: [item] });
  await h.settle();
  assert.ok(!ack(), "late state response must not revive an acknowledged item");
  assert.equal(acks, 2);
});

test("task creation requires a valid ID and retries the same draft with one key", async () => {
  const pending = deferred();
  let attempt = 0;
  const h = await createHarness([
    { when: (r) => r.path === "/api/ade/bootstrap", respond: () => bootstrapPayload({ projectId: "alpha" }) },
    { when: (r) => r.path === "/api/tasks/create", respond: () => ++attempt === 1 ? pending.promise : { id: "Task-1.a_b" } },
  ]);
  await h.boot();
  const form = h.$("task-form");
  const id = form.elements.namedItem("id");
  const posts = () => h.calls.filter((r) => r.path === "/api/tasks/create");
  for (const field of ["title", "objective", "acceptance"]) form.elements.namedItem(field).value = "fixture";
  for (const value of ["", "  ", ".", "..", "bad id", "a:b", "bad/part", "x".repeat(101)]) {
    id.value = value;
    h.fire(form, "submit");
    await h.settle();
    assert.equal(posts().length, 0, `invalid task ID ${value}`);
  }
  assert.equal(id.hasAttribute("required"), true);
  id.value = "Task-1.a_b";
  h.fire(form, "submit");
  h.fire(form, "submit");
  await h.settle();
  assert.equal(posts().length, 1);
  assert.equal(posts()[0].body.task.id, id.value);
  pending.resolve({ status: 503, data: { error: "synthetic timeout" } });
  await h.settle();
  assert.equal(id.value, "Task-1.a_b");
  h.fire(form, "submit");
  await h.settle();
  assert.equal(posts().length, 2);
  assert.ok(posts()[0].body.idempotency_key);
  assert.equal(posts()[1].body.idempotency_key, posts()[0].body.idempotency_key);
  assert.equal(id.value, "");
});

test("same-project refresh failure invalidates the old snapshot until a successful reload", async () => {
  const good = bootstrapPayload({
    projectId: "alpha", taskId: "work", tasks: [makeTask("work", 3)],
    artifacts: [{ version: 1, hash: "alpha-artifact" }],
  });
  let response = good;
  const h = await createHarness([{ when: (r) => r.path === "/api/ade/bootstrap", respond: () => response }]);
  await h.boot();
  h.assertAllGovernanceEnabled("before refresh");
  response = { status: 503, data: { error: "unavailable" } };
  h.$("refresh-ade-btn").click();
  await h.settle();
  h.assertAllGovernanceDisabled("failed refresh of the same project");
  assert.equal(h.$("artifacts-count").textContent, "0");
  h.fire(h.actionButton("cancel-request"), "click");
  h.$("message-text").value = "synthetic";
  h.fire(h.$("message-form"), "submit");
  h.fire(h.$("task-form"), "submit");
  await h.settle();
  assert.equal(h.calls.filter((r) => r.method === "POST").length, 0);
  response = good;
  h.$("refresh-ade-btn").click();
  await h.settle();
  h.assertAllGovernanceEnabled("recovered");
});

test("a valid envelope cannot authorize mismatched nested IDE, task or facts data", async () => {
  for (const [name, corrupt] of [
    ["project", (data) => { data.ide_workspace.project.id = "beta"; }],
    ["IDE task", (data) => { data.ide_workspace.task_id = "different"; }],
    ["graph", (data) => { data.ide_workspace.graph.tasks[0].project_id = "beta"; }],
    ["facts project", (data) => { data.task_facts.project_id = "beta"; }],
    ["facts task", (data) => { data.task_facts.task_id = "different"; }],
    ["facts version", (data) => { data.task_facts.task_version++; }],
    ["missing task facts", (data) => { data.task_facts = null; }],
    ["unavailable deliverables", (data) => { data.deliverables = null; }],
    ["artifact hash", (data) => { data.deliverables.artifacts[0].hash = "wrong-hash"; }],
    ["artifact version", (data) => { data.deliverables.artifacts[0].version++; }],
    ["scoped artifact", (data) => { data.ide_workspace.scoped_artifacts[0].task_id = "different"; }],
  ]) {
    const data = bootstrapPayload({
      projectId: "alpha", taskId: "work", tasks: [makeTask("work", 3)],
      artifacts: [{ version: 1, hash: "unbound-artifact" }],
    });
    corrupt(data);
    const h = await createHarness([{ when: (r) => r.path === "/api/ade/bootstrap", respond: () => data }]);
    await h.boot();
    h.assertAllGovernanceDisabled(name);
    h.fire(h.actionButton("review-approve"), "click");
    await h.settle();
    assert.equal(h.triagePosts().length, 0, name);
    assert.equal(h.$("artifacts-count").textContent, "0", name);
  }
});

test("an empty project accepts project messages without reusing the last task", async () => {
  const h = await createHarness([{
    when: (r) => r.path === "/api/ade/bootstrap",
    respond: (r) => r.query.get("project") === "beta"
      ? bootstrapPayload({ projectId: "beta" })
      : bootstrapPayload({ projectId: "alpha", taskId: "work", tasks: [makeTask("work", 3)] }),
  }]);
  await h.boot();
  h.$("project-select").value = "beta";
  h.fire(h.$("project-select"), "change");
  await h.settle();
  h.assertAllGovernanceDisabled("empty project");
  h.$("message-text").value = "synthetic project message";
  h.fire(h.$("message-form"), "submit");
  await h.settle();
  const messages = h.calls.filter((r) => r.path === "/api/messages/send");
  assert.equal(messages.length, 1);
  assert.equal(messages[0].body.project_id, "beta");
  assert.equal(messages[0].body.task_id, "");
});

test("saving a profile invalidates the old context even if device registration fails", async () => {
  const saving = deferred();
  const h = await createHarness([
    { when: (r) => r.path === "/api/profile", respond: () => saving.promise },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({ projectId: "alpha", taskId: "work", tasks: [makeTask("work", 3)] }),
    },
  ]);
  await h.boot();
  h.assertAllGovernanceEnabled("before changing profile");
  h.fire(h.$("profile-form"), "submit");
  h.$("refresh-ade-btn").click();
  await h.settle();
  h.assertAllGovernanceDisabled("while saving");
  h.fire(h.actionButton("cancel-request"), "click");
  saving.resolve({ status: 403, data: { error: "device registration rejected" } });
  await h.settle();
  h.assertAllGovernanceDisabled("after registration failure");
  h.fire(h.actionButton("cancel-request"), "click");
  await h.settle();
  assert.equal(h.triagePosts().length, 0);
  h.$("refresh-ade-btn").click();
  await h.settle();
  h.assertAllGovernanceEnabled("after fresh bootstrap");
});

test("P0-3 reproduction: switching Alpha -> Beta immediately clears Alpha task, locks governance and sends no cancel for stale work v3", async () => {
  const alphaTask = makeTask("work", 3, { title: "Alpha work" });
  const betaTask = makeTask("work", 7, { title: "Beta work" });
  const betaLoad = deferred();
  const streamSelect = deferred();
  let streamCalls = 0;

  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => betaLoad.promise,
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap" && !r.query.get("project"),
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "work",
        tasks: [alphaTask],
        artifacts: [{ version: 1, hash: "alpha-art-hash" }],
        facts: defaultFacts(2),
      }),
    },
    {
      when: (r) => r.path === "/api/stream/select",
      respond: () => {
        streamCalls++;
        if (streamCalls === 1) return streamSelect.promise;
        return { watched_project_id: "beta", stream_status: "connecting" };
      },
    },
    {
      when: (r) => r.path === "/api/triage",
      respond: () => ({ ok: true }),
    },
  ]);
  await h.boot();

  const projectSelect = h.$("project-select");
  const cancelBtn = h.actionButton("cancel-request");
  assert.match(h.$("active-task-meta").textContent, /work.*v3/);
  assert.equal(cancelBtn.disabled, false, "Alpha cancel button is initially enabled after load");

  projectSelect.value = "beta";
  const changeDone = h.fire(projectSelect, "change").done;
  await h.settle();

  // Phase A: stream selection POST has not even returned yet; clicking current Cancel must produce zero writes.
  cancelBtn.click();
  // Programmatic click dispatch (bypasses native disabled behavior) must also be rejected by handler guard.
  h.fire(cancelBtn, "click");
  await h.settle();
  assert.equal(
    h.triagePosts().length,
    0,
    `no /api/triage allowed while Beta is loading; captured=${JSON.stringify(h.triagePosts().map((r) => r.body))}`,
  );

  // UI lock and stale DOM clearing are also enforced immediately on switch.
  h.assertAllGovernanceDisabled("during Beta stream switch before Beta data loads");
  assert.doesNotMatch(h.$("active-task-meta").textContent, /v3/, "Alpha v3 meta must not remain as active task after switching to Beta");
  assert.notEqual(h.$("active-task-title").textContent, "Alpha work", "Alpha title must not remain rendered as active task");

  // Phase B: stream select resolves, Beta bootstrap still in flight; still locked and zero side effects.
  streamSelect.resolve({ watched_project_id: "beta", stream_status: "connecting" });
  await h.settle();
  h.assertAllGovernanceDisabled("after stream selected while Beta bootstrap still loading");
  h.actionButton("cancel-request").click();
  h.actionButton("review-approve").click();
  await h.settle();
  assert.equal(h.triagePosts().length, 0, "still zero governed writes before Beta bootstrap resolves");

  // Beta finishes loading; it happens to have a task with the SAME id 'work' but version 7.
  betaLoad.resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "work",
    tasks: [betaTask],
    artifacts: [{ version: 1, hash: "beta-art-hash" }],
    facts: defaultFacts(1),
  }));
  await changeDone;
  await h.settle();

  assert.equal(projectSelect.value, "beta");
  assert.match(h.$("active-task-meta").textContent, /work.*v7/, "Beta loaded version v7 must be displayed");
  h.assertAllGovernanceEnabled("after Beta context fully loaded");

  // Now a click must act on Beta's actual task/version, never Alpha's v3.
  h.actionButton("cancel-request").click();
  await h.settle();
  assert.equal(h.triagePosts().length, 1, "exactly one cancel after Beta loaded");
  const body = h.triagePosts()[0].body;
  assert.equal(body.project_id, "beta");
  assert.equal(body.task_id, "work");
  assert.equal(body.action, "cancel-request");
  assert.equal(body.body.version, 7, "version must come from Beta's loaded task (7), not Alpha's stale v3");
});

test("out-of-order ADE bootstrap responses (older project request or superseded refresh) are ignored", async () => {
  const alphaDeferreds = [];
  const betaDeferreds = [];
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => {
        const d = deferred();
        betaDeferreds.push(d);
        return d.promise;
      },
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "alpha",
      respond: () => {
        const d = deferred();
        alphaDeferreds.push(d);
        return d.promise;
      },
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap" && !r.query.get("project"),
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "work",
        tasks: [makeTask("work", 3)],
        artifacts: [{ version: 1, hash: "alpha-hash" }],
      }),
    },
    { when: (r) => r.path === "/api/triage", respond: () => ({ ok: true }) },
  ]);
  await h.boot();

  // Start slow Alpha refresh R1 while viewing Alpha.
  h.$("refresh-ade-btn").click();
  await h.settle();
  assert.equal(alphaDeferreds.length, 1, "manual refresh issued Alpha bootstrap request");

  // Switch to Beta before Alpha R1 completes.
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();
  assert.equal(betaDeferreds.length, 1, "Beta bootstrap issued without waiting for Alpha R1");

  betaDeferreds[0].resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "b-work",
    tasks: [makeTask("b-work", 2, { title: "Beta Work Item" })],
    artifacts: [{ version: 1, hash: "beta-hash" }],
  }));
  await h.settle();
  h.assertAllGovernanceEnabled("Beta loaded despite older Alpha request still in flight");
  assert.equal(sel.value, "beta");

  // Late Alpha R1 arrives with a completely different project/task graph: must be discarded.
  alphaDeferreds[0].resolve(bootstrapPayload({
    projectId: "alpha",
    taskId: "work",
    tasks: [makeTask("work", 99, { title: "Stale Alpha Work" })],
    artifacts: [{ version: 1, hash: "stale-alpha-hash" }],
  }));
  await h.settle();

  assert.equal(sel.value, "beta", "late Alpha response must not revert project selector to alpha");
  assert.equal(h.$("active-task-title").textContent, "Beta Work Item", "late Alpha response must not overwrite Beta active task");

  // Same-context supersession: issue two rapid manual refreshes, resolve newer first, older last.
  const betaNewer = deferred();
  const betaOlder = deferred();
  let countForBetaTask = 0;
  h.route((r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta", () => {
    countForBetaTask++;
    return countForBetaTask === 1 ? betaOlder.promise : betaNewer.promise;
  });
  h.$("refresh-ade-btn").click();
  h.$("refresh-ade-btn").click();
  await h.settle();
  assert.equal(countForBetaTask, 2, "two manual refreshes issued for current context");

  betaNewer.resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "b-work",
    tasks: [makeTask("b-work", 8, { title: "Newest Beta Title" })],
    artifacts: [{ version: 1, hash: "beta-hash" }],
  }));
  await h.settle();
  betaOlder.resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "b-work",
    tasks: [makeTask("b-work", 4, { title: "Older Beta Title" })],
    artifacts: [{ version: 1, hash: "beta-hash" }],
  }));
  await h.settle();

  assert.equal(h.$("active-task-title").textContent, "Newest Beta Title", "superseded older refresh response must not overwrite newer response");
  assert.match(h.$("active-task-meta").textContent, /v8/);
});

test("switching tasks within one project locks governance so Approve never mixes new task id with old task deliverables", async () => {
  const tOne = makeTask("t-one", 3, { state: "awaiting_review" });
  const tTwo = makeTask("t-two", 5, { state: "awaiting_review" });
  const tTwoLoad = deferred();

  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("task") === "t-two",
      respond: () => tTwoLoad.promise,
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: (r) => {
        const taskParam = r.query.get("task");
        const selected = taskParam === "t-one" || !taskParam ? "t-one" : "t-two";
        const tasks = selected === "t-one" ? [tOne, tTwo] : [tOne, tTwo];
        const art = selected === "t-one" ? { version: 1, hash: "hash-art-one" } : { version: 2, hash: "hash-art-two" };
        return bootstrapPayload({ projectId: "alpha", taskId: selected, tasks, artifacts: [art], facts: defaultFacts(selected === "t-one" ? 3 : 9) });
      },
    },
    { when: (r) => r.path === "/api/triage", respond: () => ({ ok: true }) },
  ]);
  await h.boot();

  h.assertAllGovernanceEnabled("initial task loaded");
  assert.match(h.$("deliverables-list").textContent, /v1/);

  // Find the t-two button in the task list and click it.
  const taskButtons = h.$("task-list").children.filter((li) => li.nodeType === 1).map((li) => li.children.find((c) => c.nodeType === 1)).filter(Boolean);
  const tTwoButton = taskButtons.find((btn) => btn.textContent.includes("t-two"));
  assert.ok(tTwoButton, "t-two button rendered in task list");
  tTwoButton.click();
  await h.settle();

  // While t-two loads: Approve must be locked and handler must refuse even direct dispatch.
  h.assertAllGovernanceDisabled("during task switch t-one -> t-two");
  h.fire(h.actionButton("review-approve"), "click");
  h.actionButton("review-approve").click();
  await h.settle();
  assert.equal(h.triagePosts().length, 0, "no review submitted while t-two deliverables are not loaded");

  tTwoLoad.resolve(bootstrapPayload({
    projectId: "alpha",
    taskId: "t-two",
    tasks: [tOne, tTwo],
    artifacts: [{ version: 2, hash: "hash-art-two" }],
    facts: defaultFacts(9),
  }));
  await h.settle();

  h.assertAllGovernanceEnabled("after t-two loaded");
  h.actionButton("review-approve").click();
  await h.settle();

  assert.equal(h.triagePosts().length, 1);
  const req = h.triagePosts()[0].body;
  assert.equal(req.project_id, "alpha");
  assert.equal(req.task_id, "t-two");
  assert.equal(req.action, "review");
  assert.equal(req.body.version, 5);
  assert.equal(req.body.artifact_version, 2);
  assert.equal(req.body.artifact_hash, "hash-art-two", "artifact hash must belong to t-two, never t-one");
});

test("attention pointer jump and command palette task jump share the same project/task context fence", async () => {
  const betaLoad = deferred();
  const tBLoad = deferred();
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("task") === "t-b",
      respond: () => tBLoad.promise,
    },
    {
      when: (r) => r.path === "/api/state",
      respond: () => ({
        vault_backend: "mock-vault",
        stream_status: "ready",
        stream_cursor: 0,
        deliveries: [{ id: "dl-1", kind: "attention", title: "Beta needs review", project_id: "beta", task_id: "b-task", state: "awaiting_review" }],
        local_entries: [],
        recent_events: [],
        active_profile: null,
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => betaLoad.promise,
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: (r) => {
        const t = r.query.get("task") || "t-a";
        const tasks = [makeTask("t-a", 2, { state: "awaiting_review" }), makeTask("t-b", 4, { state: "awaiting_review" })];
        const selected = tasks.find((x) => x.id === t) || tasks[0];
        return bootstrapPayload({
          projectId: "alpha",
          taskId: selected.id,
          tasks,
          artifacts: [{ version: selected.id === "t-a" ? 1 : 3, hash: `hash-${selected.id}` }],
          facts: defaultFacts(1),
        });
      },
    },
    { when: (r) => r.path === "/api/triage", respond: () => ({ ok: true }) },
  ]);
  await h.boot();

  // Cross-project delivery jump via "定位" button.
  const deliveryButtons = h.$("deliveries-list").children
    .flatMap((li) => (li.nodeType === 1 ? collectElements(li).filter((e) => e.tagName === "BUTTON") : []));
  const jumpBtn = deliveryButtons.find((b) => b.textContent === "定位");
  assert.ok(jumpBtn, "delivery jump button rendered");
  jumpBtn.click();
  await h.settle();

  h.assertAllGovernanceDisabled("after cross-project delivery jump while Beta loads");
  assert.equal(h.$("project-select").value, "beta", "project dropdown reflects jumped-to project");
  h.fire(h.actionButton("cancel-request"), "click");
  await h.settle();
  assert.equal(h.triagePosts().length, 0);
  assert.ok(
    h.calls.some((c) => c.path === "/api/stream/select" && c.body?.project_id === "beta"),
    "delivery jump to another project must also switch the watched event stream",
  );

  betaLoad.resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "b-task",
    tasks: [makeTask("b-task", 6, { state: "awaiting_review" })],
    artifacts: [{ version: 1, hash: "beta-b-hash" }],
  }));
  await h.settle();
  h.assertAllGovernanceEnabled("after Beta delivery target loaded");

  // Command palette jump from Beta is same project here; switch back via command palette is tested by task jump list.
  // Build command items directly from loaded Alpha context: switch back via project dropdown first.
  const sel = h.$("project-select");
  sel.value = "alpha";
  h.fire(sel, "change");
  await h.settle();
  // Alpha bootstrap is auto-responded by default route handler above.
  await h.settle();
  h.assertAllGovernanceEnabled("Alpha reloaded");

  // Open Ctrl+K palette and invoke "跳转任务：t-b".
  h.$("cmdk-trigger").click();
  h.fire(h.$("cmdk-input"), "input");
  await h.settle();
  const cmdButtons = collectElements(h.$("cmdk-list")).filter((e) => e.tagName === "BUTTON");
  const jumpTaskB = cmdButtons.find((b) => b.textContent.includes("t-b"));
  assert.ok(jumpTaskB, "command palette lists task t-b");
  jumpTaskB.click();
  await h.settle();

  // While t-b deliverables are still loading, Approve must stay locked and emit nothing.
  h.assertAllGovernanceDisabled("during command palette jump to t-b while deliverables load");
  h.fire(h.actionButton("review-approve"), "click");
  await h.settle();
  assert.equal(h.triagePosts().length, 0, "no Approve emitted while command-palette target task is still loading");

  tBLoad.resolve(bootstrapPayload({
    projectId: "alpha",
    taskId: "t-b",
    tasks: [makeTask("t-a", 2, { state: "awaiting_review" }), makeTask("t-b", 4, { state: "awaiting_review" })],
    artifacts: [{ version: 3, hash: "hash-t-b" }],
    facts: defaultFacts(4),
  }));
  await h.settle();

  h.assertAllGovernanceEnabled("after command palette jump load completes");
  h.actionButton("review-approve").click();
  await h.settle();
  const approveReq = h.triagePosts().at(-1).body;
  assert.equal(approveReq.project_id, "alpha");
  assert.equal(approveReq.task_id, "t-b");
  assert.equal(approveReq.body.version, 4);
  assert.equal(approveReq.body.artifact_hash, "hash-t-b");
});

test("mismatched project payload or failed project load never unlocks governed buttons; open-workbench never mixes projects", async () => {
  let betaMode = "mismatch";
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => {
        if (betaMode === "mismatch") {
          // Adversarial/buggy response: asked for beta, got alpha's project_id and graph.
          return bootstrapPayload({
            projectId: "alpha",
            taskId: "work",
            tasks: [makeTask("work", 3)],
            artifacts: [{ version: 1, hash: "alpha-hash" }],
          });
        }
        return { status: 503, data: { error: "upstream unavailable" } };
      },
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "work",
        tasks: [makeTask("work", 3)],
        artifacts: [{ version: 1, hash: "alpha-hash" }],
      }),
    },
    { when: (r) => r.path === "/api/open-workbench", respond: (r) => ({ url: r.body.target }) },
  ]);
  await h.boot();

  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();

  // Mismatched response arrived: must be ignored, never render Alpha data under Beta, never enable actions.
  h.assertAllGovernanceDisabled("when response project_id mismatches selected project");
  assert.equal(h.$("active-task-title").textContent.includes("work title"), false, "mismatched Alpha task must not be rendered");

  // Even programmatic click cannot trigger governed write while context is not loaded.
  h.fire(h.actionButton("cancel-request"), "click");
  await h.settle();
  assert.equal(h.triagePosts().length, 0);

  // openFullWorkbench during failed/unloaded Beta context may only open /projects/beta (or /command-center), never Alpha's task path.
  h.$("open-wb-btn").click();
  await h.settle();
  const openCalls = h.calls.filter((c) => c.path === "/api/open-workbench");
  assert.equal(openCalls.length, 1);
  assert.notEqual(openCalls[0].body.target, "/projects/beta/tasks/work");
  assert.ok(openCalls[0].body.target === "/projects/beta" || openCalls[0].body.target === "/command-center");

  // Now retry Beta with failing network: still fail-closed, no governed writes.
  betaMode = "fail";
  h.$("refresh-ade-btn").click();
  await h.settle();
  h.assertAllGovernanceDisabled("after Beta bootstrap failed");
  h.fire(h.actionButton("cancel-request"), "click");
  await h.settle();
  assert.equal(h.triagePosts().length, 0);
});

test("governed action in-flight lock prevents duplicate clicks and late Alpha completion cannot clobber Beta", async () => {
  const triageDeferreds = [];
  const betaLoad = deferred();
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => betaLoad.promise,
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "work",
        tasks: [makeTask("work", 3)],
        artifacts: [{ version: 1, hash: "alpha-hash" }],
      }),
    },
    {
      when: (r) => r.path === "/api/triage",
      respond: () => {
        const d = deferred();
        triageDeferreds.push(d);
        return d.promise;
      },
    },
  ]);
  await h.boot();
  h.assertAllGovernanceEnabled("Alpha loaded");

  // Click cancel twice rapidly: only one /api/triage submission is allowed.
  h.actionButton("cancel-request").click();
  h.actionButton("cancel-request").click();
  await h.settle();
  assert.equal(h.triagePosts().length, 1, "second rapid click while first cancel is in flight must not submit a duplicate");

  // While Alpha cancel is still in flight, user switches to Beta.
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();

  betaLoad.resolve(bootstrapPayload({
    projectId: "beta",
    taskId: "b-work",
    tasks: [makeTask("b-work", 11, { title: "Beta loaded cleanly" })],
    artifacts: [{ version: 1, hash: "beta-11-hash" }],
  }));
  await h.settle();
  assert.equal(sel.value, "beta");
  assert.match(h.$("active-task-meta").textContent, /b-work.*v11/);
  h.assertAllGovernanceEnabled("Beta context loaded independently of in-flight Alpha action");

  // Alpha triage resolves late: must not overwrite Beta context or trigger a stale Alpha refresh overwriting screen.
  triageDeferreds[0].resolve({ ok: true, state: "cancel_requested" });
  await h.settle();
  await h.settle();

  assert.equal(sel.value, "beta");
  assert.match(h.$("active-task-meta").textContent, /b-work.*v11/);
  h.assertAllGovernanceEnabled("Beta remains usable after Alpha late completion");
});

test("group chat separates lobby and task rooms, shows participants and max_rounds, and clears reply on context switch", async () => {
  const lobbyMsg = {
    sequence: 1, message_id: "m-1", project_id: "alpha", message_type: "message.send",
    actor: { type: "human", id: "owner-1" }, text: "Lobby kickoff",
  };
  const helpMsg = {
    sequence: 2, message_id: "m-2", project_id: "alpha", task_id: "t-a", message_type: "request.help",
    actor: { type: "mock", id: "mock-1" }, payload: { question: "Need fixture path", blocking: true },
  };
  const replyMsg = {
    sequence: 3, message_id: "m-3", project_id: "alpha", task_id: "t-a", message_type: "message.send",
    causation_id: "m-2", actor: { type: "mock", id: "mock-2" }, text: "Use synthetic dir",
  };
  const betaPayload = bootstrapPayload({
    projectId: "beta",
    taskId: "b-1",
    tasks: [makeTask("b-1", 1)],
  });
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => betaPayload,
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => ({
        ...bootstrapPayload({
          projectId: "alpha",
          taskId: "t-a",
          tasks: [makeTask("t-a", 2, { claimant: "mock-1", assigned_claimant: "mock-2", max_rounds: 12 })],
          transcripts: [helpMsg, replyMsg],
        }),
        project_messages: [lobbyMsg, helpMsg, replyMsg],
        workspace_agents: [{ id: "mock-1", workspace_id: "default", name: "Mock 1", active: true }],
        project_read_state: { project_id: "alpha", cursor: 0, version: 0, latest_sequence: 3, unread_count: 3 },
        task_read_state: { project_id: "alpha", task_id: "t-a", cursor: 0, version: 0, latest_sequence: 3, unread_count: 2 },
        chat_policy: { context_isolation: "isolated_discussion_only", agent_scope: "project_registered_agents" },
      }),
    },
  ]);
  await h.boot();

  assert.equal(h.$("lobby-msg-count").textContent, "1");
  assert.equal(h.$("chat-round-pill").textContent, "回合: 2/12");
  assert.equal(h.$("chat-round-pill").hidden, false);
  const feedText = h.$("timeline-feed").textContent;
  assert.match(feedText, /Need fixture path/);
  assert.match(feedText, /Use synthetic dir/);
  assert.equal(feedText.includes("Lobby kickoff"), false);
  assert.match(h.$("chat-participants").textContent, /@mock-1/);
  assert.match(h.$("chat-participants").textContent, /@mock-2/);

  // Clicking Reply populates reply banner and targets the referenced message.
  const replyBtn = h.doc.querySelectorAll("[data-reply-id]").find((b) => b.getAttribute("data-reply-id") === "m-2");
  assert.ok(replyBtn, "reply button rendered");
  replyBtn.click();
  assert.equal(h.$("reply-banner").hidden, false);
  assert.match(h.$("reply-banner-text").textContent, /m-2/);

  // Switching to Lobby shows only lobby message and updates composer target pill.
  h.$("lobby-channel-btn").click();
  assert.match(h.$("timeline-feed").textContent, /Lobby kickoff/);
  assert.equal(h.$("timeline-feed").textContent.includes("Need fixture path"), false);
  assert.equal(h.$("chat-round-pill").hidden, true);
  assert.equal(h.$("composer-target-pill").textContent, "发送至: # 项目大厅");

  // Switching projects clears reply state.
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();
  assert.equal(h.$("reply-banner").hidden, true);
});

test("structured message composer builds mutually-exclusive payload for request.tool and proposal.replan and reuses idempotency key on retry", async () => {
  let sendAttempt = 0;
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "t-a",
        tasks: [makeTask("t-a", 1)],
      }),
    },
    {
      when: (r) => r.path === "/api/messages/send",
      respond: () => {
        sendAttempt += 1;
        if (sendAttempt === 1) return { status: 503, data: { error: "temporary error" } };
        return { sequence: 1, message_id: "m-new" };
      },
    },
  ]);
  await h.boot();

  h.$("message-type").value = "request.tool";
  h.fire(h.$("message-type"), "change");
  assert.equal(h.$("structured-fields").hidden, false);
  assert.equal(h.$("msg-tool-id").hidden, false);
  h.$("msg-tool-id").value = "git-status";
  h.$("message-text").value = "check repo state";
  h.fire(h.$("message-form"), "submit");
  await h.settle();

  // Retry unchanged request after 503 must reuse idempotency_key and omit text.
  h.fire(h.$("message-form"), "submit");
  await h.settle();

  const toolPosts = h.calls.filter((c) => c.path === "/api/messages/send");
  assert.equal(toolPosts.length, 2);
  assert.equal(toolPosts[0].body.idempotency_key, toolPosts[1].body.idempotency_key);
  assert.deepEqual(toolPosts[0].body.payload, { tool: "git-status", reason: "check repo state" });
  assert.equal("text" in toolPosts[0].body, false);

  h.$("message-type").value = "proposal.replan";
  h.fire(h.$("message-type"), "change");
  h.$("message-text").value = "replan phase";
  h.$("msg-changes").value = "split step, add test";
  h.fire(h.$("message-form"), "submit");
  await h.settle();

  const replanPost = h.calls.filter((c) => c.path === "/api/messages/send").at(-1).body;
  assert.deepEqual(replanPost.payload, { summary: "replan phase", changes: ["split step", "add test"] });
  assert.equal("text" in replanPost, false);
});

test("chat mark-read advances cursor with version, fences stale responses, and clears unread badges", async () => {
  const alphaRead = deferred();
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => ({
        ...bootstrapPayload({
          projectId: "beta",
          taskId: "b-1",
          tasks: [makeTask("b-1", 1)],
        }),
        project_messages: [
          { sequence: 5, message_id: "b-m5", project_id: "beta", task_id: "b-1", message_type: "message.send", actor: { type: "human", id: "owner" }, text: "Beta msg" },
        ],
        task_read_state: { project_id: "beta", task_id: "b-1", cursor: 0, version: 0, latest_sequence: 5, unread_count: 1 },
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => ({
        ...bootstrapPayload({
          projectId: "alpha",
          taskId: "t-a",
          tasks: [makeTask("t-a", 1)],
        }),
        project_messages: [
          { sequence: 1, message_id: "a-m1", project_id: "alpha", task_id: "t-a", message_type: "message.send", actor: { type: "human", id: "owner" }, text: "Read msg" },
          { sequence: 2, message_id: "a-m2", project_id: "alpha", task_id: "t-a", message_type: "message.send", actor: { type: "mock", id: "mock-1" }, text: "Unread msg" },
        ],
        task_read_state: { project_id: "alpha", task_id: "t-a", cursor: 1, version: 1, latest_sequence: 2, unread_count: 1 },
      }),
    },
    {
      when: (r) => r.path === "/api/chat/read",
      respond: (r) => r.body.project_id === "alpha"
        ? alphaRead.promise
        : { project_id: "beta", task_id: "b-1", cursor: 5, version: 1, latest_sequence: 5, unread_count: 0 },
    },
  ]);
  await h.boot();

  assert.equal(h.$("chat-unread-pill").textContent, "未读: 1");
  assert.equal(h.$("chat-mark-read-btn").disabled, false);

  // Trigger Alpha mark-read, switch to Beta before it completes, then resolve Alpha late.
  h.$("chat-mark-read-btn").click();
  await h.settle();
  const readPosts = () => h.calls.filter((c) => c.method === "POST" && c.path === "/api/chat/read");
  assert.equal(readPosts().length, 1);
  const { idempotency_key: alphaKey, ...alphaBody } = readPosts()[0].body;
  assert.ok(alphaKey);
  assert.deepEqual(alphaBody, { project_id: "alpha", task_id: "t-a", cursor: 2, version: 1 });
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();
  assert.equal(h.$("chat-unread-pill").textContent, "未读: 1");

  alphaRead.resolve({ project_id: "alpha", task_id: "t-a", cursor: 2, version: 2, latest_sequence: 2, unread_count: 0 });
  await h.settle();
  assert.equal(h.$("chat-unread-pill").textContent, "未读: 1", "late alpha read response must not overwrite beta");

  // Mark Beta read normally.
  h.$("chat-mark-read-btn").click();
  await h.settle();
  assert.equal(readPosts().length, 2);
  const { idempotency_key: betaKey, ...betaBody } = readPosts()[1].body;
  assert.ok(betaKey);
  assert.notEqual(betaKey, alphaKey);
  assert.deepEqual(betaBody, { project_id: "beta", task_id: "b-1", cursor: 5, version: 0 });
  assert.equal(h.$("chat-unread-pill").textContent, "未读: 0");
  assert.equal(h.$("chat-mark-read-btn").disabled, true);
});

test("execution cancel stops running execution, uses fresh idempotency key on subsequent termination re-confirmation, and reuses key on network error", async () => {
  let cancelCalls = 0;
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "t-exec",
        tasks: [makeTask("t-exec", 2, { state: "running" })],
        executions: [
          { id: "exec-1", task_id: "t-exec", adapter_id: "local-1", state: "running", exit_code: 0, output: "working...", termination_unconfirmed: false },
        ],
        facts: {
          agent_claims: { artifact_claims: [], message_claims: [] },
          harness_events: { events: [], executions: [{ id: "exec-1", state: "running", termination_unconfirmed: false }] },
          objective_evidence: { verifications: [] },
        },
      }),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/executions/cancel",
      respond: () => {
        cancelCalls += 1;
        if (cancelCalls === 1) return jsonResponse({ error: "temporary network error" }, 502);
        if (cancelCalls === 2) return jsonResponse({ id: "exec-1", state: "cancelled", termination_unconfirmed: true }, 200);
        return jsonResponse({ id: "exec-1", state: "cancelled", termination_unconfirmed: false }, 200);
      },
    },
  ]);
  await h.boot();

  const stopBtn = h.doc.querySelector('[data-exec-cancel="exec-1"]');
  assert.ok(stopBtn, "running execution must render stop button");
  assert.equal(stopBtn.textContent, "停止执行");

  // 1st click fails -> retry must reuse the same idempotency key.
  stopBtn.click();
  await h.settle();
  const calls1 = h.calls.filter((c) => c.method === "POST" && c.path === "/api/executions/cancel");
  assert.equal(calls1.length, 1);
  assert.equal(calls1[0].body.execution_id, "exec-1");

  h.doc.querySelector('[data-exec-cancel="exec-1"]').click();
  await h.settle();
  const calls2 = h.calls.filter((c) => c.method === "POST" && c.path === "/api/executions/cancel");
  assert.equal(calls2.length, 2);
  assert.equal(calls2[1].body.idempotency_key, calls1[0].body.idempotency_key, "failed attempt retry must reuse key");

  // After HTTP 200 with termination_unconfirmed: true, re-confirming must use a FRESH key.
  h.route(
    (r) => r.path === "/api/ade/bootstrap",
    () => bootstrapPayload({
      projectId: "alpha",
      taskId: "t-exec",
      tasks: [makeTask("t-exec", 2, { state: "running" })],
      executions: [
        { id: "exec-1", task_id: "t-exec", adapter_id: "local-1", state: "cancelled", exit_code: -1, output: "stopping", termination_unconfirmed: true },
      ],
      facts: {
        agent_claims: { artifact_claims: [], message_claims: [] },
        harness_events: { events: [], executions: [{ id: "exec-1", state: "cancelled", termination_unconfirmed: true }] },
        objective_evidence: { verifications: [] },
      },
    }),
  );
  h.$("refresh-ade-btn").click();
  await h.settle();

  assert.equal(h.$("termination-warning").hidden, false);
  const reconfirmBtn = h.doc.querySelector('[data-exec-cancel="exec-1"]');
  assert.ok(reconfirmBtn);
  assert.equal(reconfirmBtn.textContent, "重新确认终止");
  reconfirmBtn.click();
  await h.settle();

  const calls3 = h.calls.filter((c) => c.method === "POST" && c.path === "/api/executions/cancel");
  assert.equal(calls3.length, 3);
  assert.notEqual(calls3[2].body.idempotency_key, calls2[1].body.idempotency_key, "re-confirmation after settled 200 must use a fresh key");
});

test("artifact content preview verifies hash and task scope, fences out-of-order responses, and clears on project switch", async () => {
  const slowAlpha = deferred();
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => bootstrapPayload({
        projectId: "beta",
        taskId: "t-b",
        tasks: [makeTask("t-b", 1)],
        artifacts: [{ version: 1, hash: "bbbb".repeat(16), content_size: 8, content_stored: true }],
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "t-a",
        tasks: [makeTask("t-a", 1)],
        artifacts: [
          { version: 1, hash: "aaaa".repeat(16), content_size: 10, content_stored: true },
          { version: 2, hash: "cccc".repeat(16), content_size: 12, content_stored: true },
        ],
      }),
    },
    {
      when: (r) => r.path === "/api/artifacts/content" && r.query.get("project") === "alpha" && r.query.get("version") === "1",
      respond: () => slowAlpha.promise,
    },
    {
      when: (r) => r.path === "/api/artifacts/content" && r.query.get("project") === "alpha" && r.query.get("version") === "2",
      respond: () => ({
        project_id: "alpha", task_id: "t-a", version: 2, hash: "cccc".repeat(16), size: 12,
        content_type: "application/octet-stream", created_at: 10, verified: true, binary: false, truncated: false,
        text: "verified v2 body",
      }),
    },
  ]);
  await h.boot();

  const btn1 = h.doc.querySelector('[data-preview-artifact="1"]');
  const btn2 = h.doc.querySelector('[data-preview-artifact="2"]');
  assert.ok(btn1 && btn2);

  btn1.click();
  btn2.click();
  await h.settle();
  assert.equal(h.$("artifact-viewer").textContent, "verified v2 body");

  // Resolve slow v1 late -> must be ignored.
  slowAlpha.resolve({
    project_id: "alpha", task_id: "t-a", version: 1, hash: "aaaa".repeat(16), size: 10,
    content_type: "application/octet-stream", created_at: 9, verified: true, binary: false, truncated: false,
    text: "stale v1 body",
  });
  await h.settle();
  assert.equal(h.$("artifact-viewer").textContent, "verified v2 body");

  // Switch to Beta -> preview viewer must clear.
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();
  assert.equal(h.$("artifact-viewer").textContent, "");
});

test("revision action blocks non-rejected tasks client-side and submits versioned revision on rejected task", async () => {
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({
        projectId: "alpha",
        taskId: "t-run",
        tasks: [makeTask("t-run", 3, { state: "running" })],
      }),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/triage",
      respond: () => jsonResponse({ id: "t-rej", state: "ready", version: 5 }, 200),
    },
  ]);
  await h.boot();

  const revBtn = h.doc.querySelector('[data-action="revision"]');
  assert.ok(revBtn, "revision button must exist");
  revBtn.click();
  await h.settle();
  assert.equal(h.calls.filter((c) => c.path === "/api/triage").length, 0, "must not submit revision on running task");

  h.route(
    (r) => r.path === "/api/ade/bootstrap",
    () => bootstrapPayload({
      projectId: "alpha",
      taskId: "t-rej",
      tasks: [makeTask("t-rej", 4, { state: "rejected", artifact_version: 1 })],
      artifacts: [{ version: 1, hash: "dddd".repeat(16), content_size: 8, content_stored: true }],
    }),
  );
  h.$("refresh-ade-btn").click();
  await h.settle();
  const sel = h.$("project-select");
  sel.value = "alpha";
  h.fire(sel, "change");
  await h.settle();

  h.$("triage-reason").value = "rerun after fix";
  revBtn.click();
  await h.settle();
  const posts = h.calls.filter((c) => c.method === "POST" && c.path === "/api/triage");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].body.action, "revision");
  assert.equal(posts[0].body.task_id, "t-rej");
  assert.deepEqual(posts[0].body.body, { version: 4, reason: "rerun after fix" });
});

test("transfer modal submits reassign and objective-only harness-handoff with control_lease_id, surfaces execution_busy hint, and resets on context switch", async () => {
  let handoffCount = 0;
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap" && r.query.get("project") === "beta",
      respond: () => bootstrapPayload({
        projectId: "beta",
        taskId: "t-b",
        tasks: [makeTask("t-b", 1)],
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => ({
        ...bootstrapPayload({
          projectId: "alpha",
          taskId: "t-ho",
          tasks: [makeTask("t-ho", 6, { state: "handoff", control_lease_id: "ctl-99", control_owner: "owner" })],
        }),
        workspace_agents: [
          { id: "mock-1", name: "Mock One", active: true },
          { id: "mock-2", name: "Mock Two", active: true },
        ],
        ide_workspace: {
          ...bootstrapPayload({
            projectId: "alpha",
            taskId: "t-ho",
            tasks: [makeTask("t-ho", 6, { state: "handoff", control_lease_id: "ctl-99", control_owner: "owner" })],
          }).ide_workspace,
          adapters: [{ id: "adapter-2", kind: "local", health: "healthy" }],
        },
      }),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/triage" && r.body.action === "reassign",
      respond: () => jsonResponse({ id: "t-ho", state: "ready", version: 7 }, 200),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/triage" && r.body.action === "harness-handoff",
      respond: () => {
        handoffCount += 1;
        if (handoffCount === 1) {
          return jsonResponse({ error: "execution_busy", hint: "Stop execution first" }, 409);
        }
        return jsonResponse({ id: "hoff-1", control_lease_cleared: true }, 200);
      },
    },
  ]);
  await h.boot();

  // Reassign flow.
  h.$("open-reassign-btn").click();
  assert.equal(h.$("transfer-modal").hidden, false);
  h.$("transfer-target-actor").value = "mock-2";
  h.$("transfer-reason").value = "rebalance load";
  h.fire(h.$("transfer-form"), "submit");
  await h.settle();

  const reassignPosts = h.calls.filter((c) => c.method === "POST" && c.path === "/api/triage" && c.body.action === "reassign");
  assert.equal(reassignPosts.length, 1);
  assert.deepEqual(reassignPosts[0].body.body, { version: 6, target_actor: "mock-2", reason: "rebalance load" });

  // Handoff flow with execution_busy hint surfacing and control_lease_id attachment.
  h.$("open-handoff-btn").click();
  assert.equal(h.$("transfer-modal").hidden, false);
  h.$("transfer-target-actor").value = "mock-1";
  h.$("transfer-target-adapter").value = "adapter-2";
  h.$("transfer-reason").value = "switch adapter";
  h.fire(h.$("transfer-form"), "submit");
  await h.settle();
  assert.ok(h.$("status-msg").textContent.includes("execution_busy"));
  assert.ok(h.$("status-msg").textContent.includes("Stop execution first"));

  // Retry succeeds with control_lease_id and zero forbidden context fields.
  h.fire(h.$("transfer-form"), "submit");
  await h.settle();
  const handoffPosts = h.calls.filter((c) => c.method === "POST" && c.path === "/api/triage" && c.body.action === "harness-handoff");
  assert.equal(handoffPosts.length, 2);
  assert.equal(handoffPosts[1].body.idempotency_key, handoffPosts[0].body.idempotency_key);
  assert.deepEqual(handoffPosts[1].body.body, {
    version: 6, target_actor: "mock-1", target_adapter_id: "adapter-2",
    reason: "switch adapter", control_lease_id: "ctl-99",
  });

  // Switching project closes modal.
  h.$("open-handoff-btn").click();
  assert.equal(h.$("transfer-modal").hidden, false);
  const sel = h.$("project-select");
  sel.value = "beta";
  h.fire(sel, "change");
  await h.settle();
  assert.equal(h.$("transfer-modal").hidden, true);
});

test("saved profiles list renders active badge, switches active profile via /api/profile/select with full context fence, and stays locked if switch fails", async () => {
  const profA = { id: "prof-a", label: "Cluster A", baseUrl: "https://a.example", workspaceId: "default", authMode: "bearer", credentialRef: "cred-a", deviceId: "dev-a", deviceLabel: "Desk A", defaultProjectId: "alpha" };
  const profB = { id: "prof-b", label: "Cluster B", baseUrl: "https://b.example", workspaceId: "default", authMode: "bearer", credentialRef: "cred-b", deviceId: "dev-b", deviceLabel: "Desk B", defaultProjectId: "beta" };
  let failSwitch = false;
  let active = "alpha";
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/state",
      respond: () => ({
        vault_backend: "windows-dpapi",
        stream_status: "ready",
        active_profile: active === "alpha" ? profA : profB,
        profiles: [profA, profB],
        deliveries: [],
        local_entries: [],
        recent_events: [],
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap" && (r.query.get("project") === "beta" || (!r.query.get("project") && active === "beta")),
      respond: () => bootstrapPayload({ projectId: "beta", taskId: "b-1", tasks: [makeTask("b-1", 2)] }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({ projectId: "alpha", taskId: "a-1", tasks: [makeTask("a-1", 1)] }),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/profile/select",
      respond: () => {
        if (failSwitch) return jsonResponse({ error: "device registration rejected (403)" }, 403);
        active = "beta";
        return jsonResponse({ profile: profB, profiles: [profA, profB] }, 200);
      },
    },
  ]);
  await h.boot();

  h.$("profile-modal-btn").click();
  const listText = h.$("saved-profiles-list").textContent;
  assert.ok(listText.includes("Cluster A"));
  assert.ok(listText.includes("Cluster B"));
  assert.ok(listText.includes("当前"));

  // Failed switch keeps context locked and surfaces error.
  failSwitch = true;
  h.doc.querySelector('[data-profile-select="prof-b"]').click();
  await h.settle();
  assert.ok(h.$("status-msg").textContent.includes("403"));
  h.assertAllGovernanceDisabled("after failed profile switch");

  // Successful switch posts /api/profile/select and loads Beta.
  failSwitch = false;
  h.doc.querySelector('[data-profile-select="prof-b"]').click();
  await h.settle();
  const selects = h.calls.filter((c) => c.method === "POST" && c.path === "/api/profile/select");
  assert.equal(selects.length, 2);
  assert.deepEqual(selects[1].body, { id: "prof-b" });
  assert.equal(h.$("active-task-title").textContent, "b-1 title");
});

test("editing a saved profile or clicking + new draft populates profile-form without 4s background state refresh clobbering user input", async () => {
  const profA = { id: "prof-a", label: "Cluster A", baseUrl: "https://a.example", workspaceId: "default", authMode: "bearer", credentialRef: "cred-a", deviceId: "dev-a", deviceLabel: "Desk A", defaultProjectId: "alpha" };
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/state",
      respond: () => ({
        vault_backend: "windows-dpapi",
        stream_status: "ready",
        active_profile: profA,
        profiles: [profA],
        deliveries: [],
        local_entries: [],
        recent_events: [],
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({ projectId: "alpha", taskId: "a-1", tasks: [makeTask("a-1", 1)] }),
    },
  ]);
  await h.boot();

  h.$("profile-modal-btn").click();
  h.$("profile-new-btn").click();
  const form = h.$("profile-form");
  form.elements.namedItem("id").value = "draft-b";
  form.elements.namedItem("label").value = "Draft Cluster B";
  h.fire(form.elements.namedItem("label"), "input");

  // Trigger background /api/state refresh while modal is open and dirty.
  h.intervals[0]();
  await h.settle();
  assert.equal(form.elements.namedItem("id").value, "draft-b");
  assert.equal(form.elements.namedItem("label").value, "Draft Cluster B");

  // Clicking edit on saved prof-a loads prof-a fields cleanly.
  h.doc.querySelector('[data-profile-edit="prof-a"]').click();
  assert.equal(form.elements.namedItem("id").value, "prof-a");
  assert.equal(form.elements.namedItem("baseUrl").value, "https://a.example");
});

test("deleting saved profile submits revoke_device mode, reuses idempotency key on retry, and clears loaded context when active last profile is removed", async () => {
  const profA = { id: "prof-a", label: "Cluster A", baseUrl: "https://a.example", workspaceId: "default", authMode: "bearer", credentialRef: "cred-a", deviceId: "dev-a", deviceLabel: "Desk A", defaultProjectId: "alpha" };
  let delCalls = 0;
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/state",
      respond: () => ({
        vault_backend: "windows-dpapi",
        stream_status: "ready",
        active_profile: delCalls >= 2 ? null : profA,
        profiles: delCalls >= 2 ? [] : [profA],
        deliveries: [],
        local_entries: [],
        recent_events: [],
      }),
    },
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => delCalls >= 2
        ? { configured: false }
        : bootstrapPayload({ projectId: "alpha", taskId: "a-1", tasks: [makeTask("a-1", 1)] }),
    },
    {
      when: (r) => r.method === "POST" && r.path === "/api/profile/delete",
      respond: () => {
        delCalls += 1;
        if (delCalls === 1) return jsonResponse({ error: "network timeout" }, 502);
        return jsonResponse({ deleted_id: "prof-a", device_revoked: true, vault_deleted: true, active_profile: null, profiles: [] }, 200);
      },
    },
  ]);
  await h.boot();
  h.$("profile-modal-btn").click();
  h.$("profile-delete-mode").value = "revoke";

  // 1st attempt fails -> retry must reuse the same idempotency_key.
  h.doc.querySelector('[data-profile-delete="prof-a"]').click();
  await h.settle();
  const dels1 = h.calls.filter((c) => c.method === "POST" && c.path === "/api/profile/delete");
  assert.equal(dels1.length, 1);
  assert.equal(dels1[0].body.revoke_device, true);

  h.doc.querySelector('[data-profile-delete="prof-a"]').click();
  await h.settle();
  const dels2 = h.calls.filter((c) => c.method === "POST" && c.path === "/api/profile/delete");
  assert.equal(dels2.length, 2);
  assert.equal(dels2[1].body.idempotency_key, dels1[0].body.idempotency_key);
  h.assertAllGovernanceDisabled("after deleting last active profile");
});

test("valid ?project=beta&task=b-2 deep link scopes initial boot, selects stream, and unlocks governance controls", async () => {
  const artHash = "b".repeat(64);
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: (r) => {
        if (r.query.get("project") === "beta" && r.query.get("task") === "b-2") {
          return bootstrapPayload({
            projectId: "beta",
            taskId: "b-2",
            tasks: [makeTask("b-1", 1), makeTask("b-2", 3, { title: "Deep-linked task" })],
            artifacts: [{ version: 2, hash: artHash, size: 12 }],
            facts: defaultFacts(2),
          });
        }
        return jsonResponse({ error: "unexpected unscoped bootstrap" }, 400);
      },
    },
  ], { search: "?project=beta&task=b-2" });
  await h.boot();

  const boots = h.calls.filter((c) => c.path === "/api/ade/bootstrap");
  assert.equal(boots.length, 1);
  assert.equal(boots[0].query.get("project"), "beta");
  assert.equal(boots[0].query.get("task"), "b-2");

  const streamSelects = h.calls.filter((c) => c.method === "POST" && c.path === "/api/stream/select");
  assert.equal(streamSelects.length, 1);
  assert.deepEqual(streamSelects[0].body, { project_id: "beta" });

  assert.equal(h.$("active-task-title").textContent, "Deep-linked task");
  h.assertAllGovernanceEnabled("after valid deep-link boot");
});

test("unsafe or malformed deep-link query parameters fail closed and missing deep-link task keeps governance disabled", async () => {
  for (const badSearch of [
    "?project=beta&token=secret123",
    "?project=beta&task=ccpat_leaked_1234",
    "?task=orphan-task",
    "?project=..",
  ]) {
    const h = await createHarness([
      {
        when: (r) => r.path === "/api/ade/bootstrap",
        respond: () => bootstrapPayload({ projectId: "alpha", taskId: "a-1", tasks: [makeTask("a-1", 1)] }),
      },
    ], { search: badSearch });
    await h.boot();

    const boots = h.calls.filter((c) => c.path === "/api/ade/bootstrap");
    assert.equal(boots.length, 1, badSearch);
    assert.equal(boots[0].query.get("project"), null, badSearch);
    assert.equal(boots[0].query.get("task"), null, badSearch);
    assert.equal(h.calls.filter((c) => c.path === "/api/stream/select").length, 0, badSearch);
    assert.ok(h.$("status-msg").textContent.includes("忽略无效或不安全"), badSearch);
  }

  // Valid syntax pointing to missing task -> HTTP 404 keeps governance disabled.
  const hMissing = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => jsonResponse({ error: "task not found" }, 404),
    },
  ], { search: "?project=beta&task=missing-9" });
  await hMissing.boot();
  hMissing.assertAllGovernanceDisabled("after 404 deep-link task bootstrap");
});

test("WAI-ARIA tabs support Arrow/Home/End keys, pane/filter controls sync aria state, and modal traps Tab focus and restores on Escape", async () => {
  const h = await createHarness([
    {
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => bootstrapPayload({ projectId: "alpha", taskId: "a-1", tasks: [makeTask("a-1", 1)] }),
    },
  ]);
  await h.boot();

  // Right review tablist keyboard navigation: ArrowRight -> artifacts, End -> files, Home -> diff.
  const tabDiff = h.$("right-tab-diff");
  const tabArt = h.$("right-tab-artifacts");
  const tabFiles = h.$("right-tab-files");
  assert.equal(tabDiff.getAttribute("aria-selected"), "true");
  assert.equal(tabDiff.getAttribute("tabindex"), "0");
  tabDiff.focus();
  h.fire(tabDiff, "keydown", { key: "ArrowRight" });
  assert.equal(h.doc.activeElement, tabArt);
  assert.equal(tabArt.getAttribute("aria-selected"), "true");
  assert.equal(tabArt.getAttribute("tabindex"), "0");
  assert.equal(tabDiff.getAttribute("aria-selected"), "false");
  assert.equal(tabDiff.getAttribute("tabindex"), "-1");
  assert.equal(h.$("right-artifacts-panel").hidden, false);

  h.fire(tabArt, "keydown", { key: "End" });
  assert.equal(h.doc.activeElement, tabFiles);
  assert.equal(h.$("right-files-panel").hidden, false);
  h.fire(tabFiles, "keydown", { key: "Home" });
  assert.equal(h.doc.activeElement, tabDiff);
  assert.equal(h.$("right-diff-panel").hidden, false);

  // Console tablist keyboard navigation: ArrowLeft from executions wraps to ccctl.
  const cExec = h.$("console-tab-executions");
  const cCcctl = h.$("console-tab-ccctl");
  cExec.focus();
  h.fire(cExec, "keydown", { key: "ArrowLeft" });
  assert.equal(h.doc.activeElement, cCcctl);
  assert.equal(h.$("console-ccctl").hidden, false);

  // Left pane toggle via Ctrl+B syncs aria-expanded.
  assert.equal(h.$("toggle-left-btn").getAttribute("aria-expanded"), "true");
  h.fire(h.doc, "keydown", { key: "b", ctrlKey: true });
  assert.equal(h.$("toggle-left-btn").getAttribute("aria-expanded"), "false");
  h.fire(h.doc, "keydown", { key: "b", ctrlKey: true });
  assert.equal(h.$("toggle-left-btn").getAttribute("aria-expanded"), "true");

  // Theme & filter aria-pressed sync.
  h.$("theme-toggle-btn").click();
  assert.equal(h.$("theme-toggle-btn").getAttribute("aria-pressed"), "true");
  const runFilter = h.doc.querySelector('[data-task-filter="running"]');
  runFilter.click();
  assert.equal(runFilter.getAttribute("aria-pressed"), "true");
  assert.equal(h.doc.querySelector('[data-task-filter="all"]').getAttribute("aria-pressed"), "false");

  // Modal initial focus, Tab/Shift+Tab cyclic trap, and Escape focus restoration.
  const newTaskBtn = h.$("new-task-btn");
  newTaskBtn.focus();
  newTaskBtn.click();
  const modal = h.$("task-modal");
  assert.equal(modal.hidden, false);
  const taskIdInput = h.$("task-form").elements.namedItem("id");
  assert.equal(h.doc.activeElement, taskIdInput);

  const focusable = modal
    .querySelectorAll("button, input, select, textarea, [href], [tabindex]")
    .filter((node) => !node.disabled && !node.hidden && node.getAttribute("tabindex") !== "-1");
  assert.ok(focusable.length >= 3);
  const first = focusable[0];
  const last = focusable[focusable.length - 1];

  first.focus();
  const shiftTab = h.fire(h.doc, "keydown", { key: "Tab", shiftKey: true });
  assert.equal(shiftTab.event.defaultPrevented, true);
  assert.equal(h.doc.activeElement, last);

  const fwdTab = h.fire(h.doc, "keydown", { key: "Tab", shiftKey: false });
  assert.equal(fwdTab.event.defaultPrevented, true);
  assert.equal(h.doc.activeElement, first);

  const esc = h.fire(h.doc, "keydown", { key: "Escape" });
  assert.equal(esc.event.defaultPrevented, true);
  assert.equal(modal.hidden, true);
  assert.equal(h.doc.activeElement, newTaskBtn);
});

test("chat only acknowledges the displayed scope and its contiguous page", async () => {
  const msg = (sequence, task_id) => ({ project_id: "alpha", task_id, message_id: "m"+sequence, sequence, text: "fixture" });
  for (const [scope, messages, through, expected] of [
    ["task", [msg(1, "")], 0, null],
    ["task", [msg(1, "t-a"), msg(7, "t-a")], 1, 1],
    ["lobby", [msg(1, "t-a"), msg(7, "")], 7, null],
    ["lobby", [msg(1, ""), msg(2, "t-a"), msg(7, "")], 7, 1],
    ["task", [msg(1, "t-a")], 0, null],
  ]) {
    const rs = {project_id:"alpha",cursor:0,version:0,latest_sequence:7,unread_count:3};
    const h = await createHarness([{
      when: (r) => r.path === "/api/ade/bootstrap",
      respond: () => ({
        ...bootstrapPayload({projectId:"alpha",taskId:"t-a",tasks:[makeTask("t-a",1)]}),
        project_messages: messages, task_messages_through: through, project_messages_through: through,
        project_read_state: rs, task_read_state: {...rs,task_id:"t-a"},
      }),
    }, {
      when: (r) => r.path === "/api/chat/read",
      respond: (r) => ({...rs,task_id:r.body.task_id, cursor:r.body.cursor,version:1,unread_count:0}),
    }]);
    await h.boot();
    if (scope === "lobby") h.$("lobby-channel-btn").click();
    assert.equal(h.$("chat-mark-read-btn").disabled, expected === null);
    h.$("chat-mark-read-btn").click();
    await h.settle();
    const reads = h.calls.filter((r) => r.path === "/api/chat/read");
    assert.deepEqual(reads.map((r) => r.body.cursor), expected === null ? [] : [expected]);
  }
});

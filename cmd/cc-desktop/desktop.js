// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

(() => {
  const htmlEl = document.documentElement;
  const csrf = document.querySelector('meta[name="csrf-token"]')?.getAttribute("content") ?? "";

  const state = {
    configured: false,
    profile: null,
    projects: [],
    projectId: "",
    taskId: "",
    taskFilter: "all",
    budget: null,
    ide: null,
    attention: null,
    facts: null,
    deliverables: null,
    recentEvents: [],
    deliveries: [],
    ackAttempts: new Map(),
    stateRequestSeq: 0,
    localEntries: [],
    git: null,
    activeWorktree: "",
    diffStaged: false,
    activeDiffFile: "",
    diffRequestSeq: 0,
    splitIdx: 0,
    loadingContext: false,
    savingProfile: false,
    actionInFlight: false,
    taskAttempt: null,
    contextEpoch: 0,
    adeRequestSeq: 0,
    loadedProjectId: "",
    loadedTaskId: "",
  };

  const SPLIT_MODES = ["50-50", "65-35", "35-65"];

  const el = (id) => document.getElementById(id);

  function setStatus(msg) {
    el("status-msg").textContent = msg;
  }

  function makeIdemKey(prefix) {
    const rand = globalThis.crypto?.randomUUID ? globalThis.crypto.randomUUID() : `${Date.now()}-${Math.random().toString(16).slice(2)}`;
    return `${prefix}-${rand}`;
  }

  async function apiGet(path) {
    const res = await fetch(path);
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
  }

  async function apiPost(path, payload) {
    const res = await fetch(path, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-CSRF-Token": csrf,
      },
      body: JSON.stringify(payload),
    });
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
  }

  function clearAndAppendEmpty(container, text) {
    container.replaceChildren();
    const div = document.createElement("div");
    div.className = "empty-hint";
    div.textContent = text;
    container.append(div);
  }

  function hasLoadedProject() {
    return !state.loadingContext && !state.savingProfile && Boolean(state.projectId) && state.loadedProjectId === state.projectId;
  }

  function activeTaskObject() {
    // Governance actions may only target a task belonging to an ADE snapshot
    // that was explicitly loaded and verified for the current project/task.
    if (!hasLoadedProject() || !state.taskId) return null;
    if (!state.loadedTaskId || state.loadedTaskId !== state.taskId) return null;
    const tasks = Array.isArray(state.ide?.graph?.tasks) ? state.ide.graph.tasks : [];
    return tasks.find((t) => t.id === state.taskId) ?? null;
  }

  function updateGovernanceControls() {
    const ready = !state.loadingContext && !state.actionInFlight && Boolean(activeTaskObject());
    for (const btn of document.querySelectorAll("[data-action]")) {
      btn.disabled = !ready;
    }
    const bar = el("governance-bar");
    if (bar) {
      bar.setAttribute("data-context-state", state.loadingContext ? "loading" : (ready ? "ready" : "empty"));
    }
  }

  function clearLoadedContext() {
    state.ide = null;
    state.facts = null;
    state.deliverables = null;
    state.budget = null;
    state.attention = null;
    state.loadedProjectId = "";
    state.loadedTaskId = "";
  }

  // Single entry point for every project/task context change (project select,
  // task click, delivery jump, command palette, profile change). Immediately
  // invalidates in-flight ADE requests, clears previous-context state, renders
  // empty context, and locks governance controls until the new context loads.
  function beginContextSelection(projectId, taskId, { syncStream = false, clearProjectList = false } = {}) {
    const previousProject = state.projectId;
    state.contextEpoch += 1;
    state.adeRequestSeq += 1;
    state.projectId = projectId || "";
    state.taskId = taskId || "";
    state.loadingContext = true;
    state.actionInFlight = false;
    state.taskAttempt = null;
    el("task-submit").disabled = false;
    clearLoadedContext();
    if (clearProjectList) state.projects = [];
    if (state.projectId !== previousProject) state.recentEvents = [];
    renderProjects();
    renderBudget();
    renderTasks();
    renderCenter();
    renderDeliverables();
    updateGovernanceControls();
    if (syncStream && state.projectId) {
      // Do not block refreshing the selected context on stream subscription.
      void apiPost("/api/stream/select", { project_id: state.projectId }).catch(() => {});
    }
    return refreshADE();
  }

  function statusClass(xy) {
    if (xy === "??") return "st-unk";
    if (xy.includes("D")) return "st-del";
    if (xy.includes("A")) return "st-add";
    return "st-mod";
  }

  function renderWorktrees() {
    const list = el("worktree-list");
    const pill = el("git-pill");
    if (!state.git || !state.git.configured) {
      pill.textContent = "⎇ 未关联仓库";
      clearAndAppendEmpty(list, "在「连接配置」填写 Local Workspace Root 后展示只读 Git 工作树。");
      return;
    }
    if (!state.git.is_git_repo) {
      pill.textContent = state.git.git_available ? "⎇ 非 Git 目录" : "⎇ 未找到 git";
      clearAndAppendEmpty(list, "当前目录不是 Git 仓库。");
      return;
    }
    const shortHead = state.git.head ? state.git.head.slice(0, 7) : "";
    pill.textContent = `⎇ ${state.git.branch || "detached"}${shortHead ? " @ " + shortHead : ""}`;

    list.replaceChildren();
    for (const wt of state.git.worktrees || []) {
      const li = document.createElement("li");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = `tree-item${wt.is_current ? " is-selected" : ""}`;
      const row = document.createElement("div");
      row.className = "tree-row";
      const label = document.createElement("span");
      label.className = "tree-label mono";
      label.textContent = wt.branch || (wt.detached ? "detached" : "worktree");
      const head = document.createElement("span");
      head.className = "muted-xs mono";
      head.textContent = wt.head ? wt.head.slice(0, 7) : "";
      row.append(label, head);
      const sub = document.createElement("span");
      sub.className = "tree-label muted-xs mono";
      sub.textContent = wt.path.split(/[\\/]/).filter(Boolean).pop() || wt.path;
      btn.append(row, sub);
      btn.addEventListener("click", () => {
        state.diffRequestSeq += 1;
        state.activeWorktree = wt.path;
        state.activeDiffFile = "";
        renderDiff(null);
        void refreshGitStatus();
      });
      li.append(btn);
      list.append(li);
    }
  }

  function renderChanges() {
    const list = el("changes-list");
    const changes = state.git?.changes || [];
    el("changes-count").textContent = String(changes.length);
    if (changes.length === 0) {
      clearAndAppendEmpty(list, state.git?.is_git_repo ? "工作区干净，无未提交变更。" : "未配置 Git 仓库。");
      return;
    }
    list.replaceChildren();
    for (const ch of changes) {
      const li = document.createElement("li");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = `tree-item${state.activeDiffFile === ch.path ? " is-selected" : ""}`;
      const row = document.createElement("div");
      row.className = "tree-row";
      const left = document.createElement("span");
      left.className = "tree-label";
      const st = document.createElement("span");
      st.className = `change-status ${statusClass(ch.status)}`;
      st.textContent = ch.status.trim() || "M";
      const pathSpan = document.createElement("span");
      pathSpan.className = "mono";
      pathSpan.textContent = ch.path;
      left.append(st, pathSpan);
      row.append(left);
      if (ch.protected) {
        const badge = document.createElement("span");
        badge.className = "badge badge-protected";
        badge.textContent = "🔒";
        row.append(badge);
      }
      btn.append(row);
      btn.addEventListener("click", () => {
        state.activeDiffFile = ch.path;
        renderChanges();
        void loadDiff(ch.path);
      });
      li.append(btn);
      list.append(li);
    }
  }

  function renderDiff(diffObj) {
    const head = el("diff-active-file");
    const viewer = el("diff-viewer");
    viewer.replaceChildren();
    if (!diffObj) {
      head.textContent = "点击上方文件查看只读 Diff";
      return;
    }
    head.textContent = `${diffObj.path}${diffObj.staged ? " (staged)" : " (working)"}${diffObj.truncated ? " [truncated]" : ""}`;
    if (diffObj.protected) {
      clearAndAppendEmpty(viewer, "🔒 该文件命中敏感规则（.env / 私钥 / 凭证），已拒绝读取内容与 Diff。");
      return;
    }
    if (diffObj.binary) {
      clearAndAppendEmpty(viewer, "二进制文件，跳过文本 Diff 预览。");
      return;
    }
    if (!diffObj.diff) {
      clearAndAppendEmpty(viewer, diffObj.staged ? "无暂存区变更。" : "无工作区变更。");
      return;
    }
    for (const line of diffObj.diff.split("\n")) {
      const div = document.createElement("div");
      div.className = "diff-line";
      if (line.startsWith("+") && !line.startsWith("+++")) div.classList.add("diff-add");
      else if (line.startsWith("-") && !line.startsWith("---")) div.classList.add("diff-del");
      else if (line.startsWith("@@")) div.classList.add("diff-hunk");
      else if (line.startsWith("diff ") || line.startsWith("index ") || line.startsWith("---") || line.startsWith("+++")) div.classList.add("diff-meta");
      div.textContent = line;
      viewer.append(div);
    }
  }

  function renderProjects() {
    const sel = el("project-select");
    const current = state.projectId;
    sel.replaceChildren();
    if (!state.projects.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = state.configured ? "暂无项目" : "未连接";
      sel.append(opt);
      return;
    }
    for (const p of state.projects) {
      const opt = document.createElement("option");
      opt.value = p.id;
      opt.textContent = `${p.name || p.id} (${p.id})`;
      if (p.id === current) opt.selected = true;
      sel.append(opt);
    }
    if (current && state.projects.some((p) => p.id === current)) sel.value = current;
  }

  function renderTasks() {
    const list = el("task-list");
    const allTasks = state.loadingContext ? [] : (state.ide?.graph?.tasks ?? []);
    const filtered = allTasks.filter((t) => {
      if (state.taskFilter === "running") return t.state === "running" || t.state === "claimed";
      if (state.taskFilter === "review") return t.state === "awaiting_review";
      if (state.taskFilter === "alert") return ["blocked", "failed_retryable", "failed_terminal", "rejected", "handoff"].includes(t.state);
      return true;
    });
    if (!filtered.length) {
      const msg = !state.configured ? "点击右上角「连接配置」接入控制平面。" : (state.loadingContext ? "正在加载所选项目任务…" : "当前筛选下无任务。");
      clearAndAppendEmpty(list, msg);
      return;
    }
    list.replaceChildren();
    for (const t of filtered) {
      const li = document.createElement("li");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = `tree-item${t.id === state.taskId ? " is-selected" : ""}`;
      const row = document.createElement("div");
      row.className = "tree-row";
      const left = document.createElement("span");
      left.className = "tree-label";
      const dot = document.createElement("span");
      dot.className = "state-dot";
      dot.setAttribute("data-state", t.state);
      const idText = document.createElement("span");
      idText.className = "mono";
      idText.textContent = ` ${t.id}`;
      left.append(dot, idText);
      const ver = document.createElement("span");
      ver.className = "muted-xs mono";
      ver.textContent = `v${t.version}`;
      row.append(left, ver);

      const title = document.createElement("span");
      title.className = "tree-label muted-xs";
      title.textContent = t.title || t.id;
      btn.append(row, title);
      btn.addEventListener("click", () => {
        void beginContextSelection(state.projectId, t.id);
      });
      li.append(btn);
      list.append(li);
    }
  }

  function renderDeliveries() {
    const list = el("deliveries-list");
    if (!state.deliveries.length) {
      clearAndAppendEmpty(list, "暂无未读提醒指针。");
      return;
    }
    list.replaceChildren();
    for (const item of state.deliveries) {
      const li = document.createElement("li");
      li.className = "pointer-row";
      const title = document.createElement("div");
      title.className = "tree-label";
      title.textContent = `[${item.kind}] ${item.title}`;
      const meta = document.createElement("div");
      meta.className = "muted-xs mono";
      meta.textContent = `${item.project_id}/${item.task_id} · ${item.state}`;
      const actions = document.createElement("div");
      actions.className = "pointer-actions";
      const jump = document.createElement("button");
      jump.type = "button";
      jump.className = "mini-btn";
      jump.textContent = "定位";
      jump.addEventListener("click", () => {
        const nextProject = item.project_id || state.projectId;
        const crossProject = nextProject !== state.projectId && Boolean(nextProject);
        void beginContextSelection(nextProject, item.task_id || "", { syncStream: crossProject });
      });
      const ack = document.createElement("button");
      ack.type = "button";
      ack.className = "mini-btn";
      ack.textContent = "Ack";
      const attempts = state.ackAttempts;
      ack.disabled = Boolean(attempts.get(item.id)?.pending);
      ack.addEventListener("click", async () => {
        if (state.savingProfile || attempts !== state.ackAttempts || attempts.get(item.id)?.pending) return;
        const key = attempts.get(item.id)?.key ?? makeIdemKey("desk-ack");
        attempts.set(item.id, { key, pending: true });
        ack.disabled = true;
        try {
          await apiPost("/api/deliveries/ack", { ids: [item.id], idempotency_key: key });
          if (attempts !== state.ackAttempts) return;
          attempts.delete(item.id);
          state.deliveries = state.deliveries.filter((d) => d.id !== item.id);
          renderDeliveries();
          setStatus(`已确认提醒指针 ${item.id}`);
          await refreshState();
        } catch (err) {
          if (attempts !== state.ackAttempts) return;
          attempts.set(item.id, { key, pending: false });
          renderDeliveries();
          setStatus(err.message);
        }
      });
      actions.append(jump, ack);
      li.append(title, meta, actions);
      list.append(li);
    }
  }

  function renderCenter() {
    const task = activeTaskObject();
    if (task) {
      el("active-task-dot").setAttribute("data-state", task.state);
      el("active-task-title").textContent = task.title || task.id;
      el("active-task-badge").textContent = task.state;
      el("active-task-meta").textContent = `${task.id} · v${task.version}${task.claimant ? " · " + task.claimant : ""}`;
      el("active-task-objective").textContent = `${task.objective || ""}${task.acceptance ? " | 验收：" + task.acceptance : ""}`;
    } else {
      el("active-task-dot").setAttribute("data-state", "none");
      el("active-task-title").textContent = state.loadingContext ? "正在加载所选上下文…" : (state.configured ? "暂无选中任务" : "欢迎使用 OpenAgent ADE 桌面端");
      el("active-task-badge").textContent = state.loadingContext ? "loading" : "idle";
      el("active-task-meta").textContent = "";
      el("active-task-objective").textContent = state.loadingContext
        ? "正在同步当前项目与任务的最新状态，期间已锁定治理操作。"
        : (state.configured ? "可点击左侧任务或「+ 新建」创建受控任务。" : "请点击右上角「连接配置」绑定控制平面地址、OS Vault 凭据与本地 Git 仓库。");
    }

    const facts = task ? state.facts : null;
    const claims = (facts?.agent_claims?.artifact_claims?.length ?? 0) + (facts?.agent_claims?.message_claims?.length ?? 0);
    const events = (facts?.harness_events?.events?.length ?? 0);
    const verified = (facts?.objective_evidence?.verifications?.length ?? 0);
    el("fact-claims").textContent = `Agent 自述: ${claims} (不可信)`;
    el("fact-events").textContent = `平台事件: ${events}`;
    el("fact-evidence").textContent = `客观验证: ${verified} (已校验)`;

    const hasUnconfirmed = (facts?.harness_events?.executions || []).some((ex) => ex.termination_unconfirmed === true);
    el("termination-warning").hidden = !hasUnconfirmed;
    updateGovernanceControls();

    // Collaboration timeline
    const feed = el("timeline-feed");
    const transcripts = state.ide?.transcripts || [];
    if (!transcripts.length) {
      clearAndAppendEmpty(feed, "当前项目暂无协作消息。可在下方发送结构化消息。");
    } else {
      feed.replaceChildren();
      for (const msg of transcripts) {
        const card = document.createElement("article");
        card.className = "msg-card";
        const head = document.createElement("div");
        head.className = "msg-head";
        const who = document.createElement("span");
        who.className = "mono";
        const actor = msg.actor?.id || msg.actor || "system";
        who.textContent = `${actor} · ${msg.message_type || msg.type || "message"}${msg.task_id ? " · " + msg.task_id : ""}`;
        const seq = document.createElement("span");
        seq.className = "mono";
        seq.textContent = `#${msg.sequence ?? ""}`;
        head.append(who, seq);
        const body = document.createElement("p");
        body.className = "msg-body";
        body.textContent = msg.redacted_at ? "[已脱敏内容]" : (msg.text || JSON.stringify(msg.payload || {}));
        card.append(head, body);
        feed.append(card);
      }
    }

    // Executions & logs console
    const execEl = el("console-executions");
    const execs = state.ide?.executions || [];
    if (!execs.length) {
      clearAndAppendEmpty(execEl, "当前项目暂无执行记录。");
    } else {
      execEl.replaceChildren();
      for (const ex of execs) {
        const row = document.createElement("div");
        row.className = "log-entry";
        const head = document.createElement("div");
        head.className = "log-entry-head";
        head.textContent = `[${ex.state}] ${ex.task_id} · adapter=${ex.adapter_id || "-"} · exit=${ex.exit_code ?? "-"}${ex.termination_unconfirmed ? " [UNCONFIRMED]" : ""}`;
        const body = document.createElement("div");
        body.textContent = ex.output || ex.error || "(no output)";
        row.append(head, body);
        execEl.append(row);
      }
    }

    // Live stream console
    const streamEl = el("console-stream");
    if (!state.recentEvents.length) {
      clearAndAppendEmpty(streamEl, "等待实时 WebSocket /stream 事件帧…");
    } else {
      streamEl.replaceChildren();
      for (const ev of [...state.recentEvents].reverse()) {
        const div = document.createElement("div");
        div.className = "log-entry";
        div.textContent = JSON.stringify(ev);
        streamEl.append(div);
      }
    }
  }

  function renderDeliverables() {
    const container = el("deliverables-list");
    const artifacts = activeTaskObject() ? (state.deliverables?.artifacts || []) : [];
    el("artifacts-count").textContent = String(artifacts.length);
    if (!artifacts.length) {
      clearAndAppendEmpty(container, "当前任务暂无不可变产物版本。");
      return;
    }
    container.replaceChildren();
    for (const art of artifacts) {
      const card = document.createElement("div");
      card.className = "artifact-card";
      const row = document.createElement("div");
      row.className = "tree-row";
      const title = document.createElement("strong");
      title.className = "mono";
      title.textContent = `v${art.version}`;
      const size = document.createElement("span");
      size.className = "muted-xs mono";
      size.textContent = `${art.size ?? art.content_size ?? 0} B`;
      row.append(title, size);
      const hash = document.createElement("div");
      hash.className = "hash-text";
      hash.textContent = art.hash || "";
      card.append(row, hash);
      container.append(card);
    }
  }

  function renderLocalFiles() {
    const list = el("workspace-list");
    if (!state.localEntries.length) {
      clearAndAppendEmpty(list, "未配置本地工作区目录。");
      return;
    }
    list.replaceChildren();
    for (const entry of state.localEntries) {
      const li = document.createElement("li");
      li.className = "tree-item";
      const row = document.createElement("div");
      row.className = "tree-row";
      const name = document.createElement("span");
      name.className = "tree-label mono";
      name.textContent = `${entry.is_dir ? "📁 " : "📄 "}${entry.name}`;
      row.append(name);
      if (entry.protected) {
        const badge = document.createElement("span");
        badge.className = "badge badge-protected";
        badge.textContent = "protected";
        row.append(badge);
      }
      li.append(row);
      list.append(li);
    }
  }

  function renderBudget() {
    const pill = el("budget-pill");
    if (!state.budget) {
      pill.textContent = "Budget: —";
      return;
    }
    const spent = state.budget.spent ?? 0;
    const limit = state.budget.limit ?? 0;
    pill.textContent = limit > 0 ? `Budget: ${spent}/${limit}` : `Budget: ${spent}`;
  }

  async function refreshState() {
    if (state.savingProfile) return;
    const seq = ++state.stateRequestSeq;
    try {
      const st = await apiGet("/api/state");
      if (seq !== state.stateRequestSeq) return;
      el("vault-badge").textContent = `🔒 ${st.vault_backend}`;
      const badge = el("stream-badge");
      badge.textContent = `● Stream: ${st.stream_status}`;
      badge.setAttribute("data-status", st.stream_status);
      state.deliveries = st.deliveries || [];
      state.localEntries = st.local_entries || [];
      state.recentEvents = st.recent_events || [];
      state.profile = st.active_profile || null;
      if (state.profile) {
        const form = el("profile-form");
        for (const [k, v] of Object.entries(state.profile)) {
          const input = form.elements.namedItem(k);
          if (input && typeof v === "string" && !input.value) {
            input.value = v;
          }
        }
      }
      renderDeliveries();
      renderLocalFiles();
      renderCenter();
    } catch {
      // Keep UI responsive during transient restarts.
    }
  }

  function matchesADEScope(data) {
    const { project_id: project, task_id: task, ide_workspace: ide, task_facts: facts, deliverables } = data;
    if (typeof project !== "string" || typeof task !== "string") return false;
    if (!project) return !task && !ide && !facts && !deliverables;
    if (ide?.protocol_version !== "1.0" || ide.side_effects !== false || ide.project?.id !== project ||
        !ide.workspace_id || ide.project.workspace_id !== ide.workspace_id || (ide.task_id ?? "") !== task) return false;
    const tasks = ide.graph?.tasks;
    if (!Array.isArray(tasks) || tasks.some((t) => !t?.id || t.project_id !== project || !Number.isSafeInteger(t.version) || t.version < 1)) return false;
    if (!task) return tasks.length === 0 && !facts && !deliverables;
    const selected = tasks.find((t) => t.id === task);
    if (!selected || facts?.project_id !== project || facts.task_id !== task ||
        facts.task_version !== selected.version || facts.side_effects !== false) return false;
    if (ide.scoped_artifacts?.some((ref) => ref.task_id !== task) || !Array.isArray(deliverables?.artifacts)) return false;
    const latest = deliverables.artifacts.at(-1);
    if (!latest) return selected.artifact_version === 0 && !selected.artifact_hash;
    return latest.version > 0 && latest.version === selected.artifact_version &&
      (!selected.artifact_hash || latest.hash === selected.artifact_hash);
  }

  async function refreshADE() {
    if (state.savingProfile) return;
    const epoch = state.contextEpoch;
    const seq = ++state.adeRequestSeq;
    const requestedProject = state.projectId || "";
    const requestedTask = state.taskId || "";
    const isCurrent = () => epoch === state.contextEpoch && seq === state.adeRequestSeq;

    state.loadingContext = true;
    updateGovernanceControls();

    try {
      const params = new URLSearchParams();
      if (requestedProject) params.set("project", requestedProject);
      if (requestedTask) params.set("task", requestedTask);
      const query = params.toString() ? `?${params.toString()}` : "";
      const data = await apiGet(`/api/ade/bootstrap${query}`);
      // Fence 1: ignore responses from a superseded context or an older request.
      if (!isCurrent()) return;

      if (!data.configured) {
        state.configured = false;
        clearLoadedContext();
        state.projects = [];
        state.projectId = "";
        state.taskId = "";
        state.loadingContext = false;
        renderProjects();
        renderBudget();
        renderTasks();
        renderCenter();
        renderDeliverables();
        return;
      }

      const responseProject = typeof data.project_id === "string" ? data.project_id : "";
      const effectiveTaskId = typeof data.task_id === "string" ? data.task_id : "";
      // Fence 2: payload must belong to the requested project and requested task
      // (host task_id identifies the exact task facts/deliverables were fetched for).
      if ((requestedProject && responseProject !== requestedProject) || (requestedTask && effectiveTaskId !== requestedTask) ||
          !matchesADEScope(data)) {
        throw new Error("工作台数据归属不匹配或版本已变化，请重新刷新。");
      }

      state.configured = true;
      state.projects = Array.isArray(data.projects) ? data.projects : state.projects;
      state.projectId = responseProject;
      state.taskId = effectiveTaskId;
      state.budget = data.budget || null;
      state.ide = data.ide_workspace || null;
      state.attention = data.attention || null;
      state.facts = effectiveTaskId ? (data.task_facts || null) : null;
      state.deliverables = effectiveTaskId ? (data.deliverables || null) : null;
      state.loadedProjectId = responseProject;
      state.loadedTaskId = effectiveTaskId;
      state.loadingContext = false;

      renderProjects();
      renderBudget();
      renderTasks();
      renderCenter();
      renderDeliverables();
    } catch (err) {
      if (!isCurrent()) return;
      clearLoadedContext();
      state.loadingContext = false;
      setStatus(`刷新工作台失败：${err.message}`);
      renderBudget();
      renderTasks();
      renderCenter();
      renderDeliverables();
    }
  }

  async function refreshGitStatus() {
    try {
      const q = state.activeWorktree ? `?worktree=${encodeURIComponent(state.activeWorktree)}` : "";
      state.git = await apiGet(`/api/git/status${q}`);
      if (state.git.active_worktree) {
        state.activeWorktree = state.git.active_worktree;
      }
      renderWorktrees();
      renderChanges();
      if (state.activeDiffFile) {
        await loadDiff(state.activeDiffFile);
      }
    } catch (err) {
      setStatus(`Git 状态读取失败：${err.message}`);
    }
  }

  async function loadDiff(relPath) {
    const seq = ++state.diffRequestSeq;
    const requestedPath = relPath;
    const requestedWorktree = state.activeWorktree;
    const requestedStaged = state.diffStaged;
    try {
      const q = new URLSearchParams({
        file: requestedPath,
        staged: requestedStaged ? "1" : "0",
      });
      if (requestedWorktree) q.set("worktree", requestedWorktree);
      const diffObj = await apiGet(`/api/git/diff?${q.toString()}`);
      if (
        seq !== state.diffRequestSeq ||
        state.activeDiffFile !== requestedPath ||
        state.activeWorktree !== requestedWorktree ||
        state.diffStaged !== requestedStaged
      ) {
        return;
      }
      if (
        Boolean(diffObj.staged) !== requestedStaged ||
        (diffObj.path && diffObj.path !== requestedPath)
      ) {
        return;
      }
      renderDiff(diffObj);
    } catch (err) {
      if (seq !== state.diffRequestSeq) return;
      setStatus(`读取 Diff 失败：${err.message}`);
    }
  }

  async function runGovernedAction(actionName) {
    if (state.loadingContext || state.actionInFlight) {
      setStatus(state.loadingContext ? "当前项目/任务上下文正在加载，已锁定治理操作。" : "上一项治理操作仍在提交中，请勿重复点击。");
      return;
    }
    const targetProject = state.projectId;
    const epoch = state.contextEpoch;
    const task = activeTaskObject();
    if (!task || !targetProject || state.loadedProjectId !== targetProject || state.loadedTaskId !== task.id) {
      setStatus("请先选择已加载完成的任务。");
      updateGovernanceControls();
      return;
    }
    const reason = el("triage-reason").value.trim() || "desktop ADE action";
    const latestArt = (state.deliverables?.artifacts || []).at(-1);
    let action = actionName;
    let body = { version: task.version };

    if (actionName === "verify") {
      if (!latestArt) {
        setStatus("当前任务尚无产物版本可验收。");
        return;
      }
      body = { version: task.version, artifact_version: latestArt.version, artifact_hash: latestArt.hash };
    } else if (actionName === "review-approve" || actionName === "review-reject") {
      if (!latestArt) {
        setStatus("当前任务尚无产物版本可审批。");
        return;
      }
      action = "review";
      body = {
        version: task.version,
        artifact_version: latestArt.version,
        artifact_hash: latestArt.hash,
        approve: actionName === "review-approve",
        reason,
      };
    } else if (actionName === "take-control") {
      body = { version: task.version, reason };
    } else if (actionName === "release-control") {
      if (!task.control_lease_id) {
        setStatus("当前任务无活跃人工接管租约。");
        return;
      }
      body = { version: task.version, lease_id: task.control_lease_id, reason };
    }

    // Snapshot the immutable target & request body before any await so a
    // subsequent context switch cannot alter what is being submitted.
    const payload = {
      action,
      project_id: targetProject,
      task_id: task.id,
      idempotency_key: makeIdemKey(`desk-${action}`),
      body,
    };
    state.actionInFlight = true;
    updateGovernanceControls();

    try {
      await apiPost("/api/triage", payload);
      if (epoch === state.contextEpoch) {
        setStatus(`已提交受控操作 ${actionName} -> ${targetProject}/${task.id}`);
        await refreshADE();
      }
    } catch (err) {
      if (epoch === state.contextEpoch) {
        setStatus(`操作被拒绝：${err.message}`);
      }
    } finally {
      if (epoch === state.contextEpoch) {
        state.actionInFlight = false;
      }
      updateGovernanceControls();
    }
  }

  async function runCcctl(command) {
    setConsoleTab("ccctl");
    el("console-ccctl").textContent = `正在执行 ccctl ${command}…`;
    try {
      const out = await apiPost("/api/ccctl", {
        command,
        project_id: state.projectId,
        task_id: state.taskId,
      });
      el("console-ccctl").textContent = out.stdout || out.stderr || JSON.stringify(out, null, 2);
    } catch (err) {
      el("console-ccctl").textContent = err.message;
    }
  }

  function setConsoleTab(tab) {
    for (const btn of document.querySelectorAll("[data-console-tab]")) {
      btn.classList.toggle("is-active", btn.getAttribute("data-console-tab") === tab);
    }
    el("console-executions").hidden = tab !== "executions";
    el("console-stream").hidden = tab !== "stream";
    el("console-ccctl").hidden = tab !== "ccctl";
  }

  function setRightTab(tab) {
    for (const btn of document.querySelectorAll("[data-right-tab]")) {
      btn.classList.toggle("is-active", btn.getAttribute("data-right-tab") === tab);
    }
    el("right-diff-panel").hidden = tab !== "diff";
    el("right-artifacts-panel").hidden = tab !== "artifacts";
    el("right-files-panel").hidden = tab !== "files";
  }

  function openModal(id) {
    el(id).hidden = false;
  }

  function closeModal(id) {
    el(id).hidden = true;
  }

  function buildCommandItems() {
    const items = [
      { label: "打开连接配置与 OS Vault", hint: "Profile", run: () => openModal("profile-modal") },
      { label: "新建受控任务", hint: "Task", run: () => openModal("task-modal") },
      { label: "刷新工作台与 Git 状态", hint: "Refresh", run: () => { void refreshADE(); void refreshGitStatus(); } },
      { label: "运行 ccctl ide-workspace", hint: "CLI", run: () => void runCcctl("ide-workspace") },
      { label: "运行 ccctl facts", hint: "CLI", run: () => void runCcctl("facts") },
      { label: "运行 ccctl attention", hint: "CLI", run: () => void runCcctl("attention") },
      { label: "切换深浅主题", hint: "Theme", run: () => toggleTheme() },
      { label: "打开完整 Web 管理工作台", hint: "Web", run: () => void openFullWorkbench() },
    ];
    for (const t of state.ide?.graph?.tasks || []) {
      items.push({ label: `跳转任务：${t.id} — ${t.title}`, hint: t.state, run: () => { void beginContextSelection(state.projectId, t.id); } });
    }
    for (const ch of state.git?.changes || []) {
      items.push({ label: `查看 Diff：${ch.path}`, hint: ch.status, run: () => { setRightTab("diff"); state.activeDiffFile = ch.path; renderChanges(); void loadDiff(ch.path); } });
    }
    for (const wt of state.git?.worktrees || []) {
      items.push({ label: `切换 Worktree：${wt.branch || wt.path}`, hint: "Git", run: () => { state.diffRequestSeq += 1; state.activeWorktree = wt.path; state.activeDiffFile = ""; renderDiff(null); void refreshGitStatus(); } });
    }
    return items;
  }

  function renderCmdk(filterText = "") {
    const list = el("cmdk-list");
    const q = filterText.trim().toLowerCase();
    const items = buildCommandItems().filter((i) => !q || `${i.label} ${i.hint}`.toLowerCase().includes(q));
    list.replaceChildren();
    for (const item of items.slice(0, 40)) {
      const li = document.createElement("li");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "cmdk-item";
      const lbl = document.createElement("span");
      lbl.textContent = item.label;
      const hint = document.createElement("span");
      hint.className = "muted-xs mono";
      hint.textContent = item.hint;
      btn.append(lbl, hint);
      btn.addEventListener("click", () => {
        closeModal("cmdk-modal");
        item.run();
      });
      li.append(btn);
      list.append(li);
    }
  }

  function toggleTheme() {
    const cur = htmlEl.getAttribute("data-theme") === "light" ? "dark" : "light";
    htmlEl.setAttribute("data-theme", cur);
  }

  async function openFullWorkbench() {
    try {
      const target = state.projectId
        ? (activeTaskObject() ? `/projects/${state.projectId}/tasks/${state.taskId}` : `/projects/${state.projectId}`)
        : "/command-center";
      const out = await apiPost("/api/open-workbench", { target });
      setStatus(`已校验工作台地址：${out.url}`);
    } catch (err) {
      setStatus(err.message);
    }
  }

  // Event bindings
  el("toggle-left-btn").addEventListener("click", () => {
    htmlEl.setAttribute("data-left-size", htmlEl.getAttribute("data-left-size") === "collapsed" ? "normal" : "collapsed");
  });
  el("toggle-right-btn").addEventListener("click", () => {
    htmlEl.setAttribute("data-right-size", htmlEl.getAttribute("data-right-size") === "collapsed" ? "normal" : "collapsed");
  });
  el("cycle-split-btn").addEventListener("click", () => {
    state.splitIdx = (state.splitIdx + 1) % SPLIT_MODES.length;
    htmlEl.setAttribute("data-split", SPLIT_MODES[state.splitIdx]);
  });
  el("theme-toggle-btn").addEventListener("click", toggleTheme);
  el("profile-modal-btn").addEventListener("click", () => openModal("profile-modal"));
  el("new-task-btn").addEventListener("click", () => openModal("task-modal"));
  el("open-wb-btn").addEventListener("click", () => void openFullWorkbench());
  el("refresh-ade-btn").addEventListener("click", () => void refreshADE());
  el("refresh-git-btn").addEventListener("click", () => void refreshGitStatus());

  el("poll-btn").addEventListener("click", async () => {
    try {
      await apiPost("/api/deliveries/poll", { limit: 20 });
      await refreshState();
      setStatus("已刷新提醒指针。");
    } catch (err) {
      setStatus(err.message);
    }
  });

  el("project-select").addEventListener("change", (e) => {
    void beginContextSelection(e.target.value, "", { syncStream: true });
  });

  for (const btn of document.querySelectorAll("[data-center-set]")) {
    btn.addEventListener("click", () => {
      const mode = btn.getAttribute("data-center-set");
      htmlEl.setAttribute("data-center-mode", mode);
      for (const b of document.querySelectorAll("[data-center-set]")) {
        b.classList.toggle("is-active", b === btn);
      }
    });
  }

  for (const btn of document.querySelectorAll("[data-task-filter]")) {
    btn.addEventListener("click", () => {
      state.taskFilter = btn.getAttribute("data-task-filter");
      for (const b of document.querySelectorAll("[data-task-filter]")) {
        b.classList.toggle("is-active", b === btn);
      }
      renderTasks();
    });
  }

  for (const btn of document.querySelectorAll("[data-action]")) {
    btn.addEventListener("click", () => void runGovernedAction(btn.getAttribute("data-action")));
  }

  for (const btn of document.querySelectorAll("[data-console-tab]")) {
    btn.addEventListener("click", () => setConsoleTab(btn.getAttribute("data-console-tab")));
  }

  for (const btn of document.querySelectorAll("[data-ccctl]")) {
    btn.addEventListener("click", () => void runCcctl(btn.getAttribute("data-ccctl")));
  }

  for (const btn of document.querySelectorAll("[data-right-tab]")) {
    btn.addEventListener("click", () => setRightTab(btn.getAttribute("data-right-tab")));
  }

  for (const btn of document.querySelectorAll("[data-diff-staged]")) {
    btn.addEventListener("click", () => {
      state.diffRequestSeq += 1;
      state.diffStaged = btn.getAttribute("data-diff-staged") === "1";
      for (const b of document.querySelectorAll("[data-diff-staged]")) {
        b.classList.toggle("is-active", b === btn);
      }
      if (state.activeDiffFile) void loadDiff(state.activeDiffFile);
    });
  }

  for (const btn of document.querySelectorAll("[data-close-modal]")) {
    btn.addEventListener("click", () => closeModal(btn.getAttribute("data-close-modal")));
  }

  el("cmdk-trigger").addEventListener("click", () => {
    renderCmdk("");
    el("cmdk-input").value = "";
    openModal("cmdk-modal");
    el("cmdk-input").focus();
  });
  el("cmdk-input").addEventListener("input", (e) => renderCmdk(e.target.value));

  document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      renderCmdk("");
      el("cmdk-input").value = "";
      openModal("cmdk-modal");
      el("cmdk-input").focus();
    } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "b") {
      e.preventDefault();
      htmlEl.setAttribute("data-left-size", htmlEl.getAttribute("data-left-size") === "collapsed" ? "normal" : "collapsed");
    } else if (e.key === "Escape") {
      closeModal("cmdk-modal");
      closeModal("profile-modal");
      closeModal("task-modal");
    }
  });

  el("message-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const text = el("message-text").value.trim();
    if (!text || !hasLoadedProject()) {
      setStatus(state.loadingContext ? "当前项目上下文正在加载，请稍候再发送消息。" : "请先选择项目并输入消息内容。");
      return;
    }
    const epoch = state.contextEpoch;
    const targetProject = state.projectId;
    const targetTask = state.loadedTaskId;
    try {
      await apiPost("/api/messages/send", {
        project_id: targetProject,
        task_id: targetTask,
        message_type: el("message-type").value,
        text,
        idempotency_key: makeIdemKey("desk-msg"),
      });
      if (epoch !== state.contextEpoch) return;
      el("message-text").value = "";
      setStatus("已发送协作消息。");
      await refreshADE();
    } catch (err) {
      setStatus(`发送失败：${err.message}`);
    }
  });

  el("profile-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (state.savingProfile) return;
    const raw = Object.fromEntries(new FormData(e.target).entries());
    const secret = raw.secret || "";
    delete raw.secret;
    state.savingProfile = true;
    state.stateRequestSeq += 1;
    state.ackAttempts = new Map();
    state.deliveries = [];
    renderDeliveries();
    void beginContextSelection("", "", { clearProjectList: true });
    try {
      await apiPost("/api/profile", { profile: raw, secret });
    } catch (err) {
      state.loadingContext = false;
      renderTasks();
      renderCenter();
      setStatus(err.message);
      return;
    } finally {
      state.savingProfile = false;
    }
    try {
      e.target.elements.namedItem("secret").value = "";
      closeModal("profile-modal");
      setStatus("配置已加密保存，桌面设备已注册。");
      state.diffRequestSeq += 1;
      state.activeWorktree = "";
      state.activeDiffFile = "";
      renderDiff(null);
      await Promise.all([refreshState(), refreshADE(), refreshGitStatus()]);
    } catch (err) {
      setStatus(err.message);
    }
  });

  el("task-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (state.taskAttempt?.pending) return;
    if (!hasLoadedProject()) {
      setStatus(state.loadingContext ? "当前项目上下文正在加载，请稍候。" : "请先选择项目。");
      return;
    }
    const epoch = state.contextEpoch;
    const targetProject = state.projectId;
    const raw = Object.fromEntries(new FormData(e.target).entries());
    if (!/^[A-Za-z0-9._-]{1,100}$/.test(raw.id || "") || raw.id === "." || raw.id === "..") {
      setStatus("请输入合法的任务 ID，格式见输入框下方说明。");
      e.target.elements.namedItem("id")?.focus?.();
      return;
    }
    const deps = (raw.dependencies || "").split(",").map((s) => s.trim()).filter(Boolean);
    const taskBody = {
      id: raw.id,
      title: raw.title.trim(),
      objective: raw.objective.trim(),
      acceptance: raw.acceptance.trim(),
      budget: Number(raw.budget) || 100,
    };
    if (deps.length) taskBody.dependencies = deps;
    const signature = JSON.stringify([targetProject, taskBody]);
    if (state.taskAttempt?.signature !== signature) {
      state.taskAttempt = { signature, key: makeIdemKey("desk-task") };
    }
    const attempt = state.taskAttempt;
    attempt.pending = true;
    el("task-submit").disabled = true;
    try {
      await apiPost("/api/tasks/create", {
        project_id: targetProject,
        idempotency_key: attempt.key,
        task: taskBody,
      });
      if (epoch !== state.contextEpoch) return;
      e.target.reset();
      closeModal("task-modal");
      setStatus("已创建受控任务。");
      await refreshADE();
    } catch (err) {
      if (epoch === state.contextEpoch) setStatus(`创建失败：${err.message}`);
    } finally {
      if (epoch === state.contextEpoch) {
        attempt.pending = false;
        el("task-submit").disabled = false;
      }
    }
  });

  // Boot
  void (async () => {
    await refreshState();
    await refreshADE();
    await refreshGitStatus();
  })();
  setInterval(() => { void refreshState(); }, 4000);
})();

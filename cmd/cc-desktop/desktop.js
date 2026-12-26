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
    localEntries: [],
    git: null,
    activeWorktree: "",
    diffStaged: false,
    activeDiffFile: "",
    splitIdx: 0,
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

  function activeTaskObject() {
    const tasks = state.ide?.graph?.tasks ?? [];
    return tasks.find((t) => t.id === state.taskId) ?? tasks[0] ?? null;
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
        state.activeWorktree = wt.path;
        state.activeDiffFile = "";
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
  }

  function renderTasks() {
    const list = el("task-list");
    const allTasks = state.ide?.graph?.tasks ?? [];
    const filtered = allTasks.filter((t) => {
      if (state.taskFilter === "running") return t.state === "running" || t.state === "claimed";
      if (state.taskFilter === "review") return t.state === "awaiting_review";
      if (state.taskFilter === "alert") return ["blocked", "failed_retryable", "failed_terminal", "rejected", "handoff"].includes(t.state);
      return true;
    });
    if (!filtered.length) {
      clearAndAppendEmpty(list, state.configured ? "当前筛选下无任务。" : "点击右上角「连接配置」接入控制平面。");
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
        state.taskId = t.id;
        void refreshADE();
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
        state.projectId = item.project_id;
        state.taskId = item.task_id;
        void refreshADE();
      });
      const ack = document.createElement("button");
      ack.type = "button";
      ack.className = "mini-btn";
      ack.textContent = "Ack";
      ack.addEventListener("click", async () => {
        try {
          await apiPost("/api/deliveries/ack", { ids: [item.id], idempotency_key: makeIdemKey("desk-ack") });
          setStatus(`已确认提醒指针 ${item.id}`);
          await refreshState();
        } catch (err) {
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
      state.taskId = task.id;
      el("active-task-dot").setAttribute("data-state", task.state);
      el("active-task-title").textContent = task.title || task.id;
      el("active-task-badge").textContent = task.state;
      el("active-task-meta").textContent = `${task.id} · v${task.version}${task.claimant ? " · " + task.claimant : ""}`;
      el("active-task-objective").textContent = `${task.objective || ""}${task.acceptance ? " | 验收：" + task.acceptance : ""}`;
    } else {
      el("active-task-dot").setAttribute("data-state", "none");
      el("active-task-title").textContent = state.configured ? "暂无选中任务" : "欢迎使用 OpenAgent ADE 桌面端";
      el("active-task-badge").textContent = "idle";
      el("active-task-meta").textContent = "";
      el("active-task-objective").textContent = state.configured ? "可点击左侧「+ 新建」创建受控任务。" : "请点击右上角「连接配置」绑定控制平面地址、OS Vault 凭据与本地 Git 仓库。";
    }

    const claims = (state.facts?.agent_claims?.artifact_claims?.length ?? 0) + (state.facts?.agent_claims?.message_claims?.length ?? 0);
    const events = state.facts?.harness_events?.events?.length ?? 0;
    const verified = state.facts?.objective_evidence?.verifications?.length ?? 0;
    el("fact-claims").textContent = `Agent 自述: ${claims} (不可信)`;
    el("fact-events").textContent = `平台事件: ${events}`;
    el("fact-evidence").textContent = `客观验证: ${verified} (已校验)`;

    const hasUnconfirmed = (state.facts?.harness_events?.executions || []).some((ex) => ex.termination_unconfirmed === true);
    el("termination-warning").hidden = !hasUnconfirmed;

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
    const artifacts = state.deliverables?.artifacts || state.ide?.scoped_artifacts || [];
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
    try {
      const st = await apiGet("/api/state");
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

  async function refreshADE() {
    try {
      const params = new URLSearchParams();
      if (state.projectId) params.set("project", state.projectId);
      if (state.taskId) params.set("task", state.taskId);
      const query = params.toString() ? `?${params.toString()}` : "";
      const data = await apiGet(`/api/ade/bootstrap${query}`);
      state.configured = Boolean(data.configured);
      if (!state.configured) {
        renderProjects();
        renderTasks();
        renderCenter();
        renderDeliverables();
        return;
      }
      state.projects = Array.isArray(data.projects) ? data.projects : [];
      state.projectId = data.project_id || "";
      state.budget = data.budget || null;
      state.ide = data.ide_workspace || null;
      state.attention = data.attention || null;
      state.facts = data.task_facts || null;
      state.deliverables = data.deliverables || null;
      if (!state.taskId && state.ide?.graph?.tasks?.length) {
        state.taskId = state.ide.graph.tasks[0].id;
      }
      renderProjects();
      renderBudget();
      renderTasks();
      renderCenter();
      renderDeliverables();
    } catch (err) {
      setStatus(`刷新工作台失败：${err.message}`);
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
    try {
      const q = new URLSearchParams({
        file: relPath,
        staged: state.diffStaged ? "1" : "0",
      });
      if (state.activeWorktree) q.set("worktree", state.activeWorktree);
      const diffObj = await apiGet(`/api/git/diff?${q.toString()}`);
      renderDiff(diffObj);
    } catch (err) {
      setStatus(`读取 Diff 失败：${err.message}`);
    }
  }

  async function runGovernedAction(actionName) {
    const task = activeTaskObject();
    if (!task || !state.projectId) {
      setStatus("请先选择任务。");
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

    try {
      await apiPost("/api/triage", {
        action,
        project_id: state.projectId,
        task_id: task.id,
        idempotency_key: makeIdemKey(`desk-${action}`),
        body,
      });
      setStatus(`已提交受控操作 ${actionName} -> ${task.id}`);
      await refreshADE();
    } catch (err) {
      setStatus(`操作被拒绝：${err.message}`);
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
      items.push({ label: `跳转任务：${t.id} — ${t.title}`, hint: t.state, run: () => { state.taskId = t.id; void refreshADE(); } });
    }
    for (const ch of state.git?.changes || []) {
      items.push({ label: `查看 Diff：${ch.path}`, hint: ch.status, run: () => { setRightTab("diff"); state.activeDiffFile = ch.path; renderChanges(); void loadDiff(ch.path); } });
    }
    for (const wt of state.git?.worktrees || []) {
      items.push({ label: `切换 Worktree：${wt.branch || wt.path}`, hint: "Git", run: () => { state.activeWorktree = wt.path; void refreshGitStatus(); } });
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
        ? (state.taskId ? `/projects/${state.projectId}/tasks/${state.taskId}` : `/projects/${state.projectId}`)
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

  el("project-select").addEventListener("change", async (e) => {
    const pid = e.target.value;
    state.projectId = pid;
    state.taskId = "";
    if (pid) {
      try { await apiPost("/api/stream/select", { project_id: pid }); } catch { /* ignore */ }
    }
    await refreshADE();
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
    if (!text || !state.projectId) {
      setStatus("请先选择项目并输入消息内容。");
      return;
    }
    try {
      await apiPost("/api/messages/send", {
        project_id: state.projectId,
        task_id: state.taskId,
        message_type: el("message-type").value,
        text,
        idempotency_key: makeIdemKey("desk-msg"),
      });
      el("message-text").value = "";
      setStatus("已发送协作消息。");
      await refreshADE();
    } catch (err) {
      setStatus(`发送失败：${err.message}`);
    }
  });

  el("profile-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const raw = Object.fromEntries(new FormData(e.target).entries());
    const secret = raw.secret || "";
    delete raw.secret;
    try {
      await apiPost("/api/profile", { profile: raw, secret });
      e.target.elements.namedItem("secret").value = "";
      closeModal("profile-modal");
      setStatus("配置已加密保存，桌面设备已注册。");
      state.activeWorktree = "";
      state.activeDiffFile = "";
      await Promise.all([refreshState(), refreshADE(), refreshGitStatus()]);
    } catch (err) {
      setStatus(err.message);
    }
  });

  el("task-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!state.projectId) {
      setStatus("请先选择项目。");
      return;
    }
    const raw = Object.fromEntries(new FormData(e.target).entries());
    const deps = (raw.dependencies || "").split(",").map((s) => s.trim()).filter(Boolean);
    const taskBody = {
      title: raw.title.trim(),
      objective: raw.objective.trim(),
      acceptance: raw.acceptance.trim(),
      budget: Number(raw.budget) || 100,
    };
    if (raw.id?.trim()) taskBody.id = raw.id.trim();
    if (deps.length) taskBody.dependencies = deps;
    try {
      await apiPost("/api/tasks/create", {
        project_id: state.projectId,
        idempotency_key: makeIdemKey("desk-task"),
        task: taskBody,
      });
      e.target.reset();
      closeModal("task-modal");
      setStatus("已创建受控任务。");
      await refreshADE();
    } catch (err) {
      setStatus(`创建失败：${err.message}`);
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

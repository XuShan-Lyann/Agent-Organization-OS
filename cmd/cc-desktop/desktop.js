// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

(() => {
  const htmlEl = document.documentElement;
  const csrf = document.querySelector('meta[name="csrf-token"]')?.getAttribute("content") ?? "";

  const state = {
    configured: false,
    profile: null,
    profiles: [],
    profileFormDirty: false,
    profileDeleteAttempts: new Map(),
    projects: [],
    projectId: "",
    taskId: "",
    taskFilter: "all",
    budget: null,
    ide: null,
    attention: null,
    facts: null,
    deliverables: null,
    projectMessages: null,
    projectThrough: 0,
    taskThrough: 0,
    workspaceAgents: [],
    projectReadState: null,
    taskReadState: null,
    chatPolicy: null,
    chatScope: "task",
    replyToMessageId: "",
    msgAttempt: null,
    chatReadAttempt: null,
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
    modalReturnFocus: new Map(),
    execCancelAttempts: new Map(),
    transferAttempt: null,
    activeArtifactVersion: 0,
    artifactRequestSeq: 0,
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
      const msg = data.error ? (data.hint ? `${data.error}: ${data.hint}` : data.error) : `HTTP ${res.status}`;
      throw new Error(msg);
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
      const msg = data.error ? (data.hint ? `${data.error}: ${data.hint}` : data.error) : `HTTP ${res.status}`;
      throw new Error(msg);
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
    for (const btn of document.querySelectorAll("[data-governed-trigger]")) {
      btn.disabled = !ready;
    }
    for (const btn of document.querySelectorAll("[data-exec-cancel]")) {
      btn.disabled = !ready;
    }
    const bar = el("governance-bar");
    if (bar) {
      bar.setAttribute("data-context-state", state.loadingContext ? "loading" : (ready ? "ready" : "empty"));
    }
  }

  function clearArtifactPreview() {
    state.activeArtifactVersion = 0;
    state.artifactRequestSeq += 1;
    const head = el("artifact-active-head");
    if (head) head.textContent = "点击上方产物版本预览已校验只读正文";
    const viewer = el("artifact-viewer");
    if (viewer) viewer.textContent = "";
  }

  function clearLoadedContext() {
    state.ide = null;
    state.facts = null;
    state.deliverables = null;
    state.budget = null;
    state.attention = null;
    state.projectMessages = null;
    state.projectThrough = 0;
    state.taskThrough = 0;
    state.workspaceAgents = [];
    state.projectReadState = null;
    state.taskReadState = null;
    state.chatPolicy = null;
    state.replyToMessageId = "";
    state.msgAttempt = null;
    state.chatReadAttempt = null;
    state.execCancelAttempts = new Map();
    state.transferAttempt = null;
    state.loadedProjectId = "";
    state.loadedTaskId = "";
    clearArtifactPreview();
    const tm = el("transfer-modal");
    if (tm) tm.hidden = true;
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
    if (taskId) state.chatScope = "task";
    state.loadingContext = true;
    state.actionInFlight = false;
    state.taskAttempt = null;
    el("task-submit").disabled = false;
    const msgSubmit = el("message-submit");
    if (msgSubmit) msgSubmit.disabled = false;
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

  function allProjectMessages() {
    if (Array.isArray(state.projectMessages)) return state.projectMessages;
    return state.ide?.transcripts || [];
  }

  function activeMessageTaskId() {
    if (state.chatScope === "lobby") return "";
    return state.loadedTaskId || "";
  }

  function activeRoomReadState() {
    const task = activeTaskObject();
    if (state.chatScope === "task" && task) return state.taskReadState;
    return state.projectReadState;
  }

  function currentRoomMessages() {
    const all = allProjectMessages();
    const task = activeTaskObject();
    if (state.chatScope === "lobby") return all.filter((m) => !m.task_id);
    if (state.chatScope === "all") return all;
    if (!task) return [];
    return all.filter((m) => m.task_id === task.id);
  }

  // Only a loaded page can acknowledge messages. The IDE transcript is a
  // separate preview, and the lobby shares its cursor with all project rooms.
  function visibleReadCursor(rs) {
    if (!hasLoadedProject() || !Array.isArray(state.projectMessages) || !rs || !(rs.unread_count > 0)) return 0;
    const task = state.chatScope === "task" ? state.loadedTaskId : "";
    if ((state.chatScope === "task" && !task) || rs.project_id !== state.loadedProjectId || (rs.task_id ?? "") !== task) return 0;
    const through = task ? state.taskThrough : state.projectThrough;
    if (![through, rs.cursor, rs.version, rs.latest_sequence].every((n) => Number.isSafeInteger(n) && n >= 0)) return 0;
    let cursor = rs.cursor;
    for (const msg of state.projectMessages) {
      if (msg.project_id !== rs.project_id || !Number.isSafeInteger(msg.sequence)) return 0;
      if (msg.sequence <= rs.cursor || (task && msg.task_id !== task)) continue;
      if (msg.sequence > through || msg.sequence > rs.latest_sequence) break;
      if (state.chatScope === "lobby" && msg.task_id) break;
      if (msg.sequence <= cursor) return 0;
      cursor = msg.sequence;
    }
    return cursor > rs.cursor ? cursor : 0;
  }

  function updateComposerFields() {
    const typeSel = el("message-type");
    const msgType = typeSel ? typeSel.value : "message.send";
    const box = el("structured-fields");
    const toolEl = el("msg-tool-id");
    const blockingEl = el("msg-blocking");
    const changesEl = el("msg-changes");
    const actionEl = el("msg-action");
    const riskEl = el("msg-risk");
    const hashEl = el("msg-artifact-hash");
    const evidenceEl = el("msg-evidence");
    const textEl = el("message-text");
    const targetPill = el("composer-target-pill");
    const replyBanner = el("reply-banner");
    const replyText = el("reply-banner-text");

    if (box) box.hidden = msgType === "message.send";
    if (toolEl) toolEl.hidden = msgType !== "request.tool";
    if (blockingEl) blockingEl.hidden = msgType !== "request.help";
    if (changesEl) changesEl.hidden = msgType !== "proposal.replan";
    if (actionEl) actionEl.hidden = msgType !== "approval.request";
    if (riskEl) riskEl.hidden = msgType !== "approval.request";
    if (hashEl) hashEl.hidden = msgType !== "evidence.submit";
    if (evidenceEl) evidenceEl.hidden = msgType !== "observation" && msgType !== "evidence.submit";

    if (textEl) {
      const placeholders = {
        "message.send": "向当前群聊发送消息（Enter 发送）…",
        "request.help": "填写求助问题 question（必填）…",
        "request.tool": "填写工具申请原因 reason（必填）…",
        "proposal.replan": "填写重规划摘要 summary（必填）…",
        "observation": "填写观察摘要 summary（必填）…",
        "evidence.submit": "填写证据摘要 summary（必填）…",
        "approval.request": "填写审批申请摘要 summary（必填）…",
      };
      textEl.setAttribute("placeholder", placeholders[msgType] || placeholders["message.send"]);
    }

    if (targetPill) {
      const targetTask = activeMessageTaskId();
      targetPill.textContent = targetTask ? `发送至: # ${targetTask}` : "发送至: # 项目大厅";
    }

    if (replyBanner && replyText) {
      replyBanner.hidden = !state.replyToMessageId;
      replyText.textContent = state.replyToMessageId ? `↩ 引用消息 ${state.replyToMessageId}` : "";
    }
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
    const allMsgs = state.loadingContext ? [] : allProjectMessages();
    const msgCounts = new Map();
    let lobbyCount = 0;
    for (const m of allMsgs) {
      if (m.task_id) msgCounts.set(m.task_id, (msgCounts.get(m.task_id) || 0) + 1);
      else lobbyCount += 1;
    }
    const lobbyCountEl = el("lobby-msg-count");
    if (lobbyCountEl) lobbyCountEl.textContent = String(lobbyCount);
    const lobbyBtn = el("lobby-channel-btn");
    if (lobbyBtn) lobbyBtn.classList.toggle("is-selected", state.chatScope === "lobby");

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
      const isSelected = t.id === state.taskId && state.chatScope !== "lobby";
      btn.className = `tree-item${isSelected ? " is-selected" : ""}`;
      btn.setAttribute("aria-current", isSelected ? "true" : "false");
      const row = document.createElement("div");
      row.className = "tree-row";
      const left = document.createElement("span");
      left.className = "tree-label";
      const dot = document.createElement("span");
      dot.className = "state-dot";
      dot.setAttribute("data-state", t.state);
      dot.setAttribute("aria-hidden", "true");
      const idText = document.createElement("span");
      idText.className = "mono";
      idText.textContent = ` ${t.id}`;
      left.append(dot, idText);
      const rightMeta = document.createElement("span");
      rightMeta.className = "muted-xs mono";
      const tCount = msgCounts.get(t.id) || 0;
      rightMeta.textContent = tCount > 0 ? `💬 ${tCount} · v${t.version}` : `v${t.version}`;
      row.append(left, rightMeta);

      const title = document.createElement("span");
      title.className = "tree-label muted-xs";
      title.textContent = t.title || t.id;
      btn.append(row, title);
      btn.addEventListener("click", () => {
        state.chatScope = "task";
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

    const hasUnconfirmed =
      (facts?.harness_events?.executions || []).some((ex) => ex.termination_unconfirmed === true) ||
      (task ? (state.ide?.executions || []).some((ex) => ex.task_id === task.id && ex.termination_unconfirmed === true) : false);
    el("termination-warning").hidden = !hasUnconfirmed;
    updateGovernanceControls();

    // Group chat room header, rounds, unread count, participants
    const taskScopeActive = state.chatScope === "task" && Boolean(task);
    for (const b of document.querySelectorAll("[data-chat-scope]")) {
      const isActive = b.getAttribute("data-chat-scope") === state.chatScope;
      b.classList.toggle("is-active", isActive);
      b.setAttribute("aria-pressed", isActive ? "true" : "false");
    }
    const policyPill = el("chat-policy-pill");
    if (policyPill) {
      policyPill.textContent = state.chatPolicy?.context_isolation === "isolated_discussion_only"
        ? "隔离讨论 · 不改状态"
        : "隔离讨论 · 不改状态";
    }
    const allMsgs = allProjectMessages();
    const roomMsgs = currentRoomMessages();
    const roundPill = el("chat-round-pill");
    if (roundPill) {
      if (taskScopeActive) {
        const activeRounds = allMsgs.filter((m) => m.task_id === task.id && !m.redacted_at).length;
        const maxRounds = task.max_rounds > 0 ? task.max_rounds : 100;
        roundPill.textContent = `回合: ${activeRounds}/${maxRounds}`;
        roundPill.hidden = false;
      } else {
        roundPill.hidden = true;
      }
    }
    const rs = activeRoomReadState();
    const unreadPill = el("chat-unread-pill");
    if (unreadPill) {
      if (rs && !state.loadingContext) {
        unreadPill.textContent = `未读: ${rs.unread_count ?? 0}`;
        unreadPill.hidden = false;
      } else {
        unreadPill.hidden = true;
      }
    }
    const markReadBtn = el("chat-mark-read-btn");
    if (markReadBtn) {
      const cursor = visibleReadCursor(rs);
      markReadBtn.disabled = !cursor || Boolean(state.chatReadAttempt?.pending);
      markReadBtn.textContent = cursor && cursor < rs.latest_sequence ? "标记此页已读" : "标为已读";
      markReadBtn.title = !cursor && state.chatScope === "lobby" && rs?.unread_count > 0
        ? "切换到「全部动态」查看其余未读消息" : "";
    }

    const participantsEl = el("chat-participants");
    if (participantsEl) {
      const seen = new Map();
      const addMember = (id, role) => {
        if (!id || seen.has(id)) return;
        seen.set(id, role);
      };
      if (taskScopeActive) {
        if (task.claimant) addMember(task.claimant, "认领Agent");
        if (task.assigned_claimant) addMember(task.assigned_claimant, "指派Agent");
        if (task.control_owner) addMember(task.control_owner, "接管人");
      }
      for (const ag of state.workspaceAgents || []) {
        if (ag && ag.id && ag.active !== false) addMember(ag.id, "Agent");
      }
      for (const m of roomMsgs) {
        const aid = m.actor?.id || (typeof m.actor === "string" ? m.actor : "");
        const role = m.actor?.type === "human" ? "人工" : "Agent";
        if (aid) addMember(aid, role);
      }
      participantsEl.replaceChildren();
      if (!seen.size) {
        const none = document.createElement("span");
        none.className = "muted-xs";
        none.textContent = "暂无成员";
        participantsEl.append(none);
      } else {
        for (const [id, role] of seen.entries()) {
          const chip = document.createElement("button");
          chip.type = "button";
          chip.className = "participant-chip";
          chip.textContent = `@${id} (${role})`;
          chip.addEventListener("click", () => {
            const input = el("message-text");
            if (!input) return;
            const prefix = input.value && !input.value.endsWith(" ") ? `${input.value} ` : input.value;
            input.value = `${prefix}@${id} `;
            input.focus();
          });
          participantsEl.append(chip);
        }
      }
    }

    updateComposerFields();

    // Collaboration timeline
    const feed = el("timeline-feed");
    if (!roomMsgs.length) {
      const emptyMsg = state.chatScope === "lobby"
        ? "# 项目大厅暂无消息。可在此发送项目级协作消息。"
        : (state.chatScope === "task" && !task
          ? "请先选择左侧任务进入专属任务群聊，或切换至「# 项目大厅」。"
          : "当前频道暂无协作消息。可在下方发送消息。");
      clearAndAppendEmpty(feed, emptyMsg);
    } else {
      feed.replaceChildren();
      const readCursor = rs ? (rs.cursor ?? 0) : null;
      for (const msg of roomMsgs) {
        const card = document.createElement("article");
        card.className = "msg-card";
        const head = document.createElement("div");
        head.className = "msg-head";
        const metaLeft = document.createElement("span");
        metaLeft.className = "msg-meta-group";
        const actorType = msg.actor?.type || "agent";
        const actor = msg.actor?.id || msg.actor || "system";
        const roleBadge = document.createElement("span");
        roleBadge.className = `msg-role-badge ${actorType === "human" ? "role-human" : "role-agent"}`;
        roleBadge.textContent = actorType === "human" ? "👤 人工" : "🤖 Agent · 不可信协作输入";
        const who = document.createElement("span");
        who.className = "mono";
        who.textContent = `${actor} · ${msg.message_type || msg.type || "message"}`;
        const roomBadge = document.createElement("span");
        roomBadge.className = "badge";
        roomBadge.textContent = msg.task_id ? `# ${msg.task_id}` : "# 项目大厅";
        metaLeft.append(roleBadge, who, roomBadge);
        if (msg.causation_id) {
          const refBadge = document.createElement("span");
          refBadge.className = "badge";
          refBadge.textContent = `↩ 关联 ${msg.causation_id}`;
          metaLeft.append(refBadge);
        }
        if (readCursor !== null && typeof msg.sequence === "number" && msg.sequence > readCursor) {
          const unreadBadge = document.createElement("span");
          unreadBadge.className = "pill pill-unread";
          unreadBadge.textContent = "未读";
          metaLeft.append(unreadBadge);
        }
        const metaRight = document.createElement("span");
        metaRight.className = "msg-meta-group";
        const seq = document.createElement("span");
        seq.className = "mono";
        seq.textContent = `#${msg.sequence ?? ""}`;
        metaRight.append(seq);
        if (msg.message_id) {
          const replyBtn = document.createElement("button");
          replyBtn.type = "button";
          replyBtn.className = "mini-btn";
          replyBtn.setAttribute("data-reply-id", msg.message_id);
          replyBtn.textContent = "回复";
          replyBtn.addEventListener("click", () => {
            state.replyToMessageId = msg.message_id;
            updateComposerFields();
            el("message-text")?.focus?.();
          });
          metaRight.append(replyBtn);
        }
        head.append(metaLeft, metaRight);
        card.append(head);

        const body = document.createElement("p");
        body.className = "msg-body";
        const mType = msg.message_type || msg.type || "message.send";
        const pl = msg.payload || {};
        if (msg.redacted_at) {
          body.textContent = "[已脱敏内容]";
          card.append(body);
        } else if (mType === "request.help") {
          body.textContent = `[求助${pl.blocking ? " · 阻塞" : ""}] ${pl.question || ""}`;
          card.append(body);
        } else if (mType === "request.tool") {
          body.textContent = `[申请工具: ${pl.tool || "-"}] ${pl.reason || ""}`;
          card.append(body);
        } else if (mType === "proposal.replan") {
          body.textContent = `[重规划建议] ${pl.summary || ""}`;
          card.append(body);
          if (Array.isArray(pl.changes) && pl.changes.length) {
            const ul = document.createElement("ul");
            ul.className = "msg-structured-list";
            for (const ch of pl.changes) {
              const li = document.createElement("li");
              li.textContent = String(ch);
              ul.append(li);
            }
            card.append(ul);
          }
        } else if (mType === "observation") {
          body.textContent = `[观察] ${pl.summary || ""}`;
          card.append(body);
          if (pl.evidence) {
            const note = document.createElement("div");
            note.className = "msg-structured-note mono";
            note.textContent = `证据: ${pl.evidence}`;
            card.append(note);
          }
        } else if (mType === "evidence.submit") {
          body.textContent = `[提交证据 · 非验收] ${pl.summary || ""}`;
          card.append(body);
          if (pl.artifact_hash || pl.evidence) {
            const note = document.createElement("div");
            note.className = "msg-structured-note mono";
            note.textContent = [pl.artifact_hash ? `Hash: ${pl.artifact_hash}` : "", pl.evidence || ""].filter(Boolean).join(" · ");
            card.append(note);
          }
        } else if (mType === "approval.request") {
          body.textContent = `[请求人工审批 · 非审批记录] ${pl.summary || ""}`;
          card.append(body);
          const note = document.createElement("div");
          note.className = "msg-structured-note mono";
          note.textContent = `动作: ${pl.action || "-"} · 风险: ${pl.risk || "-"}`;
          card.append(note);
        } else {
          body.textContent = msg.text || JSON.stringify(pl);
          card.append(body);
        }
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
        const summary = document.createElement("span");
        summary.textContent = `[${ex.state}] ${ex.task_id} · adapter=${ex.adapter_id || "-"} · exit=${ex.exit_code ?? "-"}${ex.termination_unconfirmed ? " [UNCONFIRMED]" : ""}`;
        head.append(summary);
        if (task && ex.task_id === task.id && ex.id && (ex.state === "running" || ex.termination_unconfirmed === true)) {
          const isRunning = ex.state === "running";
          const mode = isRunning ? "stop" : "reconfirm";
          const actBtn = document.createElement("button");
          actBtn.type = "button";
          actBtn.className = `mini-btn ${isRunning ? "btn-danger" : "btn-warn"}`;
          actBtn.setAttribute("data-exec-cancel", ex.id);
          actBtn.setAttribute("data-exec-mode", mode);
          actBtn.textContent = isRunning ? "停止执行" : "重新确认终止";
          actBtn.disabled = state.loadingContext || state.actionInFlight;
          actBtn.addEventListener("click", () => void cancelTaskExecution(ex.id, mode));
          head.append(actBtn);
        }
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
    const task = activeTaskObject();
    const artifacts = task ? (state.deliverables?.artifacts || []) : [];
    const reviews = task ? (state.deliverables?.reviews || []) : [];
    const verifications = task ? (state.deliverables?.verifications || []) : [];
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

      const metaRow = document.createElement("div");
      metaRow.className = "artifact-meta-row";
      const badges = document.createElement("span");
      badges.className = "msg-meta-group";
      const storedBadge = document.createElement("span");
      storedBadge.className = "badge";
      const hasContent = art.content_stored !== false;
      storedBadge.textContent = hasContent ? "已存正文" : "仅哈希";
      badges.append(storedBadge);
      const ver = verifications.find((v) => v.artifact_version === art.version && v.artifact_hash === art.hash);
      if (ver) {
        const vb = document.createElement("span");
        vb.className = "badge";
        vb.textContent = ver.passed ? "验收通过" : "验收未过";
        badges.append(vb);
      }
      const rev = reviews.find((r) => r.artifact_version === art.version && r.artifact_hash === art.hash);
      if (rev) {
        const rb = document.createElement("span");
        rb.className = "badge";
        rb.textContent = rev.approved ? "已批准" : "已驳回";
        badges.append(rb);
      }
      const previewBtn = document.createElement("button");
      previewBtn.type = "button";
      previewBtn.className = "mini-btn";
      previewBtn.setAttribute("data-preview-artifact", String(art.version));
      previewBtn.textContent = "预览正文";
      previewBtn.disabled = !hasContent;
      previewBtn.addEventListener("click", () => void loadArtifactContent(art.version, art.hash || ""));
      metaRow.append(badges, previewBtn);
      card.append(metaRow);
      container.append(card);
    }
  }

  async function loadArtifactContent(version, expectedHash) {
    const task = activeTaskObject();
    if (!task || !hasLoadedProject()) return;
    const epoch = state.contextEpoch;
    const targetProject = state.projectId;
    const targetTask = task.id;
    const seq = ++state.artifactRequestSeq;
    state.activeArtifactVersion = version;
    const head = el("artifact-active-head");
    const viewer = el("artifact-viewer");
    if (head) head.textContent = `正在校验读取 ${targetTask} v${version}…`;
    if (viewer) viewer.textContent = "";
    try {
      const q = new URLSearchParams({ project: targetProject, task: targetTask, version: String(version) });
      const res = await apiGet(`/api/artifacts/content?${q.toString()}`);
      if (epoch !== state.contextEpoch || seq !== state.artifactRequestSeq || state.projectId !== targetProject || state.taskId !== targetTask || state.activeArtifactVersion !== version) {
        return;
      }
      if (res.project_id !== targetProject || res.task_id !== targetTask || res.version !== version || res.verified !== true || (expectedHash && res.hash !== expectedHash)) {
        throw new Error("产物内容归属或 SHA-256 校验不一致。");
      }
      if (head) {
        head.textContent = `${targetTask} v${res.version} · ${res.size ?? 0} B · SHA-256 已校验`;
      }
      if (viewer) {
        viewer.textContent = res.binary ? "二进制产物，跳过文本预览。" : (res.text ?? "");
      }
    } catch (err) {
      if (epoch !== state.contextEpoch || seq !== state.artifactRequestSeq) return;
      if (head) head.textContent = `预览失败：${err.message}`;
      if (viewer) viewer.textContent = "";
      setStatus(`产物预览失败：${err.message}`);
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
      state.profiles = Array.isArray(st.profiles) ? st.profiles : (state.profile ? [state.profile] : []);
      renderSavedProfiles();
      const profileModal = el("profile-modal");
      const skipAutoFill = profileModal && !profileModal.hidden && state.profileFormDirty;
      if (state.profile && !skipAutoFill) {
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
    if (data.project_messages != null) {
      if (!Array.isArray(data.project_messages) || data.project_messages.some((m) => m && m.project_id && m.project_id !== project)) return false;
    }
    if (data.project_read_state != null) {
      if (data.project_read_state.project_id !== project || (data.project_read_state.task_id ?? "") !== "") return false;
    }
    if (data.task_read_state != null) {
      if (!task || data.task_read_state.project_id !== project || data.task_read_state.task_id !== task) return false;
    }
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
      state.projectMessages = Array.isArray(data.project_messages) ? data.project_messages : null;
      state.projectThrough = data.project_messages_through ?? data.project_read_state?.latest_sequence;
      state.taskThrough = data.task_messages_through ?? data.task_read_state?.latest_sequence;
      state.workspaceAgents = Array.isArray(data.workspace_agents) ? data.workspace_agents : [];
      state.projectReadState = data.project_read_state || null;
      state.taskReadState = effectiveTaskId ? (data.task_read_state || null) : null;
      state.chatPolicy = data.chat_policy || null;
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
    } else if (actionName === "revision") {
      if (task.state !== "rejected") {
        setStatus("仅已驳回（rejected）的任务可以申请新一轮修订。");
        return;
      }
      body = { version: task.version, reason };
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

  async function cancelTaskExecution(execId, mode) {
    if (state.loadingContext || state.actionInFlight) {
      setStatus(state.loadingContext ? "当前项目/任务上下文正在加载，已锁定执行控制。" : "上一项治理操作仍在提交中，请勿重复点击。");
      return;
    }
    const task = activeTaskObject();
    const targetProject = state.projectId;
    const epoch = state.contextEpoch;
    if (!task || !targetProject || !execId) {
      setStatus("请先选择已加载完成的任务。");
      return;
    }
    // Reuse the idempotency key ONLY when retrying a request that failed before
    // receiving a settled response. Once HTTP 200 is returned (even if
    // termination_unconfirmed is still true), clear the entry so a subsequent
    // re-confirmation click generates a fresh key and re-probes termination.
    const sig = `${targetProject}:${task.id}:${execId}:${mode}`;
    let idemKey = state.execCancelAttempts.get(sig);
    if (!idemKey) {
      idemKey = makeIdemKey("desk-exec-cancel");
      state.execCancelAttempts.set(sig, idemKey);
    }
    const payload = {
      project_id: targetProject,
      task_id: task.id,
      execution_id: execId,
      idempotency_key: idemKey,
    };
    state.actionInFlight = true;
    updateGovernanceControls();
    try {
      const res = await apiPost("/api/executions/cancel", payload);
      if (epoch !== state.contextEpoch) return;
      state.execCancelAttempts.delete(sig);
      if (res.termination_unconfirmed) {
        setStatus(`已请求停止 ${execId}，但终止尚未确认（termination_unconfirmed=true）；可稍后点击“重新确认终止”使用新键核验。`);
      } else {
        setStatus(`执行 ${execId} 已确认终止（state=${res.state || "cancelled"}）。`);
      }
      await refreshADE();
    } catch (err) {
      if (epoch === state.contextEpoch) {
        setStatus(`停止/确认执行失败：${err.message}`);
      }
    } finally {
      if (epoch === state.contextEpoch) {
        state.actionInFlight = false;
      }
      updateGovernanceControls();
    }
  }

  function syncTransferModeFields() {
    const mode = el("transfer-mode")?.value || "reassign";
    const isHandoff = mode === "harness-handoff";
    const adpField = el("transfer-adapter-field");
    if (adpField) adpField.hidden = !isHandoff;
    const title = el("transfer-modal-title");
    if (title) title.textContent = isHandoff ? "受控跨 Harness 交接" : "人工转派任务";
  }

  function openTransferModal(mode) {
    const task = activeTaskObject();
    if (!task) {
      setStatus("请先选择已加载完成的任务。");
      return;
    }
    const modeSel = el("transfer-mode");
    if (modeSel) modeSel.value = mode === "harness-handoff" ? "harness-handoff" : "reassign";
    const agentSel = el("transfer-agent-select");
    if (agentSel) {
      agentSel.replaceChildren();
      const empty = document.createElement("option");
      empty.value = "";
      empty.textContent = "选择或下方手填";
      agentSel.append(empty);
      for (const ag of state.workspaceAgents || []) {
        if (!ag || !ag.id || ag.active === false) continue;
        const opt = document.createElement("option");
        opt.value = ag.id;
        opt.textContent = ag.name ? `${ag.name} (${ag.id})` : ag.id;
        agentSel.append(opt);
      }
    }
    const adpSel = el("transfer-adapter-select");
    if (adpSel) {
      adpSel.replaceChildren();
      const empty = document.createElement("option");
      empty.value = "";
      empty.textContent = "选择或下方手填";
      adpSel.append(empty);
      for (const adp of state.ide?.adapters || []) {
        if (!adp || !adp.id) continue;
        const opt = document.createElement("option");
        opt.value = adp.id;
        opt.textContent = `${adp.id} (${adp.kind || "adapter"} · ${adp.health || "unknown"})`;
        adpSel.append(opt);
      }
    }
    syncTransferModeFields();
    openModal("transfer-modal");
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

  function setConsoleTab(tab, { focusTab = false } = {}) {
    for (const btn of document.querySelectorAll("[data-console-tab]")) {
      const isActive = btn.getAttribute("data-console-tab") === tab;
      btn.classList.toggle("is-active", isActive);
      btn.setAttribute("aria-selected", isActive ? "true" : "false");
      btn.setAttribute("tabindex", isActive ? "0" : "-1");
      if (focusTab && isActive) btn.focus?.();
    }
    el("console-executions").hidden = tab !== "executions";
    el("console-stream").hidden = tab !== "stream";
    el("console-ccctl").hidden = tab !== "ccctl";
  }

  function setRightTab(tab, { focusTab = false } = {}) {
    for (const btn of document.querySelectorAll("[data-right-tab]")) {
      const isActive = btn.getAttribute("data-right-tab") === tab;
      btn.classList.toggle("is-active", isActive);
      btn.setAttribute("aria-selected", isActive ? "true" : "false");
      btn.setAttribute("tabindex", isActive ? "0" : "-1");
      if (focusTab && isActive) btn.focus?.();
    }
    el("right-diff-panel").hidden = tab !== "diff";
    el("right-artifacts-panel").hidden = tab !== "artifacts";
    el("right-files-panel").hidden = tab !== "files";
  }

  function renderSavedProfiles() {
    const list = el("saved-profiles-list");
    if (!list) return;
    const profiles = Array.isArray(state.profiles) ? state.profiles : [];
    if (!profiles.length) {
      clearAndAppendEmpty(list, "尚未保存连接配置，可在下方表单创建。");
      return;
    }
    list.replaceChildren();
    const activeId = state.profile?.id || "";
    for (const p of profiles) {
      const li = document.createElement("li");
      li.className = "profile-item-row";
      const info = document.createElement("div");
      info.className = "tree-label";
      const title = document.createElement("div");
      title.textContent = `${p.label || p.id}${p.id === activeId ? " [当前]" : ""}`;
      const sub = document.createElement("div");
      sub.className = "muted-xs mono";
      sub.textContent = `${p.id} · ${p.baseUrl} · ${p.authMode}`;
      info.append(title, sub);

      const actions = document.createElement("div");
      actions.className = "profile-item-actions";
      if (p.id !== activeId) {
        const selBtn = document.createElement("button");
        selBtn.type = "button";
        selBtn.className = "mini-btn";
        selBtn.setAttribute("data-profile-select", p.id);
        selBtn.textContent = "切换";
        selBtn.disabled = state.savingProfile;
        selBtn.addEventListener("click", () => void selectSavedProfile(p.id));
        actions.append(selBtn);
      }
      const editBtn = document.createElement("button");
      editBtn.type = "button";
      editBtn.className = "mini-btn";
      editBtn.setAttribute("data-profile-edit", p.id);
      editBtn.textContent = "编辑";
      editBtn.disabled = state.savingProfile;
      editBtn.addEventListener("click", () => {
        populateProfileForm(p);
        state.profileFormDirty = true;
      });
      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "mini-btn btn-danger";
      delBtn.setAttribute("data-profile-delete", p.id);
      delBtn.textContent = "删除";
      delBtn.disabled = state.savingProfile;
      delBtn.addEventListener("click", () => void deleteSavedProfile(p.id));
      actions.append(editBtn, delBtn);

      li.append(info, actions);
      list.append(li);
    }
  }

  function populateProfileForm(p) {
    const form = el("profile-form");
    if (!form) return;
    const fields = ["id", "label", "baseUrl", "workspaceId", "organizationId", "authMode", "defaultProjectId", "credentialRef", "deviceId", "deviceLabel", "localWorkspaceRoot", "sshTargetHint"];
    for (const key of fields) {
      const input = form.elements.namedItem(key);
      if (!input) continue;
      if (p) {
        input.value = typeof p[key] === "string" ? p[key] : "";
      } else if (key === "workspaceId") {
        input.value = "default";
      } else if (key === "authMode") {
        input.value = "bearer";
      } else {
        input.value = "";
      }
    }
    const sec = form.elements.namedItem("secret");
    if (sec) sec.value = "";
  }

  async function selectSavedProfile(profileId) {
    if (state.savingProfile || !profileId) return;
    state.savingProfile = true;
    state.stateRequestSeq += 1;
    state.ackAttempts = new Map();
    state.deliveries = [];
    renderDeliveries();
    renderSavedProfiles();
    void beginContextSelection("", "", { clearProjectList: true });
    try {
      const out = await apiPost("/api/profile/select", { id: profileId });
      state.profile = out.profile || null;
      state.profiles = Array.isArray(out.profiles) ? out.profiles : state.profiles;
      state.profileFormDirty = false;
      closeModal("profile-modal");
      setStatus(`已切换至连接配置 ${profileId}。`);
      state.diffRequestSeq += 1;
      state.activeWorktree = "";
      state.activeDiffFile = "";
      renderDiff(null);
    } catch (err) {
      state.loadingContext = false;
      renderTasks();
      renderCenter();
      setStatus(`切换配置失败：${err.message}`);
      return;
    } finally {
      state.savingProfile = false;
      renderSavedProfiles();
    }
    await Promise.all([refreshState(), refreshADE(), refreshGitStatus()]);
  }

  async function deleteSavedProfile(profileId) {
    if (state.savingProfile || !profileId) return;
    const revokeDevice = el("profile-delete-mode")?.value !== "local";
    const sig = `${profileId}:${revokeDevice ? "revoke" : "local"}`;
    let idemKey = state.profileDeleteAttempts.get(sig);
    if (!idemKey) {
      idemKey = makeIdemKey("desk-prof-del");
      state.profileDeleteAttempts.set(sig, idemKey);
    }
    state.savingProfile = true;
    renderSavedProfiles();
    try {
      const payload = { id: profileId, revoke_device: revokeDevice };
      if (revokeDevice) payload.idempotency_key = idemKey;
      const out = await apiPost("/api/profile/delete", payload);
      state.profileDeleteAttempts.delete(sig);
      const prevActiveId = state.profile?.id || "";
      state.profile = out.active_profile || null;
      state.profiles = Array.isArray(out.profiles) ? out.profiles : [];
      if (prevActiveId === profileId) {
        state.stateRequestSeq += 1;
        state.ackAttempts = new Map();
        state.deliveries = [];
        renderDeliveries();
        void beginContextSelection("", "", { clearProjectList: true });
      }
      setStatus(`已删除连接配置 ${profileId}${out.device_revoked ? " 并注销服务端设备" : ""}。`);
    } catch (err) {
      setStatus(`删除配置失败：${err.message}`);
      return;
    } finally {
      state.savingProfile = false;
      renderSavedProfiles();
    }
    await Promise.all([refreshState(), refreshADE(), refreshGitStatus()]);
  }

  const MODAL_ORDER = ["cmdk-modal", "transfer-modal", "task-modal", "profile-modal"];

  function isElementVisibleForFocus(node) {
    if (!node || node.disabled || node.hidden) return false;
    let cur = node.parentNode;
    while (cur && cur.nodeType === 1) {
      if (cur.hidden) return false;
      cur = cur.parentNode;
    }
    if (typeof node.getClientRects === "function" && node.getClientRects().length === 0) {
      return false;
    }
    return true;
  }

  function modalFocusableElements(modalEl) {
    if (!modalEl || typeof modalEl.querySelectorAll !== "function") return [];
    return [...modalEl.querySelectorAll("button, input, select, textarea, [href], [tabindex]")]
      .filter((node) => node.getAttribute("tabindex") !== "-1" && isElementVisibleForFocus(node));
  }

  function topOpenModal() {
    for (const id of MODAL_ORDER) {
      const node = el(id);
      if (node && !node.hidden) return node;
    }
    return null;
  }

  function openModal(id) {
    const modal = el(id);
    if (!modal) return;
    if (modal.hidden && document.activeElement && document.activeElement !== document.body) {
      state.modalReturnFocus.set(id, document.activeElement);
    }
    modal.hidden = false;
    let initial = null;
    if (id === "cmdk-modal") initial = el("cmdk-input");
    else if (id === "task-modal") initial = el("task-form")?.elements?.namedItem("id") ?? null;
    else if (id === "transfer-modal") initial = el("transfer-mode");
    else if (id === "profile-modal") initial = el("profile-form")?.elements?.namedItem("id") ?? null;
    if (!initial || !isElementVisibleForFocus(initial)) {
      initial = modalFocusableElements(modal)[0] ?? null;
    }
    initial?.focus?.();
  }

  function closeModal(id) {
    const modal = el(id);
    if (!modal) return;
    const wasOpen = !modal.hidden;
    modal.hidden = true;
    if (id === "profile-modal") state.profileFormDirty = false;
    const prev = state.modalReturnFocus.get(id);
    state.modalReturnFocus.delete(id);
    if (wasOpen && prev && typeof prev.focus === "function" && isElementVisibleForFocus(prev)) {
      prev.focus();
    }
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
    const curProfId = state.profile?.id || "";
    for (const p of state.profiles || []) {
      if (p.id && p.id !== curProfId) {
        items.push({ label: `切换连接配置：${p.label || p.id}`, hint: p.id, run: () => void selectSavedProfile(p.id) });
      }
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
    el("theme-toggle-btn")?.setAttribute("aria-pressed", cur === "light" ? "true" : "false");
  }

  function setCenterMode(mode) {
    htmlEl.setAttribute("data-center-mode", mode);
    for (const b of document.querySelectorAll("[data-center-set]")) {
      const isActive = b.getAttribute("data-center-set") === mode;
      b.classList.toggle("is-active", isActive);
      b.setAttribute("aria-pressed", isActive ? "true" : "false");
    }
  }

  function toggleLeftPane() {
    const next = htmlEl.getAttribute("data-left-size") === "collapsed" ? "normal" : "collapsed";
    htmlEl.setAttribute("data-left-size", next);
    el("toggle-left-btn")?.setAttribute("aria-expanded", next === "normal" ? "true" : "false");
  }

  function toggleRightPane() {
    const next = htmlEl.getAttribute("data-right-size") === "collapsed" ? "normal" : "collapsed";
    htmlEl.setAttribute("data-right-size", next);
    el("toggle-right-btn")?.setAttribute("aria-expanded", next === "normal" ? "true" : "false");
  }

  function bindTablistKeyboard(selector, attr, activate) {
    const tabs = [...document.querySelectorAll(selector)];
    tabs.forEach((btn, idx) => {
      btn.addEventListener("keydown", (e) => {
        let nextIdx = -1;
        if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
        else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
        else if (e.key === "Home") nextIdx = 0;
        else if (e.key === "End") nextIdx = tabs.length - 1;
        if (nextIdx === -1) return;
        e.preventDefault();
        const nextTab = tabs[nextIdx].getAttribute(attr);
        if (nextTab) activate(nextTab, { focusTab: true });
      });
    });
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
  el("toggle-left-btn").addEventListener("click", () => toggleLeftPane());
  el("toggle-right-btn").addEventListener("click", () => toggleRightPane());
  el("cycle-split-btn").addEventListener("click", () => {
    state.splitIdx = (state.splitIdx + 1) % SPLIT_MODES.length;
    htmlEl.setAttribute("data-split", SPLIT_MODES[state.splitIdx]);
  });
  el("theme-toggle-btn").addEventListener("click", toggleTheme);
  el("profile-modal-btn").addEventListener("click", () => {
    state.profileFormDirty = false;
    renderSavedProfiles();
    openModal("profile-modal");
  });
  el("profile-new-btn")?.addEventListener("click", () => {
    populateProfileForm(null);
    state.profileFormDirty = true;
  });
  el("profile-form")?.addEventListener("input", () => { state.profileFormDirty = true; });
  el("profile-form")?.addEventListener("change", () => { state.profileFormDirty = true; });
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
    btn.addEventListener("click", () => setCenterMode(btn.getAttribute("data-center-set")));
  }

  for (const btn of document.querySelectorAll("[data-task-filter]")) {
    btn.addEventListener("click", () => {
      state.taskFilter = btn.getAttribute("data-task-filter");
      for (const b of document.querySelectorAll("[data-task-filter]")) {
        const isActive = b === btn;
        b.classList.toggle("is-active", isActive);
        b.setAttribute("aria-pressed", isActive ? "true" : "false");
      }
      renderTasks();
    });
  }

  for (const btn of document.querySelectorAll("[data-action]")) {
    btn.addEventListener("click", () => void runGovernedAction(btn.getAttribute("data-action")));
  }

  el("jump-unconfirmed-exec-btn")?.addEventListener("click", () => {
    setConsoleTab("executions");
    if (htmlEl.getAttribute("data-center-mode") === "chat") {
      setCenterMode("split");
    }
  });
  el("open-reassign-btn")?.addEventListener("click", () => openTransferModal("reassign"));
  el("open-handoff-btn")?.addEventListener("click", () => openTransferModal("harness-handoff"));
  el("transfer-mode")?.addEventListener("change", () => syncTransferModeFields());
  el("transfer-agent-select")?.addEventListener("change", (e) => {
    if (e.target.value && el("transfer-target-actor")) el("transfer-target-actor").value = e.target.value;
  });
  el("transfer-adapter-select")?.addEventListener("change", (e) => {
    if (e.target.value && el("transfer-target-adapter")) el("transfer-target-adapter").value = e.target.value;
  });

  el("transfer-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (state.loadingContext || state.actionInFlight) {
      setStatus(state.loadingContext ? "当前上下文正在加载，已锁定提交。" : "上一项治理操作仍在提交中，请勿重复点击。");
      return;
    }
    const task = activeTaskObject();
    const targetProject = state.projectId;
    const epoch = state.contextEpoch;
    if (!task || !targetProject) {
      setStatus("请先选择已加载完成的任务。");
      return;
    }
    const mode = el("transfer-mode")?.value === "harness-handoff" ? "harness-handoff" : "reassign";
    const targetActor = (el("transfer-target-actor")?.value || "").trim();
    const targetAdapter = (el("transfer-target-adapter")?.value || "").trim();
    const reason = (el("transfer-reason")?.value || "").trim();
    if (!targetActor || !reason) {
      setStatus("请填写目标 Agent ID 与原因。");
      return;
    }
    const body = { version: task.version, target_actor: targetActor, reason };
    if (mode === "harness-handoff") {
      if (!targetAdapter) {
        setStatus("跨 Harness 交接必须填写 Target Adapter ID。");
        return;
      }
      body.target_adapter_id = targetAdapter;
      if (task.control_lease_id) {
        body.control_lease_id = task.control_lease_id;
      }
    }
    const signature = JSON.stringify([targetProject, task.id, mode, body]);
    if (state.transferAttempt?.signature !== signature) {
      state.transferAttempt = { signature, key: makeIdemKey(`desk-${mode}`) };
    }
    const attempt = state.transferAttempt;
    const submitBtn = el("transfer-submit");
    state.actionInFlight = true;
    if (submitBtn) submitBtn.disabled = true;
    updateGovernanceControls();
    try {
      await apiPost("/api/triage", {
        action: mode,
        project_id: targetProject,
        task_id: task.id,
        idempotency_key: attempt.key,
        body,
      });
      if (epoch !== state.contextEpoch) return;
      state.transferAttempt = null;
      closeModal("transfer-modal");
      setStatus(`已提交 ${mode} -> ${targetProject}/${task.id}`);
      await refreshADE();
    } catch (err) {
      if (epoch === state.contextEpoch) {
        setStatus(`操作被拒绝：${err.message}`);
      }
    } finally {
      if (epoch === state.contextEpoch) {
        state.actionInFlight = false;
        if (submitBtn) submitBtn.disabled = false;
      }
      updateGovernanceControls();
    }
  });

  for (const btn of document.querySelectorAll("[data-console-tab]")) {
    btn.addEventListener("click", () => setConsoleTab(btn.getAttribute("data-console-tab")));
  }
  bindTablistKeyboard("[data-console-tab]", "data-console-tab", setConsoleTab);

  for (const btn of document.querySelectorAll("[data-ccctl]")) {
    btn.addEventListener("click", () => void runCcctl(btn.getAttribute("data-ccctl")));
  }

  for (const btn of document.querySelectorAll("[data-right-tab]")) {
    btn.addEventListener("click", () => setRightTab(btn.getAttribute("data-right-tab")));
  }
  bindTablistKeyboard("[data-right-tab]", "data-right-tab", setRightTab);

  for (const btn of document.querySelectorAll("[data-diff-staged]")) {
    btn.addEventListener("click", () => {
      state.diffRequestSeq += 1;
      state.diffStaged = btn.getAttribute("data-diff-staged") === "1";
      for (const b of document.querySelectorAll("[data-diff-staged]")) {
        const isActive = b === btn;
        b.classList.toggle("is-active", isActive);
        b.setAttribute("aria-pressed", isActive ? "true" : "false");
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
  });
  el("cmdk-input").addEventListener("input", (e) => renderCmdk(e.target.value));

  document.addEventListener("keydown", (e) => {
    if (e.key === "Tab") {
      const activeModal = topOpenModal();
      if (activeModal) {
        const focusable = modalFocusableElements(activeModal);
        if (focusable.length > 0) {
          const idx = focusable.indexOf(document.activeElement);
          if (e.shiftKey && (idx <= 0)) {
            e.preventDefault();
            focusable[focusable.length - 1].focus();
          } else if (!e.shiftKey && (idx === -1 || idx === focusable.length - 1)) {
            e.preventDefault();
            focusable[0].focus();
          }
        }
      }
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      renderCmdk("");
      el("cmdk-input").value = "";
      openModal("cmdk-modal");
    } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "b") {
      e.preventDefault();
      toggleLeftPane();
    } else if (e.key === "Escape") {
      const activeModal = topOpenModal();
      if (activeModal) {
        e.preventDefault();
        closeModal(activeModal.id);
      }
    }
  });

  el("lobby-channel-btn")?.addEventListener("click", () => {
    state.chatScope = "lobby";
    renderTasks();
    renderCenter();
  });

  for (const btn of document.querySelectorAll("[data-chat-scope]")) {
    btn.addEventListener("click", () => {
      state.chatScope = btn.getAttribute("data-chat-scope") || "task";
      renderTasks();
      renderCenter();
    });
  }

  el("clear-reply-btn")?.addEventListener("click", () => {
    state.replyToMessageId = "";
    updateComposerFields();
  });

  el("message-type")?.addEventListener("change", () => {
    updateComposerFields();
  });

  el("chat-mark-read-btn")?.addEventListener("click", async () => {
    if (!hasLoadedProject() || state.chatReadAttempt?.pending) return;
    const task = activeTaskObject();
    const targetTask = (state.chatScope === "task" && task) ? state.loadedTaskId : "";
    const rs = targetTask ? state.taskReadState : state.projectReadState;
    const cursor = visibleReadCursor(rs);
    if (!cursor) return;
    const epoch = state.contextEpoch;
    const targetProject = state.projectId;
    const signature = JSON.stringify([targetProject, targetTask, cursor, rs.version]);
    if (state.chatReadAttempt?.signature !== signature) {
      state.chatReadAttempt = { signature, key: makeIdemKey("desk-read"), pending: false };
    }
    const attempt = state.chatReadAttempt;
    attempt.pending = true;
    el("chat-mark-read-btn").disabled = true;
    try {
      const updated = await apiPost("/api/chat/read", {
        project_id: targetProject,
        task_id: targetTask,
        cursor,
        version: rs.version,
        idempotency_key: attempt.key,
      });
      if (epoch !== state.contextEpoch) return;
      if (updated.project_id !== targetProject || (updated.task_id ?? "") !== targetTask ||
          updated.cursor !== cursor || updated.version !== rs.version + 1) {
        throw new Error("消息已读回执与当前页面不匹配，请刷新。");
      }
      state.chatReadAttempt = null;
      if (targetTask) state.taskReadState = updated;
      else state.projectReadState = updated;
      setStatus(`已标记 ${targetTask ? "# " + targetTask : "项目消息"} 读到 #${updated.cursor}`);
      renderCenter();
      if (updated.unread_count > 0) await refreshADE();
    } catch (err) {
      if (epoch !== state.contextEpoch) return;
      attempt.pending = false;
      setStatus(`标为已读失败：${err.message}`);
      renderCenter();
    }
  });

  el("message-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (state.msgAttempt?.pending) return;
    if (!hasLoadedProject()) {
      setStatus(state.loadingContext ? "当前项目上下文正在加载，请稍候再发送消息。" : "请先选择项目并输入消息内容。");
      return;
    }
    const msgType = el("message-type").value || "message.send";
    const mainText = el("message-text").value.trim();
    if (!mainText) {
      setStatus("请输入消息内容或摘要。");
      return;
    }
    const epoch = state.contextEpoch;
    const targetProject = state.projectId;
    const targetTask = activeMessageTaskId();
    const reqBody = {
      project_id: targetProject,
      task_id: targetTask,
      message_type: msgType,
    };
    if (state.replyToMessageId) reqBody.causation_id = state.replyToMessageId;

    if (msgType === "message.send") {
      reqBody.text = mainText;
    } else if (msgType === "request.help") {
      reqBody.payload = { question: mainText, blocking: el("msg-blocking")?.value === "true" };
    } else if (msgType === "request.tool") {
      const toolId = (el("msg-tool-id")?.value || "").trim();
      if (!toolId) {
        setStatus("请填写 Tool ID。");
        return;
      }
      reqBody.payload = { tool: toolId, reason: mainText };
    } else if (msgType === "proposal.replan") {
      const changes = (el("msg-changes")?.value || "").split(",").map((s) => s.trim()).filter(Boolean);
      if (!changes.length) {
        setStatus("请至少填写一项重规划变更（逗号分隔）。");
        return;
      }
      reqBody.payload = { summary: mainText, changes };
    } else if (msgType === "observation") {
      const pl = { summary: mainText };
      const ev = (el("msg-evidence")?.value || "").trim();
      if (ev) pl.evidence = ev;
      reqBody.payload = pl;
    } else if (msgType === "evidence.submit") {
      const pl = { summary: mainText };
      const hash = (el("msg-artifact-hash")?.value || "").trim();
      const ev = (el("msg-evidence")?.value || "").trim();
      if (hash) {
        if (!/^[a-f0-9]{64}$/.test(hash)) {
          setStatus("Artifact Hash 须为 64 位小写十六进制 SHA-256。");
          return;
        }
        pl.artifact_hash = hash;
      }
      if (ev) pl.evidence = ev;
      reqBody.payload = pl;
    } else if (msgType === "approval.request") {
      const action = (el("msg-action")?.value || "").trim();
      if (!action) {
        setStatus("请填写待审批动作描述。");
        return;
      }
      reqBody.payload = { summary: mainText, action, risk: el("msg-risk")?.value || "low" };
    }

    const signature = JSON.stringify(reqBody);
    if (state.msgAttempt?.signature !== signature) {
      state.msgAttempt = { signature, key: makeIdemKey("desk-msg"), pending: false };
    }
    const attempt = state.msgAttempt;
    attempt.pending = true;
    const submitBtn = el("message-submit");
    if (submitBtn) submitBtn.disabled = true;
    try {
      await apiPost("/api/messages/send", {
        ...reqBody,
        idempotency_key: attempt.key,
      });
      if (epoch !== state.contextEpoch) return;
      state.msgAttempt = null;
      el("message-text").value = "";
      if (el("msg-tool-id")) el("msg-tool-id").value = "";
      if (el("msg-changes")) el("msg-changes").value = "";
      if (el("msg-action")) el("msg-action").value = "";
      if (el("msg-artifact-hash")) el("msg-artifact-hash").value = "";
      if (el("msg-evidence")) el("msg-evidence").value = "";
      state.replyToMessageId = "";
      updateComposerFields();
      setStatus("已发送协作消息。");
      await refreshADE();
    } catch (err) {
      if (epoch !== state.contextEpoch) return;
      attempt.pending = false;
      setStatus(`发送失败：${err.message}`);
    } finally {
      if (epoch === state.contextEpoch && submitBtn) {
        submitBtn.disabled = false;
      }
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
      state.profileFormDirty = false;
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

  const FORBIDDEN_DEEP_LINK_KEYS = new Set(["token", "secret", "cookie", "password", "authorization"]);
  const SAFE_ENTITY_ID_RE = /^[A-Za-z0-9._:-]{1,128}$/;

  function isSafeEntityId(val) {
    if (typeof val !== "string") return false;
    if (/[\r\n\0]/.test(val) || val.includes("ccpat_")) return false;
    const trimmed = val.trim();
    if (!trimmed || trimmed === "." || trimmed === "..") return false;
    return SAFE_ENTITY_ID_RE.test(trimmed);
  }

  function parseInitialDeepLink(search) {
    const raw = typeof search === "string" ? search.trim() : "";
    if (!raw || raw === "?") return { projectId: "", taskId: "", rejected: false };
    let params;
    try {
      params = new URLSearchParams(raw.startsWith("?") ? raw.slice(1) : raw);
    } catch {
      return { projectId: "", taskId: "", rejected: true };
    }
    for (const [k, v] of params.entries()) {
      if (FORBIDDEN_DEEP_LINK_KEYS.has(k.toLowerCase()) || k.includes("ccpat_") || v.includes("ccpat_")) {
        return { projectId: "", taskId: "", rejected: true };
      }
    }
    const rawProject = params.get("project");
    const rawTask = params.get("task");
    if (rawProject === null && rawTask === null) {
      return { projectId: "", taskId: "", rejected: false };
    }
    const projectId = rawProject ? rawProject.trim() : "";
    const taskId = rawTask ? rawTask.trim() : "";
    if ((projectId && !isSafeEntityId(projectId)) || (taskId && !isSafeEntityId(taskId)) || (taskId && !projectId)) {
      return { projectId: "", taskId: "", rejected: true };
    }
    return { projectId, taskId, rejected: false };
  }

  // Boot
  const initialLink = parseInitialDeepLink(globalThis.location?.search || "");
  if (initialLink.rejected) {
    setStatus("已忽略无效或不安全的启动跳转参数。");
  } else if (initialLink.projectId) {
    state.projectId = initialLink.projectId;
    state.taskId = initialLink.taskId;
    if (initialLink.taskId) state.chatScope = "task";
    void apiPost("/api/stream/select", { project_id: initialLink.projectId }).catch(() => {});
  }
  void (async () => {
    await refreshState();
    await refreshADE();
    await refreshGitStatus();
  })();
  setInterval(() => { void refreshState(); }, 4000);
})();

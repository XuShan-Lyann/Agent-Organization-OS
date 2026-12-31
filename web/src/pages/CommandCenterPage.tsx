// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {Activity, ArrowRight, Bell, CheckCircle2, Copy, Gauge, GitBranch, History, KeyRound, Layers3, Link2, MessageSquare, Radio, RefreshCw, ShieldCheck, Wallet} from "lucide-react";
import {useTranslation} from "react-i18next";
import {Badge} from "@/components/ui/badge";
import {Button} from "@/components/ui/button";
import {Card, CardContent, CardHeader, CardTitle} from "@/components/ui/card";
import * as Backend from "@/backend/CommandCenterBackend";
import {applyAccessTokenRotation, budgetFractions, countCascadeCancelDependents, createCoalescedRefresh, dependencyLayers, eventCursor, idempotencyAttempt, isAdminTokenRotation, mergeEvents, mergeMessages, requiresTokenRotationConfirmation, summarizeTasks, taskMatchesFilter, upsertAccessToken} from "@/lib/command-center";
import type {AccessToken, AccessTokenScope, AgentIdentity, AgentRole, Attention, Budget, Deliverables, DependencyCondition, DependencyGate, Device, DeviceDeliveries, EventBatch, Graph, HostCapabilities, LifecycleState, MCPCall, MCPCallFilter, MessageReadState, MessageType, MetricExport, NewProjectMessage, NotificationMode, Organization, Project, ProjectMessage, ProjectNotification, ProjectSnapshot, RedactionReason, Replay, RetentionCandidates, Subscription, Task, TaskFactModel, TaskState, TaskStateFilter, TraceExport, Webhook, WebhookAction, WebhookAuthMode, WebhookDelivery, Workspace, WorkspaceNotifications} from "@/lib/command-center";
import type {ConflictDiagnosticReport, KnowledgeEntry, NewTenantPolicy, Objection, OrgProposal, ProjectCapabilityReport, RecoveryEvidencePoint, RoleTemplateBundle, TaskContextNote, TenantPolicy, TenantPolicyAction, TenantPolicyEffect} from "@/lib/command-center";
import {demoDeliverables, demoMessages, demoProject, demoSnapshot, demoWorkspace} from "@/lib/command-center-demo";
import {commandCenterAppPath} from "@/lib/command-center-app";
import {attentionTaskFocusTarget, consumeAttentionTaskFocus, createProjectTaskViewLoads, reconcileProjectTaskSelection} from "@/lib/command-center-attention-navigation";
import type {AttentionTaskNavigation} from "@/lib/command-center-attention-navigation";
import {consumeNotificationProjectFocus, createWorkspaceProjectLoads, notificationProjectFocusTarget, notificationProjectUnavailable} from "@/lib/command-center-notification-navigation";
import type {NotificationProjectNavigation, WorkspaceProjectPreference} from "@/lib/command-center-notification-navigation";
import {deliveryTaskPointerForView} from "@/lib/command-center-device-navigation";
import type {DeliveryTaskPointer} from "@/lib/command-center-device-navigation";
import {IDEWorkbenchPanel} from "@/lib/command-center-ide-workbench";
import {TeamMatrixPanel} from "@/lib/command-center-team-matrix";
import {runtimeDependencyEditBase} from "@/lib/command-center-runtime-dependencies";

type Labels = (english: string, chinese: string) => string;
const selectClass = "h-11 min-w-0 max-w-full rounded-md border border-input bg-background px-3 text-base outline-none focus-visible:ring-2 focus-visible:ring-ring sm:h-9 sm:text-sm";
const formatNumber = (number: number) => new Intl.NumberFormat().format(number);
const formatTime = (seconds: number) => seconds > 0 ? new Date(seconds * 1000).toLocaleString() : "—";

function SectionNavigation<T extends string>({id, label, current, items, onChange}: {id: string; label: string; current: T; items: {value: T; label: string}[]; onChange: (value: T) => void}) {
  const onKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>, index: number) => {
    let target = -1;
    if (event.key === "ArrowRight") {target = (index + 1) % items.length;}
    else if (event.key === "ArrowLeft") {target = (index - 1 + items.length) % items.length;}
    else if (event.key === "Home") {target = 0;}
    else if (event.key === "End") {target = items.length - 1;}
    if (target < 0) {return;}
    event.preventDefault();
    const buttons = event.currentTarget.parentElement?.querySelectorAll("button");
    onChange(items[target].value);
    buttons?.[target]?.focus();
  };
  return <nav aria-label={label} className={`grid min-w-0 ${items.length === 3 ? "grid-cols-3" : "grid-cols-2"} gap-1 rounded-lg border bg-muted/50 p-1 sm:flex sm:flex-wrap`}>
    {items.map((item, index) => <button key={item.value} type="button" aria-pressed={current === item.value} aria-controls={`${id}-${item.value}`} onKeyDown={(event) => onKeyDown(event, index)} onClick={() => onChange(item.value)} className={`min-h-11 min-w-0 flex-1 rounded-md px-3 py-2 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:min-h-9 ${current === item.value ? "bg-background text-foreground shadow-sm" : "text-muted-foreground hover:bg-background/60"}`}>{item.label}</button>)}
  </nav>;
}

function scrollToWorkbenchSection(element: HTMLElement | null) {
  if (!element) {return;}
  element.focus({preventScroll: true});
  element.scrollIntoView({block: "start", behavior: window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth"});
}

export function taskGraphReturnTarget(graph: HTMLElement | null): HTMLElement | null {
  const card = graph?.querySelector<HTMLButtonElement>("button[data-task-card][aria-pressed=\"true\"]");
  return card && !card.disabled && card.getClientRects().length > 0 ? card : graph;
}

function statusText(state: TaskState, l: Labels) {
  const labels: Record<TaskState, [string, string]> = {
    draft: ["Draft", "草稿"],
    blocked: ["Blocked", "等待依赖"], ready: ["Ready", "待处理"], claimed: ["Claimed", "已认领"], running: ["Running", "处理中"],
    awaiting_review: ["Awaiting review", "待验收"], completed: ["Completed", "已完成"], rejected: ["Rejected", "已拒绝"],
    failed_retryable: ["Failed (retryable)", "失败（可重试）"], failed_terminal: ["Failed (terminal)", "失败（终态）"],
    cancel_requested: ["Cancel requested", "待取消确认"], handoff: ["Human handoff", "人工接管"], cancelled: ["Cancelled", "已取消"],
  };
  const label = labels[state];
  return label ? l(...label) : String(state);
}

function Status({state, l}: {state: TaskState; l: Labels}) {
  const color = state === "completed" ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
    : state === "running" || state === "claimed" ? "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300"
      : state === "handoff" || state === "cancel_requested" ? "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300"
        : state === "awaiting_review" || state === "failed_retryable" ? "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300"
          : state === "rejected" || state === "failed_terminal" ? "border-destructive/30 bg-destructive/10 text-destructive" : "text-muted-foreground";
  return <Badge variant="outline" className={color}>{statusText(state, l)}</Badge>;
}

const messageTypeLabels: Record<MessageType, [string, string]> = {
  "message.send": ["Message", "自然语言消息"],
  "request.help": ["Help request", "请求协助"],
  "request.tool": ["Tool request", "工具请求"],
  "proposal.replan": ["Replan", "重规划提案"],
  "observation": ["Observation", "观察记录"],
  "evidence.submit": ["Evidence", "证据提交"],
  "approval.request": ["Approval request", "审批请求"],
  "objection.raise": ["Objection", "结构化异议"],
};

const tokenScopeLabels: Record<AccessTokenScope, [string, string]> = {
  read: ["Read records", "读取记录"],
  "task.create": ["Create tasks", "创建任务"],
  "message.send": ["Send messages", "发送消息"],
};

const messagePayloadExamples: Record<Exclude<MessageType, "message.send">, string> = {
  "request.help": "{\"question\":\"What should I do next?\",\"blocking\":true}",
  "request.tool": "{\"tool\":\"runner\",\"reason\":\"Run the acceptance test\"}",
  "proposal.replan": "{\"summary\":\"Split the task\",\"changes\":[\"First slice\",\"Second slice\"]}",
  "observation": "{\"summary\":\"Observed an exit code\",\"evidence\":\"exit code 1\"}",
  "evidence.submit": "{\"summary\":\"Artifact ready\",\"evidence\":\"manual check\"}",
  "approval.request": "{\"summary\":\"Please review this change\",\"action\":\"release\",\"risk\":\"medium\"}",
  "objection.raise": "{\"decision_kind\":\"review_reject\",\"target_id\":\"task-id\",\"decision_version\":3,\"reason\":\"Why this decision is contested\",\"evidence_refs\":[\"artifact:1\"]}",
};

function messagePreview(message: ProjectMessage): string {
  if (message.text) {return message.text;}
  const payload = message.payload || {};
  for (const key of ["summary", "question", "action"]) {
    const value = payload[key];
    if (typeof value === "string" && value) {return value;}
  }
  return JSON.stringify(payload);
}

function ErrorNotice({error, l, retry}: {error: unknown; l: Labels; retry?: () => void}) {
  const code = error instanceof Backend.CommandCenterError ? error.code : "network_error";
  const status = error instanceof Backend.CommandCenterError ? error.status : 0;
  const unavailable = code === "not_mounted" || status === 503 || (status === 404 && code !== "not_found");
  const denied = status === 401 || status === 403 || code === "host_denied";
  if (code === "execution_busy") {
    return <p role="alert" className="rounded border border-amber-500/40 p-3 text-sm">{l("The execution is still running or its exit is unconfirmed. Wait or ask an operator to stop it. Confirm exit and refresh the task and control lease before retrying.", "执行仍在运行或尚未确认退出。请等待，或联系操作员停止该执行。确认退出后刷新任务版本和控制租约，再重试。")}</p>;
  }
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-4 text-sm">
      <div>
        <p className="font-medium">{unavailable ? l("Command Center API is disabled or unavailable", "Command Center 接口未启用或尚未就绪") : denied ? l("Access is unavailable for this session", "当前会话无权访问") : l("Unable to load records", "记录加载失败")}</p>
        <p className="mt-1 text-xs text-muted-foreground">{unavailable ? l("The preview remains available separately. No live records were loaded.", "你可以切换回演示工作台；当前未加载任何真实记录。") : l(`Code: ${code}`, `错误代码：${code}`)}</p>
      </div>
      {retry && <Button variant="outline" size="sm" onClick={retry}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Retry", "重试")}</Button>}
    </div>
  );
}

function TaskBudgetControl({organization, project, task, available, busy, run, l}: {
  organization: string; project: Project; task: Task; available: number; busy: boolean;
  run: (action: () => Promise<unknown>) => Promise<void>; l: Labels;
}) {
  const [value, setValue] = React.useState("");
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const delta = /^\d+$/.test(value) ? Number(value) : 0;
  const valid = Number.isSafeInteger(delta) && delta > 0 && delta <= available && Number.isSafeInteger(task.budget + delta);
  const increase = () => {
    if (!valid || busy) {return;}
    const fingerprint = JSON.stringify([organization, project.id, task.id, task.version, delta]);
    attempt.current = idempotencyAttempt("workbench-budget", project.id, fingerprint, attempt.current);
    const key = attempt.current.key;
    return run(() => Backend.increaseTaskBudget(organization, project.id, task, delta, key));
  };
  return <details className="rounded border bg-background/60 p-2 text-xs" open={task.usage >= task.budget}>
    <summary className="cursor-pointer font-medium">{l("Increase task budget", "追加任务预算")}</summary>
    <p className="my-2 text-muted-foreground">{l(`Workspace available ${formatNumber(available)}. Increasing the limit reserves funds and keeps the current task state.`, `工作区可用 ${formatNumber(available)}。追加后会预留相应额度，任务状态保持不变。`)}</p>
    <div className="flex flex-wrap items-end gap-2">
      <label className="flex min-w-0 flex-1 flex-col gap-1">{l("Additional units", "追加额度")}
        <input className={selectClass} inputMode="numeric" value={value} disabled={busy} onChange={(event) => setValue(event.target.value)} />
      </label>
      <Button type="button" size="sm" disabled={!valid || busy} onClick={increase}>{l("Confirm increase", "确认追加")}</Button>
    </div>
    {value && <p role="status" className="mt-2">{valid ? l(`New task limit ${formatNumber(task.budget + delta)}`, `追加后任务总额 ${formatNumber(task.budget + delta)}`) : l("Enter a positive whole number within the available budget.", "请输入可用额度内的正整数。")}</p>}
  </details>;
}

export function TaskIntervention({organization, project, task, graph, agents, owner, available, l, onDone, disabled}: {
  organization: string; project: Project; task: Task; graph?: Graph; agents?: AgentIdentity[]; owner: boolean; available?: number; l: Labels; onDone: () => void; disabled?: boolean;
}) {
  const activeAgents = (agents || []).filter((item) => item.active);
  const firstActiveID = activeAgents[0]?.id || "";
  const [reason, setReason] = React.useState("");
  const [targetActor, setTargetActor] = React.useState(firstActiveID);
  React.useEffect(() => {
    if (!activeAgents.some((item) => item.id === targetActor)) {
      setTargetActor(firstActiveID);
    }
  }, [activeAgents, firstActiveID, targetActor]);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const active = task.state === "claimed" || task.state === "running";
  const handoff = task.state === "handoff";
  const pendingCancel = task.state === "cancel_requested";
  const exhausted = task.usage >= task.budget;
  const retryable = task.state === "failed_retryable";
  const canRetry = retryable && !exhausted;
  const canEnd = task.state === "rejected" || retryable;
  const canReassign = !exhausted && (task.state === "ready" || active || canRetry) && activeAgents.length > 0;
  const canHarnessHandoff = (!exhausted || owner) && (task.state === "ready" || active || retryable || handoff) && activeAgents.length > 0;
  const canIncrease = owner && available !== undefined && (!handoff || Boolean(task.control_lease_id)) &&
    ["ready", "blocked", "claimed", "running", "failed_retryable", "awaiting_review", "rejected", "handoff"].includes(task.state);
  const [targetAdapterID, setTargetAdapterID] = React.useState("");
  const dependencyBase = runtimeDependencyEditBase(project, task, graph);
  const canUpdateDeps = (task.state === "ready" || task.state === "blocked") && Boolean(dependencyBase);
  const canVerify = task.state === "awaiting_review" && Boolean(task.verifier) && !(exhausted && task.verifier?.adapter_check) && task.artifact_version > 0 && Boolean(task.artifact_hash);
  // Keep edits tied to the version and edges actually read from the graph.
  // Unrelated event refreshes must not discard edits; a new version must not
  // submit an old draft under its newer optimistic version.
  const [gateDraft, setGateDraft] = React.useState<{key: string; gates: DependencyGate[]} | null>(null);
  const gates = dependencyBase && gateDraft?.key === dependencyBase.key ? gateDraft.gates : dependencyBase?.gates ?? [];
  const setGates = (update: (previous: DependencyGate[]) => DependencyGate[]) => {
    if (!dependencyBase) {return;}
    setGateDraft((previous) => ({key: dependencyBase.key, gates: update(previous?.key === dependencyBase.key ? previous.gates : dependencyBase.gates)}));
  };
  const dependencyAttempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const [newDepID, setNewDepID] = React.useState("");
  const [newDepCondition, setNewDepCondition] = React.useState<DependencyCondition>("on_completed");
  React.useEffect(() => {
    setNewDepID("");
    setNewDepCondition("on_completed");
  }, [dependencyBase?.key]);
  if (task.state === "draft") {
    return <DraftTaskPanel key={`${task.id}:${task.version}`} organization={organization} project={project} task={task} graph={graph} disabled={disabled || (project.state ?? "active") !== "active"} l={l} onDone={onDone} />;
  }
  if (disabled || (!active && !handoff && !pendingCancel && !canVerify && !canEnd && !canIncrease && !canReassign && !canUpdateDeps && !canHarnessHandoff)) {return null;}
  const candidateDeps = (graph?.tasks || []).filter((candidate) => candidate.id !== task.id && candidate.state !== "draft" && !gates.some((g) => g.depends_on === candidate.id));
  const selectedDepID = candidateDeps.some((candidate) => candidate.id === newDepID) ? newDepID : (candidateDeps[0]?.id || "");
  const cascadeCancelCount = graph && (active || pendingCancel || canEnd) ? countCascadeCancelDependents(task.id, graph) : 0;
  const key = (kind: string) => `workbench-task:${project.id}:${task.id}:${task.version}:${kind}:${globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random()}`}`;
  const run = async (action: () => Promise<unknown>) => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {await action(); onDone();} catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const saveDependencies = () => {
    if (!canUpdateDeps || !dependencyBase || pending.current || disabled) {return;}
    const fingerprint = JSON.stringify([dependencyBase.key, gates]);
    dependencyAttempt.current = idempotencyAttempt("workbench-deps", project.id, fingerprint, dependencyAttempt.current);
    const operationID = dependencyAttempt.current.key;
    return run(() => Backend.updateTaskDependencies(organization, project.id, task.id, task.version, gates, operationID));
  };
  return <div className="space-y-2 rounded-md border border-violet-500/30 bg-violet-500/5 p-3">
    <p className="text-[11px] leading-snug text-muted-foreground">{exhausted ? l("Task budget exhausted. An owner can add funds. A handoff keeps the same budget.", "任务预算已耗尽。所有者可追加额度，交接会保留原预算。") : task.state === "rejected" ? l("Cancelling ends the task and applies its dependency rules.", "取消后任务将终止，下游按各自的依赖条件处理。") : canVerify && !active && !handoff && !pendingCancel ? l("Run the independent verifier before human approval. Verification records are immutable per artifact version and hash.", "人工审批通过前须先执行独立验收器。验收记录按成果版本与哈希不可变留存。") : canRetry && !active ? l("Task failed within its idempotent retry limit; retry or reassign back to ready without re-reserving budget.", "任务处于幂等可重试失败状态，可在不重复预扣预算的前提下重试或转派回待处理。") : l("Human control is exclusive: automatic transitions stay blocked until the same account releases the lease with a recorded reason.", "人工接管具有独占性：在同一账号记录原因并释放租约前，自动控制保持阻断。")}</p>
    {canIncrease && <TaskBudgetControl key={JSON.stringify([organization, project.id, task.id, task.version])} organization={organization} project={project} task={task} available={available} busy={busy} run={run} l={l} />}
    {(active || handoff || canReassign || canHarnessHandoff) && <input className={selectClass} value={reason} maxLength={1000} disabled={busy} onChange={(event) => setReason(event.target.value)} aria-label={l("Intervention reason", "接管或转派原因")} placeholder={l("Reason for this intervention or reassignment", "填写本次接管、交还或转派原因")} />}
    {(canReassign || canHarnessHandoff) && <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Target identity", "目标身份")}<select className={selectClass} value={targetActor} disabled={busy} onChange={(event) => setTargetActor(event.target.value)}>{activeAgents.map((agent) => <option key={agent.id} value={agent.id}>{agent.name} ({agent.id})</option>)}</select></label>}
    <div className="flex flex-wrap gap-2">
      {active && <Button size="sm" variant="outline" disabled={busy || !reason.trim()} onClick={() => run(() => Backend.takeControl(organization, project.id, task.id, task.version, reason, key("take")))}>{l("Take control", "人工接管")}</Button>}
      {active && <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Backend.requestCancel(organization, project.id, task.id, task.version, key("cancel-request")))}>{l("Request cancellation", "请求取消")}</Button>}
      {handoff && <Button size="sm" variant="outline" disabled={busy || !reason.trim() || !task.control_lease_id} onClick={() => run(() => Backend.releaseControl(organization, project.id, task.id, task.version, task.control_lease_id || "", reason, key("release")))}>{l("Release control", "交还控制")}</Button>}
      {pendingCancel && <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Backend.forceCancel(organization, project.id, task.id, task.version, key("force-cancel")))}>{l("Force cancel", "强制取消")}</Button>}
      {canVerify && <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Backend.verifyTask(organization, project.id, task.id, task.version, task.artifact_version, task.artifact_hash || "", key("verify")))}>{l("Run verifier", "执行独立验收")}</Button>}
      {canEnd && <details className="text-xs"><summary className="cursor-pointer py-2">{l("Cancel task", "取消任务")}</summary>
        <Button type="button" size="sm" variant="destructive" disabled={busy} onClick={() => run(() => Backend.forceCancel(organization, project.id, task.id, task.version, key("cancel")))}>{l("Confirm cancellation", "确认取消任务")}</Button>
      </details>}
      {canRetry && <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Backend.retryTask(organization, project.id, task.id, task.version, key("retry")))}>{l("Retry task", "重试任务")}</Button>}
      {canReassign && <Button size="sm" variant="outline" disabled={busy || !reason.trim() || !targetActor} onClick={() => run(() => Backend.reassignTask(organization, project.id, task.id, task.version, targetActor, reason, key("reassign")))}>{l("Reassign", "人工转派")}</Button>}
      {active && !exhausted && <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => Backend.deferTaskOnQuota(organization, project.id, task.id, task.version, reason.trim() || "quota exhausted", key("defer-quota")))}>{l("Defer on quota", "按配额退回就绪")}</Button>}
    </div>
    {canUpdateDeps && <details className="rounded border bg-background/60 p-2 text-xs">
      <summary className="cursor-pointer font-medium">{l("Runtime dependencies", "运行期依赖调整")}</summary>
      <div className="mt-2 space-y-2">
        <p className="text-[11px] text-muted-foreground">{l("Replace prerequisite gates for this unassigned ready/blocked task. Pre-write cycle detection and gate satisfiability are enforced by the platform.", "调整未认领且处于 ready/blocked 状态的任务依赖。平台会在写入前校验 DAG 无环并重算阻塞状态。")}</p>
        {gates.length > 0 ? <div className="space-y-1">{gates.map((gate) => <div key={gate.depends_on} className="flex flex-wrap items-center justify-between gap-2 rounded border px-2 py-1 text-[11px]">
          <span className="font-mono">{gate.depends_on} · {gate.condition}</span>
          <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => setGates((prev) => prev.filter((item) => item.depends_on !== gate.depends_on))}>{l("Remove", "移除")}</Button>
        </div>)}</div> : <p className="text-[11px] text-muted-foreground">{l("No prerequisite gates.", "当前无前置依赖。")}</p>}
        {candidateDeps.length > 0 && <div className="flex flex-wrap items-end gap-2">
          <label className="flex min-w-0 flex-1 flex-col gap-1 text-[11px] text-muted-foreground">{l("Prerequisite task", "前置任务")}<select className={selectClass} value={selectedDepID} disabled={busy} onChange={(event) => setNewDepID(event.target.value)}>{candidateDeps.map((candidate) => <option key={candidate.id} value={candidate.id}>{candidate.id} · {candidate.title}</option>)}</select></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Gate condition", "条件门")}<select className={selectClass} value={newDepCondition} disabled={busy} onChange={(event) => setNewDepCondition(event.target.value as DependencyCondition)}><option value="on_completed">on_completed</option><option value="on_failed_terminal">on_failed_terminal</option><option value="on_cancelled">on_cancelled</option><option value="on_any_terminal">on_any_terminal</option></select></label>
          <Button type="button" size="sm" variant="outline" disabled={busy || !selectedDepID} onClick={() => {if (selectedDepID) {setGates((prev) => [...prev, {depends_on: selectedDepID, condition: newDepCondition}]);}}}>{l("Add gate", "添加依赖")}</Button>
        </div>}
        <Button type="button" size="sm" variant="outline" disabled={busy} onClick={saveDependencies}>{l("Update dependencies", "保存运行期依赖")}</Button>
      </div>
    </details>}
    {canHarnessHandoff && <details className="rounded border bg-background/60 p-2 text-xs">
      <summary className="cursor-pointer font-medium">{l("Cross-harness execution handoff", "跨 Harness 执行交接")}</summary>
      <div className="mt-2 space-y-2">
        <p className="text-[11px] text-muted-foreground">{l("Wait for the old execution to finish or ask an operator to stop it with ccctl execution-cancel. Confirm exit, refresh the task and control lease, then hand off. The checkpoint contains objective references only.", "等待旧执行结束，或由操作员通过 ccctl execution-cancel 停止该执行。确认退出后刷新任务版本和控制租约，再交接。交接检查点仅保留客观引用。")}</p>
        <div className="grid gap-2 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Target harness adapter ID", "目标 Harness 适配器 ID")}<input className={selectClass} value={targetAdapterID} maxLength={100} disabled={busy} onChange={(event) => setTargetAdapterID(event.target.value)} placeholder="adapter-b" /></label>
          <div className="flex items-end">
            <Button type="button" size="sm" variant="outline" disabled={busy || !targetActor || !targetAdapterID.trim() || !reason.trim()} onClick={() => run(() => Backend.handoffExecution(organization, project.id, task.id, {version: task.version, target_actor: targetActor, target_adapter_id: targetAdapterID.trim(), reason: reason.trim(), control_lease_id: handoff ? task.control_lease_id : undefined}, key("harness-handoff")))}>{l("Execute harness handoff", "执行跨 Harness 交接")}</Button>
          </div>
        </div>
      </div>
    </details>}
    {cascadeCancelCount > 0 && <p role="note" className="rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-[11px] font-medium text-amber-800 dark:text-amber-200">{l(`Irreversible: cancelling this task will cascade-cancel ${formatNumber(cascadeCancelCount)} blocked downstream ${cascadeCancelCount === 1 ? "task" : "tasks"} whose dependency gates cannot be satisfied.`, `不可逆操作：取消此任务将级联取消 ${formatNumber(cascadeCancelCount)} 个依赖条件无法再满足的等待下游任务。`)}</p>}
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

const objectionStatusLabels: Record<Objection["status"], [string, string]> = {
  pending: ["Pending", "待处置"], accepted: ["Accepted", "已采纳"], rejected: ["Rejected", "已驳回"],
};

// ADR-0038 M2 + M3: task-scoped objections and promoted context notes. Both
// sections are read-only unless the human holds a disposition/operator role.
export function TaskObjectionsAndContext({organization, project, task, canDispose, l, onDone}: {
  organization: string; project: Project; task: Task; canDispose: boolean; l: Labels; onDone: () => void;
}) {
  const [objections, setObjections] = React.useState<Objection[]>([]);
  const [notes, setNotes] = React.useState<TaskContextNote[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [busy, setBusy] = React.useState(false);
  const [reasons, setReasons] = React.useState<Record<string, string>>({});
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true); setError(null);
    return Promise.all([Backend.listObjections(organization, project.id, task.id, signal), Backend.listContextNotes(organization, project.id, task.id, signal)])
      .then(([items, contextNotes]) => {if (!signal?.aborted) {setObjections(items); setNotes(contextNotes); setLoading(false);}})
      .catch((err) => {if (!signal?.aborted) {setError(err); setLoading(false);}});
  }, [organization, project.id, task.id]);
  React.useEffect(() => {const controller = new AbortController(); void load(controller.signal); return () => controller.abort();}, [load]);
  const dispose = async (objection: Objection, status: "accepted" | "rejected") => {
    if (busy || !canDispose || objection.status !== "pending") {return;}
    const reason = (reasons[objection.message_id] ?? "").trim() || (status === "accepted" ? "Human accepted the objection" : "Human rejected the objection");
    setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify([organization, project.id, task.id, objection.message_id, objection.disposition_version, status, reason]);
      attempt.current = idempotencyAttempt("workbench-objection", task.id, fingerprint, attempt.current);
      await Backend.disposeObjection(organization, project.id, task.id, objection.message_id, objection.disposition_version, status, reason, attempt.current.key);
      attempt.current = null;
      await load(); onDone();
    } catch (failure) {setError(failure);} finally {setBusy(false);}
  };
  if (loading) {return <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading objections and task context notes…", "正在加载异议与任务上下文注记…")}</p>;}
  return <div className="space-y-2">
    {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => void load()} />}
    <details className="rounded border bg-background/60 p-2 text-xs" open={objections.some((item) => item.status === "pending")}>
      <summary className="cursor-pointer font-medium">{l(`Objections (${objections.length})`, `结构化异议（${objections.length}）`)}</summary>
      <p className="my-2 text-muted-foreground">{l("An objection binds the decision version it contests and never blocks, reverts or changes that decision. Accepting it also changes nothing by itself.", "异议只绑定其质疑的决定版本，不会阻塞、撤销或改写原决定；采纳异议本身也不改变任务。")}</p>
      {objections.length === 0 ? <p className="text-muted-foreground">{l("No objections for this task.", "此任务暂无异议。")}</p> : <div className="space-y-2">{objections.map((objection) => <div key={objection.message_id} className="space-y-1 rounded border p-2">
        <div className="flex flex-wrap items-center gap-2">{!objection.redacted && <Badge variant="outline">{objection.decision_kind}</Badge>}<Badge variant={objection.status === "pending" ? "secondary" : objection.status === "accepted" ? "default" : "destructive"}>{l(...objectionStatusLabels[objection.status])}</Badge><span className="font-mono text-[10px] text-muted-foreground">{!objection.redacted && `v${objection.decision_version} · `}#{objection.message_sequence}</span></div>
        {objection.redacted ? <p className="text-muted-foreground">{l("Source message redacted.", "来源消息已脱敏。")}</p> : <><p className="break-words">{objection.reason}</p><p className="break-all text-[10px] text-muted-foreground">{l("Evidence", "证据")}: {objection.evidence_refs.join(", ")}</p></>}
        {objection.status !== "pending" && <p className="text-[10px] text-muted-foreground">{objection.decided_by}: {objection.decision_reason}</p>}
        {canDispose && objection.status === "pending" && <div className="flex flex-wrap items-center gap-1 pt-1">
          <input aria-label={l("Disposition reason", "处置理由")} className={selectClass + " min-w-0 flex-1"} value={reasons[objection.message_id] ?? ""} maxLength={300} disabled={busy} onChange={(event) => setReasons((prev) => ({...prev, [objection.message_id]: event.target.value}))} placeholder={l("Disposition rationale", "处置理由")} />
          <Button size="sm" type="button" disabled={busy} onClick={() => void dispose(objection, "accepted")}>{l("Accept", "采纳")}</Button>
          <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void dispose(objection, "rejected")}>{l("Reject", "驳回")}</Button>
        </div>}
      </div>)}</div>}
    </details>
    <details className="rounded border bg-background/60 p-2 text-xs" open={notes.length > 0}>
      <summary className="cursor-pointer font-medium">{l(`Task context notes (${notes.length})`, `任务上下文注记（${notes.length}）`)}</summary>
      <p className="my-2 text-muted-foreground">{l("Chat messages never enter execution context automatically. Only an operator or owner can promote one task-scoped message; promoted notes are redacted, immutable and do not change permissions, budget or the verifier.", "群聊与任务消息不会自动进入执行上下文；仅操作员或所有者可将任务消息晋升为脱敏、不可变的上下文注记，且不会改变权限、预算或验收器。")}</p>
      {notes.length === 0 ? <p className="text-muted-foreground">{l("No promoted context notes.", "暂无已晋升的上下文注记。")}</p> : <div className="space-y-2">{notes.map((note) => <div key={note.id} className="space-y-1 rounded border p-2">
        <div className="flex flex-wrap items-center gap-2"><span className="font-mono text-[10px] text-muted-foreground">#{note.message_version} · {note.promoted_by}</span>{note.redacted_at && <Badge variant="outline">{l("Redacted", "已脱敏")}</Badge>}{note.truncated && <Badge variant="outline">{l("Truncated", "已截断")}</Badge>}</div>
        {note.redacted_at ? <p className="text-muted-foreground">{l("The source message was redacted; this note was cleared.", "来源消息已脱敏，此注记内容已清除。")}</p> : <p className="whitespace-pre-wrap break-words">{note.content}</p>}
      </div>)}</div>}
    </details>
  </div>;
}

const knowledgeStatusLabels: Record<KnowledgeEntry["status"], [string, string]> = {
  draft: ["Draft", "草稿"], published: ["Published", "已发布"], rejected: ["Rejected", "已驳回"], deprecated: ["Deprecated", "已废止"], revoked: ["Revoked", "已撤销"],
};

// ADR-0038 M4: versioned workspace knowledge. Only a human owner/reviewer can
// publish, deprecate or redact-revoke; nothing here edits prompts or policy.
export function KnowledgePanel({organization, workspace, canReview, l}: {organization: string; workspace: Workspace; canReview: boolean; l: Labels}) {
  const canDecide = canReview && (workspace.state ?? "active") === "active";
  const canRedact = workspace.role === "owner";
  const privacyAttempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const [entries, setEntries] = React.useState<KnowledgeEntry[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [busy, setBusy] = React.useState(false);
  const [reasons, setReasons] = React.useState<Record<string, string>>({});
  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true); setError(null);
    return Backend.listKnowledge(organization, workspace.id, signal)
      .then((items) => {if (!signal?.aborted) {setEntries(items); setLoading(false);}})
      .catch((err) => {if (!signal?.aborted) {setError(err); setLoading(false);}});
  }, [organization, workspace.id]);
  React.useEffect(() => {const controller = new AbortController(); void load(controller.signal); return () => controller.abort();}, [load]);
  const act = async (entry: KnowledgeEntry, action: "approve" | "reject" | "deprecate" | "revoke") => {
    if (busy || !canDecide || entry.redacted_at) {return;}
    const reason = (reasons[entry.id] ?? "").trim() || `Human ${action} knowledge entry`;
    setBusy(true); setError(null);
    try {
      const key = idempotencyAttempt("workbench-knowledge", workspace.id, JSON.stringify([entry.id, entry.version, action, reason])).key;
      if (action === "approve" || action === "reject") {await Backend.decideKnowledgeEntry(organization, workspace.id, entry.id, entry.version, action === "approve", reason, key);}
      else if (action === "deprecate") {await Backend.deprecateKnowledgeEntry(organization, workspace.id, entry.id, entry.version, reason, key);}
      else {await Backend.revokeKnowledgeEntry(organization, workspace.id, entry.id, entry.version, reason, key);}
      await load();
    } catch (failure) {setError(failure);} finally {setBusy(false);}
  };
  const redact = async (entry: KnowledgeEntry) => {
    if (busy || !canRedact || entry.redacted_at || entry.status === "revoked") {return;}
    if (!window.confirm(l("Permanently clear this entry and all copies in its stored versions and command receipts? The original decision status will be kept.", "永久清除此条目、历史版本及命令回执中的内容？原审批状态仍会保留。"))) {return;}
    setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify([organization, workspace.id, entry.id, entry.version, "privacy"]);
      privacyAttempt.current = idempotencyAttempt("workbench-knowledge-redact", workspace.id, fingerprint, privacyAttempt.current);
      await Backend.redactKnowledgeEntry(organization, workspace.id, entry.id, entry.version, "privacy", privacyAttempt.current.key);
      privacyAttempt.current = null;
      await load();
    } catch (failure) {setError(failure);} finally {setBusy(false);}
  };
  return <div className="min-w-0 space-y-2">
    <h4 className="text-xs font-medium">{l("Knowledge entries", "知识库条目")}</h4>
    <p className="text-[11px] text-muted-foreground">{l("Agents may only submit redacted draft proposals with objective evidence. A human owner or reviewer publishes a read-only version; published entries are never injected into prompts automatically.", "Agent 只能提交脱敏并绑定客观证据的草稿；由人工所有者或评审发布只读版本，已发布条目绝不会自动写入提示词。")}</p>
    {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => void load()} />}
    {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading knowledge entries…", "正在加载知识库条目…")}</p> : entries.length === 0 ? <p className="text-xs text-muted-foreground">{l("No knowledge entries in this workspace.", "当前工作区尚无知识库条目。")}</p> : <div className="min-w-0 space-y-2">{entries.map((entry) => <div key={entry.id} className="min-w-0 space-y-1 rounded-md border p-2.5 text-xs">
      <div className="flex flex-wrap items-center gap-2"><span className="break-all font-mono font-medium">{entry.id}</span><Badge variant="outline">{entry.kind}</Badge><Badge variant={entry.status === "published" ? "default" : entry.status === "rejected" || entry.status === "revoked" ? "destructive" : "secondary"}>{l(...knowledgeStatusLabels[entry.status])}</Badge><span className="text-[10px] text-muted-foreground">v{entry.version}{entry.published_version ? ` · ${l("published", "发布版")} v${entry.published_version}` : ""}</span></div>
      {entry.redacted_at ? <p className="text-muted-foreground"><Badge variant="outline">{l("Privacy redacted", "隐私脱敏")}</Badge> {l("Content cleared; original status retained.", "内容已清除，保留原状态。")}</p> : entry.title ? <p className="break-words font-medium">{entry.title}</p> : <p className="text-muted-foreground">{l("Content revoked and cleared.", "内容已撤销并清除。")}</p>}
      {entry.content && <p className="whitespace-pre-wrap break-words text-[11px]">{entry.content}</p>}
      {entry.evidence_refs.length > 0 && <p className="break-all text-[10px] text-muted-foreground">{l("Evidence", "证据")}: {entry.evidence_refs.join(", ")} · {entry.proposed_by}</p>}
      {entry.status !== "draft" && entry.decided_by && <p className="text-[10px] text-muted-foreground">{entry.decided_by}: {entry.decision_reason}</p>}
      {canDecide && !entry.redacted_at && (entry.status === "draft" || entry.status === "published" || entry.status === "deprecated") && <div className="flex min-w-0 flex-wrap items-center gap-1 pt-1">
        <input aria-label={l("Decision reason", "审批理由")} className={selectClass + " min-w-0 flex-1"} value={reasons[entry.id] ?? ""} maxLength={300} disabled={busy} onChange={(event) => setReasons((prev) => ({...prev, [entry.id]: event.target.value}))} placeholder={l("Decision rationale", "审批或处置理由")} />
        {entry.status === "draft" && <><Button size="sm" type="button" disabled={busy} onClick={() => void act(entry, "approve")}>{l("Publish", "批准发布")}</Button><Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void act(entry, "reject")}>{l("Reject", "驳回")}</Button></>}
        {entry.status === "published" && <><Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void act(entry, "deprecate")}>{l("Deprecate", "废止")}</Button><Button size="sm" type="button" variant="destructive" disabled={busy} onClick={() => void act(entry, "revoke")}>{l("Revoke", "撤销并清除")}</Button></>}
        {entry.status === "deprecated" && <Button size="sm" type="button" variant="destructive" disabled={busy} onClick={() => void act(entry, "revoke")}>{l("Revoke", "撤销并清除")}</Button>}
      </div>}
      {canRedact && !entry.redacted_at && entry.status !== "revoked" && <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void redact(entry)}>{l("Privacy redact", "隐私脱敏（保留原状态）")}</Button>}
    </div>)}</div>}
  </div>;
}

function BudgetPanel({budget, l}: {budget: Budget; l: Labels}) {
  const fractions = budgetFractions(budget);
  return <Card>
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><Wallet aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("Workspace budget", "工作区预算")}</CardTitle></CardHeader>
    <CardContent>
      <div className="flex min-w-0 flex-wrap items-baseline justify-between gap-2"><span className="min-w-0 break-all text-2xl font-semibold tabular-nums">{formatNumber(budget.available)}</span><span className="break-all text-xs text-muted-foreground">/ {formatNumber(budget.limit)}</span></div>
      <p className="mb-4 mt-1 text-xs text-muted-foreground">{l("Available synthetic units", "剩余模拟额度")}</p>
      <div className="flex h-2.5 overflow-hidden rounded-full bg-muted" role="img" aria-label={l(`Spent ${budget.spent}, reserved ${budget.reserved}, available ${budget.available}`, `已消耗 ${budget.spent}，已预留 ${budget.reserved}，可用 ${budget.available}`)}>
        <div className="bg-emerald-500" style={{width: `${fractions.spent}%`}} /><div className="bg-blue-500" style={{width: `${fractions.reserved}%`}} />
      </div>
      <div className="mt-4 space-y-2.5 text-xs">
        {[[l("Spent", "已消耗"), budget.spent, "bg-emerald-500"], [l("Reserved", "已预留"), budget.reserved, "bg-blue-500"], [l("Available", "可用"), budget.available, "bg-muted-foreground"]].map(([label, value, color]) => <div key={String(label)} className="flex items-center justify-between gap-2"><span className="flex items-center gap-2 text-muted-foreground"><span className={`h-2 w-2 rounded-sm ${color}`} />{label}</span><span className="font-medium tabular-nums">{formatNumber(Number(value))}</span></div>)}
      </div>
    </CardContent>
  </Card>;
}

const redactionReasonLabels: Record<RedactionReason, [string, string]> = {
  privacy: ["Personal information", "个人隐私"], confidential: ["Confidential content", "机密信息"], inappropriate: ["Inappropriate content", "不当内容"], retention: ["Retention review", "保留期限复核"],
};

type RedactAction = (id: string, reason: RedactionReason, key: string) => Promise<unknown>;

function MessageRedactionControl({id, sequence, retentionOnly, onRedact, l}: {id: string; sequence: number; retentionOnly?: boolean; onRedact: RedactAction; l: Labels}) {
  const [confirming, setConfirming] = React.useState(false);
  const [reason, setReason] = React.useState<RedactionReason>(retentionOnly ? "retention" : "privacy");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const submit = async () => {
    if (pending.current || !confirming) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      attempt.current = idempotencyAttempt("workbench-redact", id, reason, attempt.current);
      await onRedact(id, reason, attempt.current.key);
      setConfirming(false); attempt.current = null;
    } catch (failure) {setError(failure);} finally {pending.current = false; setBusy(false);}
  };
  if (!confirming) {return <Button size="sm" variant="outline" onClick={() => {setConfirming(true); setError(null);}}>{l("Review redaction", "复核脱敏")}</Button>;}
  return <div className="mt-2 space-y-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-2">
    <p className="text-xs">{l(`Remove the body of message #${sequence}? This cannot be undone in the application; attribution, reason and audit history remain.`, `移除消息 #${sequence} 的正文？应用内无法撤销；作者、原因和审计记录仍会保留。`)}</p>
    {!retentionOnly && <select className={selectClass} aria-label={l("Redaction reason", "脱敏原因")} value={reason} disabled={busy} onChange={(event) => setReason(event.target.value as RedactionReason)}>{(["privacy", "confidential", "inappropriate"] as RedactionReason[]).map((kind) => <option key={kind} value={kind}>{l(...redactionReasonLabels[kind])}</option>)}</select>}
    <div className="flex flex-wrap gap-2"><Button size="sm" variant="destructive" disabled={busy} onClick={() => void submit()}>{l("Confirm redaction", "确认脱敏")}</Button><Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirming(false)}>{l("Cancel", "取消")}</Button></div>
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

function PromoteContextControl({message, onPromote, l}: {message: ProjectMessage; onPromote: (message: ProjectMessage, key: string) => Promise<void>; l: Labels}) {
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const promote = async () => {
    if (busy) {return;}
    setBusy(true); setError(null);
    try {
      attempt.current = idempotencyAttempt("workbench-context", message.message_id, JSON.stringify([message.message_id, message.sequence]), attempt.current);
      await onPromote(message, attempt.current.key);
      attempt.current = null;
    } catch (failure) {setError(failure);} finally {setBusy(false);}
  };
  return <div className="space-y-1">
    <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void promote()}>{l("Promote to task context", "晋升为任务上下文注记")}</Button>
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

function MessagesPanel({messages, tasks, canWrite, onSend, onRedact, onPromote, loadError, readControls, readCursor, l}: {
  messages: ProjectMessage[]; tasks: Task[]; canWrite: boolean; onSend: (value: NewProjectMessage, key: string) => Promise<unknown>; onRedact?: RedactAction; onPromote?: (message: ProjectMessage, key: string) => Promise<void>; loadError?: unknown; readControls?: React.ReactNode; readCursor?: number; l: Labels;
}) {
  const [type, setType] = React.useState<MessageType>("message.send");
  const [taskID, setTaskID] = React.useState("");
  const [text, setText] = React.useState("");
  const [payload, setPayload] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const structured = type !== "message.send";
  const submit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current) {return;}
    let parsed: Record<string, unknown> | undefined;
    if (structured) {
      try {
        const candidate = JSON.parse(payload);
        if (!candidate || typeof candidate !== "object" || Array.isArray(candidate)) {throw new Error("payload must be an object");}
        parsed = candidate as Record<string, unknown>;
      } catch {
        setError(new Error("payload_json"));
        return;
      }
    }
    pending.current = true; setBusy(true); setError(null);
    try {
      const value: NewProjectMessage = {message_type: type, task_id: taskID || undefined, text: structured ? undefined : text.trim(), payload: parsed};
      attempt.current = idempotencyAttempt("workbench-message", taskID || "project", JSON.stringify(value), attempt.current);
      await onSend(value, attempt.current.key);
      attempt.current = null;
      setText(""); setPayload("");
    } catch (reason) {
      setError(reason);
    } finally {
      pending.current = false; setBusy(false);
    }
  };
  const taskName = (id?: string) => id ? tasks.find((task) => task.id === id)?.title || id : l("Project", "项目");
  return <Card>
    <CardHeader className="pb-3">
      <CardTitle className="flex items-center gap-2 text-sm"><MessageSquare className="h-4 w-4 text-muted-foreground" />{l("Structured collaboration", "结构化协作消息")}</CardTitle>
      <p className="text-xs text-muted-foreground">{l("Natural-language notes and structured requests share an ordered audit log. An owner may redact a body, but the record remains. Messages do not change task state, budget, permissions or approval status.", "自然语言记录与结构化请求共享有序审计日志。所有者可以脱敏正文，但记录仍保留；消息不会改变任务状态、预算、权限或审批结果。")}</p>
    </CardHeader>
    <CardContent>
      {canWrite && <form className="mb-4 space-y-2 rounded-md border bg-muted/30 p-3" onSubmit={submit}>
        <div className="grid gap-2 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Message type", "消息类型")}
            <select className={selectClass} value={type} disabled={busy} onChange={(event) => {setType(event.target.value as MessageType); setPayload("");}}>
              {(Object.keys(messageTypeLabels) as MessageType[]).map((kind) => <option value={kind} key={kind}>{l(...messageTypeLabels[kind])}</option>)}
            </select>
          </label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Scope", "关联范围")}
            <select className={selectClass} value={taskID} disabled={busy} onChange={(event) => setTaskID(event.target.value)}>
              <option value="">{l("Whole project", "整个项目")}</option>
              {tasks.map((task) => <option value={task.id} key={task.id}>{task.title}</option>)}
            </select>
          </label>
        </div>
        {structured
          ? <textarea className="min-h-20 w-full rounded-md border border-input bg-background p-2 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring" value={payload} maxLength={8192} disabled={busy} onChange={(event) => setPayload(event.target.value)} placeholder={messagePayloadExamples[type as Exclude<MessageType, "message.send">]} aria-label={l("Structured payload JSON", "结构化 JSON 内容")} />
          : <textarea className="min-h-20 w-full rounded-md border border-input bg-background p-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring" value={text} maxLength={4000} disabled={busy} onChange={(event) => setText(event.target.value)} placeholder={l("Write a note for the team…", "写下给团队的说明…")} aria-label={l("Message text", "消息内容")} />}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-[11px] text-muted-foreground">{structured ? l("The server validates the payload schema and rejects unknown fields.", "服务端会校验 payload schema，并拒绝未知字段。") : l("Text messages are untrusted input, never commands.", "自然语言内容是不可信输入，不会作为命令执行。")}</p>
          <Button size="sm" type="submit" disabled={busy || (structured ? !payload.trim() : !text.trim())}>{l("Send note", "发送消息")}</Button>
        </div>
      </form>}
      {!canWrite && <p className="mb-4 rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">{l("Your workspace role can read messages but cannot write them.", "当前工作区角色可读取消息，但没有写入权限。")}</p>}
      {Boolean(error) && <ErrorNotice error={error} l={l} />}
      {Boolean(loadError) && <ErrorNotice error={loadError} l={l} />}
      {readControls}
      {messages.length === 0 ? <p className="py-6 text-sm text-muted-foreground">{l("No messages yet.", "暂无协作消息。")}</p> : <div className="max-h-[420px] overflow-y-auto rounded-md border">
        {[...messages].reverse().map((message) => <div key={message.message_id} className="border-b px-3 py-3 last:border-b-0">
          {readCursor !== undefined && message.sequence > readCursor && <Badge variant="secondary" className="mb-1 text-[10px]">{l("Unread", "未读")}</Badge>}
          <div className="flex flex-wrap items-center gap-2"><Badge variant="outline" className="text-[10px]">{l(...messageTypeLabels[message.message_type])}</Badge><span className="font-mono text-[10px] text-muted-foreground">#{message.sequence}</span><span className="text-[11px] text-muted-foreground">{taskName(message.task_id)} · {message.actor.type === "human" ? l("Human", "人工") : l("Agent", "Agent")}: {message.actor.id}</span><span className="ml-auto text-[10px] text-muted-foreground">{formatTime(message.created_at)}</span></div>
          {message.redacted_at ? <div className="mt-2 space-y-1 rounded-md border bg-muted/30 p-2 text-xs"><Badge variant="outline">{l("Redacted", "已脱敏")}</Badge><p className="text-muted-foreground">{message.redaction_reason && l(...redactionReasonLabels[message.redaction_reason])} · {message.redacted_by} · {formatTime(message.redacted_at)}</p></div> : <>
            <p className="mt-2 whitespace-pre-wrap break-words text-sm">{messagePreview(message)}</p>
            {!message.text && message.payload && <p className="mt-1 break-all font-mono text-[10px] text-muted-foreground">{JSON.stringify(message.payload)}</p>}
            {onRedact && <div className="mt-2"><MessageRedactionControl id={message.message_id} sequence={message.sequence} onRedact={onRedact} l={l} /></div>}
            {onPromote && message.task_id && <div className="mt-2"><PromoteContextControl message={message} onPromote={onPromote} l={l} /></div>}
          </>}
        </div>)}
      </div>}
    </CardContent>
  </Card>;
}

function lifecycleBadge(state: LifecycleState | undefined, l: Labels) {
  const value = state ?? "active";
  const labels: Record<LifecycleState, [string, string]> = {
    active: ["Active", "运行中"],
    paused: ["Paused", "已暂停"],
    archived: ["Archived", "已归档"],
    cancelled: ["Cancelled", "已取消"],
  };
  const style = value === "active" ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300"
    : value === "paused" ? "border-amber-500/30 text-amber-700 dark:text-amber-300"
      : value === "cancelled" ? "border-destructive/30 text-destructive" : "text-muted-foreground";
  return <Badge variant="outline" className={style}>{l(...labels[value])}</Badge>;
}

function LifecycleControls({title, description, archiveNotice, state, version, canManage, onTransition, l}: {
  title: string; description: string; archiveNotice?: string; state?: LifecycleState; version?: number; canManage: boolean;
  onTransition: (action: Backend.LifecycleAction, currentVersion: number, key: string) => Promise<void>; l: Labels;
}) {
  const [confirming, setConfirming] = React.useState<"archive" | "cancel" | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  if (!state || !version) {return null;}
  const terminal = state === "archived" || state === "cancelled";
  const run = async (action: Backend.LifecycleAction) => {
    if (pending.current || !canManage || terminal) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify({title, action, version});
      attempt.current = idempotencyAttempt("workbench-lifecycle", action, fingerprint, attempt.current);
      await onTransition(action, version, attempt.current.key);
      attempt.current = null;
      setConfirming(null);
    } catch (reason) {
      setError(reason);
    } finally {
      pending.current = false; setBusy(false);
    }
  };
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle className="text-sm">{title}</CardTitle>
        <div className="flex items-center gap-2">{lifecycleBadge(state, l)}<span className="font-mono text-[11px] text-muted-foreground">v{version}</span></div>
      </div>
      <p className="text-xs text-muted-foreground">{description}</p>
    </CardHeader>
    <CardContent className="space-y-3">
      {terminal
        ? <p className="text-xs text-muted-foreground">{l("Terminal lifecycle state: records remain readable, and new writes are blocked.", "已进入终态：历史记录保持只读，新的写入操作已阻止。")}</p>
        : canManage && <div className="flex flex-wrap gap-2">
          {state === "active" && <Button size="sm" variant="outline" disabled={busy} onClick={() => void run("pause")}>{l("Pause", "暂停")}</Button>}
          {state === "paused" && <Button size="sm" variant="outline" disabled={busy} onClick={() => void run("resume")}>{l("Resume", "恢复")}</Button>}
          <Button size="sm" variant="outline" disabled={busy} onClick={() => {setConfirming("archive"); setError(null);}}>{l("Archive", "归档")}</Button>
          <Button size="sm" variant="destructive" disabled={busy} onClick={() => {setConfirming("cancel"); setError(null);}}>{l("Cancel", "取消")}</Button>
        </div>}
      {confirming && !terminal && <div className="space-y-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3">
        <p className="text-xs">{confirming === "archive"
          ? (archiveNotice ?? l("Archiving is terminal and requires no active tasks. Records stay read-only.", "归档为终态且要求无在途任务；归档后记录仅只读。"))
          : l("Cancelling is terminal: open tasks are cancelled, budget reservations released, and running executions stopped while keeping audit history.", "取消为终态：将级联取消未结束任务、释放预留预算并停止运行中的执行，同时保留审计记录。")}</p>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant={confirming === "cancel" ? "destructive" : "default"} disabled={busy} onClick={() => void run(confirming)}>{confirming === "archive" ? l("Confirm archive", "确认归档") : l("Confirm cancel", "确认取消")}</Button>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirming(null)}>{l("Keep current state", "保持现状")}</Button>
        </div>
      </div>}
      {Boolean(error) && <ErrorNotice error={error} l={l} />}
    </CardContent>
  </Card>;
}

function AgentRuntimeSwitch({organization, workspace, agent, onDone, l}: {
  organization: string; workspace: string; agent: AgentIdentity; onDone: () => void; l: Labels;
}) {
  const allowed = agent.allowed_adapters || [];
  const [targetAdapter, setTargetAdapter] = React.useState(agent.active_adapter_id || allowed[0] || "");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  if (!agent.active || !agent.runtime_version || allowed.length < 2) {return null;}
  const unchanged = !targetAdapter || targetAdapter === agent.active_adapter_id;
  const submit = async () => {
    if (pending.current || unchanged || !reason.trim()) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify({agent: agent.id, adapter: targetAdapter, version: agent.runtime_version, reason: reason.trim()});
      attempt.current = idempotencyAttempt("workbench-agent-runtime", `${workspace}:${agent.id}`, fingerprint, attempt.current);
      await Backend.switchAgentRuntime(organization, workspace, agent.id, targetAdapter, agent.runtime_version, reason.trim(), attempt.current.key);
      attempt.current = null;
      setReason("");
      onDone();
    } catch (failure) {setError(failure);} finally {pending.current = false; setBusy(false);}
  };
  return <div className="mt-2 space-y-2 border-t pt-2">
    <div className="flex flex-wrap items-end gap-2">
      <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Target runtime", "目标运行时")}<select className={selectClass} value={targetAdapter} disabled={busy} onChange={(event) => setTargetAdapter(event.target.value)}>{allowed.map((adapterID) => <option key={adapterID} value={adapterID}>{adapterID}</option>)}</select></label>
      <input className={`${selectClass} min-w-0 flex-1`} value={reason} maxLength={1000} disabled={busy} onChange={(event) => setReason(event.target.value)} aria-label={l("Runtime switch reason", "切换运行时原因")} placeholder={l("Reason to switch runtime", "填写切换运行时原因")} />
      <Button size="sm" variant="outline" disabled={busy || unchanged || !reason.trim()} onClick={() => void submit()}>{l("Switch runtime", "切换运行时")}</Button>
    </div>
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

function AgentRoleControl({organization, workspace, agent, roles, onDone, l}: {
  organization: string; workspace: string; agent: AgentIdentity; roles: AgentRole[]; onDone: () => void; l: Labels;
}) {
  const activeRoles = React.useMemo(() => roles.filter((item) => item.active), [roles]);
  const [roleID, setRoleID] = React.useState(agent.role_id || activeRoles[0]?.id || "");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  React.useEffect(() => {
    setRoleID((current) => {
      if (agent.role_id) {return agent.role_id;}
      if (current && activeRoles.some((item) => item.id === current)) {return current;}
      return activeRoles[0]?.id || "";
    });
  }, [agent.role_id, activeRoles]);
  if (!agent.active) {return null;}
  const currentVersion = agent.role_version ?? 0;
  const unchanged = !roleID || roleID === (agent.role_id || "");
  const bind = async () => {
    if (pending.current || unchanged) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify({op: "bind", agent: agent.id, roleID, version: currentVersion, reason: reason.trim()});
      attempt.current = idempotencyAttempt("workbench-agent-role", `${workspace}:${agent.id}`, fingerprint, attempt.current);
      await Backend.bindAgentRole(organization, workspace, agent.id, roleID, currentVersion, reason.trim(), attempt.current.key);
      attempt.current = null;
      setReason("");
      onDone();
    } catch (failure) {setError(failure);} finally {pending.current = false; setBusy(false);}
  };
  const unbind = async () => {
    if (pending.current || !agent.role_id || currentVersion <= 0) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const fingerprint = JSON.stringify({op: "unbind", agent: agent.id, version: currentVersion, reason: reason.trim()});
      attempt.current = idempotencyAttempt("workbench-agent-role-unbind", `${workspace}:${agent.id}`, fingerprint, attempt.current);
      await Backend.unbindAgentRole(organization, workspace, agent.id, currentVersion, reason.trim(), attempt.current.key);
      attempt.current = null;
      setReason("");
      onDone();
    } catch (failure) {setError(failure);} finally {pending.current = false; setBusy(false);}
  };
  return <div className="mt-2 space-y-2 border-t pt-2">
    <div className="flex flex-wrap items-end gap-2">
      <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Bound role", "绑定角色")}
        <select className={selectClass} value={roleID} disabled={busy || activeRoles.length === 0} onChange={(event) => setRoleID(event.target.value)}>
          {activeRoles.length === 0
            ? <option value="">{l("No active roles", "暂无启用角色")}</option>
            : activeRoles.map((item) => <option key={item.id} value={item.id}>{item.name} ({item.id})</option>)}
        </select>
      </label>
      <input className={`${selectClass} min-w-0 flex-1`} value={reason} maxLength={1000} disabled={busy} onChange={(event) => setReason(event.target.value)} aria-label={l("Role change reason", "角色变更原因")} placeholder={l("Reason (optional)", "变更原因（可选）")} />
      <Button size="sm" variant="outline" disabled={busy || unchanged || activeRoles.length === 0} onClick={() => void bind()}>{agent.role_id ? l("Switch role", "切换角色") : l("Bind role", "绑定角色")}</Button>
      {agent.role_id && currentVersion > 0 && <Button size="sm" variant="ghost" disabled={busy} onClick={() => void unbind()}>{l("Unbind", "解绑")}</Button>}
    </div>
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

export function Dashboard({project, workspace, snapshot, selected, onSelect, history, historyError, facts, factsError, recoveryEvidence, recoveryError, controls, connectionControls, taskControls, agentRuntimeControls, agentRoleControls, messagesPanel, taskForm, governancePanel, webhooksPanel, replayPanel, observabilityPanel, attentionPanel, idePanel, attentionNavigation, onAttentionNavigationHandled, lifecyclePanel, l}: {
  project: Project; workspace: Workspace; snapshot: ProjectSnapshot; selected: string; onSelect: (id: string) => void;
  history?: Deliverables; historyError?: unknown; facts?: TaskFactModel; factsError?: unknown; recoveryEvidence?: RecoveryEvidencePoint; recoveryError?: unknown; controls?: React.ReactNode; connectionControls?: React.ReactNode; taskControls?: (task: Task) => React.ReactNode; agentRuntimeControls?: (agent: AgentIdentity) => React.ReactNode; agentRoleControls?: (agent: AgentIdentity) => React.ReactNode; messagesPanel?: React.ReactNode; taskForm?: React.ReactNode; governancePanel?: React.ReactNode; webhooksPanel?: React.ReactNode; replayPanel?: React.ReactNode; observabilityPanel?: React.ReactNode; attentionPanel?: React.ReactNode; idePanel?: React.ReactNode; attentionNavigation?: AttentionTaskNavigation; onAttentionNavigationHandled?: (revision: number) => void; lifecyclePanel?: React.ReactNode; l: Labels;
}) {
  const [section, setSection] = React.useState<"attention" | "tasks" | "workspace" | "activity" | "messages" | "replay" | "observability" | "overview">("tasks");
  const [query, setQuery] = React.useState("");
  const [stateFilter, setStateFilter] = React.useState<TaskStateFilter>("all");
  const [focusDetailFor, setFocusDetailFor] = React.useState<string>();
  const navID = React.useId();
  const taskDetailTitleID = `${navID}-task-detail-title`;
  const attentionNoticeID = `${navID}-attention-unavailable`;
  const detailRef = React.useRef<HTMLDivElement>(null);
  const graphRef = React.useRef<HTMLDivElement>(null);
  const handledAttentionRevision = React.useRef<number | undefined>(undefined);
  const {graph, budget, agents, events} = snapshot;
  const stats = summarizeTasks(graph.tasks);
  const {layers, unresolved} = dependencyLayers(graph);
  const selectedTask = graph.tasks.find((task) => task.id === selected);
  const attentionUnavailable = attentionNavigation !== undefined && (attentionNavigation.status !== "found" || selectedTask?.id !== attentionNavigation.taskID);
  const activeTask = attentionUnavailable ? undefined : selectedTask;
  const activeTaskID = activeTask?.id;
  const attentionFocus = attentionTaskFocusTarget(attentionNavigation, activeTaskID);
  React.useLayoutEffect(() => {
    if (!attentionNavigation || !attentionFocus || handledAttentionRevision.current === attentionNavigation.revision) {return;}
    if (section !== "tasks") {setSection("tasks"); return;}
    handledAttentionRevision.current = attentionNavigation.revision;
    scrollToWorkbenchSection(attentionFocus === "detail" ? detailRef.current : graphRef.current);
    onAttentionNavigationHandled?.(attentionNavigation.revision);
  }, [attentionNavigation, attentionFocus, onAttentionNavigationHandled, section]);
  // Wait for the selected title and its accessible description to be
  // committed before moving focus. Requests are one-shot, including when
  // the user reopens the already-selected card.
  React.useLayoutEffect(() => {
    if (focusDetailFor === undefined) {return;}
    if (section === "tasks" && activeTaskID === focusDetailFor) {scrollToWorkbenchSection(detailRef.current);}
    setFocusDetailFor(undefined);
  }, [focusDetailFor, section, activeTaskID]);
  const taskNames = new Map(graph.tasks.map((task) => [task.id, task.title]));
  const matching = new Set(graph.tasks.filter((task) => taskMatchesFilter(task, query, stateFilter)).map((task) => task.id));
  const visibleLayers = layers.map((layer, index) => ({index, tasks: layer.filter((task) => matching.has(task.id))})).filter((layer) => layer.tasks.length > 0);
  const visibleUnresolved = unresolved.filter((task) => matching.has(task.id));
  const metricCards = [
    {label: l("Total tasks", "任务总数"), value: stats.total, icon: Layers3},
    {label: l("Completed", "已完成"), value: stats.completed, icon: CheckCircle2},
    {label: l("Active", "处理中"), value: stats.active, icon: Activity},
    {label: l("Awaiting review", "待验收"), value: stats.waiting, icon: ShieldCheck},
  ];
  const taskCard = (task: Task) => (
    <button key={task.id} type="button" data-task-card={task.id} onClick={() => {if (window.matchMedia("(max-width: 1279px)").matches) {setFocusDetailFor(task.id);} onSelect(task.id);}} aria-pressed={activeTaskID === task.id} className={`w-full min-w-0 scroll-mt-4 rounded-lg border p-3 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${activeTaskID === task.id ? "border-primary bg-muted/60" : "bg-card hover:bg-muted/40"}`}>
      <div className="flex flex-wrap items-center justify-between gap-2"><span className="break-all font-mono text-[11px] text-muted-foreground">{task.id}</span><Status state={task.state} l={l} /></div>
      <div className="my-2 break-words text-sm font-semibold leading-snug">{task.title}</div>
      <p className="line-clamp-2 break-words text-xs text-muted-foreground">{task.objective}</p>
      <div className="mt-3 break-words border-t pt-2 text-[11px] text-muted-foreground">{graph.dependencies.filter((edge) => edge.task_id === task.id).map((edge) => {
        const name = taskNames.get(edge.depends_on) || edge.depends_on;
        if (!edge.condition || edge.condition === "on_completed") {return name;}
        const gateLabel = edge.condition === "on_failed_terminal" ? l("on failure", "失败时") : edge.condition === "on_cancelled" ? l("on cancel", "取消时") : l("on any terminal", "任意终态");
        return `${name} (${gateLabel})`;
      }).join(" · ") || l("No prerequisites", "无前置依赖")}</div>
    </button>
  );
  return <div className="min-w-0 space-y-4">
    <div className="flex flex-wrap items-end justify-between gap-3"><div className="min-w-0"><p className="break-words text-xs text-muted-foreground">{workspace.name} <span className="mx-1">/</span> {l("Project overview", "项目总览")}</p><h2 className="mt-1 break-words text-xl font-semibold tracking-tight">{project.name}</h2></div><div className="flex flex-wrap items-center gap-2">{project.state && lifecycleBadge(project.state, l)}<Badge variant="outline">{workspace.role}</Badge></div></div>
    <div className="grid min-w-0 grid-cols-2 gap-2 xl:grid-cols-4">{metricCards.map(({label, value, icon: Icon}) => <Card className="min-w-0" key={label}><CardContent className="p-3 sm:p-4"><div className="flex items-center justify-between gap-2 text-xs text-muted-foreground"><span>{label}</span><Icon aria-hidden="true" className="h-4 w-4 shrink-0" /></div><div className="mt-2 break-all text-xl font-semibold tabular-nums sm:text-2xl">{value}</div></CardContent></Card>)}</div>
    {connectionControls && <div className="min-w-0 rounded-lg border p-3">{connectionControls}</div>}
    <SectionNavigation<"attention" | "tasks" | "workspace" | "activity" | "messages" | "replay" | "observability" | "overview"> id={navID} label={l("Project sections", "项目分区")} current={section} items={[...(attentionPanel ? [{value: "attention" as const, label: l("Needs me", "需要我")}] : []), {value: "tasks", label: l("Tasks", "任务")}, ...(idePanel ? [{value: "workspace" as const, label: l("IDE Workspace", "IDE 工作台")}] : []), {value: "messages", label: l("Messages", "消息")}, {value: "activity", label: l("Activity", "动态")}, ...(replayPanel ? [{value: "replay" as const, label: l("Replay", "回放")}] : []), ...(observabilityPanel ? [{value: "observability" as const, label: l("Observability", "可观测性")}] : []), {value: "overview", label: l("Overview", "概览")}]} onChange={setSection} />
    <section id={`${navID}-tasks`} hidden={section !== "tasks"} aria-label={l("Tasks", "任务")}>
      {taskForm && <div className="mb-4 min-w-0">{taskForm}</div>}
      <div className="grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(280px,320px)]">
        <div ref={graphRef} tabIndex={-1} role="region" aria-label={l("Task dependency graph", "任务依赖图")} aria-describedby={attentionUnavailable ? attentionNoticeID : undefined} className="min-w-0 scroll-mt-4 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <Card className="min-w-0"><CardHeader className="pb-3"><CardTitle className="flex flex-wrap items-center gap-2 text-sm"><GitBranch aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Task dependency graph", "任务依赖图")}<span className="ml-auto text-xs font-normal text-muted-foreground">{stats.blocked} {l("blocked", "个阻塞")}</span></CardTitle></CardHeader>
            <CardContent className="min-w-0 px-3 sm:px-6">
              {attentionUnavailable && <p id={attentionNoticeID} role="status" aria-live="polite" className="mb-3 rounded-md border border-amber-500/40 p-2 text-xs text-muted-foreground">{l("The requested task is unavailable in the refreshed records. Choose a task from the list.", "请求的待办任务在刷新后的记录中不可用，请从列表选择任务。")}</p>}
              <div className="mb-3 grid min-w-0 gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(110px,auto)]">
                <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Search tasks", "搜索任务")}<input className={selectClass} value={query} maxLength={200} onChange={(event) => setQuery(event.target.value)} placeholder={l("Title, ID or objective", "标题、编号或目标")} /></label>
                <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Task status", "任务状态")}<select className={selectClass} value={stateFilter} onChange={(event) => setStateFilter(event.target.value as TaskStateFilter)}><option value="all">{l("All statuses", "全部状态")}</option>{(["draft", "blocked", "ready", "claimed", "running", "awaiting_review", "completed", "rejected", "failed_retryable", "failed_terminal", "cancel_requested", "handoff", "cancelled"] as TaskState[]).map((state) => <option key={state} value={state}>{statusText(state, l)}</option>)}</select></label>
              </div>
              <p className="mb-3 text-xs text-muted-foreground">{l(`${matching.size} of ${stats.total} tasks · original layers preserved`, `${matching.size}/${stats.total} 项任务 · 保留原始依赖层级`)}</p>
              <div data-testid="task-layers" className="flex min-w-0 flex-col gap-3 pb-2 md:flex-row md:overflow-x-auto">{visibleLayers.map((layer, index) => <React.Fragment key={layer.index}><div className="w-full min-w-0 shrink-0 space-y-2 md:w-[225px]"><div className="flex items-center justify-between text-xs font-medium text-muted-foreground"><span>{l("Layer", "层级")} {layer.index + 1}</span><span>{layer.tasks.length}</span></div>{layer.tasks.map(taskCard)}</div>{index < visibleLayers.length - 1 && <ArrowRight aria-hidden="true" className="mt-14 hidden h-4 w-4 shrink-0 text-muted-foreground/60 md:block" />}</React.Fragment>)}</div>
              {matching.size === 0 && <p className="py-8 text-center text-sm text-muted-foreground">{stats.total === 0 ? l("No tasks in this project.", "此项目暂无任务。") : l("No matching tasks.", "没有符合筛选条件的任务。")}</p>}
              {visibleUnresolved.length > 0 && <div className="mt-3 rounded-md border border-amber-500/40 p-3"><p className="mb-2 text-xs font-medium text-amber-700 dark:text-amber-300">{l("Unresolved dependency records", "存在无法解析的依赖记录")}</p><div className="grid gap-2 sm:grid-cols-2">{visibleUnresolved.map(taskCard)}</div></div>}
            </CardContent>
          </Card>
        </div>
        <div ref={detailRef} tabIndex={-1} role="region" aria-label={l("Task details", "任务详情")} aria-describedby={activeTask ? taskDetailTitleID : undefined} className="min-w-0 scroll-mt-4 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <Card className="min-w-0"><CardHeader className="pb-3"><div className="flex flex-wrap items-center justify-between gap-2"><CardTitle className="text-sm">{l("Task details", "任务详情")}</CardTitle><Button size="sm" variant="outline" className="xl:hidden" onClick={() => scrollToWorkbenchSection(taskGraphReturnTarget(graphRef.current))}>{l("Back to tasks", "返回任务列表")}</Button></div></CardHeader><CardContent className="px-3 sm:px-6">
            {activeTask ? <div className="min-w-0 space-y-4"><div><Status state={activeTask.state} l={l} /><h3 id={taskDetailTitleID} className="mt-2 break-words text-sm font-semibold">{activeTask.title}</h3><p className="mt-1 break-words text-xs text-muted-foreground">{activeTask.objective}</p>{!matching.has(activeTask.id) && <p className="mt-2 text-xs text-muted-foreground">{l("Selected task is outside the current filter.", "当前选中任务不在筛选结果中。")}</p>}</div><div className="text-xs"><p className="font-medium">{l("Acceptance", "验收标准")}</p><p className="mt-1 whitespace-pre-wrap break-words text-muted-foreground">{activeTask.acceptance}</p></div>
              {activeTask.verifier && <div className="rounded-md border p-2.5 text-xs"><p className="font-medium">{l("Independent verifier", "独立验收器")}</p><div className="mt-1 space-y-1 text-[11px] text-muted-foreground">{activeTask.verifier.require_artifact_content && <p>{l("Requires uploaded verified artifact content", "需上传并校验成果内容")}{activeTask.verifier.min_artifact_bytes ? ` (≥ ${formatNumber(activeTask.verifier.min_artifact_bytes)} ${l("bytes", "字节")})` : ""}</p>}{activeTask.verifier.required_evidence_terms && activeTask.verifier.required_evidence_terms.length > 0 && <p className="break-words">{l("Required evidence terms", "必需证据词条")}：{activeTask.verifier.required_evidence_terms.join(", ")}</p>}{activeTask.verifier.adapter_check && <p className="break-all font-mono">{activeTask.verifier.adapter_check.adapter_id}: {activeTask.verifier.adapter_check.argv.join(" ")}</p>}</div></div>}
              <div className="grid grid-cols-2 gap-2 rounded-md bg-muted/60 p-3 text-xs"><span className="text-muted-foreground">{l("Task version", "任务版本")}</span><span className="break-all text-right font-mono">{activeTask.version}</span><span className="text-muted-foreground">{l("Usage / budget", "累计消耗 / 预算")}</span><span className="break-all text-right font-mono">{activeTask.usage} / {activeTask.budget}</span>{activeTask.max_attempts !== undefined && <><span className="text-muted-foreground">{l("Attempts", "尝试次数")}</span><span className="break-all text-right font-mono">{activeTask.attempt_no ?? 0} / {activeTask.max_attempts}{activeTask.idempotent ? ` · ${l("idempotent", "幂等")}` : ""}</span></>}{activeTask.assigned_claimant && <><span className="text-muted-foreground">{l("Assigned to", "指定认领者")}</span><span className="break-all text-right font-mono">{activeTask.assigned_claimant}</span></>}{activeTask.failure_reason && <><span className="text-muted-foreground">{l("Last failure", "失败原因")}</span><span className="break-words text-right text-destructive">{activeTask.failure_reason}</span></>}{activeTask.quota_deferred && <><span className="text-muted-foreground">{l("Quota deferral", "配额延迟退回")}</span><span className="break-all text-right font-mono">{l("Retry exemption pending", "待豁免重试")}{activeTask.deferred_until ? ` · ${l("Cooldown until", "冷却至")} ${new Date(activeTask.deferred_until * 1000).toLocaleString()}` : ""}</span></>}</div>
              {taskControls?.(activeTask)}
              {facts?.truncated && <p role="status" className="text-xs text-amber-700 dark:text-amber-300">{l("The fact model is a bounded summary; see the detailed history for omitted records and full output.", "三层事实模型为有界摘要；省略记录与完整输出请查看详细历史。")}</p>}
              <div className="border-t pt-3"><h4 className="mb-2 text-xs font-semibold">{l("Artifact & review history", "成果与审批历史")}</h4>{historyError ? <ErrorNotice error={historyError} l={l} /> : !history ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading history…", "加载历史记录…")}</p> : history.artifacts.length === 0 ? <p className="text-xs text-muted-foreground">{l("No submitted artifacts.", "暂无已提交成果。")}</p> : <div className="space-y-2">{history.artifacts.map((artifact) => {const review = history.reviews.find((item) => item.artifact_version === artifact.version); const verifications = (history.verifications || []).filter((item) => item.artifact_version === artifact.version); const latestVerification = verifications.at(-1); return <div key={artifact.version} className="rounded-md border p-2.5"><div className="flex flex-wrap items-center justify-between gap-2 text-xs"><span className="font-medium">v{artifact.version}</span><div className="flex flex-wrap items-center gap-1">{latestVerification && <Badge variant="outline">{latestVerification.passed ? l("Verified", "已验收") : l("Verification failed", "验收未通过")}</Badge>}<Badge variant="outline">{review ? review.approved ? l("Approved", "通过") : l("Rejected", "拒绝") : l("Pending", "待验收")}</Badge></div></div><p className="mt-1 break-all font-mono text-[10px] text-muted-foreground" title={artifact.hash}>{artifact.hash}</p>{artifact.content_stored && <p className="mt-1 text-[11px] text-muted-foreground">{l("Verified content stored", "已保存校验内容")} · {formatNumber(artifact.content_size || 0)} {l("bytes", "字节")}</p>}<p className="mt-2 whitespace-pre-wrap break-words text-xs">{artifact.evidence}</p>{latestVerification && <div className="mt-2 space-y-1 border-t pt-2 text-[11px] text-muted-foreground"><p className="font-medium text-foreground">{latestVerification.summary} ({verifications.length})</p>{latestVerification.checks.map((check) => <p key={check.name} className="break-words">{check.passed ? "✓" : "✗"} {check.name}: {check.detail}</p>)}{latestVerification.output && <pre className="max-h-24 overflow-y-auto whitespace-pre-wrap break-all rounded bg-muted/60 p-1.5 font-mono text-[10px]">{latestVerification.output}</pre>}</div>}{review && <p className="mt-2 break-words border-t pt-2 text-xs text-muted-foreground">{review.reason}</p>}</div>;})}</div>}{history && history.revisions.length > 0 && <p className="mt-3 text-[11px] text-muted-foreground">{history.revisions.length} {l("recorded revision requests", "条修订请求")}</p>}</div>
              {(facts || factsError) && <div className="border-t pt-3 space-y-2"><h4 className="text-xs font-semibold">{l("Three-tier fact model", "三层事实验证模型")}</h4>{factsError ? <ErrorNotice error={factsError} l={l} /> : facts && <div className="space-y-2 text-[11px]"><div className="rounded-md border border-amber-500/30 bg-amber-500/5 p-2"><div className="flex items-center justify-between gap-2 font-medium"><span>{l("1. Agent self-claims (untrusted)", "1. Agent 自述（未验证）")}</span><Badge variant="outline">{facts.agent_claims.artifact_claims.length + facts.agent_claims.message_claims.length}</Badge></div><p className="mt-1 text-muted-foreground">{facts.agent_claims.artifact_claims.length} {l("artifact claims", "条成果自述")} · {facts.agent_claims.message_claims.length} {l("agent messages", "条 Agent 消息")}</p></div><div className="rounded-md border p-2"><div className="flex items-center justify-between gap-2 font-medium"><span>{l("2. Harness & platform events", "2. Harness 与平台事件")}</span><Badge variant="outline">{facts.harness_events.events.length + facts.harness_events.executions.length}</Badge></div><p className="mt-1 text-muted-foreground">{facts.harness_events.events.length} {l("events", "条平台事件")} · {facts.harness_events.executions.length} {l("executions", "次执行记录")}</p>{facts.harness_events.executions.some((ex) => ex.termination_unconfirmed) && <p role="status" className="mt-1 break-words text-amber-700 dark:text-amber-300">{facts.harness_events.executions.filter((ex) => ex.termination_unconfirmed).length} {l("unconfirmed execution termination(s); retries and new runs stay blocked until confirmed.", "条执行终态未确认；确认前将阻止自动重试与再次执行。")}</p>}</div><div className="rounded-md border border-emerald-500/30 bg-emerald-500/5 p-2"><div className="flex items-center justify-between gap-2 font-medium"><span>{l("3. Objective verified evidence", "3. 客观验证证据")}</span><Badge variant="outline">{facts.objective_evidence.verified_artifacts.length + facts.objective_evidence.verifications.length + facts.objective_evidence.reviews.length}</Badge></div><p className="mt-1 text-muted-foreground">{facts.objective_evidence.verified_artifacts.filter((item) => item.digest_matches).length}/{facts.objective_evidence.verified_artifacts.length} {l("digest-verified blobs", "个 SHA-256 实测一致内容")} · {facts.objective_evidence.verifications.filter((item) => item.passed).length}/{facts.objective_evidence.verifications.length} {l("passed verifier checks", "次独立验收通过")} · {facts.objective_evidence.reviews.length} {l("human reviews", "条人工审批")}</p></div></div>}</div>}
              {(recoveryEvidence || recoveryError) && <div className="border-t pt-3 space-y-2"><h4 className="text-xs font-semibold">{l("Objective recovery snapshot", "恢复客观证据快照")}</h4>{recoveryError ? <ErrorNotice error={recoveryError} l={l} /> : recoveryEvidence && <div className="space-y-1.5 rounded-md border p-2.5 text-[11px]"><div className="flex flex-wrap items-center justify-between gap-2"><span className="font-mono text-[10px] text-muted-foreground">{recoveryEvidence.schema_version}</span><Badge variant="outline">{recoveryEvidence.verified ? l("Verified", "已验证") : l("Unverified", "未验证")}</Badge></div><p className="text-muted-foreground">{l("Artifact", "成果")} v{recoveryEvidence.artifact_version}{recoveryEvidence.artifact_hash ? ` · ${recoveryEvidence.artifact_hash.slice(0, 12)}…` : ""} · {l("Audit refs", "审计引用")}: {recoveryEvidence.audit_refs.length}</p>{recoveryEvidence.control_held && <p className="text-violet-700 dark:text-violet-300">{l("Single-writer control held by", "单写者控制权持有者")}: {recoveryEvidence.control_owner || l("unknown", "未知")}</p>}{recoveryEvidence.quota_deferred && <p className="text-amber-700 dark:text-amber-300">{l("Quota deferral flag active", "配额退回标志生效")}</p>}</div>}</div>}
            </div> : <p className="text-xs text-muted-foreground">{l("Select a task to inspect its records.", "选择任务以查看详细记录。")}</p>}
          </CardContent></Card>
        </div>
      </div>
    </section>
    {attentionPanel && <section id={`${navID}-attention`} hidden={section !== "attention"} aria-label={l("Needs me", "待我处理")}>{attentionPanel}</section>}
    <section id={`${navID}-activity`} hidden={section !== "activity"} aria-label={l("Activity", "动态")}>
      <Card className="min-w-0"><CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><Radio aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Project event history", "项目事件时间线")}</CardTitle></CardHeader>
        <CardContent className="min-w-0 px-3 sm:px-6"><div className="mb-4">{controls}</div>{events.length === 0 ? <p className="py-6 text-sm text-muted-foreground">{l("No event records.", "暂无事件记录。")}</p> : <div className="max-h-[65vh] overflow-y-auto rounded-md border sm:max-h-[420px]">{[...events].reverse().map((event) => <div key={event.event_id} className="grid min-w-0 gap-1 border-b px-3 py-3 last:border-b-0 sm:grid-cols-[65px_minmax(0,1fr)_auto]"><span className="font-mono text-[11px] tabular-nums text-muted-foreground">#{event.sequence}</span><div className="min-w-0"><div className="break-words text-xs font-medium">{event.type}</div><div className="mt-1 break-all text-[11px] text-muted-foreground">{event.task_id || project.id} · {event.actor}</div></div><div className="text-[11px] text-muted-foreground">{formatTime(event.created_at)}</div></div>)}</div>}</CardContent>
      </Card>
    </section>
    <section id={`${navID}-messages`} hidden={section !== "messages"} aria-label={l("Messages", "消息")}>{messagesPanel}</section>
    {idePanel && <section id={`${navID}-workspace`} hidden={section !== "workspace"} aria-label={l("IDE Workspace", "IDE 工作台")}>{idePanel}</section>}
    {replayPanel && <section id={`${navID}-replay`} hidden={section !== "replay"} aria-label={l("Replay", "回放")}>{replayPanel}</section>}
    {observabilityPanel && <section id={`${navID}-observability`} hidden={section !== "observability"} aria-label={l("Observability", "可观测性")}>{observabilityPanel}</section>}
    <section id={`${navID}-overview`} hidden={section !== "overview"} aria-label={l("Overview", "概览")}>
      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <BudgetPanel budget={budget} l={l} />
        <Card className="min-w-0"><CardHeader className="pb-3"><CardTitle className="text-sm">{l("Agent identities", "Agent 身份")}</CardTitle></CardHeader><CardContent>{agents.length === 0 ? <p className="text-xs text-muted-foreground">{l("No registered identities", "暂无注册身份")}</p> : <div className="space-y-3">{agents.map((agent) => <div key={agent.id} className="rounded-md border p-2.5"><div className="flex flex-wrap items-center justify-between gap-3"><div className="min-w-0"><div className="break-words text-sm font-medium">{agent.name}</div><div className="break-all font-mono text-[11px] text-muted-foreground">{agent.id}{agent.active_adapter_id ? ` · ${l("Runtime", "运行时")}: ${agent.active_adapter_id} (v${agent.runtime_version ?? 0})` : ""}{agent.role_id ? ` · ${l("Role", "角色")}: ${agent.role_id} (v${agent.role_version ?? 0})` : ""}</div>{agent.allowed_adapters && agent.allowed_adapters.length > 0 && <div className="mt-1 break-all font-mono text-[10px] text-muted-foreground">{l("Allowed", "允许运行时")}: {agent.allowed_adapters.join(", ")}</div>}</div><Badge variant="outline" className={agent.active ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300" : "text-muted-foreground"}>{agent.active ? l("Registered", "已注册") : l("Disabled", "已停用")}</Badge></div>{agentRuntimeControls?.(agent)}{agentRoleControls?.(agent)}</div>)}</div>}<p className="mt-4 border-t pt-3 text-[11px] text-muted-foreground">{l("Identity registration does not indicate a live runtime.", "注册状态不代表真实运行时已连接。")}</p></CardContent></Card>
      </div>
      {lifecyclePanel && <div className="mt-4 min-w-0">{lifecyclePanel}</div>}
      {webhooksPanel && <div className="mt-4 min-w-0">{webhooksPanel}</div>}
      {governancePanel && <div className="mt-4 min-w-0">{governancePanel}</div>}
    </section>
  </div>;
}

function DemoWorkbench({l}: {l: Labels}) {
  const [selected, setSelected] = React.useState("review");
  return <Dashboard project={demoProject} workspace={demoWorkspace} snapshot={demoSnapshot} selected={selected} onSelect={setSelected} history={demoDeliverables[selected] ?? {artifacts: [], reviews: [], revisions: []}} l={l} controls={<p className="text-xs text-muted-foreground">{l("Sample timeline. No network requests or task actions are made.", "示例时间线，不发送网络请求，也不会产生任务操作。")}</p>} messagesPanel={<MessagesPanel messages={demoMessages} tasks={demoSnapshot.graph.tasks} canWrite={false} onSend={async () => undefined} l={l} />} />;
}

function RecordSetupForm({title, description, needsID, submit, l}: {title: string; description: string; needsID: boolean; submit: (id: string, name: string) => Promise<void>; l: Labels}) {
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  return <Card><CardHeader className="pb-3"><CardTitle className="text-sm">{title}</CardTitle><p className="text-xs text-muted-foreground">{description}</p></CardHeader><CardContent>
    <form className="space-y-3" onSubmit={async (event) => {
      event.preventDefault();
      if (pending.current) {return;}
      const form = event.currentTarget;
      const data = new FormData(form);
      pending.current = true; setBusy(true); setError(null);
      try {
        await submit(String(data.get("id") || "").trim(), String(data.get("name") || "").trim());
        form.reset();
      } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
    }}>
      <div className={`grid gap-3 ${needsID ? "sm:grid-cols-2" : ""}`}>
        {needsID && <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Identifier (letters, numbers, hyphen)", "标识符（英文字母、数字、连字符）")}<input className={selectClass} name="id" required maxLength={100} placeholder="research-project" disabled={busy} /></label>}
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Display name", "名称")}<input className={selectClass} name="name" required maxLength={100} disabled={busy} /></label>
      </div>
      {Boolean(error) && <ErrorNotice error={error} l={l} />}
      <Button size="sm" type="submit" disabled={busy}>{busy ? l("Saving…", "保存中…") : l("Create record", "创建记录")}</Button>
    </form>
  </CardContent></Card>;
}

function TaskRecordForm({snapshot, submit, onFailure, l}: {snapshot: ProjectSnapshot; submit: (value: Backend.NewTaskRecord, key: string) => Promise<void>; onFailure: (reason: unknown) => void; l: Labels}) {
  const [busy, setBusy] = React.useState(false);
  const [draft, setDraft] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const receipt = React.useRef<{fingerprint: string; key: string} | undefined>(undefined);
  const available = snapshot.budget.available;
  return <details className="rounded-lg border bg-card p-4"><summary className="cursor-pointer text-sm font-semibold">{l("Add a human-managed task record", "添加人工管理的任务记录")}</summary>
    <p className="my-3 text-xs text-muted-foreground">{l("Ordinary creation reserves synthetic budget; a draft reserves nothing until human publication. Neither dispatches or executes work.", "普通创建会预留模拟预算；草稿在人工发布前不预留预算。两者均不会派发或执行任务。")}</p>
    <form className="space-y-3" onSubmit={async (event) => {
      event.preventDefault();
      if (pending.current) {return;}
      const form = event.currentTarget;
      const data = new FormData(form);
      pending.current = true; setBusy(true); setError(null);
      try {
        const selectedDeps = data.getAll("dependencies").map(String).filter(Boolean);
        const gateCondition = String(data.get("dependency_condition") || "on_completed") as DependencyCondition;
        const value: Backend.NewTaskRecord = {
          id: String(data.get("id") || "").trim(),
          title: String(data.get("title") || "").trim(),
          objective: String(data.get("objective") || "").trim(),
          acceptance: String(data.get("acceptance") || "").trim(),
          budget: Number(data.get("budget")),
          dependencies: gateCondition === "on_completed" ? selectedDeps : [],
          ...(gateCondition !== "on_completed" && selectedDeps.length > 0 ? {dependency_gates: selectedDeps.map((depends_on) => ({depends_on, condition: gateCondition}))} : {}),
          max_attempts: Number(data.get("max_attempts") || 1),
          max_rounds: Number(data.get("max_rounds") || 100),
          idempotent: data.get("idempotent") === "on",
          ...(draft ? {draft: true} : {}),
        };
        const fingerprint = JSON.stringify(value);
        if (receipt.current?.fingerprint !== fingerprint) {receipt.current = {fingerprint, key: taskCommandKey()};}
        await submit(value, receipt.current.key);
        receipt.current = undefined;
        setDraft(false);
        form.reset();
      } catch (reason) {setError(reason); onFailure(reason);} finally {pending.current = false; setBusy(false);}
    }}>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Task identifier", "任务标识符")}<input className={selectClass} name="id" required maxLength={100} placeholder="outline" disabled={busy} /></label>
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Title", "标题")}<input className={selectClass} name="title" required maxLength={100} disabled={busy} /></label>
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Objective", "目标")}<textarea className="min-h-20 rounded-md border border-input bg-background p-2 text-sm" name="objective" required maxLength={1000} disabled={busy} /></label>
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Acceptance criteria", "验收标准")}<textarea className="min-h-20 rounded-md border border-input bg-background p-2 text-sm" name="acceptance" required maxLength={1000} disabled={busy} /></label>
        <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Synthetic budget", "模拟预算")}{draft ? "" : ` (≤ ${formatNumber(available)})`}<input className={selectClass} type="number" name="budget" required min={1} max={draft ? undefined : available} step={1} disabled={busy || (!draft && available < 1)} /></label>
        <label className="flex items-center gap-2 text-xs text-muted-foreground"><input type="checkbox" checked={draft} onChange={(event) => setDraft(event.target.checked)} disabled={busy} />{l("Save as unpublished draft", "保存为未发布草稿")}</label>
        <div className="flex flex-wrap items-end gap-3">
          <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Max attempts (1–5)", "最大尝试次数（1–5）")}<input className={`${selectClass} w-28`} type="number" name="max_attempts" defaultValue={1} min={1} max={5} step={1} disabled={busy} /></label>
          <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Max rounds (1–100)", "最大协作轮数（1–100）")}<input className={`${selectClass} w-28`} type="number" name="max_rounds" defaultValue={100} min={1} max={100} step={1} disabled={busy} /></label>
          <label className="flex min-h-9 items-center gap-2 text-xs text-muted-foreground"><input type="checkbox" name="idempotent" disabled={busy} />{l("Idempotent (allow retry)", "声明幂等（允许重试）")}</label>
        </div>
        {snapshot.graph.tasks.length > 0 && <>
          <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Prerequisites (optional, multiple)", "前置依赖（可选，多选）")}<select name="dependencies" multiple className="min-h-20 rounded-md border border-input bg-background p-2 text-sm" disabled={busy}>{snapshot.graph.tasks.map((task) => <option key={task.id} value={task.id}>{task.title}</option>)}</select></label>
          <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Prerequisite gate condition", "前置依赖条件门")}<select name="dependency_condition" defaultValue="on_completed" className={selectClass} disabled={busy}>
            <option value="on_completed">{l("On completed (default)", "完成后解锁（默认）")}</option>
            <option value="on_failed_terminal">{l("On terminal failure (fallback)", "终态失败时解锁（回退分支）")}</option>
            <option value="on_cancelled">{l("On cancelled", "取消时解锁")}</option>
            <option value="on_any_terminal">{l("On any terminal state (join)", "任意终态解锁（汇合节点）")}</option>
          </select></label>
        </>}
      </div>
      {Boolean(error) && <ErrorNotice error={error} l={l} />}
      <Button type="submit" size="sm" disabled={busy || (!draft && available < 1)}>{busy ? l("Saving…", "保存中…") : draft ? l("Save draft", "保存草稿") : l("Create task record", "创建任务记录")}</Button>
    </form>
  </details>;
}

function DraftTaskPanel({organization, project, task, graph, disabled, l, onDone}: {organization: string; project: Project; task: Task; graph?: Graph; disabled?: boolean; l: Labels; onDone: () => void}) {
  const original = JSON.stringify({
    id: task.id, title: task.title, objective: task.objective, acceptance: task.acceptance, budget: task.budget,
    dependencies: [], dependency_gates: (graph?.dependencies || []).filter((edge) => edge.task_id === task.id).map((edge) => ({depends_on: edge.depends_on, condition: edge.condition || "on_completed"})),
    max_attempts: task.max_attempts ?? 1, max_rounds: task.max_rounds ?? 100, idempotent: Boolean(task.idempotent), verifier: task.verifier,
  }, null, 2);
  const [source, setSource] = React.useState(original);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const editAttempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const publishKey = React.useRef(taskCommandKey());
  const dirty = source !== original;
  const save = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current || disabled || !graph || !dirty) return;
    pending.current = true; setBusy(true); setError(null);
    try {
      let value: Backend.NewTaskRecord;
      try {value = JSON.parse(source) as Backend.NewTaskRecord;} catch {throw new Backend.CommandCenterError(200, "invalid_response");}
      editAttempt.current = idempotencyAttempt("workbench-draft-edit", `${project.id}:${task.id}:${task.version}`, JSON.stringify(value), editAttempt.current);
      await Backend.editDraftTaskRecord(organization, project.id, task.id, task.version, value, editAttempt.current.key);
      editAttempt.current = null;
      onDone();
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const publish = async () => {
    if (pending.current || disabled || dirty) return;
    pending.current = true; setBusy(true); setError(null);
    try {await Backend.publishDraftTask(organization, project.id, task.id, task.version, publishKey.current); onDone();}
    catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  return <div className="space-y-2 rounded-md border p-3">
    <h4 className="text-xs font-semibold">{l("Unpublished draft", "未发布草稿")}</h4>
    <p className="text-xs text-muted-foreground">{l("No budget is reserved. Publication revalidates the DAG and reserves the requested budget atomically.", "当前未预留预算；发布时平台会原子校验依赖图并预留所需预算。")}</p>
    <form className="space-y-2" onSubmit={save}>
      <label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Draft specification (JSON)", "草稿规格（JSON）")}<textarea className="min-h-40 w-full rounded-md border border-input bg-background p-2 font-mono text-xs" value={source} onChange={(event) => setSource(event.target.value)} disabled={disabled || busy || !graph} /></label>
      <div className="flex flex-wrap gap-2">
        <Button type="submit" size="sm" disabled={disabled || busy || !graph || !dirty}>{l("Save draft changes", "保存草稿修改")}</Button>
        <Button type="button" size="sm" disabled={disabled || busy || dirty} onClick={() => void publish()}>{l("Publish task", "正式发布任务")}</Button>
      </div>
    </form>
    {Boolean(error) && <ErrorNotice error={error} l={l} />}
  </div>;
}

function taskCommandKey(): string {
  return `workbench-record:${globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`}`;
}

function MessageGovernancePanel({organization, project, activityRevision, onRedact, l}: {organization: string; project: Project; activityRevision: number; onRedact: RedactAction; l: Labels}) {
  const [page, setPage] = React.useState<RetentionCandidates>();
  const [cursors, setCursors] = React.useState<number[]>([0]);
  const after = cursors[cursors.length - 1];
  const [days, setDays] = React.useState("0");
  const [revision, refresh] = React.useState(0);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const [actionError, setActionError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const policyVersion = React.useRef(-1);
  React.useEffect(() => {
    const controller = new AbortController();
    setLoading(true); setPage(undefined); setError(null);
    Backend.retentionCandidates(organization, project.id, after, controller.signal).then((data) => {
      if (controller.signal.aborted) {return;}
      setPage(data);
      if (policyVersion.current !== data.policy.version) {policyVersion.current = data.policy.version; setDays(String(data.policy.retention_days));}
    }).catch((reason) => {if (!controller.signal.aborted) {setError(reason);}}).finally(() => {if (!controller.signal.aborted) {setLoading(false);}});
    return () => controller.abort();
  }, [organization, project.id, after, activityRevision, revision]);
  const parsed = Number(days);
  const valid = days.trim() !== "" && Number.isSafeInteger(parsed) && parsed >= 0 && parsed <= 3650;
  const save = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current || loading || !page || !valid || parsed === page.policy.retention_days) {return;}
    pending.current = true; setSaving(true); setActionError(null);
    try {
      await Backend.updateMessageRetention(organization, project.id, page.policy, parsed, `message-retention:${project.id}:${page.policy.version}:${parsed}`);
      setCursors([0]);
    } catch (failure) {setActionError(failure);} finally {pending.current = false; setSaving(false); refresh((value) => value + 1);}
  };
  return <Card>
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><ShieldCheck aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("Message retention review", "消息保留复核")}</CardTitle><p className="text-xs text-muted-foreground">{l("The retention threshold only lists older messages for manual review. Nothing is automatically deleted or redacted. Zero keeps content indefinitely.", "保留阈值只列出需要人工复核的较早消息，不会自动删除或脱敏。设置为 0 表示无限期保留。")}</p></CardHeader>
    <CardContent className="space-y-3">
      <form className="flex flex-wrap items-end gap-2" onSubmit={save}><label className="flex flex-col gap-1 text-xs text-muted-foreground">{l("Retention review threshold (days)", "保留复核期限（天）")}<input className={selectClass} type="number" min={0} max={3650} step={1} value={days} disabled={loading || saving || !page} onChange={(event) => setDays(event.target.value)} /></label><Button type="submit" size="sm" disabled={loading || saving || !page || !valid || parsed === page.policy.retention_days}>{l("Save threshold", "保存阈值")}</Button><Button type="button" size="sm" variant="outline" disabled={loading || saving} onClick={() => refresh((value) => value + 1)}>{l("Refresh review", "刷新清单")}</Button></form>
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => refresh((value) => value + 1)} />}
      {Boolean(actionError) && <ErrorNotice error={actionError} l={l} retry={() => {setActionError(null); refresh((value) => value + 1);}} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading retention review…", "正在加载保留复核…")}</p> : page && <>
        <p className="text-xs text-muted-foreground">{page.policy.retention_days ? l(`Review messages at or before ${formatTime(page.cutoff)}`, `复核 ${formatTime(page.cutoff)} 及之前的消息`) : l("Indefinite retention", "无限期保留")} · {l("version", "版本")} {page.policy.version}</p>
        {page.items.length === 0 ? <p className="text-xs text-muted-foreground">{l("No eligible messages on this page.", "本页没有待复核消息。")}</p> : <div className="max-h-80 space-y-2 overflow-y-auto">{page.items.map((item) => <div key={item.message_id} className="rounded-md border p-2"><div className="flex flex-wrap items-center justify-between gap-2"><div className="text-xs"><span className="font-mono">#{item.sequence}</span> · {l(...messageTypeLabels[item.message_type])} · {formatTime(item.created_at)}</div><MessageRedactionControl id={item.message_id} sequence={item.sequence} retentionOnly onRedact={onRedact} l={l} /></div></div>)}</div>}
        <div className="flex flex-wrap gap-2"><Button size="sm" variant="outline" disabled={saving || cursors.length <= 1} onClick={() => setCursors((previous) => previous.slice(0, -1))}>{l("Previous", "上一页")}</Button><Button size="sm" variant="outline" disabled={saving || !page.next_after} onClick={() => {if (page.next_after) {setCursors((previous) => [...previous, page.next_after!]);}}}>{l("Next", "下一页")}</Button></div>
      </>}
    </CardContent>
  </Card>;
}

const attentionKindLabels: Record<string, [string, string]> = {
  approval: ["Approval", "审批"],
  takeover: ["Takeover", "接管"],
  alert: ["Alert", "告警"],
};

const attentionReasonLabels: Record<string, [string, string]> = {
  awaiting_review: ["A result is waiting for review", "有成果等待审阅"],
  rejected: ["Rejected, still parked with you", "已驳回，仍待处理"],
  failed_retryable: ["Failed within retry budget", "失败（幂等可重试）"],
  cancel_requested: ["A cancellation needs confirmation", "取消请求待确认"],
  agent_running: ["An agent holds the lease", "代理持有租约"],
  control_held: ["You hold manual control", "人工接管中"],
  lease_expired: ["The lease expired", "租约已过期"],
  execution_failed: ["The latest execution failed", "最近一次执行失败"],
  execution_timed_out: ["The latest execution timed out", "最近一次执行超时"],
  budget_exhausted: ["Task budget exhausted or insufficient funds for revision", "任务预算已耗尽或修订所需的工作区额度不足"],
  objection_raised: ["A structured objection awaits a human disposition", "有结构化异议待人工处置"],
};

const attentionActionLabels: Record<string, [string, string]> = {
  review: ["Review", "审阅"],
  revision: ["Request revision", "退回修改"],
  retry: ["Retry task", "重试任务"],
  reassign: ["Reassign", "人工转派"],
  acknowledge_cancellation: ["Acknowledge cancellation", "确认取消"],
  cancel: ["Force cancel", "强制取消"],
  take_control: ["Take control", "人工接管"],
  release_control: ["Release control", "释放接管"],
  recover: ["Recover expired lease", "恢复过期租约"],
};

// The mobile triage surface. It answers "what needs a human" and routes each
// row to the authoritative controls in the task panel instead of duplicating
// them, so the phone never becomes a second command implementation.
type AttentionSettledResult =
  | {queryKey: string; status: "success"; data: Attention}
  | {queryKey: string; status: "error"; error: unknown};

type AttentionView = AttentionSettledResult | {status: "loading"};

export function attentionViewForQuery(queryKey: string, result?: AttentionSettledResult): AttentionView {
  if (result?.queryKey !== queryKey) {return {status: "loading"};}
  return result;
}

export function AttentionCountBadges({view, l}: {view: AttentionView; l: Labels}) {
  if (view.status !== "success") {return null;}
  const counts = view.data.counts;
  const badges: Array<[string, number]> = [["approval", counts.approval], ["takeover", counts.takeover], ["alert", counts.alert]];
  return <>{badges.map(([kind, value]) => <Badge key={kind} variant={value ? "default" : "outline"}>{`${l(...attentionKindLabels[kind])} ${value}`}</Badge>)}</>;
}

function AttentionPanel({organization, project, onSelect, l}: {organization: string; project: Project; onSelect: (id: string) => void; l: Labels}) {
  const [result, setResult] = React.useState<AttentionSettledResult>();
  const [revision, refresh] = React.useState(0);
  const queryKey = JSON.stringify([organization, project.id, revision]);
  const view = attentionViewForQuery(queryKey, result);
  const loading = view.status === "loading";
  const data = view.status === "success" ? view.data : undefined;
  React.useEffect(() => {
    const controller = new AbortController();
    setResult(undefined);
    Backend.attention(organization, project.id, 50, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setResult({queryKey, status: "success", data: value});}
    }).catch((reason) => {if (!controller.signal.aborted) {setResult({queryKey, status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, project.id, queryKey]);
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <h3 className="flex flex-wrap items-center gap-2 text-sm font-semibold leading-none tracking-tight"><Bell aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Needs me", "需要我")}<Badge variant="outline" className="ml-auto border-emerald-500/30 text-emerald-700 dark:text-emerald-300">{l("Read-only · routes to task controls", "只读 · 转交任务控制")}</Badge></h3>
      <p className="text-xs text-muted-foreground">{l("Approvals, takeovers and alerts projected from the same API and permissions as the desktop workbench. Acting on a row happens in the task panel, not here.", "审批、接管与告警来自与桌面工作台相同的 API 与权限。操作在任务面板中完成，此处只做分流。")}</p>
    </CardHeader>
    <CardContent className="min-w-0 space-y-3 px-3 sm:px-6">
      <div className="flex flex-wrap items-center gap-2">
        <AttentionCountBadges view={view} l={l} />
        <Button type="button" size="sm" variant="outline" className="ml-auto" disabled={loading} onClick={() => refresh((value) => value + 1)}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Reload", "重新加载")}</Button>
      </div>
      {view.status === "error" && <ErrorNotice error={view.error} l={l} retry={() => refresh((value) => value + 1)} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading attention…", "正在加载待办…")}</p> : data && <>
        <p className="text-xs text-muted-foreground">{l(`${data.items.length} of ${data.counts.total} items`, `${data.items.length}/${data.counts.total} 项`)}{data.truncated && ` · ${l("list truncated, counts are complete", "列表已截断，计数完整")}`}</p>
        {data.items.length === 0 ? <p className="py-6 text-center text-sm text-muted-foreground">{l("Nothing needs a human right now.", "当前没有需要人工处理的事项。")}</p> : <div className="space-y-2">{data.items.map((item) => <div key={item.id} className="min-w-0 rounded-md border p-3">
          <div className="flex flex-wrap items-center gap-2"><Badge variant={item.kind === "alert" ? "outline" : "default"}>{l(...attentionKindLabels[item.kind])}</Badge><Status state={item.state} l={l} /><span className="ml-auto font-mono text-[11px] tabular-nums text-muted-foreground">v{item.version}</span></div>
          <div className="mt-2 min-w-0"><div className="break-words text-sm font-medium">{item.title}</div><div className="mt-1 break-all font-mono text-[11px] text-muted-foreground">{item.task_id}</div></div>
          <p className="mt-2 break-words text-xs text-muted-foreground">{attentionReasonLabels[item.reason] ? l(...attentionReasonLabels[item.reason]) : item.reason}{item.claimant && ` · ${item.claimant}`}</p>
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            {item.actions.length === 0 ? <span className="text-[11px] text-muted-foreground">{l("No direct action; open the task for context.", "无需直接操作，打开任务查看上下文。")}</span> : item.actions.map((action) => <span key={action} className="rounded border px-1.5 py-0.5 text-[11px] text-muted-foreground">{attentionActionLabels[action] ? l(...attentionActionLabels[action]) : action}</span>)}
            <Button size="sm" variant="outline" className="ml-auto" aria-label={l(`Open task: ${item.title}`, `打开任务：${item.title}`)} onClick={() => onSelect(item.task_id)}>{l("Open task", "打开任务")}</Button>
          </div>
        </div>)}</div>}
      </>}
    </CardContent>
  </Card>;
}

type DeviceSettledResult<T> =
  | {queryKey: string; status: "success"; data: T}
  | {queryKey: string; status: "error"; error: unknown};

type DeviceReadView<T> = DeviceSettledResult<T> | {status: "loading"} | {status: "idle"};

function deviceReadViewForQuery<T>(queryKey: string | undefined, result?: DeviceSettledResult<T>): DeviceReadView<T> {
  if (queryKey === undefined) {return {status: "idle"};}
  if (result?.queryKey !== queryKey) {return {status: "loading"};}
  return result;
}

function activeDeviceID(devices: Device[], preferred: string): string {
  return devices.find((device) => !device.revoked_at && device.id === preferred)?.id || devices.find((device) => !device.revoked_at)?.id || "";
}

export function deviceViewsForQuery(organization: string, workspace: string, preferred: string, revision: number, deliveryRevision: number, inventory?: DeviceSettledResult<Device[]>, delivery?: DeviceSettledResult<DeviceDeliveries>) {
  const inventoryKey = JSON.stringify([organization, workspace, revision]);
  const inventoryView = deviceReadViewForQuery(inventoryKey, inventory);
  const devices = inventoryView.status === "success" ? inventoryView.data : [];
  // Only a device from the current successful inventory can own a delivery
  // read. The independent delivery generation also distinguishes A -> B -> A.
  const selected = activeDeviceID(devices, preferred);
  const deliveryKey = selected ? JSON.stringify([organization, workspace, selected, revision, deliveryRevision]) : undefined;
  const deliveryView = deviceReadViewForQuery(deliveryKey, delivery);
  return {inventoryKey, inventoryView, selected, deliveryKey, deliveryView};
}

// Devices are routing targets, not credentials. This panel registers the
// current browser, shows only the caller's own devices, and renders delivery
// pointers that always route back into the project task controls.
function DevicePanel({organization, workspace, visible, onOpenTask, l}: {organization: string; workspace: Workspace; visible: boolean; onOpenTask: (pointer: DeliveryTaskPointer) => void; l: Labels}) {
  const [inventoryResult, setInventoryResult] = React.useState<DeviceSettledResult<Device[]>>();
  const [deliveryResult, setDeliveryResult] = React.useState<DeviceSettledResult<DeviceDeliveries>>();
  const [preferred, setPreferred] = React.useState("");
  const [label, setLabel] = React.useState("");
  const [revision, refresh] = React.useState(0);
  const [deliveryRevision, refreshDelivery] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const [mutationError, setMutationError] = React.useState<unknown>(null);
  const {inventoryKey, inventoryView, selected, deliveryKey, deliveryView} = deviceViewsForQuery(organization, workspace.id, preferred, revision, deliveryRevision, inventoryResult, deliveryResult);
  const active = inventoryView.status === "success" ? inventoryView.data.filter((device) => !device.revoked_at) : [];
  const openGeneration = React.useRef<string | undefined>(undefined);
  // Only the committed, visible delivery result may open a task. Clear this
  // synchronously when starting another read or device change as well.
  React.useLayoutEffect(() => {
    openGeneration.current = visible && !busy && inventoryView.status === "success" && deliveryView.status === "success" ? deliveryKey : undefined;
    return () => {openGeneration.current = undefined;};
  }, [visible, busy, inventoryView, deliveryView, deliveryKey]);
  const deviceID = React.useRef("");
  const platform = React.useMemo<Device["platform"]>(() => /Mobi|Android|iPhone/i.test(globalThis.navigator?.userAgent || "") ? "mobile" : "web", []);
  const key = (kind: string) => `workbench-device:${workspace.id}:${kind}:${globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random()}`}`;
  React.useEffect(() => {
    const controller = new AbortController();
    setInventoryResult(undefined);
    Backend.devices(organization, workspace.id, controller.signal).then((items) => {
      if (!controller.signal.aborted) {
        setInventoryResult({queryKey: inventoryKey, status: "success", data: items});
        setPreferred((current) => activeDeviceID(items, current));
      }
    }).catch((reason) => {if (!controller.signal.aborted) {setInventoryResult({queryKey: inventoryKey, status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, workspace.id, inventoryKey]);
  React.useEffect(() => {
    if (!selected || !deliveryKey) {setDeliveryResult(undefined); return;}
    const controller = new AbortController();
    setDeliveryResult(undefined);
    Backend.deliveries(organization, workspace.id, selected, 50, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setDeliveryResult({queryKey: deliveryKey, status: "success", data: value});}
    }).catch((reason) => {if (!controller.signal.aborted) {setDeliveryResult({queryKey: deliveryKey, status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, workspace.id, selected, deliveryKey]);
  const selectDevice = (id: string) => {
    if (busy || !active.some((device) => device.id === id)) {return;}
    if (selected !== id) {openGeneration.current = undefined; refreshDelivery((value) => value + 1);}
    setPreferred(id);
    deviceID.current = id;
    setMutationError(null);
  };
  const reloadInventory = () => {openGeneration.current = undefined; setMutationError(null); refresh((value) => value + 1);};
  const reloadDelivery = () => {openGeneration.current = undefined; refreshDelivery((value) => value + 1);};
  const register = async () => {
    if (busy || inventoryView.status !== "success" || active.length >= 20) {return;}
    openGeneration.current = undefined;
    setMutationError(null); setBusy(true);
    try {
      if (!deviceID.current) {deviceID.current = `dev-${globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`}`;}
      const device = await Backend.registerDevice(organization, workspace.id, {id: deviceID.current, label: label.trim() || `${platform} browser`, platform}, key("register"));
      setPreferred(device.id);
      setLabel("");
      reloadInventory();
    } catch (reason) {setMutationError(reason);}
    finally {setBusy(false);}
  };
  const revoke = async () => {
    if (!selected || busy) {return;}
    openGeneration.current = undefined;
    setMutationError(null); setBusy(true);
    try {
      await Backend.revokeDevice(organization, workspace.id, selected, key("revoke"));
      setPreferred("");
      reloadInventory();
    } catch (reason) {setMutationError(reason);}
    finally {setBusy(false);}
  };
  const acknowledge = async () => {
    if (!selected || busy || deliveryView.status !== "success" || !deliveryView.data.items.length) {return;}
    openGeneration.current = undefined;
    setMutationError(null); setBusy(true);
    try {
      await Backend.acknowledgeDeliveries(organization, workspace.id, selected, deliveryView.data.items.map((item) => item.id), key("ack"));
      reloadDelivery();
    } catch (reason) {setMutationError(reason);}
    finally {setBusy(false);}
  };
  const openTask = (id: string) => {
    if (!visible || busy || inventoryView.status !== "success" || deliveryView.status !== "success") {return;}
    const pointer = deliveryTaskPointerForView(openGeneration.current, deliveryKey, workspace.id, selected, deliveryView.data, id);
    if (!pointer) {return;}
    openGeneration.current = undefined;
    onOpenTask(pointer);
  };
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <h2 className="flex flex-wrap items-center gap-2 text-sm font-semibold leading-none tracking-tight"><Radio aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Devices and delivery", "设备与投递")}<Badge variant="outline" className="ml-auto">{l("Pointers only", "仅指针")}</Badge></h2>
      <p className="text-xs text-muted-foreground">{l("A device receives attention pointers, never message text, acceptance criteria or artifact bytes. Acknowledging hides a repeated pointer; it does not approve or take over anything.", "设备只接收待办指针，不包含消息正文、验收文本或 artifact 字节。确认只会隐藏重复指针，不会审批或接管。")}</p>
    </CardHeader>
    <CardContent className="min-w-0 space-y-3 px-3 sm:px-6">
      {Boolean(mutationError) && <ErrorNotice error={mutationError} l={l} retry={reloadInventory} />}
      {busy && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Saving device change…", "正在保存设备变更…")}</p>}
      <div className="flex flex-wrap items-end gap-2">
        <label className="flex min-w-0 flex-1 flex-col gap-1 text-xs text-muted-foreground">{l("This browser label", "本浏览器标签")}
          <input className={selectClass + " w-full"} value={label} maxLength={80} placeholder={l("e.g. Work laptop", "例如：工作笔记本")} onChange={(event) => setLabel(event.target.value)} />
        </label>
        <Button type="button" size="sm" disabled={busy || inventoryView.status !== "success" || active.length >= 20} onClick={register}>{l("Register this browser", "注册本浏览器")}</Button>
      </div>
      <DeviceInventoryResult view={inventoryView} selected={selected} busy={busy} onSelect={selectDevice} onRevoke={revoke} retry={reloadInventory} l={l} />
      <DeviceDeliveryResult view={deliveryView} busy={busy} onAcknowledge={acknowledge} onOpenTask={openTask} retry={reloadDelivery} l={l} />
    </CardContent>
  </Card>;
}

export function DeviceInventoryResult({view, selected, busy, onSelect, onRevoke, retry, l}: {
  view: DeviceReadView<Device[]>; selected: string; busy: boolean; onSelect: (id: string) => void; onRevoke: () => void; retry: () => void; l: Labels;
}) {
  if (view.status === "idle") {return null;}
  if (view.status === "loading") {return <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading devices…", "正在加载设备…")}</p>;}
  if (view.status === "error") {return <ErrorNotice error={view.error} l={l} retry={busy ? undefined : retry} />;}
  const devices = view.data;
  return <div className="flex flex-wrap gap-1.5">
    {devices.length === 0 ? <span className="text-xs text-muted-foreground">{l("No registered devices.", "尚无已注册设备。")}</span> : devices.map((device) => <button key={device.id} type="button" aria-pressed={selected === device.id} disabled={busy || Boolean(device.revoked_at)} onClick={() => onSelect(device.id)} className={`min-h-11 rounded-md border px-2.5 py-1.5 text-left text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:min-h-9 ${selected === device.id ? "border-primary bg-primary/5" : ""} ${device.revoked_at ? "opacity-50" : ""}`}>
      <span className="font-medium">{device.label}</span><span className="ml-1 text-muted-foreground">{device.platform}</span>{device.revoked_at ? <span className="ml-1 text-muted-foreground">{l("revoked", "已撤销")}</span> : null}
    </button>)}
    {selected && <Button type="button" size="sm" variant="outline" className="ml-auto" disabled={busy} onClick={onRevoke}>{l("Revoke selected", "撤销所选")}</Button>}
  </div>;
}

export function DeviceDeliveryResult({view, busy, onAcknowledge, onOpenTask, retry, l}: {
  view: DeviceReadView<DeviceDeliveries>; busy: boolean; onAcknowledge: () => void; onOpenTask?: (id: string) => void; retry: () => void; l: Labels;
}) {
  if (view.status === "idle") {return null;}
  const deliveries = view.status === "success" ? view.data : undefined;
  return <div className="space-y-2 rounded-md border p-3">
    <div className="flex flex-wrap items-center gap-2"><h3 className="text-sm font-medium">{l("Pending pointers", "待处理指针")}</h3>{deliveries && <Badge variant="outline">{deliveries.counts.total}</Badge>}<Button type="button" size="sm" variant="outline" className="ml-auto" disabled={busy || !deliveries?.items.length} onClick={onAcknowledge}>{l("Acknowledge shown", "确认已显示")}</Button></div>
    {view.status === "loading" && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading delivery pointers…", "正在加载投递指针…")}</p>}
    {view.status === "error" && <ErrorNotice error={view.error} l={l} retry={busy ? undefined : retry} />}
    {deliveries?.truncated && <p className="text-[11px] text-muted-foreground">{l("List truncated; counts cover the whole pending set.", "列表已截断，计数覆盖全部待处理项。")}</p>}
    {deliveries && deliveries.items.length === 0 ? <p className="py-4 text-center text-xs text-muted-foreground">{deliveries.counts.total === 0 ? l("Nothing pending for this device.", "此设备当前没有待处理项。") : l("No pointers in this page.", "本页没有投递指针。")}</p> : deliveries?.items.map((item) => <div key={item.id} className="min-w-0 rounded border p-2">
      <div className="flex flex-wrap items-center gap-2"><Badge variant={item.kind === "alert" ? "outline" : "default"}>{l(...attentionKindLabels[item.kind])}</Badge><span className="text-xs font-medium">{item.title}</span><span className="ml-auto font-mono text-[10px] text-muted-foreground">v{item.version}</span></div>
      <p className="mt-1 break-words text-[11px] text-muted-foreground">{attentionReasonLabels[item.reason] ? l(...attentionReasonLabels[item.reason]) : item.reason} · <span className="font-mono">{item.project_id}/{item.task_id}</span></p>
      {onOpenTask && <Button type="button" size="sm" variant="outline" className="mt-2" disabled={busy} aria-label={l(`Open delivery task: ${item.title}`, `打开投递任务：${item.title}`)} onClick={() => onOpenTask(item.id)}>{l("Open task", "打开任务")}</Button>}
    </div>)}
  </div>;
}

type ReplaySettledResult =
  | {queryKey: string; status: "success"; data: Replay}
  | {queryKey: string; status: "error"; error: unknown};

export function replayViewForQuery(valid: boolean, queryKey: string, result?: ReplaySettledResult): ReplaySettledResult | {status: "invalid" | "loading"} {
  if (!valid) {return {status: "invalid"};}
  if (result?.queryKey !== queryKey) {return {status: "loading"};}
  return result;
}

function ReplayPanel({organization, project, tasks, l}: {organization: string; project: Project; tasks: Task[]; l: Labels}) {
  const [scope, setScope] = React.useState("");
  const [cursor, setCursor] = React.useState("0");
  const [cursors, setCursors] = React.useState<number[]>([0]);
  const [messageCursors, setMessageCursors] = React.useState<number[]>([0]);
  const [result, setResult] = React.useState<ReplaySettledResult>();
  const [revision, refresh] = React.useState(0);
  const cursorErrorID = React.useId();
  const after = cursors[cursors.length - 1];
  const messageAfter = messageCursors[messageCursors.length - 1];
  const parsed = Number(cursor);
  const valid = cursor.trim() !== "" && Number.isSafeInteger(parsed) && parsed >= 0;
  const queryKey = JSON.stringify([organization, project.id, scope, after, parsed, messageAfter, revision]);
  const view = replayViewForQuery(valid, queryKey, result);
  const loading = view.status === "loading";
  const data = view.status === "success" ? view.data : undefined;
  React.useEffect(() => {
    if (!valid) {setResult(undefined); return;}
    const controller = new AbortController();
    setResult(undefined);
    // Reading history must never touch the live subscription cursor, so this
    // panel keeps its own paging stacks and issues GET only.
    Backend.replay(organization, project.id, {task: scope || undefined, after, through: parsed, message_after: messageAfter, limit: 20}, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setResult({queryKey, status: "success", data: value});}
    }).catch((reason) => {if (!controller.signal.aborted) {setResult({queryKey, status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, project.id, scope, parsed, valid, after, messageAfter, queryKey]);
  const taskNames = new Map(tasks.map((task) => [task.id, task.title]));
  const messages = data?.messages ?? [];
  const pageButtons = (stack: number[], setStack: React.Dispatch<React.SetStateAction<number[]>>, next?: number) => <div className="mt-2 flex flex-wrap gap-2">
    <Button size="sm" variant="outline" disabled={loading || stack.length <= 1} onClick={() => setStack((previous) => previous.slice(0, -1))}>{l("Previous", "上一页")}</Button>
    <Button size="sm" variant="outline" disabled={loading || !next} onClick={() => {if (next) {setStack((previous) => [...previous, next]);}}}>{l("Next", "下一页")}</Button>
  </div>;
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <h3 className="flex flex-wrap items-center gap-2 text-sm font-semibold leading-none tracking-tight"><History aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("State & session replay", "状态与会话回放")}<Badge variant="outline" className="ml-auto border-emerald-500/30 text-emerald-700 dark:text-emerald-300">{l("Read-only · no side effects", "只读 · 无副作用")}</Badge></h3>
      <p className="text-xs text-muted-foreground">{l("Rebuilds task states from the event log at a chosen cursor. Replaying never re-runs a task, re-sends a message or calls an adapter.", "按游标从事件日志重建任务状态。回放不会重新执行任务、重发消息或调用 Adapter。")}</p>
    </CardHeader>
    <CardContent className="min-w-0 space-y-3 px-3 sm:px-6">
      <div className="grid min-w-0 items-end gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(130px,auto)_auto]">
        <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Replay scope", "回放范围")}<select className={selectClass} value={scope} onChange={(event) => {setScope(event.target.value); setCursors([0]); setMessageCursors([0]);}}><option value="">{l("Whole project (states only)", "整个项目（仅状态）")}</option>{tasks.map((task) => <option key={task.id} value={task.id}>{task.id} · {task.title}</option>)}</select></label>
        <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Cursor (0 = latest)", "游标（0 表示最新）")}<input className={selectClass} type="number" min={0} max={Number.MAX_SAFE_INTEGER} step={1} aria-invalid={!valid} aria-describedby={!valid ? cursorErrorID : undefined} value={cursor} onChange={(event) => {setCursor(event.target.value); setCursors([0]); setMessageCursors([0]);}} /></label>
        <Button type="button" size="sm" variant="outline" disabled={loading || !valid} onClick={() => refresh((value) => value + 1)}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Reload", "重新加载")}</Button>
      </div>
      {!valid && <p id={cursorErrorID} role="alert" className="text-xs text-amber-700 dark:text-amber-300">{l("Enter a whole-number cursor from 0 to 9,007,199,254,740,991.", "请输入 0 至 9,007,199,254,740,991 之间的整数游标。")}</p>}
      {view.status === "error" && <ErrorNotice error={view.error} l={l} retry={() => refresh((value) => value + 1)} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading replay…", "正在加载回放…")}</p> : data && <div className="min-w-0 space-y-4">
        <p className="text-xs text-muted-foreground">{l(`Cursor ${data.through} of ${data.latest} events`, `游标 ${data.through} / 共 ${data.latest} 条事件`)} · {l(`${data.frames.length} frames on this page`, `本页 ${data.frames.length} 帧`)}{data.truncated && ` · ${l("more frames available", "还有后续帧")}`}</p>
        <div className="min-w-0">
          <h4 className="mb-2 text-xs font-semibold">{l("Reconstructed task states", "重建的任务状态")}</h4>
          {data.states.length === 0 ? <p className="text-xs text-muted-foreground">{l("No task state exists at this cursor.", "该游标处尚无任务状态。")}</p> : <div className="max-h-64 overflow-y-auto rounded-md border">{data.states.map((state) => <div key={state.task_id} className="grid min-w-0 items-center gap-1 border-b px-3 py-2 last:border-b-0 sm:grid-cols-[minmax(0,1fr)_auto_auto]"><div className="min-w-0"><div className="break-all font-mono text-[11px]">{state.task_id}</div><div className="break-words text-[11px] text-muted-foreground">{taskNames.get(state.task_id) || state.event_type}</div></div><Status state={state.state} l={l} /><span className="font-mono text-[11px] tabular-nums text-muted-foreground">v{state.task_version} · #{state.sequence}</span></div>)}</div>}
          <p className="mt-2 text-[11px] text-muted-foreground">{l("States are derived only from the event log. Budget and usage are not reconstructed.", "状态仅由事件日志推导，不重建预算与消耗。")}</p>
        </div>
        <div className="min-w-0 border-t pt-3">
          <h4 className="mb-2 text-xs font-semibold">{l("Event frames", "事件帧")}</h4>
          {data.frames.length === 0 ? <p className="text-xs text-muted-foreground">{l("No events in this window.", "该窗口内没有事件。")}</p> : <div className="max-h-72 overflow-y-auto rounded-md border">{data.frames.map((frame) => <div key={frame.event_id} className="grid min-w-0 gap-1 border-b px-3 py-2 last:border-b-0 sm:grid-cols-[65px_minmax(0,1fr)_auto]"><span className="font-mono text-[11px] tabular-nums text-muted-foreground">#{frame.sequence}</span><div className="min-w-0"><div className="break-words text-xs font-medium">{frame.type}</div><div className="mt-1 break-all text-[11px] text-muted-foreground">{frame.task_id || project.id} · {frame.actor}</div></div><div className="text-[11px] text-muted-foreground">{formatTime(frame.created_at)}</div></div>)}</div>}
          {pageButtons(cursors, setCursors, data.next_after)}
        </div>
        {scope && <div className="min-w-0 border-t pt-3">
          <h4 className="mb-2 text-xs font-semibold">{l("Session transcript", "会话记录")}</h4>
          <p className="mb-2 text-[11px] text-muted-foreground">{l("The transcript has its own cursor; it is not interleaved with event frames by timestamp.", "会话记录使用独立游标，不按时间戳与事件帧交织排序。")}</p>
          {messages.length === 0 ? <p className="text-xs text-muted-foreground">{l("No messages in this window.", "该窗口内没有消息。")}</p> : <div className="max-h-72 space-y-2 overflow-y-auto">{messages.map((message) => <div key={message.message_id} className="rounded-md border p-2"><div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground"><span className="font-mono">#{message.sequence}</span><span>{l(...messageTypeLabels[message.message_type])} · {formatTime(message.created_at)}</span></div>{message.redacted_at ? <p className="mt-1 text-xs text-muted-foreground">{message.redaction_reason ? l(...redactionReasonLabels[message.redaction_reason]) : l("Redacted", "已脱敏")} · {formatTime(message.redacted_at)}</p> : <p className="mt-1 whitespace-pre-wrap break-words text-xs">{messagePreview(message)}</p>}</div>)}</div>}
          {pageButtons(messageCursors, setMessageCursors, data.next_message_after)}
        </div>}
      </div>}
    </CardContent>
  </Card>;
}


// The observability panel renders the same OTLP documents the governed API
// exports. It is a read-only projection: gauges and spans are displayed, never
// merged into the live event stream, and every request is a GET.
type ObservabilityReadState<T> =
  | {status: "loading"}
  | {status: "success"; data: T}
  | {status: "error"; error: unknown};

export function ObservabilityResult({state, empty, loadingMessage, emptyMessage, l, retry, children}: {
  state: ObservabilityReadState<unknown>;
  empty: boolean;
  loadingMessage: string;
  emptyMessage: string;
  l: Labels;
  retry: () => void;
  children: React.ReactNode;
}) {
  if (state.status === "loading") {
    return <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{loadingMessage}</p>;
  }
  if (state.status === "error") {
    return <ErrorNotice error={state.error} l={l} retry={retry} />;
  }
  return empty ? <p className="text-xs text-muted-foreground">{emptyMessage}</p> : <>{children}</>;
}

function ObservabilityPanel({organization, project, l}: {organization: string; project: Project; l: Labels}) {
  const [metricsState, setMetricsState] = React.useState<ObservabilityReadState<MetricExport>>({status: "loading"});
  const [tracePage, setTracePage] = React.useState(0);
  const [tracesState, setTracesState] = React.useState<ObservabilityReadState<TraceExport>>({status: "loading"});
  const [revision, refresh] = React.useState(0);
  const loading = metricsState.status === "loading" || tracesState.status === "loading";
  const metrics = metricsState.status === "success" ? metricsState.data : undefined;
  const traces = tracesState.status === "success" ? tracesState.data : undefined;
  React.useEffect(() => {
    const controller = new AbortController();
    setMetricsState({status: "loading"});
    Backend.metrics(organization, project.id, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setMetricsState({status: "success", data: value});}
    }).catch((reason) => {if (!controller.signal.aborted) {setMetricsState({status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, project.id, revision]);
  React.useEffect(() => {
    const controller = new AbortController();
    setTracesState({status: "loading"});
    Backend.traces(organization, project.id, {after: tracePage, limit: 20}, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setTracesState({status: "success", data: value});}
    }).catch((reason) => {if (!controller.signal.aborted) {setTracesState({status: "error", error: reason});}});
    return () => controller.abort();
  }, [organization, project.id, tracePage, revision]);
  const gauges: Array<{name: string; value: number}> = [];
  for (const resource of metrics?.otlp.resourceMetrics ?? []) {
    for (const scope of resource.scopeMetrics ?? []) {
      for (const metric of scope.metrics ?? []) {
        const points = (metric.sum ?? metric.gauge)?.data_points ?? [];
        for (const point of points) {
          const value = point.as_int ?? point.as_double;
          if (typeof value === "number") {gauges.push({name: metric.name ?? "", value});}
        }
      }
    }
  }
  const spans: Array<{name: string; status: string; task: string}> = [];
  for (const resource of traces?.otlp.resourceSpans ?? []) {
    for (const scope of resource.scopeSpans ?? []) {
      for (const span of scope.spans ?? []) {
        const task = (span.attributes ?? []).find((attribute) => attribute.key === "cc.task.id")?.value?.as_string ?? "";
        spans.push({name: span.name ?? "", status: span.status?.code ?? "UNSET", task});
      }
    }
  }
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <h3 className="flex flex-wrap items-center gap-2 text-sm font-semibold leading-none tracking-tight"><Gauge aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Observability", "可观测性")}<Badge variant="outline" className="ml-auto border-emerald-500/30 text-emerald-700 dark:text-emerald-300">{l("Read-only · no side effects", "只读 · 无副作用")}</Badge></h3>
      <p className="text-xs text-muted-foreground">{l("Renders the exported OTLP cost/resource gauges and execution trace spans. Execution output and error text are never exported.", "渲染已导出的 OTLP 成本/资源指标与执行追踪跨度。执行输出与错误文本不会被导出。")}</p>
    </CardHeader>
    <CardContent className="min-w-0 space-y-4 px-3 sm:px-6">
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" size="sm" variant="outline" disabled={loading} onClick={() => refresh((value) => value + 1)}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Reload", "重新加载")}</Button>
        {metrics && <span className="text-[11px] text-muted-foreground">{l(`Gauges as of ${formatTime(metrics.generated_at)}`, `指标截至 ${formatTime(metrics.generated_at)}`)}</span>}
      </div>
      <div className="min-w-0">
        <h4 className="mb-2 text-xs font-semibold">{l("Cost & resource gauges", "成本与资源指标")}</h4>
        <ObservabilityResult state={metricsState} empty={gauges.length === 0} loadingMessage={l("Loading gauges…", "正在加载指标…")} emptyMessage={l("No gauges exported for this project yet.", "该项目暂无已导出指标。")} l={l} retry={() => refresh((value) => value + 1)}>
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">{gauges.map((gauge) => <div key={`${gauge.name}:${gauge.value}`} className="rounded-md border px-3 py-2"><div className="break-all text-[11px] text-muted-foreground">{gauge.name}</div><div className="font-mono text-sm tabular-nums">{gauge.value}</div></div>)}</div>
        </ObservabilityResult>
      </div>
      <div className="min-w-0 border-t pt-3">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-xs font-semibold">{l("Execution trace spans", "执行追踪跨度")}</h4>
          <div className="flex gap-2">
            <Button type="button" size="sm" variant="outline" disabled={loading || tracePage <= 0} onClick={() => setTracePage(0)}>{l("First", "首页")}</Button>
            <Button type="button" size="sm" variant="outline" disabled={loading || !traces?.next_after} onClick={() => {if (traces?.next_after !== undefined) {setTracePage(traces.next_after);}}}>{l("Next", "下一页")}</Button>
          </div>
        </div>
        {traces && <p className="text-[11px] text-muted-foreground">{l(`Cursor ${traces.after}${traces.truncated ? " · more spans available" : " · end of window"}`, `游标 ${traces.after}${traces.truncated ? " · 还有后续跨度" : " · 窗口末尾"}`)}</p>}
        <ObservabilityResult state={tracesState} empty={spans.length === 0} loadingMessage={l("Loading spans…", "正在加载跨度…")} emptyMessage={l("No trace spans in this window.", "该窗口内没有追踪跨度。")} l={l} retry={() => refresh((value) => value + 1)}>
          <div className="max-h-64 overflow-y-auto rounded-md border">{spans.map((span) => <div key={`${span.name}:${span.task}`} className="grid min-w-0 items-center gap-1 border-b px-3 py-2 last:border-b-0 sm:grid-cols-[minmax(0,1fr)_auto_auto]"><div className="min-w-0"><div className="break-words text-xs font-medium">{span.name}</div><div className="break-all text-[11px] text-muted-foreground">{span.task || project.id}</div></div><Badge variant="outline" className="text-[10px]">{span.status}</Badge></div>)}</div>
        </ObservabilityResult>
      </div>
    </CardContent>
  </Card>;
}

function LiveProject({organization, workspace, project, initialTaskID, secretStoreAvailable, onMessageActivity, onLifecycleChange, l}: {organization: string; workspace: Workspace; project: Project; initialTaskID?: string; secretStoreAvailable?: boolean; onMessageActivity: () => void; onLifecycleChange: () => void; l: Labels}) {
  const [viewLoads] = React.useState(() => createProjectTaskViewLoads(initialTaskID));
  const [reload, setReload] = React.useState(() => viewLoads.current());
  const revision = reload.revision;
  const [snapshot, setSnapshot] = React.useState<ProjectSnapshot | null>(null);
  const [workspaceRoles, setWorkspaceRoles] = React.useState<AgentRole[]>([]);
  const [error, setError] = React.useState<unknown>(null);
  const [taskSelection, setSelected] = React.useState<string | undefined>(initialTaskID !== undefined ? "" : undefined);
  const selected = taskSelection ?? "";
  const [attentionNavigation, setAttentionNavigation] = React.useState<AttentionTaskNavigation>();
  const [history, setHistory] = React.useState<{taskID: string; data: Deliverables}>();
  const [historyError, setHistoryError] = React.useState<{taskID: string; reason: unknown}>();
  const [facts, setFacts] = React.useState<{taskID: string; data: TaskFactModel}>();
  const [factsError, setFactsError] = React.useState<{taskID: string; reason: unknown}>();
  const [recoveryEvidence, setRecoveryEvidence] = React.useState<{taskID: string; data: RecoveryEvidencePoint}>();
  const [recoveryError, setRecoveryError] = React.useState<{taskID: string; reason: unknown}>();
  const [messages, setMessages] = React.useState<ProjectMessage[]>([]);
  const [governanceRevision, refreshGovernance] = React.useState(0);
  const [messageError, setMessageError] = React.useState<unknown>(null);
  const [readState, setReadState] = React.useState<MessageReadState>();
  const [readError, setReadError] = React.useState<unknown>(null);
  const [readBusy, setReadBusy] = React.useState(false);
  const readBusyRef = React.useRef(false);
  const [subscription, setSubscription] = React.useState<Subscription>();
  const [batch, setBatch] = React.useState<EventBatch>();
  const [subscriptionError, setSubscriptionError] = React.useState<unknown>(null);
  const [busy, setBusy] = React.useState(false);
  const [more, setMore] = React.useState(false);
  const [historyCursor, setHistoryCursor] = React.useState(0);
  const [live, setLive] = React.useState(false);
  const [liveStatus, setLiveStatus] = React.useState<"connecting" | "open" | "retrying" | "closed">("connecting");
  const [liveError, setLiveError] = React.useState<unknown>(null);
  const busyRef = React.useRef(false);
  const cursorRef = React.useRef(0);
  const messageCursorRef = React.useRef(0);
  const messageEpoch = React.useRef(0);
  const reloadScheduler = React.useRef<ReturnType<typeof createCoalescedRefresh> | undefined>(undefined);
  const refresh = React.useCallback(() => {
    const request = viewLoads.begin();
    setAttentionNavigation(undefined);
    setReload(request);
  }, [viewLoads]);
  const openAttentionTask = React.useCallback((id: string) => {
    const request = viewLoads.begin(id);
    setAttentionNavigation(undefined);
    // Do not request task-specific records for an unconfirmed pointer or
    // leave the previous task's controls available during the read.
    setSelected("");
    setSnapshot(null);
    setReload(request);
  }, [viewLoads]);
  const selectTask = React.useCallback((id: string) => {
    setAttentionNavigation(undefined);
    setSelected(id);
  }, []);
  const handleAttentionNavigation = React.useCallback((revision: number) => {
    setAttentionNavigation((previous) => consumeAttentionTaskFocus(previous, revision));
  }, []);
  const clearIfDenied = React.useCallback((reason: unknown) => {
    if (reason instanceof Backend.CommandCenterError && (reason.status === 401 || reason.status === 403 || reason.code === "host_denied")) {
      viewLoads.invalidateRead();
      setAttentionNavigation(undefined);
      reloadScheduler.current?.stop();
      messageEpoch.current += 1; messageCursorRef.current = 0;
      setMessages([]); setReadState(undefined); setHistory(undefined); setFacts(undefined); setRecoveryEvidence(undefined); setSnapshot(null);
      setLive(false); setLiveStatus("closed"); setError(reason);
    }
  }, [viewLoads]);
  const acceptReadState = React.useCallback((next: MessageReadState) => {
    setReadState((previous) => !previous || next.version > previous.version || (next.version === previous.version && next.latest_sequence >= previous.latest_sequence) ? next : previous);
  }, []);
  const loadReadState = React.useCallback(async (signal?: AbortSignal) => {
    const request = viewLoads.current();
    if (!viewLoads.isCurrent(request)) {return;}
    try {
      const next = await Backend.messageReadState(organization, project.id, undefined, signal);
      if (!signal?.aborted && viewLoads.isCurrent(request)) {acceptReadState(next); setReadError(null);}
    } catch (reason) {
      if (!signal?.aborted && viewLoads.isCurrent(request)) {setReadError(reason); clearIfDenied(reason);}
    }
  }, [organization, project.id, viewLoads, acceptReadState, clearIfDenied]);
  const resetMessagePages = React.useCallback(() => {
    messageEpoch.current += 1; messageCursorRef.current = 0; setMessages([]);
  }, []);
  const loadMessagePage = React.useCallback(async (signal?: AbortSignal) => {
    // Advance only from ordered pages, never from a send response. A new message
    // could have been appended after other, not-yet-loaded messages.
    const epoch = messageEpoch.current;
    const request = viewLoads.current();
    if (!viewLoads.isCurrent(request)) {return;}
    try {
      const incoming = await Backend.messages(organization, project.id, messageCursorRef.current, undefined, signal);
      if (signal?.aborted || epoch !== messageEpoch.current || !viewLoads.isCurrent(request)) {return;}
      if (incoming.length > 0) {messageCursorRef.current = Math.max(messageCursorRef.current, ...incoming.map((message) => message.sequence));}
      setMessages((previous) => mergeMessages(previous, incoming));
      setMessageError(null);
    } catch (reason) {
      if (!signal?.aborted && epoch === messageEpoch.current && viewLoads.isCurrent(request)) {setMessageError(reason); clearIfDenied(reason);}
    }
    if (!signal?.aborted && epoch === messageEpoch.current && viewLoads.isCurrent(request)) {await loadReadState(signal);}
  }, [organization, project.id, viewLoads, loadReadState, clearIfDenied]);
  // Events are invalidations for the human record view. A single-flight read
  // reconciles authoritative data without starving on a busy project.
  const refreshLive = React.useCallback(() => {
    if (!viewLoads.deferLiveRefresh()) {reloadScheduler.current?.request();}
  }, [viewLoads]);
  React.useEffect(() => {
    const scheduler = createCoalescedRefresh(async (signal) => {
      if (viewLoads.deferLiveRefresh(reload)) {return;}
      const snapshotRead = Backend.snapshot(organization, project, signal).then((data) => {
        if (signal.aborted || !viewLoads.isCurrent(reload)) {return;}
        setSnapshot((previous) => previous ? {...data, events: mergeEvents(previous.events, data.events)} : data);
        setHistoryCursor((previous) => Math.max(previous, eventCursor(data.events)));
        setSelected((previous) => reconcileProjectTaskSelection(data.graph.tasks, previous));
      }).catch((reason) => {if (!signal.aborted && viewLoads.isCurrent(reload)) {setLiveError(reason); clearIfDenied(reason);}});
      await Promise.all([snapshotRead, loadMessagePage(signal)]);
    }, 400, (reason) => {if (viewLoads.isCurrent(reload)) {setLiveError(reason); clearIfDenied(reason);}});
    reloadScheduler.current = scheduler;
    return () => {scheduler.stop(); if (reloadScheduler.current === scheduler) {reloadScheduler.current = undefined;}};
  }, [organization, project, reload, viewLoads, clearIfDenied, loadMessagePage]);
  React.useEffect(() => {
    if (!viewLoads.isCurrent(reload)) {return;}
    const controller = new AbortController();
    setAttentionNavigation(undefined);
    setSnapshot(null); setError(null); setBatch(undefined); setSubscription(undefined); setSubscriptionError(null); setMessageError(null);
    resetMessagePages();
    void loadMessagePage(controller.signal);
    Backend.snapshot(organization, project, controller.signal).then((data) => {
      if (controller.signal.aborted) {return;}
      const accepted = viewLoads.acceptSnapshot(reload, data.graph.tasks);
      if (!accepted) {return;}
      const cursor = eventCursor(data.events);
      setHistoryCursor((previous) => Math.max(previous, cursor));
      cursorRef.current = Math.max(cursorRef.current, cursor);
      setSnapshot((previous) => previous ? {...data, events: mergeEvents(previous.events, data.events)} : data);
      setMore(data.events.length >= 50);
      if (accepted.navigation) {
        setSelected(accepted.navigation.status === "found" ? accepted.navigation.taskID : "");
        setAttentionNavigation(accepted.navigation);
      } else {
        setSelected((previous) => reconcileProjectTaskSelection(data.graph.tasks, previous));
      }
      if (accepted.followupLiveRefresh) {reloadScheduler.current?.request();}
    }).catch((reason) => {
      if (!controller.signal.aborted && viewLoads.isCurrent(reload)) {
        viewLoads.invalidateRead(reload);
        setError(reason);
      }
    });
    Backend.subscriptions(organization, project.id, controller.signal).then((items) => {
      if (!controller.signal.aborted && viewLoads.isCurrent(reload)) {setSubscription(items.find((item) => item.id === "workbench"));}
    }).catch((reason) => {if (!controller.signal.aborted && viewLoads.isCurrent(reload)) {setSubscriptionError(reason); clearIfDenied(reason);}});
    Backend.roles(organization, workspace.id, controller.signal).then((items) => {
      if (!controller.signal.aborted && viewLoads.isCurrent(reload)) {setWorkspaceRoles(items);}
    }).catch((reason) => {if (!controller.signal.aborted && viewLoads.isCurrent(reload)) {clearIfDenied(reason);}});
    return () => controller.abort();
  }, [organization, workspace.id, project, reload, viewLoads, clearIfDenied, loadMessagePage, resetMessagePages]);
  React.useEffect(() => {
    const controller = new AbortController();
    setHistory(undefined); setHistoryError(undefined);
    setFacts(undefined); setFactsError(undefined);
    setRecoveryEvidence(undefined); setRecoveryError(undefined);
    const acceptRead = () => !controller.signal.aborted && viewLoads.isCurrent(reload);
    if (selected && acceptRead() && !viewLoads.isAwaitingAttention(reload)) {
      Backend.deliverables(organization, project.id, selected, controller.signal).then((data) => {if (acceptRead()) {setHistory({taskID: selected, data});}}).catch((reason) => {if (acceptRead()) {setHistoryError({taskID: selected, reason}); clearIfDenied(reason);}});
      Backend.taskFacts(organization, project.id, selected, controller.signal).then((data) => {if (acceptRead()) {setFacts({taskID: selected, data});}}).catch((reason) => {if (acceptRead()) {setFactsError({taskID: selected, reason}); clearIfDenied(reason);}});
      Backend.taskRecoveryEvidence(organization, project.id, selected, controller.signal).then((data) => {if (acceptRead()) {setRecoveryEvidence({taskID: selected, data});}}).catch((reason) => {if (acceptRead()) {setRecoveryError({taskID: selected, reason}); clearIfDenied(reason);}});
    }
    return () => controller.abort();
  }, [organization, project.id, selected, reload, viewLoads, clearIfDenied]);
  React.useEffect(() => {
    if (!live) {return;}
    let stopped = false;
    let attempts = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let close: (() => void) | undefined;
    const reconnect = (code: number) => {
      if (stopped) {return;}
      if (attempts >= 3) {
        setLiveStatus("closed"); setLive(false);
        setLiveError(new Backend.CommandCenterError(code === 1001 || code === 1012 ? 503 : 0, code === 1001 || code === 1012 ? "stream_unavailable" : "stream_closed"));
        return;
      }
      attempts += 1;
      setLiveStatus("retrying");
      retry = setTimeout(connect, Backend.streamRetryDelay(attempts));
    };
    const connect = () => {
      if (stopped) {return;}
      setLiveStatus("connecting");
      try {close = Backend.openEventStream(organization, project.id, cursorRef.current, {
        onMessage: (message) => {
          if (stopped) {return;}
          setLiveStatus("open");
          setLiveError(null);
          cursorRef.current = Math.max(cursorRef.current, message.cursor);
          // A ready frame alone does not prove a stable connection. A valid
          // heartbeat or event resets the reconnect budget, including idle projects.
          if (message.type !== "ready") {attempts = 0;}
          if (message.type !== "event" || !message.event) {return;}
          const event = message.event;
          if (event.type === "message.redacted") {
            // A redaction may cover a previously loaded page. Drop that local
            // cache immediately and invalidate responses from older reads.
            resetMessagePages(); refreshGovernance((value) => value + 1); onMessageActivity();
          } else if (event.type === "message.retention_changed") {refreshGovernance((value) => value + 1);}
          // event_id, not sequence or arrival time, is the dedupe boundary:
          // a reconnect may replay the event that was already rendered.
          setSnapshot((previous) => previous ? {...previous, events: mergeEvents(previous.events, [event])} : previous);
          refreshLive();
        },
        onError: (reason) => {if (!stopped) {setLiveError(reason);}},
        onClose: ({code}) => {
          if (stopped) {return;}
          if (code === 1008) {
            setLiveStatus("closed"); setLive(false);
            const denied = new Backend.CommandCenterError(403, "stream_denied");
            resetMessagePages(); clearIfDenied(denied); setLiveError(denied);
            return;
          }
          if (code === 1002 || code === Backend.streamClientProtocolCode) {
            setLiveStatus("closed"); setLive(false);
            setLiveError(new Backend.CommandCenterError(200, "invalid_response"));
            return;
          }
          reconnect(code);
        },
      });} catch (failure) {
        if (stopped) {return;}
        setLiveError(failure);
        if (failure instanceof Backend.CommandCenterError && failure.code === "invalid_response") {setLiveStatus("closed"); setLive(false);} else {reconnect(1006);}
      }
    };
    connect();
    return () => {stopped = true; if (retry) {clearTimeout(retry);} close?.();};
  }, [organization, project.id, live, refreshLive, resetMessagePages, onMessageActivity, clearIfDenied]);

  const run = async (action: () => Promise<void>) => {
    if (busyRef.current) {return;}
    busyRef.current = true;
    setBusy(true); setSubscriptionError(null);
    try {await action();} catch (reason) {setSubscriptionError(reason); clearIfDenied(reason);} finally {busyRef.current = false; setBusy(false);}
  };
  const enable = () => run(async () => {
    const result = await Backend.createSubscription(organization, project.id, "workbench", `workbench-create:${project.id}`);
    setSubscription(result);
  });
  const poll = () => run(async () => {
    if (!subscription) {return;}
    const next = await Backend.pollSubscription(organization, project.id, subscription.id);
    setBatch(next); setSubscription(next.subscription);
    setSnapshot((previous) => previous ? {...previous, events: mergeEvents(previous.events, next.events)} : previous);
  });
  const acknowledge = () => run(async () => {
    if (!batch || batch.events.length === 0) {return;}
    const cursor = eventCursor(batch.events);
    const state = batch.subscription;
    setSubscription(await Backend.acknowledgeSubscription(organization, project.id, state, cursor, `workbench-ack:${project.id}:${state.id}:${state.version}:${cursor}`));
    setBatch(undefined);
  });
  const loadMore = () => run(async () => {
    if (!snapshot) {return;}
    const next = await Backend.events(organization, project.id, historyCursor);
    setMore(next.length >= 50);
    if (next.length > 0) {setHistoryCursor(eventCursor(next));}
    setSnapshot((previous) => previous ? {...previous, events: mergeEvents(previous.events, next)} : previous);
  });
  const sendMessage = async (value: NewProjectMessage, key: string) => {
    const created = await Backend.sendMessage(organization, project.id, value, key);
    await loadMessagePage();
    onMessageActivity();
    return created;
  };
  const redactMessage: RedactAction = async (id, reason, key) => {
    try {
      await Backend.redactMessage(organization, project.id, id, reason, key);
      resetMessagePages();
      refreshGovernance((value) => value + 1); onMessageActivity();
      await loadMessagePage();
    } catch (failure) {
      if (failure instanceof Backend.CommandCenterError && failure.status === 409) {
        resetMessagePages(); await loadMessagePage();
      }
      clearIfDenied(failure);
      throw failure;
    }
  };
  const promoteMessage = async (message: ProjectMessage, key: string) => {
    if (!message.task_id) {return;}
    try {
      await Backend.promoteContextNote(organization, project.id, message.task_id, message.message_id, message.sequence, key);
      refresh();
    } catch (failure) {
      clearIfDenied(failure);
      throw failure;
    }
  };
  const markRead = async () => {
    const cursor = messages.at(-1)?.sequence ?? 0;    if (readBusyRef.current || !readState || cursor <= readState.cursor || cursor > readState.latest_sequence) {return;}
    readBusyRef.current = true; setReadBusy(true); setReadError(null);
    try {
      acceptReadState(await Backend.markMessagesRead(organization, project.id, readState, cursor, `workbench-message-read:${project.id}:${readState.version}:${cursor}`));
      await loadReadState();
      onMessageActivity();
    } catch (reason) {
      // Stale versions require an explicit new acknowledgement after refresh.
      await loadReadState();
      setReadError(reason); clearIfDenied(reason);
    } finally {
      readBusyRef.current = false; setReadBusy(false);
    }
  };
  if (error) {return <ErrorNotice error={error} l={l} retry={refresh} />;}
  if (!snapshot) {return <div role="status" aria-live="polite" className="py-12 text-center text-sm text-muted-foreground">{viewLoads.isAwaitingAttention(reload) ? l("Opening task from attention…", "正在从待办打开任务…") : l("Loading project records…", "正在加载项目记录…")}</div>;}
  const connectionControls = <div className="min-w-0 space-y-2">
    <div className="flex flex-wrap items-center gap-2"><Button size="sm" variant={live ? "default" : "outline"} onClick={() => {setLiveError(null); setLive(!live);}}><Radio aria-hidden="true" className={`h-3.5 w-3.5 ${live ? "animate-pulse" : ""}`} />{live ? l("Stop live updates", "停止实时更新") : l("Live updates", "实时更新")}</Button><Button size="sm" variant="outline" disabled={busy} onClick={() => refresh()}><RefreshCw aria-hidden="true" className="h-3.5 w-3.5" />{l("Refresh", "刷新")}</Button></div>
    <p role="status" className="break-words text-xs text-muted-foreground">{!live ? l("Manual refresh mode", "手动刷新模式") : liveStatus === "open" ? l(`Streaming, resume after #${cursorRef.current}`, `实时更新中，游标 #${cursorRef.current}`) : liveStatus === "retrying" ? l("Reconnecting from the last event id…", "正在从最后事件续传…") : liveStatus === "connecting" ? l("Opening stream…", "正在建立事件流…") : l("Stream closed", "事件流已关闭")}</p>
    {Boolean(liveError) && <ErrorNotice error={liveError} l={l} retry={() => {setLiveError(null); setLive(true);}} />}
  </div>;
  const controls = <div className="space-y-2">
    <div className="flex flex-wrap items-center gap-2"><Button size="sm" variant="outline" disabled={busy || !more} onClick={loadMore}>{l("More history", "更多历史")}</Button>{subscription ? <><Button size="sm" variant="outline" disabled={busy} onClick={poll}>{l("Read subscription", "读取订阅")}</Button><Button size="sm" disabled={busy || !batch?.events.length} onClick={acknowledge}>{l("Acknowledge", "确认已读")}</Button></> : <Button size="sm" variant="outline" disabled={busy} onClick={enable}>{l("Enable saved cursor", "启用持久游标")}</Button>}</div>
    {subscription && <p className="text-xs text-muted-foreground">{l("Acknowledged", "已确认")} #{subscription.cursor} · {l("Delivered", "已投递")} #{subscription.delivered_through}{batch && ` · ${batch.events.length} ${l("unacknowledged events", "条未确认事件")}`}</p>}
    {Boolean(subscriptionError) && <ErrorNotice error={subscriptionError} l={l} retry={() => refresh()} />}
  </div>;
  const containerActive = (workspace.state ?? "active") === "active" && (project.state ?? "active") === "active";
  const containerOpen = workspace.state !== "archived" && workspace.state !== "cancelled" && project.state !== "archived" && project.state !== "cancelled";
  const canManage = workspace.role === "owner" || workspace.role === "operator";
  const canAdmitNewWork = canManage && containerActive;
  const canWriteExisting = canManage && containerOpen;
  const renderedMessageCursor = messages.at(-1)?.sequence ?? 0;
  const readControls = <div className="mb-3 space-y-2 rounded-md border p-3">
    <p className="text-xs text-muted-foreground">{readState ? l(`${readState.unread_count} unread · acknowledged through #${readState.cursor}`, `${readState.unread_count} 条未读 · 已确认至 #${readState.cursor}`) : l("Loading personal read progress…", "正在加载个人已读进度…")}</p>
    <div className="flex flex-wrap gap-2">
      <Button size="sm" variant="outline" disabled={readBusy || !readState || renderedMessageCursor <= readState.cursor || renderedMessageCursor > readState.latest_sequence} onClick={markRead}>{l("Mark loaded messages read", "确认已加载消息为已读")}</Button>
      <Button size="sm" variant="outline" disabled={readBusy || !readState || readState.latest_sequence <= messageCursorRef.current} onClick={() => void loadMessagePage()}>{l("Load more messages", "加载更多消息")}</Button>
      <Button size="sm" variant="outline" disabled={readBusy} onClick={() => {resetMessagePages(); void loadMessagePage();}}>{l("Reload messages", "重新加载消息")}</Button>
    </div>
    {Boolean(readError) && <ErrorNotice error={readError} l={l} retry={() => void loadReadState()} />}
  </div>;
  const taskForm = canAdmitNewWork && <TaskRecordForm snapshot={snapshot} l={l} onFailure={clearIfDenied} submit={async (value, key) => {
    const task = await Backend.createTaskRecord(organization, project.id, value, key);
    setSelected(task.id); refresh();
  }} />;
  const governancePanel = workspace.role === "owner" && <MessageGovernancePanel organization={organization} project={project} activityRevision={governanceRevision} onRedact={redactMessage} l={l} />;
  const lifecyclePanel = <LifecycleControls title={l("Project lifecycle", "项目生命周期")} description={l("Pause blocks new work while letting active tasks finish. Archive and cancel are terminal.", "暂停会阻止新工作准入并保留在途任务收尾；归档与取消均为终态。")} state={project.state} version={project.version} canManage={canManage && workspace.state !== "archived" && workspace.state !== "cancelled"} onTransition={async (action, version, key) => {
    await Backend.transitionProjectLifecycle(organization, project.id, action, version, key);
    onLifecycleChange();
  }} l={l} />;
  const webhooksPanel = <WebhookPanel organization={organization} project={project} canManage={canAdmitNewWork} secretStoreAvailable={secretStoreAvailable} activityRevision={revision} l={l} />;
  const replayPanel = <ReplayPanel organization={organization} project={project} tasks={snapshot.graph.tasks} l={l} />;
  const attentionPanel = <AttentionPanel organization={organization} project={project} onSelect={openAttentionTask} l={l} />;
  const idePanel = <IDEWorkbenchPanel organization={organization} workspace={workspace} project={project} selectedTask={snapshot.graph.tasks.find((item) => item.id === selected)} snapshot={snapshot} onSelectTask={selectTask} onReload={refresh} l={l} />;
  return <Dashboard project={project} workspace={workspace} snapshot={snapshot} selected={selected} onSelect={selectTask} attentionNavigation={attentionNavigation?.revision === revision ? attentionNavigation : undefined} onAttentionNavigationHandled={handleAttentionNavigation} history={history?.taskID === selected ? history.data : undefined} historyError={historyError?.taskID === selected ? historyError.reason : undefined} facts={facts?.taskID === selected ? facts.data : undefined} factsError={factsError?.taskID === selected ? factsError.reason : undefined} recoveryEvidence={recoveryEvidence?.taskID === selected ? recoveryEvidence.data : undefined} recoveryError={recoveryError?.taskID === selected ? recoveryError.reason : undefined} controls={controls} connectionControls={connectionControls} taskForm={taskForm} governancePanel={governancePanel} lifecyclePanel={lifecyclePanel} webhooksPanel={webhooksPanel} replayPanel={replayPanel} observabilityPanel={<div className="space-y-4"><ObservabilityPanel organization={organization} project={project} l={l} /><CapabilityDiagnosticsPanel organization={organization} project={project} l={l} /></div>} attentionPanel={attentionPanel} idePanel={idePanel} agentRuntimeControls={canAdmitNewWork ? (agent) => <AgentRuntimeSwitch key={`${agent.id}:${agent.runtime_version ?? 0}`} organization={organization} workspace={workspace.id} agent={agent} onDone={() => refresh()} l={l} /> : undefined} agentRoleControls={canAdmitNewWork ? (agent) => <AgentRoleControl key={`role:${agent.id}:${agent.role_version ?? 0}:${agent.role_id ?? ""}`} organization={organization} workspace={workspace.id} agent={agent} roles={workspaceRoles} onDone={() => refresh()} l={l} /> : undefined} taskControls={(task) => <React.Fragment key={`${task.id}:${revision}`}><TaskIntervention key={task.id} owner={workspace.role === "owner"} available={containerActive ? snapshot.budget.available : undefined} organization={organization} project={project} task={task} graph={snapshot.graph} agents={snapshot.agents} onDone={() => refresh()} disabled={!canWriteExisting} l={l} /><div className="mt-2"><TaskObjectionsAndContext organization={organization} project={project} task={task} canDispose={containerOpen && (workspace.role === "owner" || workspace.role === "operator" || workspace.role === "reviewer")} l={l} onDone={() => refresh()} /></div></React.Fragment>} messagesPanel={<MessagesPanel messages={messages} tasks={snapshot.graph.tasks} canWrite={canWriteExisting} onSend={sendMessage} onRedact={workspace.role === "owner" ? redactMessage : undefined} onPromote={canWriteExisting ? promoteMessage : undefined} loadError={messageError} readControls={readControls} readCursor={readState?.cursor} l={l} />} l={l} />;
}

function CapabilityDiagnosticsPanel({organization, project, l}: {organization: string; project: Project; l: Labels}) {
  const [capState, setCapState] = React.useState<ObservabilityReadState<ProjectCapabilityReport>>({status: "loading"});
  const [conflictReport, setConflictReport] = React.useState<ConflictDiagnosticReport | undefined>(undefined);
  const [conflictError, setConflictError] = React.useState<unknown>(null);
  const [checkingConflicts, setCheckingConflicts] = React.useState(false);
  const [revision, refresh] = React.useState(0);
  const conflictController = React.useRef<AbortController | undefined>(undefined);
  React.useEffect(() => {
    const controller = new AbortController();
    setCapState({status: "loading"});
    Backend.capabilityStats(organization, project.id, controller.signal).then((value) => {
      if (!controller.signal.aborted) {setCapState({status: "success", data: value});}
    }).catch((reason) => {
      if (!controller.signal.aborted) {setCapState({status: "error", error: reason});}
    });
    return () => controller.abort();
  }, [organization, project.id, revision]);
  React.useEffect(() => {
    setConflictReport(undefined);
    setConflictError(null);
    setCheckingConflicts(false);
    return () => {
      conflictController.current?.abort();
      conflictController.current = undefined;
    };
  }, [organization, project.id]);
  const runConflictCheck = async () => {
    if (checkingConflicts) {return;}
    conflictController.current?.abort();
    const controller = new AbortController();
    conflictController.current = controller;
    setCheckingConflicts(true);
    setConflictError(null);
    try {
      const report = await Backend.diagnoseProjectConflicts(organization, project.id, {snapshots: []}, controller.signal);
      if (!controller.signal.aborted && conflictController.current === controller) {setConflictReport(report);}
    } catch (reason) {
      if (!controller.signal.aborted && conflictController.current === controller) {setConflictError(reason);}
    } finally {
      if (conflictController.current === controller) {
        conflictController.current = undefined;
        setCheckingConflicts(false);
      }
    }
  };
  const report = capState.status === "success" ? capState.data : undefined;
  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <h3 className="flex flex-wrap items-center gap-2 text-sm font-semibold leading-none tracking-tight"><ShieldCheck aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />{l("Capability & read-only diagnostics", "能力统计与只读诊断")}<Badge variant="outline" className="ml-auto border-emerald-500/30 text-emerald-700 dark:text-emerald-300">{l("Read-only · diagnostic only", "只读 · 仅作诊断参考")}</Badge></h3>
      <p className="text-xs text-muted-foreground">{l("Objective-only project statistics and conflict checks. Agent self-claims are excluded and results never mutate policies, budgets, roles, or task states.", "仅基于客观落库证据的能力统计与冲突检查，排除 Agent 未验证自述，且不会自动修改策略、预算、角色或任务状态。")}</p>
    </CardHeader>
    <CardContent className="min-w-0 space-y-4 px-3 sm:px-6">
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" size="sm" variant="outline" disabled={capState.status === "loading"} onClick={() => refresh((value) => value + 1)}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Reload stats", "重新加载统计")}</Button>
        {report && <span className="text-[11px] text-muted-foreground">{report.statistics_version} · {formatTime(report.generated_at)}</span>}
      </div>
      <div className="min-w-0">
        <h4 className="mb-2 text-xs font-semibold">{l("Objective capability summary", "客观能力统计汇总")}</h4>
        <ObservabilityResult state={capState} empty={report !== undefined && report.summary.total_tasks === 0} loadingMessage={l("Loading capability stats…", "正在加载能力统计…")} emptyMessage={l("No tasks recorded in capability statistics yet.", "暂未统计到项目任务样本。")} l={l} retry={() => refresh((value) => value + 1)}>
          {report && <div className="space-y-3">
            <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
              <div className="rounded-md border px-3 py-2"><div className="text-[11px] text-muted-foreground">{l("Completed / sampled", "完成 / 终态样本")}</div><div className="font-mono text-sm tabular-nums">{report.summary.completed_tasks} / {report.summary.sampled_terminal_tasks}</div></div>
              <div className="rounded-md border px-3 py-2"><div className="text-[11px] text-muted-foreground">{l("Digest-verified blobs", "摘要校验成果")}</div><div className="font-mono text-sm tabular-nums">{report.summary.digest_verified_artifacts}</div></div>
              <div className="rounded-md border px-3 py-2"><div className="text-[11px] text-muted-foreground">{l("Verifier pass / fail", "验收通过 / 失败")}</div><div className="font-mono text-sm tabular-nums">{report.summary.verifier_passed} / {report.summary.verifier_failed}</div></div>
              <div className="rounded-md border px-3 py-2"><div className="text-[11px] text-muted-foreground">{l("Rework cycles", "返工次数")}</div><div className="font-mono text-sm tabular-nums">{report.summary.rework_cycles}</div></div>
            </div>
            {report.summary.insufficient_sample && <p className="text-[11px] text-amber-700 dark:text-amber-300">{l(`Small sample (< ${report.min_recommended_samples}): treat rates as preliminary only.`, `当前样本不足（少于 ${report.min_recommended_samples} 项）：统计指标仅供参考。`)}</p>}
            {report.advisories.length > 0 && <div className="space-y-1.5">{report.advisories.map((adv, idx) => <div key={`${adv.code}:${adv.subject_id}:${idx}`} className="rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-xs"><span className="font-medium">{adv.code}</span> · <span className="text-muted-foreground">{adv.message}</span></div>)}</div>}
            {report.agents.length > 0 && <div className="space-y-1.5">{report.agents.map((agent) => <div key={agent.agent_id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs"><span className="font-mono">{agent.agent_id}</span><span className="text-muted-foreground">{l("Samples", "样本")}: {agent.sample_tasks} · {l("Verified", "已验")}: {agent.digest_verified_artifacts} · {l("Passed", "验收")}: {agent.verifier_passed}</span></div>)}</div>}
          </div>}
        </ObservabilityResult>
      </div>
      <div className="min-w-0 border-t pt-3 space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-xs font-semibold">{l("Read-only conflict check", "只读冲突检查")}</h4>
          <Button type="button" size="sm" variant="outline" disabled={checkingConflicts} onClick={() => void runConflictCheck()}>{checkingConflicts ? l("Checking…", "正在检查…") : l("Run diagnostic check", "运行只读检查")}</Button>
        </div>
        {conflictError ? <ErrorNotice error={conflictError} l={l} /> : null}
        {checkingConflicts ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Checking conflicts…", "正在检查冲突…")}</p> : conflictReport && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{conflictReport.clean ? l("Clean (no findings reported; non-authoritative).", "未发现冲突（仅作非权威只读参考）。") : `${conflictReport.findings.length} ${l("finding(s) reported.", "条冲突发现。")}`}</p>}
      </div>
    </CardContent>
  </Card>;
}

const webhookActionLabels: Record<WebhookAction, [string, string]> = {
  "task.create": ["Create tasks", "创建任务"],
  "message.send": ["Send messages", "发送消息"],
};

function WebhookPanel({organization, project, canManage, secretStoreAvailable, activityRevision, l}: {organization: string; project: Project; canManage: boolean; secretStoreAvailable?: boolean; activityRevision: number; l: Labels}) {
  const [hooks, setHooks] = React.useState<Webhook[]>([]);
  const [deliveries, setDeliveries] = React.useState<WebhookDelivery[]>([]);
  const [name, setName] = React.useState("");
  const [authMode, setAuthMode] = React.useState<WebhookAuthMode>("bearer_token");
  const [hmacLocked, setHmacLocked] = React.useState(secretStoreAvailable === false);
  const [credentialRef, setCredentialRef] = React.useState("");
  const [actions, setActions] = React.useState<WebhookAction[]>(["task.create", "message.send"]);
  const [maxBudget, setMaxBudget] = React.useState(100);
  const [secret, setSecret] = React.useState<{id: string; name: string; value: string} | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  React.useEffect(() => {
    if (secretStoreAvailable !== undefined) {
      setHmacLocked(!secretStoreAvailable);
      if (!secretStoreAvailable) {
        setAuthMode("bearer_token");
        setCredentialRef("");
      }
    }
  }, [secretStoreAvailable]);
  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true);
    Promise.all([
      Backend.webhooks(organization, project.id, signal),
      Backend.webhookDeliveries(organization, project.id, 0, signal),
    ]).then(([items, recent]) => {
      if (signal?.aborted) {return;}
      setHooks(items);
      setDeliveries(recent);
      setError(null);
    }).catch((reason) => {
      if (!signal?.aborted) {setError(reason);}
    }).finally(() => {
      if (!signal?.aborted) {setLoading(false);}
    });
  }, [organization, project.id]);
  React.useEffect(() => {
    const controller = new AbortController();
    load(controller.signal);
    return () => controller.abort();
  }, [load, activityRevision]);
  const toggleAction = (action: WebhookAction) => setActions((previous) => previous.includes(action) ? previous.filter((item) => item !== action) : [...previous, action]);
  const allowsTaskCreate = actions.includes("task.create");
  const create = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const sorted = [...actions].sort();
      const budget = allowsTaskCreate ? maxBudget : 0;
      const ref = authMode === "hmac_sha256" ? credentialRef.trim() : undefined;
      const fingerprint = JSON.stringify({name: name.trim(), authMode, ref, sorted, budget});
      attempt.current = idempotencyAttempt("workbench-webhook", project.id, fingerprint, attempt.current);
      const created = await Backend.createWebhook(organization, project.id, {
        name: name.trim(),
        auth_mode: authMode,
        credential_ref: ref,
        allowed_actions: sorted,
        max_task_budget: budget,
      }, attempt.current.key);
      setHooks((previous) => [created.webhook, ...previous]);
      if (authMode === "bearer_token") {
        setSecret({id: created.webhook.id, name: created.webhook.name, value: created.secret});
      } else {
        setSecret(null);
      }
      attempt.current = null;
      setName("");
      setCredentialRef("");
    } catch (reason) {
      if (reason instanceof Backend.CommandCenterError && reason.code === "secret_store_unavailable") {setHmacLocked(true); setAuthMode("bearer_token"); setCredentialRef("");}
      setError(reason);
    } finally {pending.current = false; setBusy(false);}
  };
  const disable = async (hook: Webhook) => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const updated = await Backend.disableWebhook(organization, project.id, hook.id, `workbench-webhook-disable:${project.id}:${hook.id}`);
      setHooks((previous) => previous.map((item) => item.id === updated.id ? updated : item));
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  return <Card className="min-w-0">
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><Link2 aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("Inbound webhooks", "入站 Webhook 触发器")}</CardTitle>
      <p className="text-xs text-muted-foreground">{l("Accept signed GitHub Issue/CI or harness-collab v1.0 events into this project under strict budget and action limits. External payloads are untrusted input.", "接收已签名的 GitHub Issue/CI 或 harness-collab v1.0 事件，受限于预算上限与动作白名单；外部负载始终按不可信输入处理。")}</p>
    </CardHeader>
    <CardContent className="space-y-4">
      {canManage && <form className="space-y-3 rounded-md border bg-muted/30 p-3" onSubmit={create}>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Webhook name", "Webhook 名称")}<input className={selectClass} value={name} maxLength={100} disabled={busy} onChange={(event) => setName(event.target.value)} placeholder={l("GitHub repository", "GitHub 仓库事件")} /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Authentication mode", "认证方式")}<select className={selectClass} value={authMode} disabled={busy} onChange={(event) => {
            const next = event.target.value as WebhookAuthMode;
            if (next === "hmac_sha256" && hmacLocked) {return;}
            setAuthMode(next);
          }}><option value="bearer_token">{l("One-time bearer token", "一次性 Bearer 令牌")}</option><option value="hmac_sha256" disabled={hmacLocked}>{l("HMAC-SHA256 (SecretResolver ref)", "HMAC-SHA256（外部密钥引用）")}</option></select></label>
        </div>
        {hmacLocked && <p className="text-[11px] text-amber-600 dark:text-amber-400">{l("This host has no secret directory configured, so HMAC webhooks are unavailable. Use a one-time bearer token, or ask the operator to set commandCenterSecretsDir.", "当前主机未配置密钥目录，HMAC Webhook 不可用。请改用一次性 Bearer 令牌，或让运维配置 commandCenterSecretsDir。")}</p>}
        {authMode === "hmac_sha256" && <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Credential reference", "密钥引用 ID")}<input className={selectClass} value={credentialRef} maxLength={100} disabled={busy} onChange={(event) => setCredentialRef(event.target.value)} placeholder="github-webhook-secret" /></label>}
        <div className="flex flex-wrap items-center gap-4">
          <div role="group" aria-label={l("Allowed webhook actions", "允许的 Webhook 操作")} className="flex flex-wrap gap-3">{(Object.keys(webhookActionLabels) as WebhookAction[]).map((action) => <label key={action} className="flex items-center gap-1.5 text-xs"><input type="checkbox" checked={actions.includes(action)} disabled={busy} onChange={() => toggleAction(action)} />{l(...webhookActionLabels[action])}</label>)}</div>
          {allowsTaskCreate && <label className="flex items-center gap-2 text-[11px] text-muted-foreground">{l("Max task budget", "单任务预算上限")}<input className={selectClass} type="number" min={1} max={1_000_000_000} value={maxBudget} disabled={busy} onChange={(event) => setMaxBudget(Number(event.target.value))} /></label>}
        </div>
        <Button size="sm" type="submit" disabled={busy || !name.trim() || actions.length === 0 || (authMode === "hmac_sha256" && !credentialRef.trim()) || (allowsTaskCreate && (!Number.isSafeInteger(maxBudget) || maxBudget < 1))}>{busy ? l("Saving…", "保存中…") : l("Create webhook", "创建 Webhook")}</Button>
      </form>}
      {secret && <div className="rounded-md border border-emerald-500/40 bg-emerald-500/5 p-3">
        {secret.value
          ? <><p className="text-xs font-medium">{l(`Copy the bearer token for "${secret.name}" now. It will not be shown again.`, `请立即复制“${secret.name}”的 Bearer 令牌，之后不会再次显示。`)}</p>
            <div className="mt-2 flex flex-wrap gap-2 sm:flex-nowrap"><input className={`${selectClass} min-w-0 flex-1 font-mono`} readOnly value={secret.value} aria-label={l("One-time webhook secret", "一次性 Webhook 密钥")} /><Button size="sm" variant="outline" type="button" onClick={() => {globalThis.navigator?.clipboard?.writeText(secret.value).catch(() => undefined);}}><Copy aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />{l("Copy", "复制")}</Button></div></>
          : <p className="text-xs font-medium">{l(`Webhook "${secret.name}" already existed for this key; its secret cannot be re-displayed.`, `Webhook “${secret.name}” 已由该幂等键创建，明文密钥无法恢复。`)}</p>}
        <p className="mt-2 break-all font-mono text-[11px] text-muted-foreground">POST /api/command-center/webhooks/{secret.id}</p>
      </div>}
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => load()} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading webhooks…", "正在加载 Webhook…")}</p> : <>
        {hooks.length === 0 ? <p className="text-xs text-muted-foreground">{l("No webhooks configured for this project.", "当前项目暂无 Webhook。")}</p> : <div className="space-y-2">{hooks.map((hook) => <div key={hook.id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-2.5">
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2"><span className="text-xs font-medium">{hook.name}</span><Badge variant="outline" className={hook.enabled ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300" : "text-muted-foreground"}>{hook.enabled ? l("Enabled", "已启用") : l("Disabled", "已停用")}</Badge><span className="font-mono text-[10px] text-muted-foreground">{hook.id}</span>{hook.hint && <span className="font-mono text-[10px] text-muted-foreground">{hook.hint}…</span>}</div>
            <p className="mt-1 break-all text-[11px] text-muted-foreground">{hook.auth_mode} · {hook.allowed_actions.join(", ")}{hook.max_task_budget > 0 ? ` · ${l("max budget", "预算上限")} ${formatNumber(hook.max_task_budget)}` : ""}{hook.credential_ref ? ` · ref=${hook.credential_ref}` : ""}</p>
            <p className="mt-0.5 break-all font-mono text-[10px] text-muted-foreground">POST /api/command-center/webhooks/{hook.id}</p>
          </div>
          {canManage && <Button size="sm" variant="outline" disabled={busy || !hook.enabled} onClick={() => void disable(hook)}>{l("Disable", "停用")}</Button>}
        </div>)}</div>}
        {deliveries.length > 0 && <div className="space-y-1.5 border-t pt-3">
          <p className="text-xs font-medium">{l("Recent webhook deliveries", "最近 Webhook 投递记录")}</p>
          <div className="max-h-48 overflow-y-auto rounded-md border">{[...deliveries].reverse().map((d) => <div key={d.sequence} className="flex flex-wrap items-center justify-between gap-2 border-b px-2.5 py-2 text-xs last:border-b-0">
            <div className="min-w-0"><span className="font-mono text-[10px] text-muted-foreground">#{d.sequence}</span> <span className="font-medium">{d.event_type}</span> · <span className="font-mono text-[11px]">{d.webhook_id}</span>{d.target_id ? ` → ${d.target_id}` : ""}{d.error_code ? ` (${d.error_code})` : ""}</div>
            <Badge variant="outline" className={d.outcome === "ok" ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300" : d.outcome === "error" ? "border-destructive/30 text-destructive" : "text-muted-foreground"}>{d.outcome}</Badge>
          </div>)}</div>
        </div>}
      </>}
    </CardContent>
  </Card>;
}

type TokenAuditSettledResult =
  | {queryKey: string; filter: MCPCallFilter; status: "success"; data: MCPCall[]}
  | {queryKey: string; filter: MCPCallFilter; status: "error"; error: unknown};

type TokenAuditView = TokenAuditSettledResult | {status: "idle"} | {status: "loading"};

export function tokenAuditViewForQuery(queryKey: string, loading: boolean, result?: TokenAuditSettledResult): TokenAuditView {
  if (loading) {return {status: "loading"};}
  return result?.queryKey === queryKey ? result : {status: "idle"};
}

function TokenPanel({organization, workspace, owner, currentActorID, l}: {organization: string; workspace: Workspace; owner: boolean; currentActorID?: string; l: Labels}) {
  const [tokens, setTokens] = React.useState<AccessToken[]>([]);
  const [name, setName] = React.useState("");
  const [scopes, setScopes] = React.useState<AccessTokenScope[]>(["read"]);
  const [days, setDays] = React.useState(30);
  const [secret, setSecret] = React.useState<{name: string; value: string} | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const [rotating, setRotating] = React.useState<string | null>(null);
  const [confirmAdminRotate, setConfirmAdminRotate] = React.useState(false);
  const [rotateDays, setRotateDays] = React.useState(30);
  const [rotateGrace, setRotateGrace] = React.useState(60);
  const [callFilter, setCallFilter] = React.useState<MCPCallFilter>({limit: 100});
  const [auditResult, setAuditResult] = React.useState<TokenAuditSettledResult>();
  const [auditLoading, setAuditLoading] = React.useState(false);
  const auditController = React.useRef<AbortController | undefined>(undefined);
  const auditQueryKey = JSON.stringify([organization, workspace.id, callFilter.tool ?? "", callFilter.outcome ?? "", callFilter.limit ?? 100]);
  const auditView = tokenAuditViewForQuery(auditQueryKey, auditLoading, auditResult);
  React.useEffect(() => {
    setAuditResult(undefined);
    setAuditLoading(false);
    return () => {
      auditController.current?.abort();
      auditController.current = undefined;
    };
  }, [organization, workspace.id]);
  const loadAudit = React.useCallback(() => {
    auditController.current?.abort();
    const controller = new AbortController();
    auditController.current = controller;
    const filterSnapshot: MCPCallFilter = {
      ...(callFilter.tool ? {tool: callFilter.tool} : {}),
      ...(callFilter.outcome ? {outcome: callFilter.outcome} : {}),
      limit: callFilter.limit ?? 100,
    };
    const queryKey = JSON.stringify([organization, workspace.id, filterSnapshot.tool ?? "", filterSnapshot.outcome ?? "", filterSnapshot.limit]);
    setAuditLoading(true);
    Backend.mcpCalls(organization, workspace.id, filterSnapshot, controller.signal).then((items) => {
      if (!controller.signal.aborted && auditController.current === controller) {
        setAuditResult({queryKey, filter: filterSnapshot, status: "success", data: items});
      }
    }).catch((reason) => {
      if (!controller.signal.aborted && auditController.current === controller) {
        setAuditResult({queryKey, filter: filterSnapshot, status: "error", error: reason});
      }
    }).finally(() => {
      if (auditController.current === controller) {
        auditController.current = undefined;
        setAuditLoading(false);
      }
    });
  }, [organization, workspace.id, callFilter]);
  const exportAudit = () => {
    if (auditLoading || auditResult?.status !== "success" || auditResult.queryKey !== auditQueryKey) {return;}
    const blob = new Blob([JSON.stringify({filter: auditResult.filter, calls: auditResult.data}, null, 2)], {type: "application/json"});
    const url = URL.createObjectURL(blob);
    const anchor = globalThis.document?.createElement("a");
    if (!anchor) {return;}
    anchor.href = url;
    anchor.download = `mcp-audit-${workspace.id}.json`;
    anchor.click();
    URL.revokeObjectURL(url);
  };
  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true);
    Backend.accessTokens(organization, workspace.id, signal).then((items) => {if (!signal?.aborted) {setTokens(items); setError(null);}}).catch((reason) => {if (!signal?.aborted) {setError(reason);}}).finally(() => {if (!signal?.aborted) {setLoading(false);}});
  }, [organization, workspace.id]);
  React.useEffect(() => {
    const controller = new AbortController();
    load(controller.signal);
    return () => controller.abort();
  }, [load]);
  const toggle = (scope: AccessTokenScope) => setScopes((previous) => previous.includes(scope) ? previous.filter((item) => item !== scope) : [...previous, scope]);
  const create = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const sortedScopes = [...scopes].sort();
      const fingerprint = JSON.stringify({name: name.trim(), scopes: sortedScopes, days});
      attempt.current = idempotencyAttempt("workbench-token", workspace.id, fingerprint, attempt.current);
      const created = await Backend.createAccessToken(organization, workspace.id, name, scopes, days, attempt.current.key);
      setTokens((previous) => upsertAccessToken(previous, created.token));
      setSecret({name: created.token.name, value: created.secret});
      attempt.current = null;
      setName("");
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const revoke = async (token: AccessToken) => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const updated = await Backend.revokeAccessToken(organization, workspace.id, token.id, `workbench-token-revoke:${workspace.id}:${token.id}`);
      setTokens((previous) => previous.map((item) => item.id === updated.id ? updated : item));
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const rotate = async (token: AccessToken) => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const result = await Backend.rotateAccessToken(organization, workspace.id, token.id, rotateDays, rotateGrace, `workbench-token-rotate:${workspace.id}:${token.id}:${rotateDays}:${rotateGrace}:${token.created_at}`);
      const rotatedAt = Math.floor(Date.now() / 1000);
      setTokens((previous) => applyAccessTokenRotation(previous, token.id, rotatedAt, rotateGrace, result.token));
      setSecret({name: result.token.name, value: result.secret});
      setRotating(null);
      // Re-read so the displayed grace deadline and the replacement's server
      // timestamps come from the authoritative clock, not the browser clock.
      void load();
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const now = Math.floor(Date.now() / 1000);
  return <Card>
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><KeyRound aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("MCP access tokens", "MCP 访问令牌")}</CardTitle>
      <p className="text-xs text-muted-foreground">{l("External MCP clients authenticate with a workspace token. The plaintext is shown once; only a hash and a four-character hint are stored.", "外部 MCP 客户端使用工作区令牌认证。明文只展示一次，服务端仅保存哈希与四位提示。")}</p>
    </CardHeader>
    <CardContent className="space-y-4">
      <form className="space-y-3 rounded-md border bg-muted/30 p-3" onSubmit={create}>
        <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_120px]">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Token name", "令牌名称")}<input className={selectClass} value={name} maxLength={100} disabled={busy} onChange={(event) => setName(event.target.value)} placeholder={l("CI agent", "CI 代理")} /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Expires in days", "有效期（天）")}<input className={selectClass} type="number" min={1} max={365} value={days} disabled={busy} onChange={(event) => setDays(Number(event.target.value))} /></label>
        </div>
        <div role="group" aria-label={l("Token scopes", "令牌权限范围")} className="flex flex-wrap gap-3">{(Object.keys(tokenScopeLabels) as AccessTokenScope[]).map((scope) => <label key={scope} className="flex items-center gap-1.5 text-xs"><input type="checkbox" checked={scopes.includes(scope)} disabled={busy} onChange={() => toggle(scope)} />{l(...tokenScopeLabels[scope])}</label>)}</div>
        <p className="text-[11px] text-muted-foreground">{l("Scopes only narrow your current role; they never grant more than your workspace membership.", "Scope 只会在当前角色范围内收窄权限，不会授予超出工作区成员身份的权限。")}</p>
        <Button size="sm" type="submit" disabled={busy || !name.trim() || scopes.length === 0}>{busy ? l("Creating…", "创建中…") : l("Create token", "创建令牌")}</Button>
      </form>
      {secret && <div className="rounded-md border border-emerald-500/40 bg-emerald-500/5 p-3">
        {secret.value
          ? <><p className="text-xs font-medium">{l(`Copy the secret for "${secret.name}" now. It will not be shown again.`, `请立即复制“${secret.name}”的密钥，之后不会再次显示。`)}</p>
            <div className="mt-2 flex flex-wrap gap-2 sm:flex-nowrap"><input className={`${selectClass} min-w-0 flex-1 font-mono`} readOnly value={secret.value} aria-label={l("One-time token secret", "一次性令牌密钥")} /><Button size="sm" variant="outline" type="button" onClick={() => {globalThis.navigator?.clipboard?.writeText(secret.value).catch(() => undefined);}}><Copy aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />{l("Copy", "复制")}</Button></div></>
          : <p className="text-xs font-medium">{l(`The token "${secret.name}" was created, but its plaintext secret is unavailable because this request was replayed. Revoke it from the list below and create a replacement.`, `令牌“${secret.name}”已创建，但由于此请求为幂等重放，明文密钥无法恢复。请在下方撤销该令牌并重新创建。`)}</p>}
        <p className="mt-2 text-[11px] text-muted-foreground">{l("Endpoint: POST /api/command-center/mcp · Authorization: Bearer <token>", "端点：POST /api/command-center/mcp · Authorization: Bearer <token>")}</p>
      </div>}
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => load()} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading tokens…", "正在加载令牌…")}</p> : tokens.length === 0 ? <p className="text-xs text-muted-foreground">{l("No access tokens in this workspace.", "当前工作区暂无访问令牌。")}</p> : <div className="space-y-2">{tokens.map((token) => {
        const active = !token.revoked_at && token.expires_at > now;
        const inGrace = Boolean(token.revoked_at && token.grace_until && token.grace_until > now);
        const status = inGrace ? l("Rotating", "轮换中") : token.revoked_at ? l("Revoked", "已撤销") : active ? l("Active", "有效") : l("Expired", "已过期");
        const adminRotate = isAdminTokenRotation(token, currentActorID);
        const needsRotateConfirm = requiresTokenRotationConfirmation(token, owner, currentActorID);
        return <div key={token.id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-2.5">
          <div className="min-w-0"><div className="flex flex-wrap items-center gap-2"><span className="text-xs font-medium">{token.name}</span><Badge variant="outline" className={active || inGrace ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300" : "text-muted-foreground"}>{status}</Badge>{token.expiring_soon && active && <Badge variant="outline" className="border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300">{l("Expires soon", "即将到期")}</Badge>}<span className="font-mono text-[10px] text-muted-foreground">{token.hint}…</span></div>
            <p className="mt-1 text-[11px] text-muted-foreground">{token.scopes.join(" · ")} · {l("expires", "到期")} {formatTime(token.expires_at)}{inGrace ? ` · ${l("old secret valid until", "旧密钥可用至")} ${formatTime(token.grace_until!)}` : ""}{token.last_used_at ? ` · ${l("last used", "最近使用")} ${formatTime(token.last_used_at)}` : ""}{owner && <span className="font-mono"> · {token.actor_id}</span>}</p>
            {rotating === token.id && <div className="mt-2 space-y-2">
              {needsRotateConfirm && <div className="space-y-1.5 rounded-md border border-amber-500/30 bg-amber-500/10 p-2 text-[11px] text-amber-800 dark:text-amber-200">
                <p>{adminRotate
                  ? l(`Admin rotation: the replacement secret will be minted and authenticated as member "${token.actor_id}" (not your account), and an admin-rotation audit event will be recorded.`, `管理员代轮换提示：新密钥将以成员“${token.actor_id}”的身份签发与认证（非你本人身份），并写入管理员代轮换审计事件。`)
                  : l(`Confirm token owner: rotating this token mints a replacement authenticating as "${token.actor_id}" and writes an admin-rotation audit event if it belongs to another member.`, `请确认令牌归属：轮换后新密钥仍以“${token.actor_id}”的身份认证，若非本人令牌将写入管理员代轮换审计事件。`)}</p>
                <label className="flex items-center gap-1.5 font-medium"><input type="checkbox" checked={confirmAdminRotate} disabled={busy} onChange={(event) => setConfirmAdminRotate(event.target.checked)} />{l(`I understand the new token authenticates as "${token.actor_id}"`, `我已知晓新密钥将以成员“${token.actor_id}”身份认证`)}</label>
              </div>}
              <div className="flex flex-wrap items-end gap-2">
                <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("New lifetime (days)", "新有效期（天）")}<input className={`${selectClass} w-24`} type="number" min={1} max={365} value={rotateDays} disabled={busy} onChange={(event) => setRotateDays(Number(event.target.value))} /></label>
                <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Grace (seconds)", "宽限（秒）")}<input className={`${selectClass} w-24`} type="number" min={0} max={300} value={rotateGrace} disabled={busy} onChange={(event) => setRotateGrace(Number(event.target.value))} /></label>
                <Button size="sm" disabled={busy || rotateDays < 1 || rotateDays > 365 || rotateGrace < 0 || rotateGrace > 300 || (needsRotateConfirm && !confirmAdminRotate)} onClick={() => rotate(token)}>{l("Rotate now", "立即轮换")}</Button>
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => {setRotating(null); setConfirmAdminRotate(false);}}>{l("Cancel", "取消")}</Button>
              </div>
            </div>}
          </div>
          <div className="flex gap-2"><Button size="sm" variant="outline" disabled={busy || !active || rotating === token.id} onClick={() => {setRotating(token.id); setConfirmAdminRotate(false);}}>{l("Rotate", "轮换")}</Button><Button size="sm" variant="outline" disabled={busy || (!active && !inGrace)} onClick={() => revoke(token)}>{l("Revoke", "撤销")}</Button></div>
        </div>;
      })}</div>}
      {owner && <div className="space-y-3 rounded-md border bg-muted/30 p-3">
        <div className="flex flex-wrap items-end gap-2">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Tool", "工具")}<input className={`${selectClass} w-36`} value={callFilter.tool ?? ""} disabled={busy} onChange={(event) => setCallFilter((previous) => ({...previous, tool: event.target.value || undefined}))} placeholder="task.create" /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Outcome", "结果")}<select className={`${selectClass} w-28`} value={callFilter.outcome ?? ""} disabled={busy} onChange={(event) => setCallFilter((previous) => ({...previous, outcome: (event.target.value || undefined) as MCPCallFilter["outcome"]}))}><option value="">{l("All", "全部")}</option><option value="ok">ok</option><option value="error">error</option><option value="started">started</option></select></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Rows", "条数")}<input className={`${selectClass} w-20`} type="number" min={1} max={500} value={callFilter.limit ?? 100} disabled={busy} onChange={(event) => setCallFilter((previous) => ({...previous, limit: Number(event.target.value)}))} /></label>
          <Button size="sm" variant="outline" disabled={busy || auditLoading} onClick={() => loadAudit()}>{l("Load audit", "加载审计")}</Button>
          <Button size="sm" variant="outline" disabled={busy || auditView.status !== "success"} onClick={exportAudit}>{l("Export JSON", "导出 JSON")}</Button>
        </div>
        <p className="text-[11px] text-muted-foreground">{l("Audit export contains metadata only; token secrets and message content are never included.", "审计导出仅含元数据，不包含令牌密钥或消息正文。")}</p>
        {auditView.status === "error" && <ErrorNotice error={auditView.error} l={l} retry={() => loadAudit()} />}
        {auditView.status === "loading" ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading MCP audit…", "正在加载 MCP 审计…")}</p> : auditView.status === "success" && (auditView.data.length === 0 ? <p className="text-xs text-muted-foreground">{l("No matching MCP calls.", "没有匹配的 MCP 调用。")}</p> : <div className="max-h-48 space-y-1 overflow-auto">{auditView.data.map((call) => <div key={call.sequence} className="flex flex-wrap items-center gap-2 rounded border px-2 py-1 text-[11px]"><span className="font-mono text-muted-foreground">#{call.sequence}</span><span>{call.tool}</span><Badge variant="outline">{call.outcome}</Badge>{call.error_code && <span className="font-mono text-destructive">{call.error_code}</span>}<span className="ml-auto text-muted-foreground">{formatTime(call.created_at)}</span></div>)}</div>)}
      </div>}
    </CardContent>
  </Card>;
}


function WorkspaceRolesPanel({organization, workspace, canManage, onRolesChanged, l}: {organization: string; workspace: Workspace; canManage: boolean; onRolesChanged: () => void; l: Labels}) {
  const [roles, setRoles] = React.useState<AgentRole[]>([]);
  const [id, setId] = React.useState("");
  const [name, setName] = React.useState("");
  const [objective, setObjective] = React.useState("");
  const [toolsText, setToolsText] = React.useState("");
  const [maxBudget, setMaxBudget] = React.useState(0);
  const [inputTerms, setInputTerms] = React.useState("");
  const [outputTerms, setOutputTerms] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [templateJSON, setTemplateJSON] = React.useState("");
  const [templateNextAfter, setTemplateNextAfter] = React.useState("");
  const [templateNotice, setTemplateNotice] = React.useState("");
  const [error, setError] = React.useState<unknown>(null);
  const pending = React.useRef(false);
  const attempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const importAttempt = React.useRef<{fingerprint: string; key: string} | null>(null);
  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true);
    Backend.roles(organization, workspace.id, signal).then((items) => {
      if (!signal?.aborted) {setRoles(items); setError(null);}
    }).catch((reason) => {
      if (!signal?.aborted) {setError(reason);}
    }).finally(() => {
      if (!signal?.aborted) {setLoading(false);}
    });
  }, [organization, workspace.id]);
  React.useEffect(() => {
    const controller = new AbortController();
    load(controller.signal);
    return () => controller.abort();
  }, [load]);
  const splitTerms = (raw: string) => raw.split(",").map((s) => s.trim()).filter(Boolean);
  const create = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const payload = {
        id: id.trim(),
        name: name.trim(),
        objective: objective.trim(),
        tools_allowlist: splitTerms(toolsText),
        max_budget: Number.isSafeInteger(maxBudget) && maxBudget >= 0 ? maxBudget : 0,
        io_contract: {
          required_input_terms: splitTerms(inputTerms),
          required_output_terms: splitTerms(outputTerms),
        },
      };
      const fingerprint = JSON.stringify(payload);
      attempt.current = idempotencyAttempt("workbench-role-create", workspace.id, fingerprint, attempt.current);
      const created = await Backend.createRole(organization, workspace.id, payload, attempt.current.key);
      attempt.current = null;
      setRoles((previous) => [...previous.filter((item) => item.id !== created.id), created].sort((a, b) => a.id.localeCompare(b.id)));
      onRolesChanged();
      setId(""); setName(""); setObjective(""); setToolsText(""); setMaxBudget(0); setInputTerms(""); setOutputTerms("");
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const toggleActive = async (role: AgentRole) => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null);
    try {
      const updated = await Backend.updateRole(organization, workspace.id, role.id, {
        name: role.name,
        objective: role.objective,
        tools_allowlist: role.tools_allowlist,
        max_budget: role.max_budget,
        io_contract: role.io_contract,
        active: !role.active,
        version: role.version,
      }, `workbench-role-toggle:${workspace.id}:${role.id}:${role.version}:${!role.active}`);
      setRoles((previous) => previous.map((item) => item.id === updated.id ? updated : item));
      onRolesChanged();
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const exportTemplates = async (after = "") => {
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null); setTemplateNotice("");
    try {
      const bundle = await Backend.exportRoleTemplates(organization, workspace.id, undefined, after);
      setTemplateJSON(JSON.stringify(bundle, null, 2));
      setTemplateNextAfter(bundle.has_more ? bundle.next_after || "" : "");
      setTemplateNotice(bundle.has_more ? l(`Exported ${bundle.roles.length} roles in this page. Copy this bundle before loading the next page.`, `本页已导出 ${bundle.roles.length} 个角色，请复制当前模板包后再加载下一页。`) : l(`Exported ${bundle.roles.length} active role template(s).`, `已导出 ${bundle.roles.length} 个活跃角色模板。`));
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  const importTemplates = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending.current) {return;}
    pending.current = true; setBusy(true); setError(null); setTemplateNotice("");
    try {
      let parsed: RoleTemplateBundle;
      try {parsed = JSON.parse(templateJSON) as RoleTemplateBundle;} catch {throw new Backend.CommandCenterError(200, "invalid_response");}
      const fingerprint = JSON.stringify(parsed);
      importAttempt.current = idempotencyAttempt("workbench-role-import", workspace.id, fingerprint, importAttempt.current);
      const res = await Backend.importRoleTemplates(organization, workspace.id, parsed, importAttempt.current.key);
      importAttempt.current = null;
      setRoles((previous) => {
        const byID = new Map(previous.map((item) => [item.id, item]));
        for (const item of res.roles) {byID.set(item.id, item);}
        return [...byID.values()].sort((a, b) => a.id.localeCompare(b.id));
      });
      onRolesChanged();
      setTemplateNotice(l(`Imported ${res.imported_count} role(s).`, `已导入 ${res.imported_count} 个角色。`));
    } catch (reason) {setError(reason);} finally {pending.current = false; setBusy(false);}
  };
  return <Card>
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-sm"><ShieldCheck aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("Agent roles & contracts", "Agent 角色与协作契约")}</CardTitle>
      <p className="text-xs text-muted-foreground">{l("Dynamic workspace roles enforce tool allowlists, task budget caps, and input/output contract terms in platform code.", "工作区动态角色会在平台代码中强制校验工具白名单、任务预算上限与输入/输出契约。")}</p>
    </CardHeader>
    <CardContent className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void exportTemplates()}>{l("Export role templates", "导出角色模板")}</Button>
        {templateNextAfter && <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void exportTemplates(templateNextAfter)}>{l("Export next page", "导出下一页")}</Button>}
        {templateNotice && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{templateNotice}</p>}
      </div>
      {canManage && (workspace.state ?? "active") === "active" && <form className="space-y-2 rounded-md border bg-muted/20 p-3" onSubmit={importTemplates}>
        <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Role template bundle JSON", "角色模板包 JSON")}<textarea aria-label={l("Role template bundle JSON", "角色模板包 JSON")} className="min-h-24 w-full rounded-md border border-input bg-background px-3 py-2 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring" value={templateJSON} disabled={busy} onChange={(event) => setTemplateJSON(event.target.value)} placeholder='{"schema":"openagent.role-templates/v1","side_effects":false,"roles":[...]}' /></label>
        <Button size="sm" type="submit" variant="outline" disabled={busy || !templateJSON.trim()}>{busy ? l("Importing…", "导入中…") : l("Import role templates", "导入角色模板")}</Button>
      </form>}
      {(!canManage || (workspace.state ?? "active") !== "active") && templateJSON && <pre className="max-h-48 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-[11px]">{templateJSON}</pre>}
      {canManage && (workspace.state ?? "active") === "active" && <form className="space-y-3 rounded-md border bg-muted/30 p-3" onSubmit={create}>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Role ID", "角色 ID")}<input className={selectClass} value={id} maxLength={100} disabled={busy} onChange={(event) => setId(event.target.value)} placeholder="coder" /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Role name", "角色名称")}<input className={selectClass} value={name} maxLength={200} disabled={busy} onChange={(event) => setName(event.target.value)} placeholder={l("Software Coder", "软件开发")} /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground sm:col-span-2">{l("Objective", "角色目标")}<input className={selectClass} value={objective} maxLength={2000} disabled={busy} onChange={(event) => setObjective(event.target.value)} placeholder={l("Implement scoped changes within budget", "在预算范围内实现受限变更")} /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Tools allowlist (comma-separated)", "工具白名单（逗号分隔）")}<input className={selectClass} value={toolsText} disabled={busy} onChange={(event) => setToolsText(event.target.value)} placeholder="git, go" /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Max task budget (0 = unlimited)", "单任务预算上限（0 为不限）")}<input className={selectClass} type="number" min={0} value={maxBudget} disabled={busy} onChange={(event) => setMaxBudget(Number(event.target.value))} /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Required input terms (comma-separated)", "输入契约关键词（逗号分隔）")}<input className={selectClass} value={inputTerms} disabled={busy} onChange={(event) => setInputTerms(event.target.value)} placeholder="spec" /></label>
          <label className="flex flex-col gap-1 text-[11px] text-muted-foreground">{l("Required output terms (comma-separated)", "输出契约关键词（逗号分隔）")}<input className={selectClass} value={outputTerms} disabled={busy} onChange={(event) => setOutputTerms(event.target.value)} placeholder="verified" /></label>
        </div>
        <Button size="sm" type="submit" disabled={busy || !id.trim() || !name.trim() || !objective.trim()}>{busy ? l("Saving…", "保存中…") : l("Create role", "创建角色")}</Button>
      </form>}
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => load()} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading roles…", "正在加载角色…")}</p> : roles.length === 0 ? <p className="text-xs text-muted-foreground">{l("No roles defined in this workspace.", "当前工作区尚未定义角色。")}</p> : <div className="space-y-2">{roles.map((role) => <div key={role.id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-2.5">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2"><span className="text-xs font-medium">{role.name}</span><span className="font-mono text-[10px] text-muted-foreground">{role.id} · v{role.version}</span><Badge variant="outline" className={role.active ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300" : "text-muted-foreground"}>{role.active ? l("Active", "启用") : l("Inactive", "停用")}</Badge></div>
          <p className="mt-1 break-words text-[11px] text-muted-foreground">{role.objective}</p>
          <p className="mt-0.5 break-all text-[10px] text-muted-foreground">
            {role.max_budget > 0 ? `${l("max budget", "预算上限")}: ${formatNumber(role.max_budget)}` : l("no budget cap", "无预算上限")}
            {role.tools_allowlist.length > 0 ? ` · ${l("tools", "工具")}: ${role.tools_allowlist.join(", ")}` : ""}
            {role.io_contract.required_input_terms?.length ? ` · ${l("in", "输入")}: ${role.io_contract.required_input_terms.join(", ")}` : ""}
            {role.io_contract.required_output_terms?.length ? ` · ${l("out", "输出")}: ${role.io_contract.required_output_terms.join(", ")}` : ""}
          </p>
        </div>
        {canManage && (workspace.state ?? "active") === "active" && <Button size="sm" variant="outline" disabled={busy} onClick={() => void toggleActive(role)}>{role.active ? l("Deactivate", "停用") : l("Reactivate", "重新启用")}</Button>}
      </div>)}</div>}
    </CardContent>
  </Card>;
}

type TenantPolicyFields = Required<Pick<NewTenantPolicy, "action" | "effect" | "max_budget_cents" | "max_rate_per_minute">>;
const defaultTenantPolicyFields: TenantPolicyFields = {action: "task.create", effect: "allow", max_budget_cents: 500, max_rate_per_minute: 0};
const tenantPolicyActions: TenantPolicyAction[] = ["task.create", "adapter.register", "execution.start", "webhook.deliver", "artifact.publish", "*"];

function TenantPolicyInputs({value, onChange, disabled, l}: {value: TenantPolicyFields; onChange: (value: TenantPolicyFields) => void; disabled: boolean; l: Labels}) {
  return <>
    <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Action", "受控动作")}<select className={selectClass} value={value.action} disabled={disabled} onChange={(e) => onChange({...value, action: e.target.value as TenantPolicyAction})}>{tenantPolicyActions.map((action) => <option key={action} value={action}>{action}</option>)}</select></label>
    <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Effect", "决策效果")}<select className={selectClass} value={value.effect} disabled={disabled} onChange={(e) => onChange({...value, effect: e.target.value as TenantPolicyEffect})}><option value="allow">allow</option><option value="deny">deny</option></select></label>
    <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Max budget cents (0 = unlimited)", "预算上限（0 不限）")}<input className={selectClass} type="number" min={0} value={value.max_budget_cents} disabled={disabled} onChange={(e) => onChange({...value, max_budget_cents: Number(e.target.value)})} /></label>
    <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Max rate per minute (0 = unlimited)", "每分钟调用上限（0 不限）")}<input className={selectClass} type="number" min={0} value={value.max_rate_per_minute} disabled={disabled} onChange={(e) => onChange({...value, max_rate_per_minute: Number(e.target.value)})} /></label>
  </>;
}

function ProposalChangeDetails({proposal, l}: {proposal: OrgProposal; l: Labels}) {
  const policy = proposal.policy;
  const role = proposal.role_update;
  const unlimited = l("Unlimited", "不限");
  const empty = l("None", "无");
  const state = (active: boolean | undefined) => active === undefined ? l("Keep current status", "保留当前状态") : active ? l("Active", "启用") : l("Inactive", "停用");
  let fields: [string, string | number][];
  if (proposal.kind === "tenant_policy" && policy) {
    fields = [
      [l("Action", "受控动作"), policy.action],
      [l("Effect", "决策效果"), policy.effect],
      [l("Max budget cents", "预算上限（分）"), policy.max_budget_cents || unlimited],
      [l("Max rate per minute", "每分钟调用上限"), policy.max_rate_per_minute || unlimited],
      [l("Allowed adapter kinds", "允许的适配器类型"), policy.allowed_adapter_kinds?.join(", ") || l("Any", "不限")],
      [l("Priority", "优先级"), policy.priority ?? 100],
      [l("Status after approval", "批准后状态"), state(policy.active ?? true)],
      [l("Policy version", "策略版本"), policy.version ? `v${policy.version}` : l("New policy", "新建策略")],
    ];
  } else if (proposal.kind === "role_update" && role) {
    fields = [
      [l("Role name", "角色名称"), role.name],
      [l("Objective", "角色目标"), role.objective],
      [l("Max task budget", "单任务预算上限"), role.max_budget || unlimited],
      [l("Tools allowlist", "工具白名单"), role.tools_allowlist?.join(", ") || empty],
      [l("Required input terms", "输入契约关键词"), role.io_contract?.required_input_terms?.join(", ") || empty],
      [l("Required output terms", "输出契约关键词"), role.io_contract?.required_output_terms?.join(", ") || empty],
      [l("Status after approval", "批准后状态"), state(role.active)],
      [l("Role version", "角色版本"), `v${role.version}`],
    ];
  } else {
    return null;
  }
  return <div className="min-w-0 space-y-1 rounded-md bg-muted/30 p-2">
    <p className="font-medium">{l("Proposed changes", "拟应用的变更")}</p>
    <dl className="grid min-w-0 gap-x-3 gap-y-1 sm:grid-cols-2">
      {fields.map(([label, value]) => <div key={label} className="min-w-0"><dt className="text-muted-foreground">{label}</dt><dd className="break-words">{value}</dd></div>)}
    </dl>
  </div>;
}

function WorkspaceGovernancePanel({organization, workspace, projects, isOwner, onRolesChanged, l}: {
  organization: string; workspace: Workspace; projects: Project[]; isOwner: boolean; onRolesChanged: () => void; l: Labels;
}) {
  const [policies, setPolicies] = React.useState<TenantPolicy[]>([]);
  const [proposals, setProposals] = React.useState<OrgProposal[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [busy, setBusy] = React.useState(false);
  const policyAttempt = React.useRef<{fingerprint: string; key: string} | null>(null);

  const [policyID, setPolicyID] = React.useState("");
  const [policyFields, setPolicyFields] = React.useState(defaultTenantPolicyFields);
  const [editingPolicy, setEditingPolicy] = React.useState<TenantPolicy>();

  const [proposalID, setProposalID] = React.useState("");
  const [proposalProject, setProposalProject] = React.useState(projects[0]?.id ?? "");
  const [advisoryCode, setAdvisoryCode] = React.useState("high_rework_rate");
  const [targetID, setTargetID] = React.useState("");
  const [summary, setSummary] = React.useState("");
  const [proposalFields, setProposalFields] = React.useState(defaultTenantPolicyFields);
  const [decisionReasons, setDecisionReasons] = React.useState<Record<string, string>>({});

  React.useEffect(() => {
    if (!proposalProject && projects[0]) {
      setProposalProject(projects[0].id);
    }
  }, [projects, proposalProject]);

  const load = React.useCallback((signal?: AbortSignal) => {
    setLoading(true);
    setError(null);
    return Promise.all([
      Backend.tenantPolicies(organization, workspace.id, signal),
      Backend.orgProposals(organization, workspace.id, signal),
    ]).then(([policyItems, proposalItems]) => {
      if (signal?.aborted) {return;}
      setPolicies(policyItems);
      setProposals(proposalItems);
      setLoading(false);
    }).catch((err) => {
      if (!signal?.aborted) {setError(err); setLoading(false);}
    });
  }, [organization, workspace.id]);

  React.useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const activeWorkspace = (workspace.state ?? "active") === "active";
  const canEditPolicies = isOwner && activeWorkspace;
  const currentEditingPolicy = policies.find((policy) => policy.id === editingPolicy?.id && policy.workspace_id === workspace.id);
  const stalePolicyDraft = editingPolicy !== undefined && currentEditingPolicy?.version !== editingPolicy.version;

  const editPolicy = (policy?: TenantPolicy) => {
    setEditingPolicy(policy);
    setPolicyID(policy?.id ?? "");
    setPolicyFields(policy ? {
      action: policy.action, effect: policy.effect, max_budget_cents: policy.max_budget_cents, max_rate_per_minute: policy.max_rate_per_minute,
    } : defaultTenantPolicyFields);
  };

  const persistPolicy = async (payload: NewTenantPolicy, onSaved?: () => void) => {
    if (busy || !canEditPolicies) {return;}
    setBusy(true);
    setError(null);
    try {
      policyAttempt.current = idempotencyAttempt("policy", workspace.id, JSON.stringify(payload), policyAttempt.current);
      await Backend.upsertTenantPolicy(organization, workspace.id, payload, policyAttempt.current.key);
      policyAttempt.current = null;
      onSaved?.();
      await load();
    } catch (err) {
      if (err instanceof Backend.CommandCenterError && err.status === 409) {await load();}
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  const savePolicy = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!policyID.trim() || stalePolicyDraft) {return;}
    await persistPolicy({
      id: policyID.trim(),
      ...policyFields,
      allowed_adapter_kinds: editingPolicy?.allowed_adapter_kinds,
      priority: editingPolicy?.priority,
      active: editingPolicy?.active ?? true,
      version: editingPolicy?.version,
    }, () => editPolicy());
  };

  const togglePolicy = (policy: TenantPolicy) => {
    if (policy.workspace_id !== workspace.id) {return;}
    const {id, action, effect, max_budget_cents, max_rate_per_minute, allowed_adapter_kinds, priority, active, version} = policy;
    return persistPolicy({id, action, effect, max_budget_cents, max_rate_per_minute, allowed_adapter_kinds, priority, active: !active, version});
  };

  const createProposal = async (event: React.FormEvent) => {
    event.preventDefault();
    if (busy || !proposalID.trim() || !proposalProject || !targetID.trim() || !summary.trim()) {return;}
    setBusy(true);
    setError(null);
    try {
      await Backend.createOrgProposal(organization, workspace.id, {
        id: proposalID.trim(),
        kind: "tenant_policy",
        project_id: proposalProject,
        advisory_code: advisoryCode.trim() || "high_rework_rate",
        statistics_version: "openagent.capability-stats/v1",
        target_id: targetID.trim(),
        summary: summary.trim(),
        policy: {
          id: targetID.trim(),
          workspace_id: workspace.id,
          ...proposalFields,
          active: true,
        },
        evidence_refs: [`stats:${proposalProject}`],
      }, idempotencyAttempt("proposal", workspace.id, proposalID.trim()).key);
      setProposalID("");
      setSummary("");
      await load();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  const decide = async (proposal: OrgProposal, approve: boolean) => {
    if (busy || !isOwner) {return;}
    const reason = (decisionReasons[proposal.id] ?? "").trim() || (approve ? "Owner approved governance proposal" : "Owner rejected governance proposal");
    setBusy(true);
    setError(null);
    try {
      await Backend.decideOrgProposal(
        organization,
        workspace.id,
        proposal.id,
        proposal.version,
        approve,
        reason,
        idempotencyAttempt("proposal-decide", workspace.id, `${proposal.id}:${proposal.version}:${approve ? "approve" : "reject"}`).key,
      );
      if (approve && proposal.kind === "role_update") {onRolesChanged();}
      await load();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };

  return <Card className="min-w-0">
    <CardHeader className="pb-3"><CardTitle className="flex items-center gap-2 text-base"><ShieldCheck className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />{l("Tenant policy & org learning governance", "租户策略与组织学习治理")}</CardTitle></CardHeader>
    <CardContent className="min-w-0 space-y-4">
      <p className="text-xs text-muted-foreground">{l("Tenant policies enforce server-side budget and rate limits. Organizational learning proposals record capability evidence and require explicit workspace owner approval before changing any rule.", "租户策略由服务端强制执行预算与速率限制；组织学习提案关联客观统计证据，必须经工作区所有者显式批准后才生效。")}</p>
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => load()} />}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading governance policies and proposals…", "正在加载治理策略与组织学习提案…")}</p> : <>
        <div className="min-w-0 space-y-2">
          <h4 className="text-xs font-medium">{l("Tenant policies", "租户策略")}</h4>
          {policies.length === 0 ? <p className="text-xs text-muted-foreground">{l("No workspace tenant policies configured.", "当前工作区尚未配置租户策略。")}</p> : <div className="min-w-0 space-y-2">{policies.map((pol) => <div key={pol.id} className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-md border p-2.5 text-xs">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <span className="break-all font-mono font-medium">{pol.id}</span>
                <Badge variant="outline">{pol.action}</Badge>
                <Badge variant={pol.effect === "deny" ? "destructive" : "secondary"}>{pol.effect}</Badge>
                <Badge variant="outline">{pol.active ? l("Active", "启用") : l("Inactive", "停用")}</Badge>
                {pol.workspace_id === "" && <Badge variant="outline">{l("Tenant-wide", "租户全局")}</Badge>}
                <span className="text-[10px] text-muted-foreground">v{pol.version}</span>
              </div>
              <p className="mt-1 text-[11px] text-muted-foreground">
                {pol.max_budget_cents > 0 ? `${l("max budget cents", "预算上限")}: ${formatNumber(pol.max_budget_cents)}` : l("no budget cap", "无预算上限")}
                {pol.max_rate_per_minute > 0 ? ` · ${l("rate/min", "每分钟限额")}: ${pol.max_rate_per_minute}` : ""}
              </p>
            </div>
            {canEditPolicies && pol.workspace_id === workspace.id && <div className="flex min-w-0 flex-wrap gap-2">
              <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => editPolicy(pol)}>{l("Edit policy", "编辑策略")}</Button>
              <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void togglePolicy(pol)}>{pol.active ? l("Disable policy", "停用策略") : l("Enable policy", "启用策略")}</Button>
            </div>}
          </div>)}</div>}
          {canEditPolicies && <form className="grid min-w-0 grid-cols-1 gap-2 rounded-md border bg-muted/30 p-3 sm:grid-cols-2" onSubmit={savePolicy}>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Policy ID", "策略 ID")}<input className={selectClass} value={policyID} maxLength={100} disabled={busy || Boolean(editingPolicy)} onChange={(e) => setPolicyID(e.target.value)} placeholder="cap-create" /></label>
            <TenantPolicyInputs value={policyFields} disabled={busy || stalePolicyDraft} onChange={setPolicyFields} l={l} />
            {stalePolicyDraft && <p role="status" className="text-xs text-muted-foreground sm:col-span-2">{l("This policy changed. Choose Edit policy again to load the current version.", "策略已变更。请再次选择编辑策略以加载当前版本。")}</p>}
            <div className="flex min-w-0 flex-wrap items-end gap-2">
              <Button size="sm" type="submit" disabled={busy || !policyID.trim() || stalePolicyDraft}>{busy ? l("Saving…", "保存中…") : editingPolicy ? l("Save policy changes", "保存策略修改") : l("Create policy", "创建策略")}</Button>
              {editingPolicy && <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => editPolicy()}>{l("Cancel editing", "取消编辑")}</Button>}
            </div>
          </form>}
        </div>

        <div className="min-w-0 space-y-2 border-t pt-3">
          <h4 className="text-xs font-medium">{l("Organizational learning proposals", "组织学习提案")}</h4>
          {proposals.length === 0 ? <p className="text-xs text-muted-foreground">{l("No organizational learning proposals recorded.", "当前工作区尚无组织学习提案。")}</p> : <div className="min-w-0 space-y-2">{proposals.map((prop) => <div key={prop.id} className="min-w-0 space-y-2 rounded-md border p-2.5 text-xs">
            <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="break-all font-mono font-medium">{prop.id}</span>
                <Badge variant="outline">{prop.kind}</Badge>
                <Badge variant={prop.status === "approved" ? "default" : prop.status === "rejected" ? "destructive" : "secondary"}>{prop.status}</Badge>
                <span className="break-all font-mono text-[10px] text-muted-foreground">{prop.project_id} · {prop.advisory_code}</span>
              </div>
              <span className="text-[10px] text-muted-foreground">v{prop.version}</span>
            </div>
            <p className="break-words text-xs">{prop.summary}</p>
            <p className="break-all text-[10px] text-muted-foreground">{l("Target", "目标")}: <span className="font-mono">{prop.target_id}</span> · {prop.statistics_version}</p>
            <ProposalChangeDetails proposal={prop} l={l} />
            {isOwner && activeWorkspace && prop.status === "pending" && <div className="flex min-w-0 flex-wrap items-center gap-2 pt-1">
              <input aria-label={l("Decision reason", "审批理由")} className={selectClass + " min-w-0 flex-1"} value={decisionReasons[prop.id] ?? ""} maxLength={300} disabled={busy} onChange={(e) => setDecisionReasons((prev) => ({...prev, [prop.id]: e.target.value}))} placeholder={l("Owner rationale", "所有者审批理由")} />
              <Button size="sm" type="button" disabled={busy} onClick={() => void decide(prop, true)}>{l("Approve", "批准")}</Button>
              <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void decide(prop, false)}>{l("Reject", "拒绝")}</Button>
            </div>}
          </div>)}</div>}
          {activeWorkspace && projects.length > 0 && <form className="grid min-w-0 grid-cols-1 gap-2 rounded-md border bg-muted/20 p-3 sm:grid-cols-2" onSubmit={createProposal}>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Proposal ID", "提案 ID")}<input className={selectClass} value={proposalID} maxLength={100} disabled={busy} onChange={(e) => setProposalID(e.target.value)} placeholder="prop-cap-1" /></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Project", "关联项目")}<select className={selectClass + " w-full"} value={proposalProject} disabled={busy} onChange={(e) => setProposalProject(e.target.value)}>{projects.map((p) => <option key={p.id} value={p.id}>{p.name} ({p.id})</option>)}</select></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Advisory code", "统计建议码")}<input className={selectClass} value={advisoryCode} maxLength={100} disabled={busy} onChange={(e) => setAdvisoryCode(e.target.value)} /></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Target policy ID", "目标策略 ID")}<input className={selectClass} value={targetID} maxLength={100} disabled={busy} onChange={(e) => setTargetID(e.target.value)} placeholder="cap-create" /></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground sm:col-span-2">{l("Summary", "提案摘要")}<input className={selectClass} value={summary} maxLength={300} disabled={busy} onChange={(e) => setSummary(e.target.value)} placeholder={l("Recommend tighter task budget cap based on rework rate", "依据返工率建议收紧任务预算上限")} /></label>
            <TenantPolicyInputs value={proposalFields} disabled={busy} onChange={setProposalFields} l={l} />
            <div className="min-w-0 sm:col-span-2"><Button size="sm" type="submit" variant="outline" disabled={busy || !proposalID.trim() || !targetID.trim() || !summary.trim()}>{busy ? l("Submitting…", "提交中…") : l("Propose policy update", "提交组织学习提案")}</Button></div>
          </form>}
        </div>

        <div className="min-w-0 space-y-2 border-t pt-3">
          <KnowledgePanel organization={organization} workspace={workspace} canReview={workspace.role === "owner" || workspace.role === "reviewer"} l={l} />
        </div>
      </>}
    </CardContent>
  </Card>;
}

function NotificationPanel({organization, workspace, selectedProject, onSelect, activityRevision, active, l}: {
  organization: string; workspace: Workspace; selectedProject: string; onSelect: (id: string) => void; activityRevision: number; active: boolean; l: Labels;
}) {
  const [cursors, setCursors] = React.useState<string[]>([""]);
  const after = cursors[cursors.length - 1];
  const [page, setPage] = React.useState<{after: string; data: WorkspaceNotifications}>();
  const [revision, refresh] = React.useState(0);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [actionError, setActionError] = React.useState<unknown>(null);
  const [busyProject, setBusyProject] = React.useState("");
  const pending = React.useRef(false);
  const controllerRef = React.useRef<AbortController | undefined>(undefined);
  const modeLabels: Record<NotificationMode, [string, string]> = {all: ["All messages", "全部提醒"], requests: ["Requests only", "仅协作请求"], muted: ["Muted", "静音"]};
  React.useEffect(() => {
    if (!active) {return;}
    let stopped = false;
    const load = async () => {
      if (stopped || pending.current) {return;}
      controllerRef.current?.abort();
      const controller = new AbortController();
      controllerRef.current = controller;
      setLoading(true);
      try {
        const data = await Backend.workspaceNotifications(organization, workspace.id, after, controller.signal);
        if (!controller.signal.aborted && !stopped) {setPage({after, data}); setError(null);}
      } catch (reason) {
        if (!controller.signal.aborted && !stopped) {setPage(undefined); setError(reason);}
      } finally {
        if (!controller.signal.aborted && !stopped) {setLoading(false);}
      }
    };
    const pollVisible = () => {if (document.visibilityState === "visible") {void load();}};
    void load();
    const timer = setInterval(pollVisible, 30_000);
    document.addEventListener("visibilitychange", pollVisible);
    return () => {stopped = true; controllerRef.current?.abort(); clearInterval(timer); document.removeEventListener("visibilitychange", pollVisible);};
  }, [organization, workspace.id, after, revision, activityRevision, active]);
  const data = page?.after === after ? page.data : undefined;
  const changeMode = async (item: ProjectNotification, mode: NotificationMode) => {
    if (pending.current || mode === item.mode) {return;}
    pending.current = true; controllerRef.current?.abort(); setBusyProject(item.project_id); setActionError(null); setLoading(false);
    try {
      await Backend.updateNotificationPreference(organization, item, mode, `notification-pref:${item.project_id}:${item.version}:${mode}`);
    } catch (reason) {
      setActionError(reason);
      if (reason instanceof Backend.CommandCenterError && (reason.status === 401 || reason.status === 403 || reason.code === "host_denied")) {setPage(undefined);}
    } finally {
      pending.current = false; setBusyProject(""); refresh((value) => value + 1);
    }
  };
  return <Card>
    <CardHeader className="pb-3"><div className="flex flex-wrap items-center justify-between gap-2"><CardTitle className="flex items-center gap-2 text-sm"><Bell aria-hidden="true" className="h-4 w-4 text-muted-foreground" />{l("Message notifications", "消息通知")}</CardTitle><Button size="sm" variant="outline" disabled={loading || Boolean(busyProject)} onClick={() => refresh((value) => value + 1)}><RefreshCw aria-hidden="true" className="mr-2 h-3.5 w-3.5" />{l("Refresh", "刷新")}</Button></div>
      <p className="text-xs text-muted-foreground">{l("Private in-app reminders for this workspace. Your own messages do not alert you; muted messages remain unread until you acknowledge them.", "当前工作区的个人站内提醒。自己发送的消息不产生提醒；静音消息仍保留未读状态，直到你主动确认。")}</p>
    </CardHeader>
    <CardContent className="space-y-2">
      {Boolean(error) && <ErrorNotice error={error} l={l} retry={() => refresh((value) => value + 1)} />}
      {Boolean(actionError) && <ErrorNotice error={actionError} l={l} retry={() => {setActionError(null); refresh((value) => value + 1);}} />}
      {!data ? (!error && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading notification summary…", "正在加载通知摘要…")}</p>) : data.items.length === 0 ? <p className="text-xs text-muted-foreground">{l("No projects on this page.", "本页没有项目。")}</p> : data.items.map((item) => <div key={item.project_id} className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-2.5">
        <div className="min-w-0 flex-1"><div className="flex flex-wrap items-center gap-2"><span className="break-all text-sm font-medium">{item.project_name}</span>{item.project_id === selectedProject && <Badge variant="outline">{l("Current", "当前")}</Badge>}{item.notification_count > 0 && <Badge>{item.notification_count} {l("new", "条提醒")}</Badge>}</div><p className="mt-1 text-xs text-muted-foreground">{item.unread_count} {l("unread", "条未读")}</p></div>
        <div className="flex min-w-0 flex-wrap items-center gap-2"><select className={selectClass} aria-label={l(`Notification preference for ${item.project_name}`, `${item.project_name} 的通知设置`)} value={item.mode} disabled={loading || Boolean(busyProject)} onChange={(event) => void changeMode(item, event.target.value as NotificationMode)}>{(Object.keys(modeLabels) as NotificationMode[]).map((mode) => <option key={mode} value={mode}>{l(...modeLabels[mode])}</option>)}</select><Button size="sm" variant="outline" aria-label={l(`Open project: ${item.project_name}`, `打开项目：${item.project_name}`)} onClick={() => onSelect(item.project_id)}>{l("Open project", "打开项目")}</Button></div>
      </div>)}
      <div className="flex flex-wrap items-center gap-2"><Button size="sm" variant="outline" disabled={loading || Boolean(busyProject) || cursors.length <= 1} onClick={() => setCursors((previous) => previous.slice(0, -1))}>{l("Previous", "上一页")}</Button><Button size="sm" variant="outline" disabled={loading || Boolean(busyProject) || !data?.next_after} onClick={() => {if (data?.next_after) {setCursors((previous) => [...previous, data.next_after!]);}}}>{l("Next", "下一页")}</Button><span className="text-[11px] text-muted-foreground">{l(`Page ${cursors.length} · refreshes every 30s while visible`, `第 ${cursors.length} 页 · 可见时每 30 秒刷新`)}</span></div>
    </CardContent>
  </Card>;
}

export function ProjectWorkspaceRegion({id, active, workspaceID, project, navigation, onNavigationHandled, emptyContent, children, l}: {
  id: string; active: boolean; workspaceID: string; project?: Pick<Project, "id" | "workspace_id" | "name">; navigation?: NotificationProjectNavigation; onNavigationHandled?: (revision: number) => void; emptyContent: React.ReactNode; children?: React.ReactNode; l: Labels;
}) {
  const ref = React.useRef<HTMLElement>(null);
  const handledRevision = React.useRef<number | undefined>(undefined);
  const unavailable = notificationProjectUnavailable(navigation, workspaceID, project);
  const visibleProject = !unavailable && project?.workspace_id === workspaceID && workspaceID ? project : undefined;
  const descriptionID = `${id}-description`;
  const noticeID = `${id}-notification-unavailable`;
  const focusTarget = notificationProjectFocusTarget(navigation, workspaceID, project);
  React.useLayoutEffect(() => {
    if (!active || !navigation || !focusTarget || handledRevision.current === navigation.revision || !ref.current) {return;}
    handledRevision.current = navigation.revision;
    if (focusTarget === "project") {scrollToWorkbenchSection(ref.current);}
    onNavigationHandled?.(navigation.revision);
  }, [active, navigation, focusTarget, onNavigationHandled]);
  return <section ref={ref} id={id} hidden={!active} tabIndex={-1} aria-label={l("Project workspace", "当前项目")} aria-describedby={unavailable ? noticeID : visibleProject ? descriptionID : undefined} className="min-w-0 space-y-3 scroll-mt-4 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
    {visibleProject && <span id={descriptionID} className="sr-only">{l(`Selected project: ${visibleProject.name}`, `当前项目：${visibleProject.name}`)}</span>}
    {unavailable && <p id={noticeID} role="status" aria-live="polite" className="rounded-md border border-amber-500/40 p-3 text-sm text-muted-foreground">{unavailable === "workspace-missing" ? l("The requested workspace is unavailable in the refreshed records. Choose a workspace from the list.", "请求的工作区在刷新后的记录中不可用，请从列表选择工作区。") : l("The requested project is unavailable in the refreshed workspace records. Choose a project from the list.", "请求的项目在刷新后的工作区记录中不可用，请从列表选择项目。")}</p>}
    {visibleProject ? children : emptyContent}
  </section>;
}

function OrganizationWorkbench({organization, currentActorID, secretStoreAvailable, l}: {organization: string; currentActorID?: string; secretStoreAvailable?: boolean; l: Labels}) {
  const [catalogLoads] = React.useState(createWorkspaceProjectLoads);
  const [reload, setReload] = React.useState(() => catalogLoads.current());
  const [workspaces, setWorkspaces] = React.useState<Workspace[]>([]);
  const [projects, setProjects] = React.useState<Project[]>([]);
  const [workspaceID, setWorkspaceID] = React.useState("");
  const [projectID, setProjectID] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [projectNavigation, setProjectNavigation] = React.useState<NotificationProjectNavigation>();
  const [activityRevision, setActivityRevision] = React.useState(0);
  const [roleCatalogRevision, setRoleCatalogRevision] = React.useState(0);
  const [section, setSection] = React.useState<"project" | "notifications" | "settings">("project");
  const navID = React.useId();
  const onMessageActivity = React.useCallback(() => setActivityRevision((value) => value + 1), []);
  const onRolesChanged = React.useCallback(() => setRoleCatalogRevision((value) => value + 1), []);
  const preferred = React.useRef<WorkspaceProjectPreference>({});
  const refresh = React.useCallback(() => {
    const request = catalogLoads.begin();
    setProjectNavigation(undefined); setLoading(true); setError(null); setReload(request);
  }, [catalogLoads]);
  const openNotificationProject = React.useCallback((sourceWorkspaceID: string, id: string) => {
    const request = catalogLoads.beginNotification(preferred.current.workspace ?? "", sourceWorkspaceID, id);
    if (!request) {return;}
    // Keep the source scope, but never expose the previous project's controls
    // or a guessed selection while checking the notification pointer.
    preferred.current = {workspace: sourceWorkspaceID, project: ""};
    setProjectID(""); setProjectNavigation(undefined); setLoading(true); setError(null); setReload(request);
  }, [catalogLoads]);
  const openDeliveryTask = React.useCallback((sourceWorkspaceID: string, pointer: DeliveryTaskPointer) => {
    const request = catalogLoads.beginDelivery(preferred.current.workspace ?? "", sourceWorkspaceID, pointer.projectID, pointer.taskID);
    if (!request) {return;}
    preferred.current = {workspace: sourceWorkspaceID, project: ""};
    setProjectID(""); setProjectNavigation(undefined); setLoading(true); setError(null); setReload(request);
  }, [catalogLoads]);
  const handleNotificationNavigation = React.useCallback((revision: number) => {
    setProjectNavigation((previous) => consumeNotificationProjectFocus(previous, revision));
  }, []);
  React.useEffect(() => {
    if (!catalogLoads.isPending(reload)) {return;}
    const controller = new AbortController(); setLoading(true); setError(null);
    Promise.all([Backend.workspaces(organization, controller.signal), Backend.projects(organization, controller.signal)]).then(([ws, ps]) => {
      if (controller.signal.aborted) {return;}
      const accepted = catalogLoads.acceptCatalog(reload, ws, ps, preferred.current);
      if (!accepted) {return;}
      setWorkspaces(ws); setProjects(ps);
      preferred.current = accepted.preferred;
      setWorkspaceID(accepted.workspaceID); setProjectID(accepted.projectID);
      setProjectNavigation(accepted.navigation);
      if (accepted.navigation) {setSection("project");}
    }).catch((reason) => {if (!controller.signal.aborted && catalogLoads.fail(reload)) {setError(reason);}}).finally(() => {if (!controller.signal.aborted && catalogLoads.isCurrent(reload)) {setLoading(false);}});
    return () => controller.abort();
  }, [organization, reload, catalogLoads]);
  if (error) {return <ErrorNotice error={error} l={l} retry={refresh} />;}
  if (loading) {return <p role="status" aria-live="polite" className="py-10 text-center text-sm text-muted-foreground">{reload.notification && catalogLoads.isPending(reload) ? reload.notification.taskID ? l("Opening task from device delivery…", "正在从设备投递打开任务…") : l("Opening project from notification…", "正在从通知打开项目…") : l("Loading workspaces…", "正在加载工作区…")}</p>;}
  const workspace = workspaces.find((item) => item.id === workspaceID);
  const navigation = projectNavigation?.revision === reload.revision ? projectNavigation : undefined;
  const selectedProject = projects.find((item) => item.id === projectID && item.workspace_id === workspaceID);
  const project = workspace && !notificationProjectUnavailable(navigation, workspaceID, selectedProject) ? selectedProject : undefined;
  const deliveryTaskID = navigation?.status === "found" ? navigation.taskID : undefined;
  const workspaceProjects = workspace ? projects.filter((item) => item.workspace_id === workspaceID) : [];
  const owner = workspaces.some((item) => item.role === "owner");
  const canManage = workspace && (workspace.role === "owner" || workspace.role === "operator");
  const emptyProjectContent = <Card><CardContent className="space-y-3 py-10 text-center text-sm text-muted-foreground"><p>{!workspace && workspaces.length ? l("Choose a workspace to inspect its projects.", "选择工作区以查看项目。") : workspaceProjects.length ? l("Choose a project from the list.", "请从列表选择项目。") : l("No accessible projects in this workspace.", "当前工作区没有可访问的项目。")}</p>{canManage && <Button size="sm" variant="outline" onClick={() => setSection("settings")}>{l("Open settings", "打开设置")}</Button>}</CardContent></Card>;
  return <div className="min-w-0 space-y-4">
    <div className="grid min-w-0 gap-3 sm:grid-cols-2">
      <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Workspace", "工作区")}
        <select className={selectClass + " w-full"} value={workspace?.id ?? ""} onChange={(event) => {
          const id = event.target.value; const next = projects.find((item) => item.workspace_id === id)?.id || "";
          if (!workspaces.some((item) => item.id === id)) {return;}
          preferred.current = {workspace: id, ...(next ? {project: next} : {})}; setProjectNavigation(undefined); setWorkspaceID(id); setProjectID(next); setSection(next ? "project" : "settings");
          if (catalogLoads.isPending()) {refresh();}
        }}><option value="" disabled>{l("Choose workspace", "选择工作区")}</option>{workspaces.map((item) => <option value={item.id} key={item.id}>{item.name} · {item.role}</option>)}</select>
      </label>
      <label className="flex min-w-0 flex-col gap-1 text-xs text-muted-foreground">{l("Project", "项目")}
        <select className={selectClass + " w-full"} value={project?.id ?? ""} onChange={(event) => {
          const id = event.target.value;
          if (preferred.current.workspace !== workspaceID || !workspaceProjects.some((item) => item.id === id)) {return;}
          preferred.current = {workspace: workspaceID, project: id}; setProjectNavigation(undefined); setProjectID(id); setSection("project");
          if (catalogLoads.isPending()) {refresh();}
        }}><option value="" disabled>{l("Choose project", "选择项目")}</option>{workspaceProjects.map((item) => <option value={item.id} key={item.id}>{item.name}</option>)}</select>
      </label>
    </div>
    <SectionNavigation<"notifications" | "settings" | "project"> id={navID} label={l("Workspace sections", "工作区分区")} current={section} items={[{value: "project", label: l("Project", "项目")}, {value: "notifications", label: l("Notifications", "通知")}, {value: "settings", label: l("Settings", "设置")}]} onChange={setSection} />
    <section id={`${navID}-settings`} hidden={section !== "settings"} aria-label={l("Workspace settings", "工作区设置")} className="space-y-4">
      {owner && <details className="rounded-lg border p-3"><summary className="cursor-pointer rounded text-sm font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{l("Create workspace", "创建工作区")}</summary><div className="mt-2"><RecordSetupForm title={l("New workspace", "新工作区")} description={l("Create a separate workspace for records and synthetic quota.", "创建独立的记录与模拟预算工作区。")} needsID l={l} submit={async (id, name) => {
        const created = await Backend.createWorkspace(organization, id, name, `workbench-workspace:${id}`);
        preferred.current = {workspace: created.id}; setSection("settings"); refresh();
      }} /></div></details>}
      {workspace && <LifecycleControls title={l("Workspace lifecycle", "工作区生命周期")} description={l("Owner controls workspace admission. Pausing blocks new projects and work; cancelling cascades across open projects.", "工作区所有者可控制准入状态：暂停阻止新建项目和任务，取消将级联终止未归档项目。")} archiveNotice={l("Archiving is terminal and requires every project in this workspace to be archived or cancelled (cancelled projects stay cancelled). Records stay read-only.", "归档为终态，要求工作区下所有项目均已归档或已取消（已取消项目保持 cancelled）；归档后记录仅只读。")} state={workspace.state} version={workspace.version} canManage={workspace.role === "owner"} onTransition={async (action, version, key) => {
        await Backend.transitionWorkspaceLifecycle(organization, workspace.id, action, version, key);
        refresh();
      }} l={l} />}
      {canManage && (!workspace || (workspace.state ?? "active") === "active") && <details className="rounded-lg border p-3" open={!project}><summary className="cursor-pointer rounded text-sm font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{l("Create project", "创建项目")}</summary><div className="mt-2"><RecordSetupForm title={l("New project record", "新项目记录")} description={l("Projects contain human-managed task and governance records.", "项目用于保存人工管理的任务与治理记录。")} needsID l={l} submit={async (id, name) => {
        const created = await Backend.createProject(organization, workspaceID, id, name, `workbench-project:${id}`);
        preferred.current = {workspace: workspaceID, project: created.id}; setSection("project"); refresh();
      }} /></div></details>}
      {workspace && <TokenPanel key={`${organization}:${workspace.id}`} organization={organization} workspace={workspace} owner={workspace.role === "owner"} currentActorID={currentActorID} l={l} />}
      {workspace && <WorkspaceRolesPanel key={`roles:${organization}:${workspace.id}`} organization={organization} workspace={workspace} canManage={Boolean(canManage)} onRolesChanged={onRolesChanged} l={l} />}
      {workspace && <TeamMatrixPanel key={`matrix:${organization}:${workspace.id}`} organization={organization} workspace={workspace} projects={workspaceProjects} canManage={Boolean(canManage)} roleCatalogRevision={roleCatalogRevision} l={l} />}
      {workspace && <WorkspaceGovernancePanel key={`gov:${organization}:${workspace.id}`} organization={organization} workspace={workspace} projects={workspaceProjects} isOwner={workspace.role === "owner"} onRolesChanged={onRolesChanged} l={l} />}
      {workspace && <DevicePanel key={`devices:${organization}:${workspace.id}`} organization={organization} workspace={workspace} visible={section === "settings"} onOpenTask={(pointer) => openDeliveryTask(workspace.id, pointer)} l={l} />}
    </section>
    <section id={`${navID}-notifications`} hidden={section !== "notifications"} aria-label={l("Notifications", "通知与提醒")}>
      {workspace ? <NotificationPanel key={`${organization}:${workspace.id}`} organization={organization} workspace={workspace} selectedProject={project?.id ?? ""} activityRevision={activityRevision} active={section === "notifications"} onSelect={(id) => openNotificationProject(workspace.id, id)} l={l} /> : <p className="text-sm text-muted-foreground">{l("Choose a workspace to inspect notifications.", "选择工作区以查看通知。")}</p>}
    </section>
    <ProjectWorkspaceRegion id={`${navID}-project`} active={section === "project"} workspaceID={workspaceID} project={project} navigation={navigation} onNavigationHandled={handleNotificationNavigation} emptyContent={emptyProjectContent} l={l}>
      {workspace && project && <LiveProject key={`${organization}:${workspace.id}:${project.id}:${deliveryTaskID ? reload.revision : "project"}`} organization={organization} workspace={workspace} project={project} initialTaskID={deliveryTaskID} secretStoreAvailable={secretStoreAvailable} onMessageActivity={onMessageActivity} onLifecycleChange={refresh} l={l} />}
    </ProjectWorkspaceRegion>
  </div>;
}

function LiveWorkbench({l}: {l: Labels}) {
  const [organizations, setOrganizations] = React.useState<Organization[]>([]);
  const [selected, setSelected] = React.useState("");
  const [currentActorID, setCurrentActorID] = React.useState<string | undefined>(undefined);
  const [capabilities, setCapabilities] = React.useState<HostCapabilities | undefined>(undefined);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<unknown>(null);
  const [revision, refresh] = React.useState(0);
  React.useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError(null);
    Promise.all([
      Backend.organizations(controller.signal),
      Backend.me(undefined, controller.signal),
      Backend.capabilities(controller.signal),
    ]).then(([items, identity, caps]) => {
      if (!controller.signal.aborted) {
        setOrganizations(items);
        setSelected(items[0]?.id || "");
        setCurrentActorID(identity.actor_id);
        setCapabilities(caps);
      }
    }).catch((reason) => {if (!controller.signal.aborted) {setError(reason);}}).finally(() => {if (!controller.signal.aborted) {setLoading(false);}});
    return () => controller.abort();
  }, [revision]);
  if (error) {return <ErrorNotice error={error} l={l} retry={() => refresh((value) => value + 1)} />;}
  if (loading) {return <p role="status" aria-live="polite" className="py-10 text-center text-sm text-muted-foreground">{l("Checking session and organization membership…", "正在检查会话与组织成员关系…")}</p>;}
  if (!organizations.length) {
    return <RecordSetupForm title={l("Create your personal organization", "创建个人组织")} description={l("Your verified account will own an isolated organization and a default workspace. No agents will be started.", "使用当前已验证账号创建独立组织和默认工作区，不会启动 Agent。")} needsID={false} l={l} submit={async (_id, name) => {
      await Backend.createPersonalOrganization(name, "workbench-personal-organization");
      refresh((value) => value + 1);
    }} />;
  }
  return <div className="min-w-0 space-y-4"><label className="flex min-w-0 max-w-full flex-col gap-1 text-xs text-muted-foreground sm:max-w-md">{l("Organization", "组织")}<select className={selectClass + " w-full"} value={selected} onChange={(event) => setSelected(event.target.value)}>{organizations.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>{selected && <OrganizationWorkbench key={selected} organization={selected} currentActorID={currentActorID} secretStoreAvailable={capabilities?.secret_store} l={l} />}</div>;
}

export default function CommandCenterPage() {
  const {i18n} = useTranslation();
  const l: Labels = (english, chinese) => i18n.language?.startsWith("zh") ? chinese : english;
  const [mode, setMode] = React.useState<"demo" | "live">("demo");
  const pathname = globalThis.location?.pathname || "";
  const showAppEntry = pathname === "/command-center" || pathname === "/command-center/";
  return <main data-command-center="true" className="min-w-0 space-y-4 sm:space-y-6">
    <a href="#command-center-workspace" className="sr-only focus:not-sr-only focus:inline-flex focus:items-center focus:rounded-md focus:border focus:bg-background focus:px-3 focus:py-2 focus:text-sm focus:font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{l("Skip to workspace", "跳至工作区内容")}</a>
    <header className="flex min-w-0 flex-wrap items-start justify-between gap-3 border-b pb-4">
      <div className="min-w-0"><div className="flex flex-wrap items-center gap-2"><GitBranch aria-hidden="true" className="h-5 w-5 shrink-0" /><h1 className="text-xl font-semibold tracking-tight sm:text-2xl">Command Center</h1><Badge variant="outline">{l("Human-managed", "人工管理")}</Badge></div><p className="mt-2 break-words text-sm text-muted-foreground">{l("Project dependencies, governance and verifiable collaboration records.", "统一查看项目依赖、治理状态与可追溯协作记录。")}</p></div>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Button aria-pressed={mode === "demo"} variant={mode === "demo" ? "default" : "outline"} size="sm" onClick={() => setMode("demo")}>{l("Demo", "演示模式")}</Button>
        <Button aria-pressed={mode === "live"} variant={mode === "live" ? "default" : "outline"} size="sm" onClick={() => setMode("live")}>{l("Connect records", "真实数据")}</Button>
        {showAppEntry && <Button asChild variant="outline" size="sm"><a href={commandCenterAppPath}>{l("Open app view", "独立应用")}</a></Button>}
      </div>
    </header>
    <div id="command-center-workspace" tabIndex={-1} className="min-w-0 outline-none">
      {mode === "demo" ? <><div className="rounded-lg border border-blue-500/30 bg-blue-500/5 px-3 py-3 text-xs text-blue-700 dark:text-blue-300 sm:px-4"><strong>{l("Synthetic preview · ", "模拟预览 · ")}</strong>{l("Every record below is a local fixture, not a real execution or billing event.", "以下全部为本地演示数据，不代表真实运行或计费。")}</div><DemoWorkbench l={l} /></> : <LiveWorkbench l={l} />}
    </div>
  </main>;
}

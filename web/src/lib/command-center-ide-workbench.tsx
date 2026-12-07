// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {FileCode2, GitBranch, MessageSquareText, RefreshCw, Terminal} from "lucide-react";
import {Badge} from "@/components/ui/badge";
import {Button} from "@/components/ui/button";
import {Card, CardContent, CardHeader, CardTitle} from "@/components/ui/card";
import * as Backend from "@/backend/CommandCenterBackend";
import type {IDEWorkspaceView, Project, ProjectSnapshot, Task, Workspace} from "@/lib/command-center";

type Labels = (english: string, chinese: string) => string;
type IDEWorkbenchPane = "all" | "context" | "files" | "transcript" | "console";

export function IDEWorkbenchPanel({organization, workspace, project, selectedTask, snapshot, initialView, onSelectTask, onReload, l}: {
  organization: string;
  workspace: Workspace;
  project: Project;
  selectedTask?: Task;
  snapshot: ProjectSnapshot;
  initialView?: IDEWorkspaceView;
  onSelectTask: (id: string) => void;
  onReload: () => void;
  l: Labels;
}) {
  const [paneFilter, setPaneFilter] = React.useState<IDEWorkbenchPane>("all");
  const [view, setView] = React.useState<IDEWorkspaceView | undefined>(initialView);
  const [loading, setLoading] = React.useState(!initialView);
  const [error, setError] = React.useState<string | null>(null);
  const controllerRef = React.useRef<AbortController | null>(null);
  const selectedTaskID = selectedTask?.id;

  const load = React.useCallback(() => {
    controllerRef.current?.abort();
    const controller = new AbortController();
    controllerRef.current = controller;
    setLoading(true);
    setError(null);
    void Backend.ideWorkspace(organization, project.id, selectedTaskID, controller.signal)
      .then((data) => {
        if (controller.signal.aborted) {return;}
        setView(data);
        setLoading(false);
      })
      .catch((reason: unknown) => {
        if (controller.signal.aborted) {return;}
        setError(reason instanceof Error ? reason.message : "load_failed");
        setLoading(false);
      });
  }, [organization, project.id, selectedTaskID]);

  React.useEffect(() => {
    load();
    return () => controllerRef.current?.abort();
  }, [load]);

  const tasks = view?.graph.tasks ?? snapshot.graph.tasks;
  const activeTask = tasks.find((t) => t.id === selectedTaskID) ?? selectedTask ?? tasks[0];
  const artifacts = view?.scoped_artifacts ?? [];
  const transcripts = view?.transcripts ?? [];
  const adapters = view?.adapters ?? [];
  const executions = view?.executions ?? [];
  const handoffs = view?.harness_handoffs ?? [];

  const show = (pane: Exclude<IDEWorkbenchPane, "all">) => paneFilter === "all" || paneFilter === pane;

  return <div className="min-w-0 space-y-4">
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-card p-3">
      <div className="min-w-0">
        <p className="text-xs text-muted-foreground">{workspace.name} · {project.name} · FR-005</p>
        <h3 className="text-sm font-semibold">{l("IDE multi-panel workbench (read-only projection)", "IDE 式多面板协同工作台（只读投影）")}</h3>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label={l("IDE panel filter", "面板过滤")} className="flex flex-wrap gap-1">
          {([
            ["all", l("All panes", "四栏协同")],
            ["context", l("Context & DAG", "上下文与图")],
            ["files", l("Scoped files & artifacts", "受限产物与文件")],
            ["transcript", l("Session transcript", "会话转录")],
            ["console", l("Runtime console", "执行控制台")],
          ] as [IDEWorkbenchPane, string][]).map(([key, label]) => (
            <Button key={key} size="sm" type="button" variant={paneFilter === key ? "default" : "outline"} onClick={() => setPaneFilter(key)}>
              {label}
            </Button>
          ))}
        </div>
        <Button size="sm" type="button" variant="outline" disabled={loading} onClick={() => { load(); onReload(); }}>
          <RefreshCw aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
          {l("Refresh", "刷新")}
        </Button>
      </div>
    </div>

    {loading && <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading IDE workspace projection…", "正在加载 IDE 多面板工作台…")}</p>}
    {error && <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-xs text-destructive">{l("Failed to load IDE workspace projection:", "加载 IDE 工作台失败：")} {error}</p>}

    <div className="grid min-w-0 gap-4 lg:grid-cols-12">
      {show("context") && <section aria-label={l("Context & DAG", "上下文与图")} className={`min-w-0 ${paneFilter === "all" ? "lg:col-span-6" : "lg:col-span-12"}`}>
        <Card className="h-full min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-sm">
              <GitBranch aria-hidden="true" className="h-4 w-4 text-primary" />
              {l("Context & DAG", "上下文与图")}
            </CardTitle>
          </CardHeader>
          <CardContent className="min-w-0 space-y-3 text-xs">
            <div className="flex flex-wrap gap-1.5">
              {tasks.map((t) => (
                <Button key={t.id} size="sm" type="button" variant={activeTask?.id === t.id ? "secondary" : "outline"} onClick={() => onSelectTask(t.id)}>
                  <span className="font-mono">{t.id}</span>
                  <Badge variant="outline" className="ml-1.5 text-[10px]">{t.state}</Badge>
                </Button>
              ))}
            </div>
            {activeTask ? <div className="min-w-0 space-y-1.5 rounded-md border bg-muted/20 p-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-medium">{activeTask.title}</span>
                <span className="break-all font-mono text-[10px] text-muted-foreground">v{activeTask.version} · {activeTask.claimant || activeTask.assigned_claimant || l("unassigned", "未认领")}</span>
              </div>
              <p className="break-words text-muted-foreground">{activeTask.objective}</p>
              <p className="break-words text-[11px] text-muted-foreground">{l("Acceptance:", "验收标准：")} {activeTask.acceptance}</p>
            </div> : <p className="text-muted-foreground">{l("No task selected.", "暂无选中任务。")}</p>}
            {handoffs.length > 0 && <div className="min-w-0 space-y-1">
              <p className="text-[11px] font-medium text-muted-foreground">{l("Cross-harness handoff checkpoints", "跨 Harness 交接检查点")}</p>
              {handoffs.map((h) => (
                <div key={h.id} className="min-w-0 rounded border px-2 py-1.5 text-[11px]">
                  <span className="break-all font-mono">{h.from_actor || "—"} ({h.from_adapter_id || "—"}) → {h.to_actor} ({h.to_adapter_id})</span>
                  <span className="ml-2 break-words text-muted-foreground">v{h.task_version} · {h.reason}</span>
                </div>
              ))}
            </div>}
          </CardContent>
        </Card>
      </section>}

      {show("files") && <section aria-label={l("Scoped files & artifacts", "受限产物与文件")} className={`min-w-0 ${paneFilter === "all" ? "lg:col-span-6" : "lg:col-span-12"}`}>
        <Card className="h-full min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-sm">
              <FileCode2 aria-hidden="true" className="h-4 w-4 text-primary" />
              {l("Scoped files & artifacts", "受限产物与文件")}
            </CardTitle>
          </CardHeader>
          <CardContent className="min-w-0 space-y-2 text-xs">
            <p className="text-[11px] text-muted-foreground">{l("Immutable artifact versions and SHA-256 hashes scoped to this project. Host filesystem reads are disabled by platform policy.", "仅展示该项目作用域内的不可变成果版本与 SHA-256 摘要，禁止直接读取宿主机任意路径。")}</p>
            {artifacts.length === 0 ? <p className="text-muted-foreground">{l("No immutable artifacts recorded for this scope.", "当前作用域尚未上传不可变产物。")}</p> : (
              <div className="max-h-60 min-w-0 space-y-1.5 overflow-y-auto">
                {artifacts.map((art) => (
                  <div key={`${art.task_id}:${art.version}`} className="min-w-0 rounded border p-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="break-all font-mono font-medium">{art.task_id} · v{art.version}</span>
                      <span className="text-[10px] text-muted-foreground">{art.size} B · {art.content_type}</span>
                    </div>
                    <p className="mt-1 truncate font-mono text-[10px] text-muted-foreground">{art.hash}</p>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </section>}

      {show("transcript") && <section aria-label={l("Session transcript", "会话转录")} className={`min-w-0 ${paneFilter === "all" ? "lg:col-span-6" : "lg:col-span-12"}`}>
        <Card className="h-full min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-sm">
              <MessageSquareText aria-hidden="true" className="h-4 w-4 text-primary" />
              {l("Session transcript", "会话转录")}
            </CardTitle>
          </CardHeader>
          <CardContent className="min-w-0 space-y-2 text-xs">
            {transcripts.length === 0 ? <p className="text-muted-foreground">{l("No transcript messages recorded.", "暂无会话转录消息。")}</p> : (
              <div className="max-h-64 min-w-0 space-y-1.5 overflow-y-auto">
                {transcripts.map((msg) => (
                  <div key={msg.message_id} className="min-w-0 rounded border p-2">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-muted-foreground">
                      <span className="break-all font-mono">{msg.actor.id} ({msg.actor.type}) · #{msg.sequence}</span>
                      <span>{msg.message_type}</span>
                    </div>
                    <p className="mt-1 break-words">{(msg.redacted_at ?? 0) > 0 ? l("[Redacted message body]", "[正文已脱敏]") : (msg.text || l("[Structured message]", "[结构化消息]"))}</p>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </section>}

      {show("console") && <section aria-label={l("Runtime console", "执行控制台")} className={`min-w-0 ${paneFilter === "all" ? "lg:col-span-6" : "lg:col-span-12"}`}>
        <Card className="h-full min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 text-sm">
              <Terminal aria-hidden="true" className="h-4 w-4 text-primary" />
              {l("Runtime console", "执行控制台")}
            </CardTitle>
          </CardHeader>
          <CardContent className="min-w-0 space-y-3 text-xs">
            <div className="flex flex-wrap gap-1.5">
              {adapters.length === 0 ? <p className="text-muted-foreground">{l("No adapters registered in this workspace.", "当前工作区尚未注册运行时适配器。")}</p> : adapters.map((adp) => (
                <Badge key={adp.id} variant="outline" className="max-w-full break-all">{adp.id} · {adp.kind} ({adp.health || "unknown"})</Badge>
              ))}
            </div>
            {executions.length === 0 ? <p className="text-muted-foreground">{l("No recent executions recorded.", "暂无受控执行记录。")}</p> : (
              <div className="max-h-56 min-w-0 space-y-1.5 overflow-y-auto">
                {executions.map((ex) => (
                  <div key={ex.id} className="min-w-0 rounded border bg-muted/20 p-2">
                    <div className="flex flex-wrap items-center justify-between gap-2 font-mono text-[10px]">
                      <span className="break-all">{ex.task_id} · {ex.adapter_id}</span>
                      <div className="flex flex-wrap items-center gap-1">
                        <Badge variant="outline" className="text-[10px]">{ex.state}</Badge>
                        {ex.termination_unconfirmed && <Badge variant="outline" className="border-amber-500/40 text-[10px] text-amber-700 dark:text-amber-300">{l("Termination unconfirmed", "终止未确认")}</Badge>}
                      </div>
                    </div>
                    {ex.termination_unconfirmed && <p role="status" className="mt-1 break-words text-[10px] text-amber-700 dark:text-amber-300">{l("Execution termination is unconfirmed; retries and new runs stay blocked until confirmed.", "执行终态尚未确认；确认前将阻止自动重试与再次执行。")}</p>}
                    {ex.output && <pre className="mt-1 max-h-24 overflow-auto whitespace-pre-wrap break-words font-mono text-[10px] text-muted-foreground">{ex.output}</pre>}
                    {ex.error && <p className="mt-1 font-mono text-[10px] text-destructive">{ex.error}</p>}
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </section>}
    </div>
  </div>;
}

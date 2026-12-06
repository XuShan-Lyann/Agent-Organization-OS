// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {Users} from "lucide-react";
import {Badge} from "@/components/ui/badge";
import {Button} from "@/components/ui/button";
import {Card, CardContent, CardHeader, CardTitle} from "@/components/ui/card";
import * as Backend from "@/backend/CommandCenterBackend";
import {idempotencyAttempt} from "@/lib/command-center";
import type {AgentIdentity, AgentRole, Project, Team, TeamAssignment, TeamMatrix, Workspace} from "@/lib/command-center";

type Labels = (english: string, chinese: string) => string;
const selectClass = "h-11 min-w-0 max-w-full rounded-md border border-input bg-background px-3 text-base outline-none focus-visible:ring-2 focus-visible:ring-ring sm:h-9 sm:text-sm";

export function TeamMatrixPanel({organization, workspace, projects, canManage, roleCatalogRevision, l}: {
  organization: string;
  workspace: Workspace;
  projects: Project[];
  canManage: boolean;
  roleCatalogRevision: number;
  l: Labels;
}) {
  const [matrix, setMatrix] = React.useState<TeamMatrix | undefined>(undefined);
  const [agents, setAgents] = React.useState<AgentIdentity[]>([]);
  const [roles, setRoles] = React.useState<AgentRole[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState(false);
  const currentLoad = React.useRef<AbortController | undefined>(undefined);

  const [teamID, setTeamID] = React.useState("");
  const [teamName, setTeamName] = React.useState("");
  const [teamDesc, setTeamDesc] = React.useState("");

  const [assignTeamID, setAssignTeamID] = React.useState("");
  const [assignProjectID, setAssignProjectID] = React.useState("");
  const [assignAgentID, setAssignAgentID] = React.useState("");
  const [assignRoleID, setAssignRoleID] = React.useState("");

  const load = React.useCallback(() => {
    currentLoad.current?.abort();
    const controller = new AbortController();
    currentLoad.current = controller;
    const {signal} = controller;
    setLoading(true);
    setError(null);
    return Promise.all([
      Backend.teamMatrix(organization, workspace.id, signal),
      Backend.workspaceAgents(organization, workspace.id, signal),
      Backend.roles(organization, workspace.id, signal),
    ]).then(([matrixView, agentItems, roleItems]) => {
      if (signal.aborted) {return;}
      const activeTeams = matrixView.teams.filter((team) => team.active);
      const activeAgents = agentItems.filter((agent) => agent.active);
      const activeRoles = roleItems.filter((role) => role.active);
      setMatrix(matrixView);
      setAgents(activeAgents);
      setRoles(activeRoles);
      setAssignTeamID((prev) => activeTeams.some((team) => team.id === prev) ? prev : activeTeams[0]?.id ?? "");
      setAssignAgentID((prev) => activeAgents.some((agent) => agent.id === prev) ? prev : activeAgents[0]?.id ?? "");
      setAssignRoleID((prev) => activeRoles.some((role) => role.id === prev) ? prev : activeRoles[0]?.id ?? "");
      setLoading(false);
    }).catch((err: unknown) => {
      if (signal.aborted) {return;}
      setError(err instanceof Error ? err.message : "load_failed");
      setLoading(false);
    });
  }, [organization, workspace.id]);

  React.useEffect(() => {
    void load();
    return () => currentLoad.current?.abort();
  }, [load, roleCatalogRevision]);

  const activeProjects = React.useMemo(() => projects.filter((project) => (project.state ?? "active") === "active"), [projects]);
  React.useEffect(() => {
    setAssignProjectID((prev) => activeProjects.some((project) => project.id === prev) ? prev : activeProjects[0]?.id ?? "");
  }, [activeProjects]);

  const activeWorkspace = (workspace.state ?? "active") === "active";
  const editable = canManage && activeWorkspace;
  const canRetire = (projectID: string) => {
    const project = projects.find((item) => item.id === projectID);
    const workspaceState = workspace.state ?? "active";
    const projectState = project?.state ?? "active";
    return canManage && project !== undefined && (workspaceState === "active" || workspaceState === "paused") &&
      (projectState === "active" || projectState === "paused");
  };

  const create = async (event: React.FormEvent) => {
    event.preventDefault();
    if (busy || !editable || !teamID.trim() || !teamName.trim()) {return;}
    setBusy(true);
    setError(null);
    try {
      await Backend.createTeam(
        organization,
        workspace.id,
        {id: teamID.trim(), name: teamName.trim(), description: teamDesc.trim() || undefined},
        idempotencyAttempt("team-create", workspace.id, `${teamID.trim()}:${teamName.trim()}`).key,
      );
      setTeamID("");
      setTeamName("");
      setTeamDesc("");
      await load();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : "create_failed");
    } finally {
      setBusy(false);
    }
  };

  const toggleTeam = async (team: Team) => {
    if (busy || !editable) {return;}
    setBusy(true);
    setError(null);
    try {
      await Backend.updateTeam(
        organization,
        workspace.id,
        team.id,
        {version: team.version, name: team.name, active: !team.active},
        idempotencyAttempt("team-update", workspace.id, `${team.id}:v${team.version}:${!team.active}`).key,
      );
      await load();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : "update_failed");
    } finally {
      setBusy(false);
    }
  };

  const assign = async (event: React.FormEvent) => {
    event.preventDefault();
    if (busy || !editable || !assignTeamID || !assignProjectID || !assignAgentID || !assignRoleID) {return;}
    const existing = matrix?.assignments.find(
      (item) => item.team_id === assignTeamID && item.project_id === assignProjectID && item.agent_id === assignAgentID,
    );
    const version = existing?.version ?? 0;
    setBusy(true);
    setError(null);
    try {
      await Backend.setTeamAssignment(
        organization,
        workspace.id,
        assignTeamID,
        {project_id: assignProjectID, agent_id: assignAgentID, role_id: assignRoleID, version, active: true},
        idempotencyAttempt("team-assign", workspace.id, `${assignTeamID}:${assignProjectID}:${assignAgentID}:${assignRoleID}:v${version}`).key,
      );
      await load();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : "assign_failed");
    } finally {
      setBusy(false);
    }
  };

  const retireCell = async (cell: TeamAssignment) => {
    if (busy || !canRetire(cell.project_id)) {return;}
    setBusy(true);
    setError(null);
    try {
      await Backend.setTeamAssignment(
        organization,
        workspace.id,
        cell.team_id,
        {project_id: cell.project_id, agent_id: cell.agent_id, role_id: cell.role_id, version: cell.version, active: false},
        idempotencyAttempt("team-retire", workspace.id, `${cell.team_id}:${cell.project_id}:${cell.agent_id}:v${cell.version}`).key,
      );
      await load();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : "retire_failed");
    } finally {
      setBusy(false);
    }
  };

  const teams = matrix?.teams ?? [];
  const activeTeams = teams.filter((team) => team.active);
  const assignments = matrix?.assignments ?? [];

  return <Card className="min-w-0">
    <CardHeader className="pb-3">
      <CardTitle className="flex items-center gap-2 text-base">
        <Users className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
        {l("Planning team matrix (FR-025)", "规划团队矩阵（FR-025）")}
      </CardTitle>
    </CardHeader>
    <CardContent className="min-w-0 space-y-4">
      <p className="text-xs text-muted-foreground">{l("Non-authoritative human planning view (human_planning_non_authoritative): organizes agents across multiple teams and projects without mutating effective runtime role bindings, leases, or budgets.", "非授权人工规划视图（human_planning_non_authoritative）：支持按团队/项目规划矩阵式兼任，绝不越权更改运行期有效角色绑定、认领租约或预算。")}</p>
      {error && <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-xs text-destructive">{error}</p>}
      {loading ? <p role="status" aria-live="polite" className="text-xs text-muted-foreground">{l("Loading planning team matrix…", "正在加载规划团队矩阵…")}</p> : <>
        <div className="min-w-0 space-y-2">
          <h4 className="text-xs font-medium">{l("Planning teams", "规划团队")}</h4>
          {teams.length === 0 ? <p className="text-xs text-muted-foreground">{l("No planning teams configured in this workspace.", "当前工作区尚未创建规划团队。")}</p> : (
            <div className="min-w-0 space-y-2">
              {teams.map((team) => (
                <div key={team.id} className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-md border p-2.5 text-xs">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{team.name}</span>
                      <span className="break-all font-mono text-[10px] text-muted-foreground">{team.id} · v{team.version}</span>
                      <Badge variant="outline">{team.active ? l("Active", "启用") : l("Inactive", "停用")}</Badge>
                    </div>
                    {team.description && <p className="mt-1 break-words text-[11px] text-muted-foreground">{team.description}</p>}
                  </div>
                  {editable && <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void toggleTeam(team)}>{team.active ? l("Deactivate", "停用") : l("Reactivate", "重新启用")}</Button>}
                </div>
              ))}
            </div>
          )}
          {editable && <form className="grid min-w-0 grid-cols-1 gap-2 rounded-md border bg-muted/30 p-3 sm:grid-cols-2" onSubmit={create}>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Team ID", "团队 ID")}<input className={selectClass} value={teamID} maxLength={100} disabled={busy} onChange={(e) => setTeamID(e.target.value)} placeholder="core-platform" /></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Team name", "团队名称")}<input className={selectClass} value={teamName} maxLength={200} disabled={busy} onChange={(e) => setTeamName(e.target.value)} placeholder={l("Core Platform", "核心平台组")} /></label>
            <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground sm:col-span-2">{l("Description (optional)", "团队说明（可选）")}<input className={selectClass} value={teamDesc} maxLength={1000} disabled={busy} onChange={(e) => setTeamDesc(e.target.value)} /></label>
            <div className="min-w-0 sm:col-span-2"><Button size="sm" type="submit" disabled={busy || !teamID.trim() || !teamName.trim()}>{busy ? l("Saving…", "保存中…") : l("Create team", "创建团队")}</Button></div>
          </form>}
        </div>

        <div className="min-w-0 space-y-2 border-t pt-3">
          <h4 className="text-xs font-medium">{l("Matrix assignments", "跨项目矩阵分工")}</h4>
          {assignments.length === 0 ? <p className="text-xs text-muted-foreground">{l("No matrix assignments recorded.", "暂无矩阵分工记录。")}</p> : (
            <div className="min-w-0 space-y-2">
              {assignments.map((cell) => (
                <div key={`${cell.team_id}:${cell.project_id}:${cell.agent_id}`} className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-md border p-2.5 text-xs">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="break-all font-mono font-medium">{cell.team_id} / {cell.project_id} / {cell.agent_id}</span>
                      <Badge variant="outline">{cell.role_id}</Badge>
                      <Badge variant={cell.available_for_planning ? "default" : "secondary"}>{cell.available_for_planning ? l("Available for planning", "可用于规划") : cell.active ? l("Blocked by lifecycle/status", "受生命周期阻塞") : l("Retired", "已停用")}</Badge>
                      <span className="text-[10px] text-muted-foreground">v{cell.version}</span>
                    </div>
                  </div>
                  {cell.active && canRetire(cell.project_id) && <Button size="sm" type="button" variant="outline" disabled={busy} onClick={() => void retireCell(cell)}>{l("Retire", "退出规划")}</Button>}
                </div>
              ))}
            </div>
          )}
          {editable && activeTeams.length > 0 && activeProjects.length > 0 && agents.length > 0 && roles.length > 0 && (
            <form className="grid min-w-0 grid-cols-1 gap-2 rounded-md border bg-muted/20 p-3 sm:grid-cols-2" onSubmit={assign}>
              <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Team", "团队")}<select className={selectClass + " w-full"} value={assignTeamID} disabled={busy} onChange={(e) => setAssignTeamID(e.target.value)}>{activeTeams.map((t) => <option key={t.id} value={t.id}>{t.name} ({t.id})</option>)}</select></label>
              <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Project", "项目")}<select className={selectClass + " w-full"} value={assignProjectID} disabled={busy} onChange={(e) => setAssignProjectID(e.target.value)}>{activeProjects.map((p) => <option key={p.id} value={p.id}>{p.name} ({p.id})</option>)}</select></label>
              <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Agent identity", "Agent 身份")}<select className={selectClass + " w-full"} value={assignAgentID} disabled={busy} onChange={(e) => setAssignAgentID(e.target.value)}>{agents.map((a) => <option key={a.id} value={a.id}>{a.name} ({a.id})</option>)}</select></label>
              <label className="flex min-w-0 flex-col gap-1 text-[11px] text-muted-foreground">{l("Planned role", "规划角色")}<select className={selectClass + " w-full"} value={assignRoleID} disabled={busy} onChange={(e) => setAssignRoleID(e.target.value)}>{roles.map((r) => <option key={r.id} value={r.id}>{r.name} ({r.id})</option>)}</select></label>
              <div className="min-w-0 sm:col-span-2"><Button size="sm" type="submit" variant="outline" disabled={busy || !assignTeamID || !assignProjectID || !assignAgentID || !assignRoleID}>{busy ? l("Saving…", "保存中…") : l("Assign matrix cell", "保存矩阵分工")}</Button></div>
            </form>
          )}
        </div>
      </>}
    </CardContent>
  </Card>;
}

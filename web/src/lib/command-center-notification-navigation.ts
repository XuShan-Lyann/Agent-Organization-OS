// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {Project, Workspace} from "./command-center";

type WorkspaceKey = Pick<Workspace, "id">;
type ProjectKey = Pick<Project, "id" | "workspace_id">;
export type WorkspaceProjectPreference = Readonly<{workspace?: string; project?: string}>;
type NotificationPointer = Readonly<{workspaceID: string; projectID: string; taskID?: string}>;
export type WorkspaceCatalogRequest = Readonly<{revision: number; notification?: NotificationPointer}>;
export type NotificationProjectNavigation = Readonly<NotificationPointer & {revision: number; status: "found" | "workspace-missing" | "project-missing"; focusPending: boolean}>;
type CatalogSelection = {workspaceID: string; projectID: string; preferred: WorkspaceProjectPreference};

// undefined permits an initial/default selection. An explicitly empty or
// removed workspace/project stays unselected until the human chooses again.
export function reconcileWorkspaceProjectSelection(workspaces: readonly WorkspaceKey[], projects: readonly ProjectKey[], preferred: WorkspaceProjectPreference): CatalogSelection {
  const workspace = preferred.workspace === undefined
    ? workspaces.find((item) => projects.some((project) => project.workspace_id === item.id)) ?? workspaces[0]
    : preferred.workspace ? workspaces.find((item) => item.id === preferred.workspace) : undefined;
  if (!workspace) {return {workspaceID: "", projectID: "", preferred: preferred.workspace === undefined ? {} : {workspace: "", project: ""}};}
  const candidates = projects.filter((project) => project.workspace_id === workspace.id);
  const requested = preferred.workspace === undefined ? undefined : preferred.project;
  const project = requested === undefined ? candidates[0] : requested ? candidates.find((item) => item.id === requested) : undefined;
  const nextProject = project?.id ?? (requested === undefined ? undefined : "");
  return {workspaceID: workspace.id, projectID: project?.id ?? "", preferred: {workspace: workspace.id, ...(nextProject === undefined ? {} : {project: nextProject})}};
}

// Local catalog-read generations only. Notification and delivery pointers
// never authorize access or pick a different workspace/project as a fallback.
export function createWorkspaceProjectLoads() {
  let currentRequest: WorkspaceCatalogRequest = {revision: 0};
  let settled = false;
  const isCurrent = (request: WorkspaceCatalogRequest) => request === currentRequest;
  const isPending = (request: WorkspaceCatalogRequest = currentRequest) => isCurrent(request) && !settled;
  const begin = (notification?: NotificationPointer): WorkspaceCatalogRequest => {
    currentRequest = {revision: currentRequest.revision + 1, ...(notification ? {notification} : {})};
    settled = false;
    return currentRequest;
  };
  return {
    current: () => currentRequest,
    begin: () => begin(),
    beginNotification(activeWorkspaceID: string, sourceWorkspaceID: string, projectID: string): WorkspaceCatalogRequest | undefined {
      if (!sourceWorkspaceID || activeWorkspaceID !== sourceWorkspaceID || !projectID) {return undefined;}
      return begin({workspaceID: sourceWorkspaceID, projectID});
    },
    beginDelivery(activeWorkspaceID: string, sourceWorkspaceID: string, projectID: string, taskID: string): WorkspaceCatalogRequest | undefined {
      if (!sourceWorkspaceID || activeWorkspaceID !== sourceWorkspaceID || !projectID || !taskID) {return undefined;}
      return begin({workspaceID: sourceWorkspaceID, projectID, taskID});
    },
    isCurrent,
    isPending,
    acceptCatalog(request: WorkspaceCatalogRequest, workspaces: readonly WorkspaceKey[], projects: readonly ProjectKey[], preferred: WorkspaceProjectPreference): (CatalogSelection & {navigation?: NotificationProjectNavigation}) | undefined {
      if (!isPending(request)) {return undefined;}
      const pointer = request.notification;
      let accepted: CatalogSelection & {navigation?: NotificationProjectNavigation};
      if (!pointer) {
        accepted = {...reconcileWorkspaceProjectSelection(workspaces, projects, preferred), navigation: undefined};
      } else {
        const workspaceExists = workspaces.some((item) => item.id === pointer.workspaceID);
        const projectExists = workspaceExists && projects.some((item) => item.id === pointer.projectID && item.workspace_id === pointer.workspaceID);
        const workspaceID = workspaceExists ? pointer.workspaceID : "";
        const projectID = projectExists ? pointer.projectID : "";
        accepted = {
          workspaceID, projectID, preferred: {workspace: workspaceID, project: projectID},
          navigation: {...pointer, revision: request.revision, status: !workspaceExists ? "workspace-missing" : projectExists ? "found" : "project-missing", focusPending: true},
        };
      }
      // A malformed catalog must remain eligible for the current read's
      // error handling instead of prematurely settling a successful view.
      settled = true;
      return accepted;
    },
    fail(request: WorkspaceCatalogRequest): boolean {
      if (!isPending(request)) {return false;}
      settled = true;
      return true;
    },
  };
}

export function notificationProjectUnavailable(navigation: NotificationProjectNavigation | undefined, workspaceID: string, project: ProjectKey | undefined): "workspace-missing" | "project-missing" | undefined {
  if (!navigation) {return undefined;}
  if (navigation.status === "workspace-missing" || workspaceID !== navigation.workspaceID) {return "workspace-missing";}
  return navigation.status !== "found" || project?.id !== navigation.projectID || project.workspace_id !== navigation.workspaceID ? "project-missing" : undefined;
}

export function notificationProjectFocusTarget(navigation: NotificationProjectNavigation | undefined, workspaceID: string, project: ProjectKey | undefined): "project" | "task" | undefined {
  if (!navigation?.focusPending) {return undefined;}
  // A confirmed delivery route delegates focus to the exact fresh task view;
  // a missing project still needs the outer region's unavailable notice.
  return navigation.taskID && !notificationProjectUnavailable(navigation, workspaceID, project) ? "task" : "project";
}

export function consumeNotificationProjectFocus(navigation: NotificationProjectNavigation | undefined, revision: number): NotificationProjectNavigation | undefined {
  return navigation?.revision === revision && navigation.focusPending ? {...navigation, focusPending: false} : navigation;
}

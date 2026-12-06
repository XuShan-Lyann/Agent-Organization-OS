// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import type {Task} from "./command-center";

export type ProjectTaskViewRequest = Readonly<{revision: number; attentionTaskID?: string}>;
export type AttentionTaskNavigation = Readonly<{revision: number; taskID: string; status: "found" | "missing"; focusPending: boolean}>;

// undefined means the view has never selected a task, while an empty string
// is an explicit no-selection. A removed selection must not silently become
// a different task, including after a subsequent live refresh.
export function reconcileProjectTaskSelection(tasks: readonly Pick<Task, "id">[], selected: string | undefined): string | undefined {
  if (selected === undefined) {return tasks[0]?.id;}
  return selected && tasks.some((task) => task.id === selected) ? selected : "";
}

// This coordinates local read generations and one-shot focus requests only.
// It owns no task state, authorization, mutation, network or runtime action.
export function createProjectTaskViewLoads(initialTaskID?: string) {
  let currentRequest: ProjectTaskViewRequest = {revision: 0, ...(initialTaskID === undefined ? {} : {attentionTaskID: initialTaskID})};
  let invalidated = false;
  let awaitingAttention = initialTaskID !== undefined;
  let deferredLiveRefresh = false;
  const isCurrent = (request: ProjectTaskViewRequest) => request === currentRequest && !invalidated;
  return {
    current: () => currentRequest,
    begin(attentionTaskID?: string): ProjectTaskViewRequest {
      currentRequest = {revision: currentRequest.revision + 1, ...(attentionTaskID === undefined ? {} : {attentionTaskID})};
      invalidated = false;
      awaitingAttention = attentionTaskID !== undefined;
      deferredLiveRefresh = false;
      return currentRequest;
    },
    isCurrent,
    isAwaitingAttention(request: ProjectTaskViewRequest = currentRequest): boolean {
      return isCurrent(request) && awaitingAttention;
    },
    deferLiveRefresh(request: ProjectTaskViewRequest = currentRequest): boolean {
      if (!isCurrent(request)) {return true;}
      if (!awaitingAttention) {return false;}
      deferredLiveRefresh = true;
      return true;
    },
    acceptSnapshot(request: ProjectTaskViewRequest, tasks: readonly Pick<Task, "id">[]): {navigation?: AttentionTaskNavigation; followupLiveRefresh: boolean} | undefined {
      if (!isCurrent(request)) {return undefined;}
      const taskID = request.attentionTaskID;
      const navigation: AttentionTaskNavigation | undefined = awaitingAttention && taskID !== undefined ? {
        revision: request.revision, taskID, status: tasks.some((task) => task.id === taskID) ? "found" : "missing", focusPending: true,
      } : undefined;
      const followupLiveRefresh = awaitingAttention && deferredLiveRefresh;
      awaitingAttention = false;
      deferredLiveRefresh = false;
      return {navigation, followupLiveRefresh};
    },
    invalidateRead(request: ProjectTaskViewRequest = currentRequest): void {
      if (request !== currentRequest) {return;}
      invalidated = true;
      awaitingAttention = false;
      deferredLiveRefresh = false;
    },
  };
}

export function attentionTaskFocusTarget(navigation: AttentionTaskNavigation | undefined, activeTaskID: string | undefined): "detail" | "graph" | undefined {
  if (!navigation?.focusPending) {return undefined;}
  return navigation.status === "found" && navigation.taskID === activeTaskID ? "detail" : "graph";
}

export function consumeAttentionTaskFocus(navigation: AttentionTaskNavigation | undefined, revision: number): AttentionTaskNavigation | undefined {
  return navigation?.revision === revision && navigation.focusPending ? {...navigation, focusPending: false} : navigation;
}

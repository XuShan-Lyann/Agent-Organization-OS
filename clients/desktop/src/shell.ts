// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  SurfaceClient,
  requireNonEmptyId,
  summarizeTerminationFacts,
  type AgentIdentity,
  type Attention,
  type CollaborationMessage,
  type CollaborationMessageType,
  type ConnectEventStreamOptions,
  type Deliverables,
  type Delivery,
  type DeliveryAck,
  type Device,
  type DeviceDeliveries,
  type EventStreamHandlers,
  type EventStreamSubscription,
  type Execution,
  type ExecutionPage,
  type HarnessExecutionFact,
  type HarnessHandoffInput,
  type HarnessHandoffRecord,
  type IDEArtifactRef,
  type IDEWorkspaceView,
  type MarkMessagesReadInput,
  type MessageReadState,
  type ReassignTaskInput,
  type ReleaseControlInput,
  type RequestRevisionInput,
  type ReviewTaskInput,
  type SecretStorageBridge,
  type SendMessageInput,
  type SurfaceClientConfig,
  type TakeControlInput,
  type Task,
  type TaskFactModel,
  type TerminationFactsSummary,
  type VerificationRecord,
  type VerifyTaskInput,
} from "../../shared/src/surface-client.ts";
import {
  resolveAllowedWorkbenchUrl,
  validateDesktopProfile,
  type DesktopProfile,
} from "./profile.ts";

export {
  parseDesktopProfileList,
  resolveAllowedWorkbenchUrl,
  serializeDesktopProfileList,
  validateDesktopProfile,
  type DesktopProfile,
} from "./profile.ts";
export {
  buildGovernedCcctlInvocation,
  redactSecretOutput,
  validateLocalWorkspacePath,
  type CcctlCommandSpec,
} from "./workspace-companion.ts";
export { summarizeTerminationFacts };
export type {
  AgentIdentity,
  CollaborationMessage,
  CollaborationMessageType,
  Execution,
  ExecutionPage,
  HarnessExecutionFact,
  HarnessHandoffInput,
  HarnessHandoffRecord,
  IDEArtifactRef,
  IDEWorkspaceView,
  MarkMessagesReadInput,
  MessageReadState,
  RequestRevisionInput,
  SendMessageInput,
  TerminationFactsSummary,
};

export type DesktopStreamState = "connecting" | "ready" | "reconnecting" | "revoked" | "closed";

export interface DesktopHostBridge {
  /** Opens or navigates the embedded WebView to a validated same-origin workbench URL. */
  navigateWebView(url: string): void | Promise<void>;
  /** Surfaces a pointer-only OS notification (no secret or artifact body). */
  notifyPointer(pointer: { id: string; kind: Delivery["kind"]; title: string; path: string }): void | Promise<void>;
  /** Optional local workspace reveal hook after path-traversal validation. */
  openLocalWorkspace?(validatedPath: string): void | Promise<void>;
  /** Optional live event stream lifecycle callback. */
  onStreamStateChange?(state: DesktopStreamState): void | Promise<void>;
}

export interface DesktopAttentionWatcher {
  readonly state: DesktopStreamState;
  readonly cursor: number;
  close(): void;
}

export interface DesktopShellConfig extends Omit<SurfaceClientConfig, "platform"> {
  deviceLabel: string;
  bridge?: DesktopHostBridge;
}

const MAX_NOTIFIED_POINTER_IDS = 512;

/**
 * Native desktop shell adapter.
 * Wraps the shared Web workbench and /v1/ delivery, stream, and triage APIs without local orchestration.
 */
export class DesktopShell {
  readonly client: SurfaceClient;
  readonly deviceLabel: string;
  readonly #bridge?: DesktopHostBridge;

  constructor(config: DesktopShellConfig) {
    const label = config.deviceLabel.trim();
    if (!label) {
      throw new Error("deviceLabel is required");
    }
    this.deviceLabel = label;
    this.client = new SurfaceClient({ ...config, platform: "desktop" });
    this.#bridge = config.bridge;
  }

  /** Creates a DesktopShell from a validated non-secret DesktopProfile and OS SecretStorageBridge. */
  static fromProfile(
    profile: DesktopProfile,
    secretStore: SecretStorageBridge,
    bridge?: DesktopHostBridge,
    overrides?: Pick<SurfaceClientConfig, "fetchImpl" | "webSocketFactory" | "allowInsecureHttp">,
  ): DesktopShell {
    const clean = validateDesktopProfile(profile);
    return new DesktopShell({
      baseUrl: clean.baseUrl,
      authMode: clean.authMode,
      credentialRef: clean.authMode === "bearer" ? clean.credentialRef : undefined,
      sessionCookieRef: clean.authMode === "session" ? clean.credentialRef : undefined,
      secretStore,
      organizationId: clean.organizationId,
      origin: clean.origin,
      workspaceId: clean.workspaceId,
      deviceId: clean.deviceId,
      deviceLabel: clean.deviceLabel,
      bridge,
      ...overrides,
    });
  }

  /** Builds the shared Web workbench URL for the embedded OS WebView (never embeds credentials). */
  workbenchUrl(projectId?: string, taskId?: string): string {
    if (taskId !== undefined && projectId === undefined) {
      throw new Error("projectId is required when taskId is provided");
    }
    const url = new URL(this.client.baseUrl);
    url.pathname = "/command-center";
    url.searchParams.set("workspace", this.client.workspaceId);
    if (projectId !== undefined) {
      url.searchParams.set("project", requireNonEmptyId(projectId, "projectId"));
    }
    if (taskId !== undefined) {
      url.searchParams.set("task", requireNonEmptyId(taskId, "taskId"));
    }
    return url.toString();
  }

  async bootstrap(projectId?: string, taskId?: string): Promise<{ device: Device; workbenchUrl: string }> {
    const device = await this.client.registerDevice(this.deviceLabel);
    const url = this.workbenchUrl(projectId, taskId);
    if (this.#bridge) {
      await this.#bridge.navigateWebView(url);
    }
    return { device, workbenchUrl: url };
  }

  async onWindowFocus(limit = 20): Promise<DeviceDeliveries> {
    const deliveries = await this.client.pollDeliveries(limit);
    if (this.#bridge) {
      for (const item of deliveries.items) {
        await this.#bridge.notifyPointer({
          id: item.id,
          kind: item.kind,
          title: item.title,
          path: item.path,
        });
      }
    }
    return deliveries;
  }

  ackDeliveryPointers(ids: string[], idempotencyKey: string): Promise<DeliveryAck> {
    return this.client.ackDeliveries(ids, idempotencyKey);
  }

  fetchAttention(projectId: string, limit?: number): Promise<Attention> {
    return this.client.fetchAttention(projectId, limit);
  }

  buildStreamUrl(projectId: string, after?: number, options?: { taskId?: string }): string {
    return this.client.buildStreamUrl(projectId, after, options);
  }

  watchProjectStream(
    projectId: string,
    handlers: EventStreamHandlers,
    options?: ConnectEventStreamOptions,
  ): EventStreamSubscription {
    return this.client.connectEventStream(projectId, handlers, options);
  }

  async openDeliveryPointer(
    pointer: Pick<Delivery, "id" | "path">,
    ackIdempotencyKey?: string,
  ): Promise<{ url: string; ack?: DeliveryAck }> {
    const url = resolveAllowedWorkbenchUrl(this.client.baseUrl, pointer.path);
    if (this.#bridge) {
      await this.#bridge.navigateWebView(url);
    }
    if (ackIdempotencyKey !== undefined) {
      const ack = await this.ackDeliveryPointers([pointer.id], ackIdempotencyKey);
      return { url, ack };
    }
    return { url };
  }

  /**
   * Watches a project's live /stream and polls pointer-only deliveries on ready/events,
   * notifying DesktopHostBridge at most once per delivery ID and halting permanently on 1008 revocation.
   */
  startLiveAttentionWatcher(
    projectId: string,
    options?: ConnectEventStreamOptions & {
      pollLimit?: number;
      onRevoked?: (info: { code: number; reason: string }) => void;
      onError?: (error: Error) => void;
    },
  ): DesktopAttentionWatcher {
    const pollLimit = options?.pollLimit ?? 20;
    const seen = new Set<string>();
    const seenOrder: string[] = [];
    let state: DesktopStreamState = "connecting";
    let closed = false;
    let polling = false;
    let pollQueued = false;

    const setState = (next: DesktopStreamState) => {
      if (state === next) {
        return;
      }
      state = next;
      void this.#bridge?.onStreamStateChange?.(next);
    };

    void this.#bridge?.onStreamStateChange?.("connecting");

    const remember = (id: string): boolean => {
      if (seen.has(id)) {
        return false;
      }
      seen.add(id);
      seenOrder.push(id);
      while (seenOrder.length > MAX_NOTIFIED_POINTER_IDS) {
        const oldest = seenOrder.shift();
        if (oldest !== undefined) {
          seen.delete(oldest);
        }
      }
      return true;
    };

    const isRevoked = (): boolean => state === "revoked";

    const runPoll = async () => {
      if (closed || isRevoked()) {
        return;
      }
      if (polling) {
        pollQueued = true;
        return;
      }
      polling = true;
      try {
        do {
          pollQueued = false;
          if (closed || isRevoked()) {
            return;
          }
          const deliveries = await this.client.pollDeliveries(pollLimit);
          if (closed || isRevoked()) {
            return;
          }
          for (const item of deliveries.items) {
            if (remember(item.id) && this.#bridge) {
              await this.#bridge.notifyPointer({
                id: item.id,
                kind: item.kind,
                title: item.title,
                path: item.path,
              });
            }
          }
        } while (pollQueued && !closed && !isRevoked());
      } catch (err) {
        if (!closed && !isRevoked()) {
          options?.onError?.(err instanceof Error ? err : new Error(String(err)));
        }
      } finally {
        polling = false;
      }
    };

    const sub = this.watchProjectStream(
      projectId,
      {
        onReady: () => {
          if (!closed && state !== "revoked") {
            setState("ready");
            void runPoll();
          }
        },
        onEvent: () => {
          if (!closed && state !== "revoked") {
            void runPoll();
          }
        },
        onReconnectScheduled: () => {
          if (!closed && state !== "revoked") {
            setState("reconnecting");
          }
        },
        onAuthRevoked: (info) => {
          setState("revoked");
          options?.onRevoked?.(info);
        },
        onError: (err) => {
          if (!closed && state !== "revoked") {
            options?.onError?.(err);
          }
        },
      },
      options,
    );

    return {
      get state() {
        return state;
      },
      get cursor() {
        return sub.cursor;
      },
      close: () => {
        if (closed) {
          return;
        }
        closed = true;
        if (state !== "revoked") {
          setState("closed");
        }
        sub.close();
      },
    };
  }

  getIDEWorkspace(projectId: string, taskId?: string): Promise<IDEWorkspaceView> {
    return this.client.getIDEWorkspace(projectId, taskId);
  }

  getTask(projectId: string, taskId: string): Promise<Task> {
    return this.client.getTask(projectId, taskId);
  }

  getTaskDeliverables(projectId: string, taskId: string): Promise<Deliverables> {
    return this.client.getTaskDeliverables(projectId, taskId);
  }

  getTaskFacts(projectId: string, taskId: string): Promise<TaskFactModel> {
    return this.client.getTaskFacts(projectId, taskId);
  }

  verifyTask(
    projectId: string,
    taskId: string,
    input: VerifyTaskInput,
    idempotencyKey: string,
  ): Promise<VerificationRecord> {
    return this.client.verifyTask(projectId, taskId, input, idempotencyKey);
  }

  reviewTask(
    projectId: string,
    taskId: string,
    input: ReviewTaskInput,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.reviewTask(projectId, taskId, input, idempotencyKey);
  }

  takeTaskControl(
    projectId: string,
    taskId: string,
    input: TakeControlInput,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.takeControl(projectId, taskId, input, idempotencyKey);
  }

  releaseTaskControl(
    projectId: string,
    taskId: string,
    input: ReleaseControlInput,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.releaseControl(projectId, taskId, input, idempotencyKey);
  }

  requestTaskCancel(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.requestCancelTask(projectId, taskId, version, idempotencyKey);
  }

  forceTaskCancel(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.forceCancelTask(projectId, taskId, version, idempotencyKey);
  }

  increaseTaskBudget(
    projectId: string,
    taskId: string,
    version: number,
    delta: number,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.increaseTaskBudget(projectId, taskId, version, delta, idempotencyKey);
  }

  retryTask(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.retryTask(projectId, taskId, version, idempotencyKey);
  }

  reassignTask(
    projectId: string,
    taskId: string,
    input: ReassignTaskInput,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.reassignTask(projectId, taskId, input, idempotencyKey);
  }

  listWorkspaceAgents(workspaceId?: string): Promise<AgentIdentity[]> {
    return this.client.listWorkspaceAgents(workspaceId);
  }

  requestTaskRevision(
    projectId: string,
    taskId: string,
    input: RequestRevisionInput,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.requestRevision(projectId, taskId, input, idempotencyKey);
  }

  handoffTaskHarness(
    projectId: string,
    taskId: string,
    input: HarnessHandoffInput,
    idempotencyKey: string,
  ): Promise<HarnessHandoffRecord> {
    return this.client.handoffTaskExecution(projectId, taskId, input, idempotencyKey);
  }

  listTaskHarnessHandoffs(projectId: string, taskId: string): Promise<HarnessHandoffRecord[]> {
    return this.client.listHarnessHandoffs(projectId, taskId);
  }

  listMessages(
    projectId: string,
    options?: { taskId?: string; after?: number; limit?: number },
  ): Promise<CollaborationMessage[]> {
    return this.client.listMessages(projectId, options);
  }

  sendMessage(
    projectId: string,
    input: SendMessageInput,
    idempotencyKey: string,
  ): Promise<CollaborationMessage> {
    return this.client.sendMessage(projectId, input, idempotencyKey);
  }

  getMessageReadState(projectId: string, taskId?: string): Promise<MessageReadState> {
    return this.client.getMessageReadState(projectId, taskId);
  }

  markMessagesRead(
    projectId: string,
    input: MarkMessagesReadInput,
    idempotencyKey: string,
  ): Promise<MessageReadState> {
    return this.client.markMessagesRead(projectId, input, idempotencyKey);
  }

  listTaskExecutions(
    projectId: string,
    taskId: string,
    options?: { after?: string; limit?: number },
  ): Promise<ExecutionPage> {
    return this.client.listTaskExecutions(projectId, taskId, options);
  }

  cancelTaskExecution(
    projectId: string,
    taskId: string,
    executionId: string,
    idempotencyKey: string,
  ): Promise<Execution> {
    return this.client.cancelTaskExecution(projectId, taskId, executionId, idempotencyKey);
  }

  async inspectTaskTerminationFacts(
    projectId: string,
    taskId: string,
  ): Promise<{ facts: TaskFactModel; termination: TerminationFactsSummary }> {
    const facts = await this.client.getTaskFacts(projectId, taskId);
    return { facts, termination: summarizeTerminationFacts(facts) };
  }
}

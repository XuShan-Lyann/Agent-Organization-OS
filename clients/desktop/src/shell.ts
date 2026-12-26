// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  SurfaceClient,
  requireNonEmptyId,
  type Attention,
  type ConnectEventStreamOptions,
  type Deliverables,
  type Delivery,
  type DeliveryAck,
  type Device,
  type DeviceDeliveries,
  type EventStreamHandlers,
  type EventStreamSubscription,
  type ReassignTaskInput,
  type ReleaseControlInput,
  type ReviewTaskInput,
  type SurfaceClientConfig,
  type TakeControlInput,
  type Task,
  type TaskFactModel,
  type VerificationRecord,
  type VerifyTaskInput,
} from "../../shared/src/surface-client.ts";

export interface DesktopHostBridge {
  /** Opens or navigates the embedded WebView to a validated same-origin workbench URL. */
  navigateWebView(url: string): void | Promise<void>;
  /** Surfaces a pointer-only OS notification (no secret or artifact body). */
  notifyPointer(pointer: { id: string; kind: Delivery["kind"]; title: string; path: string }): void | Promise<void>;
}

export interface DesktopShellConfig extends Omit<SurfaceClientConfig, "platform"> {
  deviceLabel: string;
  bridge?: DesktopHostBridge;
}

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
}

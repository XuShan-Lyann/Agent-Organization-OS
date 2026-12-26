// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  SurfaceClient,
  type Attention,
  type ConnectEventStreamOptions,
  type Delivery,
  type DeliveryAck,
  type Device,
  type DeviceDeliveries,
  type EventStreamHandlers,
  type EventStreamSubscription,
  type ReleaseControlInput,
  type ReviewTaskInput,
  type SurfaceClientConfig,
  type TakeControlInput,
  type Task,
  type TaskFactModel,
  type VerificationRecord,
  type VerifyTaskInput,
} from "../../shared/src/surface-client.ts";

export interface MobileNativeBridge {
  /** Opens a validated in-app relative Command Center route in the mobile WebView. */
  openDeepLink(relativePath: string): void | Promise<void>;
}

export interface MobileShellConfig extends Omit<SurfaceClientConfig, "platform"> {
  deviceLabel: string;
  bridge?: MobileNativeBridge;
}

/** Validates that a delivery deep link is an internal relative route without scheme/host injection. */
export function sanitizeDeepLinkPath(rawPath: string): string {
  const trimmed = rawPath.trim();
  if (!trimmed.startsWith("/") || trimmed.startsWith("//") || /[\r\n]/.test(trimmed)) {
    throw new Error(`unsafe deep link path rejected: ${rawPath}`);
  }
  const parsed = new URL(trimmed, "https://openagent.invalid");
  if (parsed.origin !== "https://openagent.invalid") {
    throw new Error(`cross-origin deep link rejected: ${rawPath}`);
  }
  return `${parsed.pathname}${parsed.search}${parsed.hash}`;
}

/**
 * Native mobile shell adapter (iOS/Android WebView & push pointer wrapper).
 * Shares /v1/ APIs and authorization with Web; never stores artifact bodies or runs local orchestration.
 */
export class MobileShell {
  readonly client: SurfaceClient;
  readonly deviceLabel: string;
  readonly #bridge?: MobileNativeBridge;

  constructor(config: MobileShellConfig) {
    const label = config.deviceLabel.trim();
    if (!label) {
      throw new Error("deviceLabel is required");
    }
    this.deviceLabel = label;
    this.client = new SurfaceClient({ ...config, platform: "mobile" });
    this.#bridge = config.bridge;
  }

  register(): Promise<Device> {
    return this.client.registerDevice(this.deviceLabel);
  }

  onAppForeground(limit = 20): Promise<DeviceDeliveries> {
    return this.client.pollDeliveries(limit);
  }

  async openDeliveryPointer(delivery: Pick<Delivery, "id" | "path">): Promise<string> {
    const safePath = sanitizeDeepLinkPath(delivery.path);
    if (this.#bridge) {
      await this.#bridge.openDeepLink(safePath);
    }
    return safePath;
  }

  /** Fetches live task state and three-tier facts for a pointer without caching or downloading artifact bytes. */
  async inspectDeliveryPointer(
    delivery: Pick<Delivery, "project_id" | "task_id">,
  ): Promise<{ task: Task; facts: TaskFactModel }> {
    const [task, facts] = await Promise.all([
      this.client.getTask(delivery.project_id, delivery.task_id),
      this.client.getTaskFacts(delivery.project_id, delivery.task_id),
    ]);
    return { task, facts };
  }

  ackDeliveryPointers(ids: string[], idempotencyKey: string): Promise<DeliveryAck> {
    return this.client.ackDeliveries(ids, idempotencyKey);
  }

  fetchAttention(projectId: string, limit?: number): Promise<Attention> {
    return this.client.fetchAttention(projectId, limit);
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

  retryTask(
    projectId: string,
    taskId: string,
    version: number,
    idempotencyKey: string,
  ): Promise<Task> {
    return this.client.retryTask(projectId, taskId, version, idempotencyKey);
  }
}

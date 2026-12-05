// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  SurfaceClient,
  type Attention,
  type Delivery,
  type DeliveryAck,
  type Device,
  type DeviceDeliveries,
  type SurfaceClientConfig,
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

  ackDeliveryPointers(ids: string[], idempotencyKey: string): Promise<DeliveryAck> {
    return this.client.ackDeliveries(ids, idempotencyKey);
  }

  fetchAttention(projectId: string, limit?: number): Promise<Attention> {
    return this.client.fetchAttention(projectId, limit);
  }
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  SurfaceClient,
  requireNonEmptyId,
  type Attention,
  type Delivery,
  type DeliveryAck,
  type Device,
  type DeviceDeliveries,
  type SurfaceClientConfig,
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
 * Wraps the shared Web workbench and /v1/ delivery/attention APIs without local orchestration.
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

  /** Builds the shared Web workbench URL for the embedded OS WebView. */
  workbenchUrl(projectId?: string): string {
    const url = new URL(this.client.baseUrl);
    url.pathname = "/command-center";
    url.searchParams.set("workspace", this.client.workspaceId);
    if (projectId !== undefined) {
      url.searchParams.set("project", requireNonEmptyId(projectId, "projectId"));
    }
    return url.toString();
  }

  async bootstrap(projectId?: string): Promise<{ device: Device; workbenchUrl: string }> {
    const device = await this.client.registerDevice(this.deviceLabel);
    const url = this.workbenchUrl(projectId);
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

  buildStreamUrl(projectId: string, after?: number): string {
    return this.client.buildStreamUrl(projectId, after);
  }
}

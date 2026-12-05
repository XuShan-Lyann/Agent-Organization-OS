// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

export type DevicePlatform = "web" | "desktop" | "mobile";
export type AttentionKind = "approval" | "takeover" | "alert";

export interface Device {
  id: string;
  workspace_id: string;
  actor_id: string;
  label: string;
  platform: DevicePlatform;
  created_at: number;
  last_seen_at: number;
  revoked_at?: number;
}

export interface DeviceList {
  workspace_id: string;
  items: Device[];
}

export interface AttentionCounts {
  approval: number;
  takeover: number;
  alert: number;
  total: number;
}

export interface AttentionItem {
  id: string;
  kind: AttentionKind;
  reason: string;
  task_id: string;
  title: string;
  state: string;
  version: number;
  actions: string[];
  path: string;
  updated_at: number;
}

export interface Attention {
  project_id: string;
  protocol_version: string;
  generated_at: number;
  counts: AttentionCounts;
  items: AttentionItem[];
  truncated: boolean;
  side_effects: boolean;
}

export interface Delivery {
  id: string;
  project_id: string;
  kind: AttentionKind;
  reason: string;
  task_id: string;
  title: string;
  state: string;
  version: number;
  actions: string[];
  path: string;
  updated_at: number;
}

export interface DeviceDeliveries {
  workspace_id: string;
  device_id: string;
  generated_at: number;
  counts: AttentionCounts;
  items: Delivery[];
  truncated: boolean;
  side_effects: boolean;
}

export interface DeliveryAck {
  device_id: string;
  acknowledged: number;
}

export interface SurfaceClientConfig {
  baseUrl: string;
  token: string;
  workspaceId: string;
  deviceId: string;
  platform: Exclude<DevicePlatform, "web">;
  allowInsecureHttp?: boolean;
  fetchImpl?: typeof fetch;
}

export class SurfaceClientError extends Error {
  readonly status: number;
  readonly code?: string;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = "SurfaceClientError";
    this.status = status;
    this.code = code;
  }
}

const LOOPBACK_HOSTS = new Set(["localhost", "127.0.0.1", "[::1]", "::1"]);

export function normalizeBaseUrl(raw: string, allowInsecureHttp = false): string {
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (!trimmed) {
    throw new Error("baseUrl is required");
  }
  const parsed = new URL(trimmed);
  if (parsed.protocol === "https:") {
    return parsed.toString().replace(/\/+$/, "");
  }
  if (parsed.protocol === "http:" && (allowInsecureHttp || LOOPBACK_HOSTS.has(parsed.hostname))) {
    return parsed.toString().replace(/\/+$/, "");
  }
  throw new Error(`insecure baseUrl rejected for non-loopback host: ${parsed.hostname}`);
}

export function requireNonEmptyId(value: string, field: string): string {
  const trimmed = value.trim();
  if (!trimmed || /[\s/\\?#]/.test(trimmed)) {
    throw new Error(`invalid ${field}`);
  }
  return trimmed;
}

/**
 * Shared thin client for native desktop and mobile shells.
 * All governance, state transitions, and authorization remain server-side in /v1/.
 */
export class SurfaceClient {
  readonly baseUrl: string;
  readonly workspaceId: string;
  readonly deviceId: string;
  readonly platform: Exclude<DevicePlatform, "web">;
  readonly #token: string;
  readonly #fetch: typeof fetch;

  constructor(config: SurfaceClientConfig) {
    this.baseUrl = normalizeBaseUrl(config.baseUrl, Boolean(config.allowInsecureHttp));
    this.workspaceId = requireNonEmptyId(config.workspaceId, "workspaceId");
    this.deviceId = requireNonEmptyId(config.deviceId, "deviceId");
    if (config.platform !== "desktop" && config.platform !== "mobile") {
      throw new Error(`unsupported native shell platform: ${String(config.platform)}`);
    }
    this.platform = config.platform;
    const token = config.token.trim();
    if (!token) {
      throw new Error("token is required");
    }
    this.#token = token;
    this.#fetch = config.fetchImpl ?? globalThis.fetch;
    if (typeof this.#fetch !== "function") {
      throw new Error("fetch implementation is required");
    }
  }

  /** Returns sanitized connection metadata; never exposes credentials. */
  describe(): { baseUrl: string; workspaceId: string; deviceId: string; platform: string; tokenConfigured: true } {
    return {
      baseUrl: this.baseUrl,
      workspaceId: this.workspaceId,
      deviceId: this.deviceId,
      platform: this.platform,
      tokenConfigured: true,
    };
  }

  async registerDevice(label: string): Promise<Device> {
    const cleanLabel = label.trim();
    if (!cleanLabel) {
      throw new Error("device label is required");
    }
    return this.#request<Device>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices`,
      { id: this.deviceId, label: cleanLabel, platform: this.platform },
    );
  }

  async listDevices(): Promise<DeviceList> {
    return this.#request<DeviceList>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices`,
    );
  }

  async revokeDevice(targetDeviceId = this.deviceId): Promise<Device> {
    const id = requireNonEmptyId(targetDeviceId, "deviceId");
    return this.#request<Device>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(id)}/revoke`,
      {},
    );
  }

  async pollDeliveries(limit?: number): Promise<DeviceDeliveries> {
    const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : "";
    return this.#request<DeviceDeliveries>(
      "GET",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(this.deviceId)}/deliveries${query}`,
    );
  }

  async ackDeliveries(ids: string[], idempotencyKey: string): Promise<DeliveryAck> {
    const key = idempotencyKey.trim();
    if (!key) {
      throw new Error("idempotencyKey is required");
    }
    return this.#request<DeliveryAck>(
      "POST",
      `/v1/workspaces/${encodeURIComponent(this.workspaceId)}/devices/${encodeURIComponent(this.deviceId)}/deliveries/ack`,
      { ids },
      { "Idempotency-Key": key },
    );
  }

  async fetchAttention(projectId: string, limit?: number): Promise<Attention> {
    const pid = requireNonEmptyId(projectId, "projectId");
    const query = limit !== undefined ? `?limit=${encodeURIComponent(String(limit))}` : "";
    return this.#request<Attention>(
      "GET",
      `/v1/projects/${encodeURIComponent(pid)}/attention${query}`,
    );
  }

  buildStreamUrl(projectId: string, after?: number): string {
    const pid = requireNonEmptyId(projectId, "projectId");
    const url = new URL(this.baseUrl);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    url.pathname = `${url.pathname.replace(/\/+$/, "")}/v1/projects/${encodeURIComponent(pid)}/stream`;
    if (after !== undefined) {
      url.searchParams.set("after", String(after));
    }
    return url.toString();
  }

  async #request<T>(
    method: "GET" | "POST",
    path: string,
    body?: unknown,
    extraHeaders?: Record<string, string>,
  ): Promise<T> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      Authorization: `Bearer ${this.#token}`,
      ...extraHeaders,
    };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
    }
    const res = await this.#fetch(`${this.baseUrl}${path}`, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    let parsed: unknown;
    if (text) {
      try {
        parsed = JSON.parse(text);
      } catch {
        parsed = undefined;
      }
    }
    if (!res.ok) {
      const code =
        parsed && typeof parsed === "object" && "error" in parsed && typeof (parsed as { error?: unknown }).error === "string"
          ? (parsed as { error: string }).error
          : undefined;
      throw new SurfaceClientError(`HTTP ${res.status} on ${method} ${path}`, res.status, code);
    }
    return parsed as T;
  }
}

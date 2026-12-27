// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

export const STREAM_PROTOCOL_VERSION = "1.0";
export const STREAM_CLIENT_TIMEOUT_CODE = 4000;
export const STREAM_CLIENT_PROTOCOL_CODE = 4002;
export const STREAM_POLICY_VIOLATION_CODE = 1008;
export const MAX_STREAM_FRAME_BYTES = 64 * 1024;
export const DEFAULT_READY_TIMEOUT_MS = 10_000;
export const DEFAULT_IDLE_TIMEOUT_MS = 45_000;
export const DEFAULT_MAX_SEEN_EVENT_IDS = 2048;

export interface ProjectEvent {
  sequence: number;
  event_id: string;
  trace_id: string;
  protocol_version: string;
  project_id: string;
  task_id?: string;
  actor: string;
  type: string;
  state?: string;
  task_version?: number;
  created_at: number;
}

export type StreamMessage =
  | { type: "ready"; protocol_version: "1.0"; cursor: number }
  | { type: "heartbeat"; protocol_version: "1.0"; cursor: number }
  | { type: "event"; protocol_version: "1.0"; cursor: number; event: ProjectEvent };

export interface StreamCloseEventLike {
  code?: number;
  reason?: string;
}

export interface StreamMessageEventLike {
  data: unknown;
}

export interface WebSocketLike {
  onmessage: ((event: StreamMessageEventLike) => void) | null;
  onerror: ((event: unknown) => void) | null;
  onclose: ((event: StreamCloseEventLike) => void) | null;
  close(code?: number, reason?: string): void;
}

export type WebSocketFactory = (url: string, headers: Record<string, string>) => WebSocketLike;

export interface EventStreamHandlers {
  onReady?(cursor: number): void;
  onEvent?(event: ProjectEvent, cursor: number): void;
  onHeartbeat?(cursor: number): void;
  onError?(error: Error): void;
  onReconnectScheduled?(info: { attempt: number; delayMs: number; cursor: number }): void;
  onAuthRevoked?(info: { code: number; reason: string }): void;
  onClose?(info: { code: number; reason: string; permanent: boolean }): void;
}

export interface ConnectEventStreamOptions {
  after?: number;
  taskId?: string;
  autoReconnect?: boolean;
  maxReconnectAttempts?: number;
  baseRetryDelayMs?: number;
  readyTimeoutMs?: number;
  idleTimeoutMs?: number;
  maxSeenEventIds?: number;
  webSocketFactory?: WebSocketFactory;
}

export interface EventStreamSubscription {
  close(): void;
  readonly cursor: number;
  readonly connected: boolean;
}

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder("utf-8", { fatal: true });

function isNonNegativeSafeInt(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === "string" && value.length > 0;
}

function decodeFrameData(data: unknown): string {
  if (typeof data === "string") {
    return data;
  }
  if (data instanceof ArrayBuffer) {
    return textDecoder.decode(new Uint8Array(data));
  }
  if (ArrayBuffer.isView(data)) {
    return textDecoder.decode(new Uint8Array(data.buffer, data.byteOffset, data.byteLength));
  }
  throw new Error("invalid stream frame payload type");
}

/**
 * Validates one JSON frame emitted by GET /v1/projects/{project}/stream.
 * Fails closed on oversized payloads, protocol drift, foreign projects, or bad cursors.
 */
export function parseStreamFrame(raw: string, expectedProjectId: string): StreamMessage {
  if (typeof raw !== "string" || textEncoder.encode(raw).byteLength > MAX_STREAM_FRAME_BYTES) {
    throw new Error("stream frame exceeds 64 KiB limit or is not a string");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    throw new Error("stream frame is not valid JSON");
  }
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("stream frame must be a JSON object");
  }
  const data = parsed as Record<string, unknown>;
  if (data.protocol_version !== STREAM_PROTOCOL_VERSION) {
    throw new Error(`unsupported stream protocol_version: ${String(data.protocol_version)}`);
  }
  if (data.type !== "ready" && data.type !== "heartbeat" && data.type !== "event") {
    throw new Error(`unsupported stream frame type: ${String(data.type)}`);
  }
  if (!isNonNegativeSafeInt(data.cursor)) {
    throw new Error("stream frame cursor must be a non-negative safe integer");
  }
  const cursor = data.cursor;
  if (data.type === "event") {
    const rawEvent = data.event;
    if (rawEvent === null || typeof rawEvent !== "object" || Array.isArray(rawEvent)) {
      throw new Error("stream event frame missing event object");
    }
    const ev = rawEvent as Record<string, unknown>;
    if (
      !isNonNegativeSafeInt(ev.sequence) ||
      ev.sequence !== cursor ||
      ev.protocol_version !== STREAM_PROTOCOL_VERSION ||
      ev.project_id !== expectedProjectId ||
      !isNonEmptyString(ev.event_id) ||
      !isNonEmptyString(ev.trace_id) ||
      !isNonEmptyString(ev.actor) ||
      !isNonEmptyString(ev.type) ||
      !isNonNegativeSafeInt(ev.created_at)
    ) {
      throw new Error("stream event frame failed field or project validation");
    }
    if (ev.task_id !== undefined && typeof ev.task_id !== "string") {
      throw new Error("stream event task_id must be a string");
    }
    if (ev.state !== undefined && typeof ev.state !== "string") {
      throw new Error("stream event state must be a string");
    }
    if (ev.task_version !== undefined && !isNonNegativeSafeInt(ev.task_version)) {
      throw new Error("stream event task_version must be a non-negative safe integer");
    }
    return {
      type: "event",
      protocol_version: "1.0",
      cursor,
      event: {
        sequence: ev.sequence,
        event_id: ev.event_id,
        trace_id: ev.trace_id,
        protocol_version: STREAM_PROTOCOL_VERSION,
        project_id: expectedProjectId,
        ...(ev.task_id !== undefined ? { task_id: ev.task_id } : {}),
        actor: ev.actor,
        type: ev.type,
        ...(ev.state !== undefined ? { state: ev.state } : {}),
        ...(ev.task_version !== undefined ? { task_version: ev.task_version } : {}),
        created_at: ev.created_at,
      },
    };
  }
  if (data.event !== undefined) {
    throw new Error(`unexpected event payload on ${data.type} frame`);
  }
  return { type: data.type, protocol_version: "1.0", cursor };
}

/** Computes jittered bounded exponential backoff delay in milliseconds. */
export function streamRetryDelayMs(attempt: number, baseMs = 1000, random = Math.random()): number {
  const safeAttempt = Number.isFinite(attempt) ? Math.trunc(attempt) : 1;
  const step = Math.max(1, Math.min(5, safeAttempt));
  const safeRandom = Number.isFinite(random) ? random : 0.5;
  const clampedRandom = Math.max(0, Math.min(1, safeRandom));
  const safeBase = Number.isFinite(baseMs) && baseMs >= 0 ? baseMs : 1000;
  return Math.round(safeBase * 2 ** (step - 1) * (0.8 + 0.4 * clampedRandom));
}

function defaultWebSocketFactory(url: string, headers: Record<string, string>): WebSocketLike {
  const Ctor = globalThis.WebSocket as unknown as
    | (new (target: string, init?: { headers: Record<string, string> }) => WebSocketLike)
    | undefined;
  if (typeof Ctor !== "function") {
    throw new Error("globalThis.WebSocket is not available");
  }
  if (Object.keys(headers).length === 0) {
    return new Ctor(url);
  }
  return new Ctor(url, { headers });
}

/**
 * Maintains a read-only, cursor-resumable WebSocket event stream subscription.
 * Deduplicates events by event_id across reconnect replays, stops permanently on
 * protocol violations (4002) or authorization revocation (1008), and resolves fresh
 * credentials on every connect/reconnect attempt.
 */
export function connectProjectEventStream(params: {
  projectId: string;
  resolveConnection: (
    cursor: number,
    taskId?: string,
  ) => Promise<{ url: string; headers: Record<string, string> }>;
  handlers: EventStreamHandlers;
  options?: ConnectEventStreamOptions;
}): EventStreamSubscription {
  const { projectId, resolveConnection, handlers, options } = params;
  const initialCursor = options?.after ?? 0;
  if (!isNonNegativeSafeInt(initialCursor)) {
    throw new Error("after cursor must be a non-negative safe integer");
  }
  for (const [field, value] of [
    ["baseRetryDelayMs", options?.baseRetryDelayMs],
    ["readyTimeoutMs", options?.readyTimeoutMs],
    ["idleTimeoutMs", options?.idleTimeoutMs],
  ] as const) {
    if (value !== undefined && (typeof value !== "number" || !Number.isFinite(value) || value < 0)) {
      throw new Error(`${field} must be a non-negative finite number`);
    }
  }
  if (options?.maxReconnectAttempts !== undefined && !isNonNegativeSafeInt(options.maxReconnectAttempts)) {
    throw new Error("maxReconnectAttempts must be a non-negative safe integer");
  }
  if (options?.maxSeenEventIds !== undefined && !isNonNegativeSafeInt(options.maxSeenEventIds)) {
    throw new Error("maxSeenEventIds must be a non-negative safe integer");
  }
  const taskId = options?.taskId;
  const autoReconnect = options?.autoReconnect !== false;
  const maxReconnectAttempts = options?.maxReconnectAttempts;
  const baseRetryDelayMs = options?.baseRetryDelayMs ?? 1000;
  const readyTimeoutMs = options?.readyTimeoutMs ?? DEFAULT_READY_TIMEOUT_MS;
  const idleTimeoutMs = options?.idleTimeoutMs ?? DEFAULT_IDLE_TIMEOUT_MS;
  const maxSeenEventIds = Math.max(1, options?.maxSeenEventIds ?? DEFAULT_MAX_SEEN_EVENT_IDS);
  const webSocketFactory = options?.webSocketFactory ?? defaultWebSocketFactory;

  let currentCursor = initialCursor;
  let stoppedByCaller = false;
  let permanentStop = false;
  let connected = false;
  let attempt = 0;
  let activeGeneration = 0;
  let activeSocket: WebSocketLike | undefined;
  let watchdog: ReturnType<typeof setTimeout> | undefined;
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  const seenEventIds = new Set<string>();

  const clearWatchdog = () => {
    if (watchdog !== undefined) {
      clearTimeout(watchdog);
      watchdog = undefined;
    }
  };

  const clearReconnect = () => {
    if (reconnectTimer !== undefined) {
      clearTimeout(reconnectTimer);
      reconnectTimer = undefined;
    }
  };

  const rememberEventId = (id: string): boolean => {
    if (seenEventIds.has(id)) {
      return false;
    }
    seenEventIds.add(id);
    if (seenEventIds.size > maxSeenEventIds) {
      const oldest = seenEventIds.values().next().value;
      if (oldest !== undefined) {
        seenEventIds.delete(oldest);
      }
    }
    return true;
  };

  const scheduleOrFinalize = (code: number, reason: string) => {
    clearWatchdog();
    connected = false;
    if (stoppedByCaller || permanentStop) {
      return;
    }
    if (code === STREAM_POLICY_VIOLATION_CODE) {
      permanentStop = true;
      handlers.onAuthRevoked?.({ code, reason });
      handlers.onClose?.({ code, reason, permanent: true });
      return;
    }
    if (!autoReconnect || (maxReconnectAttempts !== undefined && attempt >= maxReconnectAttempts)) {
      permanentStop = true;
      handlers.onClose?.({ code, reason, permanent: true });
      return;
    }
    attempt += 1;
    const delayMs = streamRetryDelayMs(attempt, baseRetryDelayMs);
    handlers.onClose?.({ code, reason, permanent: false });
    handlers.onReconnectScheduled?.({ attempt, delayMs, cursor: currentCursor });
    clearReconnect();
    reconnectTimer = setTimeout(() => {
      reconnectTimer = undefined;
      void connect();
    }, delayMs);
  };

  const connect = async (): Promise<void> => {
    if (stoppedByCaller || permanentStop) {
      return;
    }
    const generation = ++activeGeneration;
    const openedAfter = currentCursor;
    let resolved: { url: string; headers: Record<string, string> };
    try {
      resolved = await resolveConnection(openedAfter, taskId);
    } catch (err) {
      if (generation !== activeGeneration || stoppedByCaller || permanentStop) {
        return;
      }
      permanentStop = true;
      connected = false;
      const error = err instanceof Error ? err : new Error(String(err));
      handlers.onError?.(error);
      handlers.onClose?.({ code: 0, reason: "auth_resolution_failed", permanent: true });
      return;
    }
    if (generation !== activeGeneration || stoppedByCaller || permanentStop) {
      return;
    }

    let socket: WebSocketLike;
    try {
      socket = webSocketFactory(resolved.url, resolved.headers);
    } catch (err) {
      if (generation !== activeGeneration || stoppedByCaller || permanentStop) {
        return;
      }
      const error = err instanceof Error ? err : new Error(String(err));
      handlers.onError?.(error);
      scheduleOrFinalize(0, "connect_failed");
      return;
    }
    activeSocket = socket;
    let ready = false;
    let socketClosed = false;

    const failSocket = (code: number, reason: string, error: Error, permanent: boolean) => {
      if (socketClosed || generation !== activeGeneration) {
        return;
      }
      socketClosed = true;
      clearWatchdog();
      connected = false;
      if (permanent) {
        permanentStop = true;
      }
      handlers.onError?.(error);
      try {
        socket.close(code, reason);
      } catch {
        // Ignore close errors on already-closed or connecting sockets.
      }
      if (permanent) {
        handlers.onClose?.({ code, reason, permanent: true });
      } else {
        scheduleOrFinalize(code, reason);
      }
    };

    const armWatchdog = (delayMs: number) => {
      clearWatchdog();
      watchdog = setTimeout(() => {
        failSocket(
          STREAM_CLIENT_TIMEOUT_CODE,
          "stream timeout",
          new Error(`stream timeout after ${delayMs}ms`),
          false,
        );
      }, delayMs);
    };

    armWatchdog(readyTimeoutMs);

    socket.onmessage = (msgEvent) => {
      if (socketClosed || generation !== activeGeneration || stoppedByCaller || permanentStop) {
        return;
      }
      let frame: StreamMessage;
      try {
        const raw = decodeFrameData(msgEvent.data);
        frame = parseStreamFrame(raw, projectId);
        if (!ready) {
          if (frame.type !== "ready" || frame.cursor !== openedAfter) {
            throw new Error(`expected initial ready frame at cursor ${openedAfter}`);
          }
          ready = true;
          connected = true;
          attempt = 0;
        } else if (
          frame.type === "ready" ||
          frame.cursor < currentCursor ||
          (frame.type === "event" &&
            (frame.cursor <= currentCursor ||
              (taskId !== undefined && frame.event.task_id !== taskId))) ||
          (frame.type === "heartbeat" && taskId === undefined && frame.cursor !== currentCursor)
        ) {
          throw new Error("stream frame violated cursor or filter invariants");
        }
      } catch (err) {
        const error = err instanceof Error ? err : new Error(String(err));
        failSocket(STREAM_CLIENT_PROTOCOL_CODE, "invalid stream frame", error, true);
        return;
      }

      armWatchdog(idleTimeoutMs);
      if (frame.type === "ready") {
        currentCursor = frame.cursor;
        handlers.onReady?.(frame.cursor);
        return;
      }
      currentCursor = frame.cursor;
      if (frame.type === "heartbeat") {
        handlers.onHeartbeat?.(frame.cursor);
        return;
      }
      if (rememberEventId(frame.event.event_id)) {
        handlers.onEvent?.(frame.event, currentCursor);
      }
    };

    socket.onerror = (err) => {
      if (socketClosed || generation !== activeGeneration || stoppedByCaller || permanentStop) {
        return;
      }
      const error = err instanceof Error ? err : new Error("stream transport error");
      handlers.onError?.(error);
    };

    socket.onclose = (closeEvent) => {
      if (socketClosed || generation !== activeGeneration) {
        return;
      }
      socketClosed = true;
      const code = typeof closeEvent?.code === "number" ? closeEvent.code : 1006;
      const reason = typeof closeEvent?.reason === "string" ? closeEvent.reason : "";
      scheduleOrFinalize(code, reason);
    };
  };

  void connect();

  return {
    close() {
      if (stoppedByCaller) {
        return;
      }
      stoppedByCaller = true;
      activeGeneration += 1;
      clearWatchdog();
      clearReconnect();
      connected = false;
      const socket = activeSocket;
      activeSocket = undefined;
      if (socket) {
        try {
          socket.close(1000, "client closed");
        } catch {
          // Ignore close errors.
        }
      }
      handlers.onClose?.({ code: 1000, reason: "client closed", permanent: true });
    },
    get cursor() {
      return currentCursor;
    },
    get connected() {
      return connected;
    },
  };
}

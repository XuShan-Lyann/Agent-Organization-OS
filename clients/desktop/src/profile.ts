// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {
  normalizeBaseUrl,
  requireNonEmptyId,
  requireSecretRef,
  type SurfaceAuthMode,
} from "../../shared/src/surface-client.ts";

export interface DesktopProfile {
  id: string;
  label: string;
  baseUrl: string;
  workspaceId: string;
  organizationId?: string;
  origin?: string;
  authMode: SurfaceAuthMode;
  credentialRef: string;
  deviceId: string;
  deviceLabel: string;
  defaultProjectId?: string;
  localWorkspaceRoot?: string;
  sshTargetHint?: string;
}

const ALLOWED_PROFILE_KEYS = new Set([
  "id",
  "label",
  "baseUrl",
  "workspaceId",
  "organizationId",
  "origin",
  "authMode",
  "credentialRef",
  "deviceId",
  "deviceLabel",
  "defaultProjectId",
  "localWorkspaceRoot",
  "sshTargetHint",
]);

const FORBIDDEN_SECRET_KEYS = new Set([
  "token",
  "secret",
  "password",
  "cookie",
  "sessioncookie",
  "session_cookie",
  "privatekey",
  "private_key",
  "authorization",
  "apikey",
  "api_key",
]);

const FORBIDDEN_QUERY_PARAMS = new Set([
  "token",
  "secret",
  "cookie",
  "password",
  "authorization",
]);

const ALLOWED_WORKBENCH_PATHS = new Set([
  "/command-center",
  "/command-center/app",
]);

function assertNoForbiddenSecretFields(record: Record<string, unknown>): void {
  for (const [key, value] of Object.entries(record)) {
    const lower = key.toLowerCase();
    if (FORBIDDEN_SECRET_KEYS.has(lower)) {
      throw new Error(`desktop profile must not store secret field: ${key}`);
    }
    if (typeof value === "string" && value.includes("ccpat_")) {
      throw new Error(`desktop profile must not contain plaintext token material in field: ${key}`);
    }
  }
}

function optionalTrimmedString(value: unknown, field: string, maxLength = 256): string | undefined {
  if (value === undefined) {
    return undefined;
  }
  if (typeof value !== "string") {
    throw new Error(`${field} must be a string`);
  }
  const trimmed = value.trim();
  if (!trimmed) {
    return undefined;
  }
  if (trimmed.length > maxLength || /[\r\n\0]/.test(trimmed)) {
    throw new Error(`invalid ${field}`);
  }
  return trimmed;
}

function requireLabel(value: unknown, field: string, maxLength = 80): string {
  if (typeof value !== "string") {
    throw new Error(`${field} is required`);
  }
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > maxLength || /[\r\n\0]/.test(trimmed)) {
    throw new Error(`invalid ${field}`);
  }
  return trimmed;
}

export function validateDesktopProfile(raw: unknown): DesktopProfile {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    throw new Error("desktop profile must be an object");
  }
  const record = raw as Record<string, unknown>;
  assertNoForbiddenSecretFields(record);

  for (const key of Object.keys(record)) {
    if (!ALLOWED_PROFILE_KEYS.has(key)) {
      throw new Error(`unknown desktop profile field: ${key}`);
    }
  }

  const baseUrlRaw = typeof record.baseUrl === "string" ? record.baseUrl : "";
  const parsedBase = new URL(normalizeBaseUrl(baseUrlRaw));
  if (parsedBase.search || parsedBase.hash) {
    throw new Error("baseUrl must not contain query parameters or fragments");
  }
  const baseUrl = normalizeBaseUrl(baseUrlRaw);

  const authModeRaw = record.authMode;
  if (authModeRaw !== "bearer" && authModeRaw !== "session") {
    throw new Error("authMode must be 'bearer' or 'session'");
  }

  const id = requireNonEmptyId(typeof record.id === "string" ? record.id : "", "id");
  const label = requireLabel(record.label, "label");
  const workspaceId = requireNonEmptyId(
    typeof record.workspaceId === "string" ? record.workspaceId : "",
    "workspaceId",
  );
  const credentialRef = requireSecretRef(
    typeof record.credentialRef === "string" ? record.credentialRef : "",
  );
  const deviceId = requireNonEmptyId(
    typeof record.deviceId === "string" ? record.deviceId : "",
    "deviceId",
  );
  const deviceLabel = requireLabel(record.deviceLabel, "deviceLabel");

  const organizationId =
    record.organizationId === undefined
      ? undefined
      : requireNonEmptyId(
          typeof record.organizationId === "string" ? record.organizationId : "",
          "organizationId",
        );

  let origin: string | undefined;
  if (record.origin !== undefined) {
    const originText = optionalTrimmedString(record.origin, "origin", 512);
    if (originText !== undefined) {
      const parsedOrigin = new URL(originText);
      if (
        (parsedOrigin.protocol !== "http:" && parsedOrigin.protocol !== "https:") ||
        parsedOrigin.username ||
        parsedOrigin.password ||
        (parsedOrigin.pathname !== "" && parsedOrigin.pathname !== "/") ||
        parsedOrigin.search ||
        parsedOrigin.hash
      ) {
        throw new Error(`invalid origin: ${originText}`);
      }
      origin = parsedOrigin.origin;
    }
  }

  const defaultProjectId =
    record.defaultProjectId === undefined
      ? undefined
      : requireNonEmptyId(
          typeof record.defaultProjectId === "string" ? record.defaultProjectId : "",
          "defaultProjectId",
        );

  const localWorkspaceRoot = optionalTrimmedString(record.localWorkspaceRoot, "localWorkspaceRoot", 512);
  const sshTargetHint = optionalTrimmedString(record.sshTargetHint, "sshTargetHint", 128);

  const profile: DesktopProfile = {
    id,
    label,
    baseUrl,
    workspaceId,
    authMode: authModeRaw,
    credentialRef,
    deviceId,
    deviceLabel,
  };
  if (organizationId !== undefined) profile.organizationId = organizationId;
  if (origin !== undefined) profile.origin = origin;
  if (defaultProjectId !== undefined) profile.defaultProjectId = defaultProjectId;
  if (localWorkspaceRoot !== undefined) profile.localWorkspaceRoot = localWorkspaceRoot;
  if (sshTargetHint !== undefined) profile.sshTargetHint = sshTargetHint;
  return profile;
}

export function parseDesktopProfileList(jsonText: string): DesktopProfile[] {
  const parsed: unknown = JSON.parse(jsonText);
  if (!Array.isArray(parsed)) {
    throw new Error("desktop profile list must be a JSON array");
  }
  const seen = new Set<string>();
  return parsed.map((item) => {
    const profile = validateDesktopProfile(item);
    if (seen.has(profile.id)) {
      throw new Error(`duplicate desktop profile id: ${profile.id}`);
    }
    seen.add(profile.id);
    return profile;
  });
}

export function serializeDesktopProfileList(profiles: readonly DesktopProfile[]): string {
  const seen = new Set<string>();
  const validated = profiles.map((profile) => {
    const clean = validateDesktopProfile(profile);
    if (seen.has(clean.id)) {
      throw new Error(`duplicate desktop profile id: ${clean.id}`);
    }
    seen.add(clean.id);
    return clean;
  });
  return `${JSON.stringify(validated, null, 2)}\n`;
}

function assertNoCredentialQueryParams(url: URL): void {
  for (const key of url.searchParams.keys()) {
    if (FORBIDDEN_QUERY_PARAMS.has(key.toLowerCase())) {
      throw new Error(`workbench URL must not embed credential query parameter: ${key}`);
    }
  }
}

function parseProjectTaskPointerPath(pathname: string): { projectId: string; taskId?: string } | undefined {
  const taskMatch = /^\/projects\/([^/]+)\/tasks\/([^/]+)$/.exec(pathname);
  if (taskMatch) {
    return {
      projectId: requireNonEmptyId(decodeURIComponent(taskMatch[1]), "projectId"),
      taskId: requireNonEmptyId(decodeURIComponent(taskMatch[2]), "taskId"),
    };
  }
  const projectMatch = /^\/projects\/([^/]+)$/.exec(pathname);
  if (projectMatch) {
    return {
      projectId: requireNonEmptyId(decodeURIComponent(projectMatch[1]), "projectId"),
    };
  }
  return undefined;
}

/**
 * Resolves a navigation target or delivery pointer path into a strictly same-origin
 * Command Center workbench URL without credential query parameters.
 */
export function resolveAllowedWorkbenchUrl(baseUrl: string, targetUrlOrPath: string): string {
  const normalizedBase = normalizeBaseUrl(baseUrl);
  const baseOrigin = new URL(normalizedBase).origin;
  const trimmed = targetUrlOrPath.trim();
  if (!trimmed || /[\r\n\0]/.test(trimmed)) {
    throw new Error("workbench navigation target is required");
  }
  if (trimmed.startsWith("//")) {
    throw new Error(`protocol-relative navigation rejected: ${targetUrlOrPath}`);
  }

  let candidate: URL;
  if (trimmed.startsWith("/")) {
    candidate = new URL(trimmed, baseOrigin);
    if (candidate.origin !== baseOrigin) {
      throw new Error(`cross-origin navigation rejected: ${targetUrlOrPath}`);
    }
    const pointer = parseProjectTaskPointerPath(candidate.pathname);
    if (pointer) {
      assertNoCredentialQueryParams(candidate);
      const wb = new URL("/command-center", baseOrigin);
      wb.searchParams.set("project", pointer.projectId);
      if (pointer.taskId !== undefined) {
        wb.searchParams.set("task", pointer.taskId);
      }
      return wb.toString();
    }
  } else {
    candidate = new URL(trimmed);
    if (candidate.protocol !== "http:" && candidate.protocol !== "https:") {
      throw new Error(`disallowed navigation scheme rejected: ${candidate.protocol}`);
    }
    if (candidate.username || candidate.password) {
      throw new Error("workbench URL must not contain embedded credentials");
    }
    if (candidate.origin !== baseOrigin) {
      throw new Error(`cross-origin navigation rejected: ${candidate.origin}`);
    }
  }

  if (!ALLOWED_WORKBENCH_PATHS.has(candidate.pathname)) {
    throw new Error(`disallowed workbench path rejected: ${candidate.pathname}`);
  }
  assertNoCredentialQueryParams(candidate);
  return candidate.toString();
}

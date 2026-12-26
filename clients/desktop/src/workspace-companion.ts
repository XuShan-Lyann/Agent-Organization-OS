// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import { normalizeBaseUrl, requireNonEmptyId } from "../../shared/src/surface-client.ts";

export type CcctlCommandSpec =
  | { command: "workspace" | "projects" | "team-matrix" | "policies" }
  | { command: "graph" | "attention"; projectId: string }
  | { command: "ide-workspace" | "harness-handoffs"; projectId: string; taskId?: string }
  | { command: "task-get" | "deliverables" | "facts" | "recovery-evidence"; projectId: string; taskId: string };

const ABSOLUTE_PATH_RE = /^(?:\/|[A-Za-z]:[\\/]|\\\\)/;

function detectSeparator(rootDir: string): "/" | "\\" {
  return rootDir.includes("\\") && !rootDir.startsWith("/") ? "\\" : "/";
}

function splitPathSegments(input: string): string[] {
  return input.split(/[\\/]+/).filter((seg) => seg.length > 0 && seg !== ".");
}

/**
 * Validates that a relative path stays strictly inside an absolute local workspace root.
 * Performs no filesystem access.
 */
export function validateLocalWorkspacePath(rootDir: string, relativePath = ""): string {
  const trimmedRoot = rootDir.trim();
  if (!trimmedRoot || trimmedRoot.includes("\0")) {
    throw new Error("local workspace rootDir is required");
  }
  if (!ABSOLUTE_PATH_RE.test(trimmedRoot)) {
    throw new Error("local workspace rootDir must be an absolute path");
  }
  if (relativePath.includes("\0")) {
    throw new Error("relative path must not contain NUL bytes");
  }
  if (ABSOLUTE_PATH_RE.test(relativePath.trim())) {
    throw new Error("relative path must not be absolute");
  }

  const sep = detectSeparator(trimmedRoot);
  const windowsDriveMatch = /^([A-Za-z]:)[\\/]/.exec(trimmedRoot);
  const uncPrefix = trimmedRoot.startsWith("\\\\");

  const rootSegments = windowsDriveMatch
    ? splitPathSegments(trimmedRoot.slice(2))
    : splitPathSegments(trimmedRoot);

  const relSegments = splitPathSegments(relativePath);
  const resolved = [...rootSegments];
  for (const segment of relSegments) {
    if (segment === "..") {
      if (resolved.length <= rootSegments.length) {
        throw new Error(`relative path escapes workspace root: ${relativePath}`);
      }
      resolved.pop();
      continue;
    }
    resolved.push(segment);
  }

  if (windowsDriveMatch) {
    return `${windowsDriveMatch[1]}${sep}${resolved.join(sep)}`;
  }
  if (uncPrefix) {
    return `\\\\${resolved.join("\\")}`;
  }
  return `/${resolved.join("/")}`;
}

/**
 * Builds an allowlisted read-only ccctl invocation passing credentials via environment only.
 */
export function buildGovernedCcctlInvocation(
  baseUrl: string,
  token: string,
  spec: CcctlCommandSpec,
): { args: string[]; env: Record<string, string> } {
  const normalizedBase = normalizeBaseUrl(baseUrl);
  const cleanToken = token.trim();
  if (!cleanToken) {
    throw new Error("ccctl token is required");
  }
  const args = ["--url", normalizedBase, spec.command];

  switch (spec.command) {
    case "workspace":
    case "projects":
    case "team-matrix":
    case "policies":
      break;
    case "graph":
    case "attention":
      args.push("--project", requireNonEmptyId(spec.projectId, "projectId"));
      break;
    case "ide-workspace":
    case "harness-handoffs":
      args.push("--project", requireNonEmptyId(spec.projectId, "projectId"));
      if (spec.taskId !== undefined) {
        args.push("--task", requireNonEmptyId(spec.taskId, "taskId"));
      }
      break;
    case "task-get":
    case "deliverables":
    case "facts":
    case "recovery-evidence":
      args.push(
        "--project",
        requireNonEmptyId(spec.projectId, "projectId"),
        "--task",
        requireNonEmptyId(spec.taskId, "taskId"),
      );
      break;
    default: {
      const exhaustive: never = spec;
      throw new Error(`unsupported ccctl command: ${String(exhaustive)}`);
    }
  }

  return {
    args,
    env: {
      CC_BASE_URL: normalizedBase,
      CC_TOKEN: cleanToken,
    },
  };
}

export function redactSecretOutput(text: string, secrets: readonly string[]): string {
  let out = text;
  for (const secret of secrets) {
    if (secret && secret.length > 0) {
      out = out.split(secret).join("[REDACTED]");
    }
  }
  return out;
}

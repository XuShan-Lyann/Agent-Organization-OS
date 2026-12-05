// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import { DesktopShell } from "./shell.ts";

interface NodeProcessLike {
  env: Record<string, string | undefined>;
  argv: string[];
}

function currentProcess(): NodeProcessLike | undefined {
  const candidate = (globalThis as { process?: NodeProcessLike }).process;
  return candidate;
}

export function createDesktopShellFromEnv(
  env: Record<string, string | undefined> = currentProcess()?.env ?? {},
): DesktopShell {
  return new DesktopShell({
    baseUrl: env.OPENAGENT_BASE_URL ?? "",
    token: env.OPENAGENT_TOKEN ?? "",
    workspaceId: env.OPENAGENT_WORKSPACE ?? "",
    deviceId: env.OPENAGENT_DEVICE_ID ?? "",
    deviceLabel: env.OPENAGENT_DEVICE_LABEL ?? "OpenAgent Desktop",
  });
}

const proc = currentProcess();
if (proc && import.meta.url === `file://${proc.argv[1]}`) {
  const shell = createDesktopShellFromEnv();
  const summary = {
    ...shell.client.describe(),
    workbenchUrl: shell.workbenchUrl(),
  };
  console.log(JSON.stringify(summary));
}

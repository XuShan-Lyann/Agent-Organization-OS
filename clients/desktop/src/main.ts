// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import { InMemorySecretStorage } from "../../shared/src/surface-client.ts";
import { DesktopShell, validateDesktopProfile } from "./shell.ts";

interface NodeProcessLike {
  env: Record<string, string | undefined>;
  argv: string[];
}

function currentProcess(): NodeProcessLike | undefined {
  const candidate = (globalThis as { process?: NodeProcessLike }).process;
  return candidate;
}

function toFileUrl(filePath: string): string {
  const normalized = filePath.replace(/\\/g, "/");
  if (/^[A-Za-z]:\//.test(normalized)) {
    return `file:///${normalized}`;
  }
  return normalized.startsWith("/") ? `file://${normalized}` : `file:///${normalized}`;
}

export function createDesktopShellFromEnv(
  env: Record<string, string | undefined> = currentProcess()?.env ?? {},
): DesktopShell {
  if (env.OPENAGENT_DESKTOP_PROFILE_JSON) {
    const profile = validateDesktopProfile(JSON.parse(env.OPENAGENT_DESKTOP_PROFILE_JSON));
    const store = new InMemorySecretStorage();
    if (env.OPENAGENT_TOKEN) {
      store.setSecret(profile.credentialRef, env.OPENAGENT_TOKEN);
    }
    return DesktopShell.fromProfile(profile, store);
  }
  return new DesktopShell({
    baseUrl: env.OPENAGENT_BASE_URL ?? "",
    token: env.OPENAGENT_TOKEN ?? "",
    workspaceId: env.OPENAGENT_WORKSPACE ?? "",
    deviceId: env.OPENAGENT_DEVICE_ID ?? "",
    deviceLabel: env.OPENAGENT_DEVICE_LABEL ?? "OpenAgent Desktop",
  });
}

const proc = currentProcess();
if (proc && proc.argv[1] && import.meta.url === toFileUrl(proc.argv[1])) {
  const shell = createDesktopShellFromEnv();
  const summary = {
    ...shell.client.describe(),
    workbenchUrl: shell.workbenchUrl(),
  };
  console.log(JSON.stringify(summary));
}

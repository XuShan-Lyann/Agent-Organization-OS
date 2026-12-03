// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

export const commandCenterAppPath = "/command-center/app";
export const commandCenterManifest = "/command-center.webmanifest";
export const commandCenterIcon = "/command-center-icon-192.png";

export function isCommandCenterAppPath(path: string): boolean {
  return path === commandCenterAppPath || path === `${commandCenterAppPath}/`;
}

// Only the fixed application entry is shared. Never copy a current query,
// fragment, account identifier, session token, or selected project.
export function commandCenterLaunchURL(origin: string): string {
  const parsed = new URL(origin);
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {throw new Error("Unsupported app origin");}
  return new URL(commandCenterAppPath, parsed.origin).href;
}

export function commandCenterAppPresentation(path: string, from?: string | null): boolean {
  if (isCommandCenterAppPath(path)) {return true;}
  // Keep the dedicated manifest through the existing sign-in/callback flow.
  // `from` is only a local presentation hint, never an authorization input.
  return (path === "/signin" || path === "/callback") && /^\/command-center\/app\/?(?:\?[^#]*)?$/.test(from ?? "");
}

export function syncCommandCenterAppMetadata(dedicated: boolean, doc: Document = document) {
  const set = (id: string, attribute: string, value: string) => doc.getElementById(id)?.setAttribute(attribute, value);
  set("openagent-manifest", "href", dedicated ? commandCenterManifest : "/manifest.json");
  set("openagent-favicon", "href", dedicated ? commandCenterIcon : "https://cdn.casibase.com/static/favicon.png");
  set("openagent-touch-icon", "href", dedicated ? commandCenterIcon : "/img/openagent.png");
  set("openagent-viewport", "content", dedicated ? "width=device-width, initial-scale=1, viewport-fit=cover" : "width=device-width, initial-scale=1");
  set("openagent-theme-color", "content", dedicated ? "#0f172a" : "#000000");
  doc.title = dedicated ? "Command Center · OpenAgent" : "OpenAgent";
}

export type InstallStatus = "unavailable" | "ready" | "prompting" | "accepted" | "dismissed" | "installed" | "failed";

export interface InstallPromptEvent {
  preventDefault(): void;
  prompt(): Promise<void>;
  userChoice: Promise<{outcome: "accepted" | "dismissed"}>;
}

// Browser install offers are transient, single-use UI events. This controller
// does not store account data, trigger installation on load, or persist the
// event. The only method that calls prompt is the explicit button action.
export function createInstallPromptController() {
  let status: InstallStatus = "unavailable";
  let pending: InstallPromptEvent | undefined;
  let generation = 0;
  const listeners = new Set<() => void>();
  const publish = (next: InstallStatus) => {
    if (status === next) {return;}
    status = next;
    listeners.forEach((listener) => listener());
  };
  return {
    getSnapshot: () => status,
    subscribe(listener: () => void) {listeners.add(listener); return () => {listeners.delete(listener);};},
    capture(event: InstallPromptEvent) {
      if (status === "prompting" || status === "installed") {return;}
      event.preventDefault();
      pending = event;
      generation += 1;
      publish("ready");
    },
    async request(): Promise<InstallStatus> {
      if (!pending || status !== "ready") {return status;}
      const event = pending;
      pending = undefined;
      const attempt = generation;
      publish("prompting");
      try {
        await event.prompt();
        const choice = await event.userChoice;
        if (attempt === generation) {publish(choice.outcome);}
      } catch {
        if (attempt === generation) {publish("failed");}
      }
      return status;
    },
    markInstalled() {generation += 1; pending = undefined; publish("installed");},
    reset() {generation += 1; pending = undefined; publish("unavailable");},
  };
}

export const commandCenterInstallPrompt = createInstallPromptController();

export function registerCommandCenterInstallEvents(target: Window = window) {
  const before = (event: Event) => {
    const candidate = event as unknown as InstallPromptEvent;
    if (isCommandCenterAppPath(target.location.pathname) && typeof candidate.prompt === "function" && candidate.userChoice) {
      commandCenterInstallPrompt.capture(candidate);
    }
  };
  const installed = () => {if (isCommandCenterAppPath(target.location.pathname)) {commandCenterInstallPrompt.markInstalled();}};
  target.addEventListener("beforeinstallprompt", before);
  target.addEventListener("appinstalled", installed);
  return () => {target.removeEventListener("beforeinstallprompt", before); target.removeEventListener("appinstalled", installed); commandCenterInstallPrompt.reset();};
}

export function isStandaloneDisplay(target: Window = window): boolean {
  return (typeof target.matchMedia === "function" && target.matchMedia("(display-mode: standalone)").matches) || (target.navigator as Navigator & {standalone?: boolean}).standalone === true;
}

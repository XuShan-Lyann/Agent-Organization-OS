// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Development-only entry; not part of the production application build.
import React from "react";
import {createRoot} from "react-dom/client";
import i18next from "i18next";
import {initReactI18next} from "react-i18next";
import "../src/index.css";
import CommandCenterPage from "../src/pages/CommandCenterPage";
import {CommandCenterAppShell} from "../src/lib/command-center-app-shell";
import {commandCenterLaunchURL, createInstallPromptController} from "../src/lib/command-center-app";
import {createReadOnlyFixtureFetch} from "./command-center-responsive-fixture";

function installReadOnlyFixture() {
  const flags = new URLSearchParams(location.search);
  window.fetch = createReadOnlyFixtureFetch(location.origin, {staleAttention: flags.has("staleAttention"), staleNotification: flags.has("staleNotification"), staleDelivery: flags.has("staleDelivery")});
  const BrowserWebSocket = window.WebSocket;
  window.WebSocket = class extends BrowserWebSocket {
    constructor(url: string | URL, protocols?: string | string[]) {
      if (new URL(url, location.href).pathname.startsWith("/api/command-center/v1")) {throw new Error("Read-only responsive fixture: live streams are disabled.");}
      super(url, protocols);
    }
  };
}

function PreviewFrame() {
  const [width, setWidth] = React.useState(390);
  return <main className="min-h-screen bg-muted/40 p-3 text-foreground sm:p-5">
    <header className="mb-4 flex flex-wrap items-center gap-3"><div className="flex-1"><h1 className="text-lg font-semibold">Responsive workbench fixture</h1><p className="text-xs text-muted-foreground">Synthetic, read-only records. No live backend or stream.</p></div><div role="group" aria-label="Preview width" className="flex flex-wrap gap-2">{[390, 768, 1280].map((size) => <button key={size} type="button" className={`rounded-md border px-3 py-2 text-sm ${width === size ? "bg-primary text-primary-foreground" : "bg-background"}`} aria-pressed={width === size} onClick={() => setWidth(size)}>{size} px</button>)}</div></header>
    <div className="overflow-auto rounded-lg border bg-background p-2"><iframe title="Command Center preview" src="?preview=1" style={{width, height: "max(640px, 80vh)", maxWidth: "none"}} className="mx-auto block border-0" /></div>
  </main>;
}

// Exercise the production application shell without invoking the browser's
// real installation, clipboard, connectivity or sign-out mechanisms.
function FixtureAppShell({children}: {children: React.ReactNode}) {
  const [fixture] = React.useState(() => {
    const controller = createInstallPromptController();
    let dismiss = () => {};
    const userChoice = new Promise<{outcome: "dismissed"}>((resolve) => {dismiss = () => resolve({outcome: "dismissed"});});
    controller.capture({preventDefault() {}, prompt: async () => {window.dispatchEvent(new Event("fixture-install-prompted"));}, userChoice});
    return {controller, dismiss};
  });
  const [online, setOnline] = React.useState(true);
  const copyAttempts = React.useRef(0);
  const status = React.useSyncExternalStore(fixture.controller.subscribe, fixture.controller.getSnapshot);
  React.useLayoutEffect(() => {
    const offline = () => setOnline(false);
    const connected = () => setOnline(true);
    window.addEventListener("fixture-install-dismissed", fixture.dismiss);
    window.addEventListener("fixture-network-offline", offline);
    window.addEventListener("fixture-network-online", connected);
    return () => {
      window.removeEventListener("fixture-install-dismissed", fixture.dismiss);
      window.removeEventListener("fixture-network-offline", offline);
      window.removeEventListener("fixture-network-online", connected);
    };
  }, [fixture]);
  return <CommandCenterAppShell online={online} standalone={false} secure={true} installStatus={status} launchURL={commandCenterLaunchURL(location.origin)} accountName="Fixture reader" onInstall={() => {void fixture.controller.request();}} onCopyAddress={async (address) => {
    copyAttempts.current += 1;
    if (address !== commandCenterLaunchURL(location.origin) || copyAttempts.current === 1) {throw new Error("Fixture clipboard unavailable");}
  }} l={(english) => english}>{children}</CommandCenterAppShell>;
}

const root = createRoot(document.getElementById("root")!);
const previewFlags = new URLSearchParams(location.search);
if (previewFlags.has("preview")) {
  installReadOnlyFixture();
  void i18next.use(initReactI18next).init({lng: "en", fallbackLng: "en", resources: {en: {translation: {}}}}).then(() => root.render(previewFlags.has("appShell") ? <FixtureAppShell><CommandCenterPage /></FixtureAppShell> : <div className="min-w-0 bg-background p-3 text-foreground sm:p-5"><CommandCenterPage /></div>));
} else {
  root.render(<PreviewFrame />);
}

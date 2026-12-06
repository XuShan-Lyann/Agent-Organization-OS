// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Development-only entry; not part of the production application build.
import React from "react";
import {createRoot} from "react-dom/client";
import i18next from "i18next";
import {initReactI18next} from "react-i18next";
import "../src/index.css";
import CommandCenterPage from "../src/pages/CommandCenterPage";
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

const root = createRoot(document.getElementById("root")!);
if (new URLSearchParams(location.search).has("preview")) {
  installReadOnlyFixture();
  void i18next.use(initReactI18next).init({lng: "en", fallbackLng: "en", resources: {en: {translation: {}}}}).then(() => root.render(<div className="min-w-0 bg-background p-3 text-foreground sm:p-5"><CommandCenterPage /></div>));
} else {
  root.render(<PreviewFrame />);
}

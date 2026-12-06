// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {Copy, Download, ExternalLink, LogOut} from "lucide-react";
import {Button} from "@/components/ui/button";
import {Badge} from "@/components/ui/badge";
import {commandCenterIcon} from "./command-center-app";
import type {InstallStatus} from "./command-center-app";

type Labels = (english: string, chinese: string) => string;

type AppShellProps = {
  online: boolean; standalone: boolean; secure: boolean; installStatus: InstallStatus;
  launchURL: string; accountName?: string; onSignOut?: () => void;
  onInstall: () => void; onCopyAddress: (address: string) => Promise<void>;
  l: Labels; children: React.ReactNode;
};

// The app chrome is presentation only. The caller owns device observation,
// the single-use browser prompt controller, and the existing host session.
export function CommandCenterAppShell({online, standalone, secure, installStatus, launchURL, accountName, onSignOut, onInstall, onCopyAddress, l, children}: AppShellProps) {
  const [copyStatus, setCopyStatus] = React.useState<"idle" | "copied" | "manual">("idle");
  const [guideOpen, setGuideOpen] = React.useState(false);
  const titleID = React.useId();
  const statusID = React.useId();
  const guideID = React.useId();
  const copyStatusID = React.useId();
  const copy = async () => {
    setCopyStatus("idle");
    try {
      await onCopyAddress(launchURL);
      setCopyStatus("copied");
    } catch {setCopyStatus("manual");}
  };
  const labels: Record<InstallStatus, [string, string]> = {
    unavailable: ["Browser app", "浏览器应用"],
    ready: ["Ready to install", "可安装"],
    prompting: ["Waiting for the browser…", "等待浏览器确认…"],
    accepted: ["Installation accepted by browser", "浏览器已确认安装"],
    dismissed: ["Installation dismissed", "已取消安装"],
    installed: ["Installed", "已安装"],
    failed: ["Use the browser install menu", "请使用浏览器安装菜单"],
  };
  const installationMessage = standalone ? l("Standalone app", "独立应用") : l(...labels[installStatus]);
  // A captured offer stays represented by the same keyboard-focusable
  // control even after consumption. aria-disabled announces that it cannot
  // be used again; the handler and controller both guard the request.
  const showInstall = secure && installStatus !== "unavailable";
  const canInstall = showInstall && !standalone && installStatus === "ready";
  return <div data-command-center-app-shell="true" className="command-center-app-shell min-h-screen min-w-0 bg-background text-foreground">
    <header className="border-b bg-card"><div className="mx-auto flex max-w-[1480px] flex-wrap items-center justify-between gap-3 px-3 py-3 sm:px-6">
      <div className="flex min-w-0 flex-wrap items-center gap-3"><img src={commandCenterIcon} alt="" className="h-10 w-10 shrink-0 rounded-lg" /><div className="min-w-0"><p className="text-sm font-semibold">OpenAgent</p><p className="text-xs text-muted-foreground">{l("Command Center app", "Command Center 应用")}</p></div><Badge id={statusID} variant="outline" role="status" aria-live="polite" aria-atomic="true">{installationMessage}</Badge></div>
      <div className="flex min-w-0 flex-wrap items-center gap-2"><span className="max-w-48 truncate text-xs text-muted-foreground" title={accountName}>{accountName}</span><Button asChild variant="outline" size="sm"><a href="/command-center"><ExternalLink aria-hidden="true" />{l("Full console", "完整控制台")}</a></Button>{onSignOut && <Button type="button" variant="outline" size="sm" onClick={onSignOut}><LogOut aria-hidden="true" />{l("Sign out", "退出登录")}</Button>}</div>
    </div></header>
    <div className="mx-auto max-w-[1480px] min-w-0 space-y-4 px-3 py-4 sm:px-6 sm:py-6">
      <div role="status" aria-live="polite" aria-atomic="true" className={online ? "sr-only" : "rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-sm"}>{online ? l("Device network connection is available. Server availability is checked separately.", "设备网络已连接，服务器可用性需另行确认。") : l("Device is offline. Live records require a network connection. No project or session records are saved for offline use.", "设备当前离线。真实记录需要网络连接；应用不会将项目记录或会话数据保存到离线缓存。")}</div>
      <section className="min-w-0 rounded-lg border bg-card p-3 sm:p-4" aria-labelledby={titleID}>
        <div className="flex flex-wrap items-center justify-between gap-3"><div className="min-w-0"><p id={titleID} className="text-sm font-semibold">{l("Quick access on your devices", "跨设备快捷访问")}</p><p className="mt-1 break-words text-xs text-muted-foreground">{l("Install the browser app when supported, or open the same authenticated address on another device.", "浏览器支持时可安装独立应用，也可在其他设备访问同一登录地址。")}</p></div><div className="flex flex-wrap gap-2">{showInstall && <Button type="button" size="sm" aria-disabled={!canInstall} aria-describedby={statusID} className={!canInstall ? "cursor-not-allowed opacity-50" : undefined} onClick={() => {if (canInstall) {onInstall();}}}><Download aria-hidden="true" />{l("Install app", "安装应用")}</Button>}<Button type="button" size="sm" variant="outline" aria-expanded={guideOpen} aria-controls={guideID} onClick={() => setGuideOpen((value) => !value)}>{l("Install options", "安装方式")}</Button><Button type="button" size="sm" variant="outline" aria-describedby={copyStatusID} onClick={() => void copy()}><Copy aria-hidden="true" />{l("Copy app link", "复制应用链接")}</Button></div></div>
        <div id={guideID} hidden={!guideOpen} className="mt-3 space-y-2 border-t pt-3 text-xs text-muted-foreground"><p>{l("Desktop: open your browser's app installation or shortcut menu. Mobile: use the browser menu or Share → Add to Home Screen when available.", "桌面端：使用浏览器的应用安装或快捷方式菜单。移动端：在支持的浏览器菜单或分享菜单中选择添加到主屏幕。")}</p><p>{secure ? l("Installation availability depends on the browser and device. No additional backend permissions are granted.", "安装可用性取决于浏览器和设备，不会获得额外的后端权限。") : l("Installable web apps require HTTPS or localhost. For another device, use your deployment's authenticated HTTPS address.", "可安装应用需要 HTTPS 或 localhost。其他设备应使用部署后的已认证 HTTPS 地址访问。")}</p><label className="flex min-w-0 flex-col gap-1">{l("App address", "应用地址")}<input readOnly value={launchURL} onFocus={(event) => event.currentTarget.select()} className="h-11 w-full min-w-0 rounded-md border border-input bg-background px-3 text-base sm:h-10 sm:text-sm" /></label></div>
        <p id={copyStatusID} role="status" aria-live="polite" aria-atomic="true" className={copyStatus === "idle" ? "sr-only" : "mt-2 text-xs text-muted-foreground"}>{copyStatus === "copied" ? l("App link copied.", "已复制应用链接。") : copyStatus === "manual" ? l("Clipboard unavailable. Open Install options to select the app address.", "剪贴板不可用，请打开安装方式并选中应用地址。") : ""}</p>
      </section>
      {children}
    </div>
  </div>;
}

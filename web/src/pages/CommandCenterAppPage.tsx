// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {Copy, Download, ExternalLink, LogOut} from "lucide-react";
import {useTranslation} from "react-i18next";
import {Button} from "@/components/ui/button";
import {Badge} from "@/components/ui/badge";
import {useAccount} from "@/hooks/use-account";
import {useLogout} from "@/hooks/use-logout";
import * as Setting from "@/lib/setting";
import {commandCenterIcon, commandCenterInstallPrompt, commandCenterLaunchURL, isStandaloneDisplay} from "@/lib/command-center-app";
import type {InstallStatus} from "@/lib/command-center-app";
import CommandCenterPage from "./CommandCenterPage";

function useDeviceStatus() {
  const [online, setOnline] = React.useState(() => navigator.onLine);
  const [standalone, setStandalone] = React.useState(() => isStandaloneDisplay());
  React.useEffect(() => {
    const media = window.matchMedia?.("(display-mode: standalone)");
    const changeOnline = () => setOnline(navigator.onLine);
    const changeDisplay = () => setStandalone(isStandaloneDisplay());
    window.addEventListener("online", changeOnline);
    window.addEventListener("offline", changeOnline);
    window.addEventListener("appinstalled", changeDisplay);
    media?.addEventListener?.("change", changeDisplay);
    return () => {
      window.removeEventListener("online", changeOnline);
      window.removeEventListener("offline", changeOnline);
      window.removeEventListener("appinstalled", changeDisplay);
      media?.removeEventListener?.("change", changeDisplay);
    };
  }, []);
  return {online, standalone};
}

export default function CommandCenterAppPage() {
  const {i18n} = useTranslation();
  const l = (english: string, chinese: string) => i18n.language?.startsWith("zh") ? chinese : english;
  const {account} = useAccount();
  const logout = useLogout();
  const {online, standalone} = useDeviceStatus();
  const installStatus = React.useSyncExternalStore(commandCenterInstallPrompt.subscribe, commandCenterInstallPrompt.getSnapshot);
  const [copyStatus, setCopyStatus] = React.useState<"idle" | "copied" | "manual">("idle");
  const [guideOpen, setGuideOpen] = React.useState(false);
  const launchURL = commandCenterLaunchURL(location.origin);
  const secure = window.isSecureContext;
  const copy = async () => {
    try {
      if (!navigator.clipboard?.writeText) {setCopyStatus("manual"); return;}
      await navigator.clipboard.writeText(launchURL);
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
  return <div className="command-center-app-shell min-h-screen min-w-0 bg-background text-foreground">
    <header className="border-b bg-card"><div className="mx-auto flex max-w-[1480px] flex-wrap items-center justify-between gap-3 px-3 py-3 sm:px-6">
      <div className="flex min-w-0 flex-wrap items-center gap-3"><img src={commandCenterIcon} alt="" className="h-10 w-10 shrink-0 rounded-lg" /><div className="min-w-0"><p className="text-sm font-semibold">OpenAgent</p><p className="text-xs text-muted-foreground">{l("Command Center app", "Command Center 应用")}</p></div><Badge variant="outline">{installationMessage}</Badge></div>
      <div className="flex min-w-0 flex-wrap items-center gap-2"><span className="max-w-48 truncate text-xs text-muted-foreground" title={account?.displayName || account?.name}>{account?.displayName || account?.name}</span><Button asChild variant="outline" size="sm"><a href="/command-center"><ExternalLink />{l("Full console", "完整控制台")}</a></Button>{account && !Setting.isAnonymousUser(account) && <Button variant="outline" size="sm" onClick={logout}><LogOut />{l("Sign out", "退出登录")}</Button>}</div>
    </div></header>
    <div className="mx-auto max-w-[1480px] min-w-0 space-y-4 px-3 py-4 sm:px-6 sm:py-6">
      {!online && <div role="status" className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-sm">{l("Device is offline. Live records require a network connection. No project or session records are saved for offline use.", "设备当前离线。真实记录需要网络连接；应用不会将项目记录或会话数据保存到离线缓存。")}</div>}
      <section className="min-w-0 rounded-lg border bg-card p-3 sm:p-4" aria-label={l("Application installation", "应用安装")}>
        <div className="flex flex-wrap items-center justify-between gap-3"><div className="min-w-0"><h2 className="text-sm font-semibold">{l("Quick access on your devices", "跨设备快捷访问")}</h2><p className="mt-1 break-words text-xs text-muted-foreground">{l("Install the browser app when supported, or open the same authenticated address on another device.", "浏览器支持时可安装独立应用，也可在其他设备访问同一登录地址。")}</p></div><div className="flex flex-wrap gap-2">{!standalone && secure && installStatus === "ready" && <Button size="sm" onClick={() => {void commandCenterInstallPrompt.request();}}><Download />{l("Install app", "安装应用")}</Button>}<Button size="sm" variant="outline" aria-expanded={guideOpen} onClick={() => setGuideOpen((value) => !value)}>{l("Install options", "安装方式")}</Button><Button size="sm" variant="outline" onClick={() => void copy()}><Copy />{l("Copy app link", "复制应用链接")}</Button></div></div>
        {guideOpen && <div className="mt-3 space-y-2 border-t pt-3 text-xs text-muted-foreground"><p>{l("Desktop: open your browser's app installation or shortcut menu. Mobile: use the browser menu or Share → Add to Home Screen when available.", "桌面端：使用浏览器的应用安装或快捷方式菜单。移动端：在支持的浏览器菜单或分享菜单中选择添加到主屏幕。")}</p><p>{secure ? l("Installation availability depends on the browser and device. No additional backend permissions are granted.", "安装可用性取决于浏览器和设备，不会获得额外的后端权限。") : l("Installable web apps require HTTPS or localhost. For another device, use your deployment's authenticated HTTPS address.", "可安装应用需要 HTTPS 或 localhost。其他设备应使用部署后的已认证 HTTPS 地址访问。")}</p><label className="flex min-w-0 flex-col gap-1">{l("App address", "应用地址")}<input readOnly value={launchURL} onFocus={(event) => event.target.select()} className="h-10 w-full min-w-0 rounded-md border border-input bg-background px-3 text-base sm:text-sm" /></label></div>}
        {copyStatus !== "idle" && <p role="status" className="mt-2 text-xs text-muted-foreground">{copyStatus === "copied" ? l("App link copied.", "已复制应用链接。") : l("Clipboard unavailable. Open Install options to select the app address.", "剪贴板不可用，请打开安装方式并选中应用地址。")}</p>}
      </section>
      <CommandCenterPage />
    </div>
  </div>;
}

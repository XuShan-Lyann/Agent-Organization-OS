// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import * as React from "react";
import {useTranslation} from "react-i18next";
import {useAccount} from "@/hooks/use-account";
import {useLogout} from "@/hooks/use-logout";
import * as Setting from "@/lib/setting";
import {commandCenterInstallPrompt, commandCenterLaunchURL, isStandaloneDisplay} from "@/lib/command-center-app";
import {CommandCenterAppShell} from "@/lib/command-center-app-shell";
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
  const launchURL = commandCenterLaunchURL(location.origin);
  const copyAddress = async (address: string) => {
    if (!navigator.clipboard?.writeText) {throw new Error("Clipboard unavailable");}
    await navigator.clipboard.writeText(address);
  };
  return <CommandCenterAppShell online={online} standalone={standalone} secure={window.isSecureContext} installStatus={installStatus} launchURL={launchURL} accountName={account?.displayName || account?.name} onSignOut={account && !Setting.isAnonymousUser(account) ? logout : undefined} onInstall={() => {void commandCenterInstallPrompt.request();}} onCopyAddress={copyAddress} l={l}>
    <CommandCenterPage />
  </CommandCenterAppShell>;
}

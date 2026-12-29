// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ValidateLoopbackListenAddr requires a literal loopback IP (e.g. 127.0.0.1:0 or [::1]:0)
// so DNS rebinding and non-loopback LAN exposure are rejected at startup.
func ValidateLoopbackListenAddr(addr string) (string, error) {
	trimmed := strings.TrimSpace(addr)
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("listen address must use a literal loopback IP (127.0.0.1 or ::1), got %q", host)
	}
	return net.JoinHostPort(ip.String(), port), nil
}

// DetectBrowserBinary locates an installed Chromium-family browser for isolated --app= windows.
func DetectBrowserBinary() (string, error) {
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, envName := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			root := os.Getenv(envName)
			if root == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
			)
		}
		candidates = append(candidates, "msedge", "chrome", "chromium")
	case "darwin":
		candidates = []string{
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"chromium",
		}
	default:
		candidates = []string{"microsoft-edge", "google-chrome", "chromium", "chromium-browser"}
	}

	for _, candidate := range candidates {
		if filepath.IsAbs(candidate) {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
			continue
		}
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved, nil
		}
	}
	return "", errors.New("no installed Edge/Chrome/Chromium binary found")
}

// BuildAppWindowArgs constructs isolated Chromium --app= window flags with zero credentials.
func BuildAppWindowArgs(appURL, userDataDir string) []string {
	args := []string{
		"--app=" + appURL,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
	}
	if strings.TrimSpace(userDataDir) != "" {
		args = append(args, "--user-data-dir="+userDataDir)
	}
	return args
}

var (
	windowLauncherFunc    = launchAppWindow
	backgroundStarterFunc = startDetachedServe
)

func launchAppWindow(appURL, configDir string) error {
	bin, err := DetectBrowserBinary()
	if err != nil {
		return err
	}
	profileDir := filepath.Join(configDir, "window-profile")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(bin, BuildAppWindowArgs(appURL, profileDir)...)
	return cmd.Start()
}

func startDetachedServe(configDir, listenAddr string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "serve", "-listen", listenAddr, "-config-dir", configDir, "-no-launch")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Start()
}

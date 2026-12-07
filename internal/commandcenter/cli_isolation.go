// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var deniedCredentialSegments = map[string]bool{
	".codex":        true,
	".claude":       true,
	".gemini":       true,
	".ssh":          true,
	".aws":          true,
	".azure":        true,
	".kube":         true,
	".gnupg":        true,
	".docker":       true,
	".mozilla":      true,
	"google-chrome": true,
	"chromium":      true,
	"ms-playwright": true,
	"keychains":     true,
}

var deniedCredentialBasenames = map[string]bool{
	"auth.json":        true,
	"credentials.json": true,
	".netrc":           true,
	".npmrc":           true,
	".pypirc":          true,
	".git-credentials": true,
	"id_rsa":           true,
	"id_ed25519":       true,
	"id_ecdsa":         true,
	".env":             true,
}

var deniedConfigApps = map[string]bool{
	"gh":            true,
	"codex":         true,
	"claude":        true,
	"gemini":        true,
	"gcloud":        true,
	"google-chrome": true,
	"chromium":      true,
	"mozilla":       true,
}

func normalizeComparePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	slash := filepath.ToSlash(cleaned)
	if runtime.GOOS == "windows" {
		slash = strings.ToLower(slash)
	}
	return slash
}

func resolveComparePaths(raw string) []string {
	cleaned := normalizeComparePath(raw)
	if cleaned == "" {
		return nil
	}
	out := []string{cleaned}
	if resolved, err := filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(raw))); err == nil {
		if norm := normalizeComparePath(resolved); norm != "" && norm != cleaned {
			out = append(out, norm)
		}
	}
	return out
}

func pathsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	for _, pa := range resolveComparePaths(a) {
		for _, pb := range resolveComparePaths(b) {
			if pa == pb || strings.HasPrefix(pa, strings.TrimSuffix(pb, "/")+"/") || strings.HasPrefix(pb, strings.TrimSuffix(pa, "/")+"/") {
				return true
			}
		}
	}
	return false
}

func pathInsideOrEqual(candidate, parent string) bool {
	if candidate == "" || parent == "" {
		return false
	}
	for _, pc := range resolveComparePaths(candidate) {
		for _, pp := range resolveComparePaths(parent) {
			if pc == pp || strings.HasPrefix(pc, strings.TrimSuffix(pp, "/")+"/") {
				return true
			}
		}
	}
	return false
}

func hasDeniedPathComponents(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	slash := strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(raw))))
	for _, prefix := range []string{"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/run/secrets", "/var/run/secrets"} {
		if slash == prefix || strings.HasPrefix(slash, prefix+"/") {
			return true
		}
	}
	parts := strings.Split(slash, "/")
	for i, seg := range parts {
		if seg == "" {
			continue
		}
		if deniedCredentialSegments[seg] {
			return true
		}
		if seg == ".config" && i+1 < len(parts) && deniedConfigApps[parts[i+1]] {
			return true
		}
		if seg == "appdata" && i+1 < len(parts) && parts[i+1] == "roaming" {
			return true
		}
		if seg == "appdata" && i+2 < len(parts) && parts[i+1] == "local" && (parts[i+2] == "google" || parts[i+2] == "microsoft") {
			if parts[i+2] == "google" {
				return true
			}
			if i+3 < len(parts) && (parts[i+3] == "edge" || parts[i+3] == "credentials" || parts[i+3] == "vault") {
				return true
			}
		}
		if (seg == "chrome" || seg == "edge" || seg == "chromium") && i+1 < len(parts) && parts[i+1] == "user data" {
			return true
		}
		if seg == "firefox" && i+1 < len(parts) && parts[i+1] == "profiles" {
			return true
		}
	}
	base := parts[len(parts)-1]
	if deniedCredentialBasenames[base] || strings.HasPrefix(base, ".env.") {
		return true
	}
	return false
}

func hostHomeDirectories() []string {
	seen := map[string]bool{}
	var homes []string
	add := func(v string) {
		for _, p := range resolveComparePaths(v) {
			if p != "" && p != "/" && !seen[p] {
				seen[p] = true
				homes = append(homes, p)
			}
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		add(h)
	}
	add(os.Getenv("HOME"))
	add(os.Getenv("USERPROFILE"))
	return homes
}

func isDeniedCredentialPath(rawPath string, extraDenied ...string) bool {
	if strings.TrimSpace(rawPath) == "" {
		return false
	}
	for _, candidate := range resolveComparePaths(rawPath) {
		if hasDeniedPathComponents(candidate) {
			return true
		}
		for _, home := range hostHomeDirectories() {
			// Reject registering or exposing the host user home directory itself
			// (or an ancestor directory containing host home). Subdirectories inside
			// OS Temp (such as Windows %USERPROFILE%\AppData\Local\Temp) are allowed
			// unless they hit a denied credential segment or extraDenied path.
			if candidate == home || strings.HasPrefix(home, strings.TrimSuffix(candidate, "/")+"/") {
				return true
			}
		}
		for _, extra := range extraDenied {
			if strings.TrimSpace(extra) != "" && pathsOverlap(candidate, extra) {
				return true
			}
		}
	}
	return false
}

func validateAdapterSecurityPaths(in NewAdapter, secretsDir string) error {
	var extra []string
	if strings.TrimSpace(secretsDir) != "" {
		extra = append(extra, secretsDir)
	}
	switch in.Kind {
	case AdapterLocal:
		if in.Local == nil {
			return ErrInvalid
		}
		if in.Local.RuntimeHome != "" {
			if _, err := validateRuntimeHome(in.Local.Root, in.Local.RuntimeHome, secretsDir); err != nil {
				return err
			}
			extra = append(extra, in.Local.RuntimeHome)
		}
		if isDeniedCredentialPath(in.Local.Root, extra...) {
			return ErrInvalid
		}
		for _, program := range in.Local.Programs {
			if isDeniedCredentialPath(program, extra...) {
				return ErrInvalid
			}
		}
	case AdapterSSH:
		if in.SSH == nil {
			return ErrInvalid
		}
		if hasDeniedPathComponents(in.SSH.RemoteDir) {
			return ErrInvalid
		}
		for _, program := range in.SSH.Programs {
			if hasDeniedPathComponents(program) {
				return ErrInvalid
			}
		}
	case AdapterRemote:
		if in.Remote == nil {
			return ErrInvalid
		}
		for _, program := range in.Remote.Programs {
			if hasDeniedPathComponents(program) {
				return ErrInvalid
			}
		}
	}
	return nil
}

func validateRuntimeHome(root, runtimeHome, secretsDir string) (string, error) {
	cleaned := filepath.Clean(strings.TrimSpace(runtimeHome))
	if !filepath.IsAbs(cleaned) || filepath.Dir(cleaned) == cleaned || strings.ContainsRune(cleaned, 0) {
		return "", ErrInvalid
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil || filepath.Dir(resolved) == resolved {
		return "", ErrInvalid
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", ErrInvalid
	}
	if root != "" && pathsOverlap(root, resolved) {
		return "", ErrInvalid
	}
	if isDeniedCredentialPath(resolved, secretsDir) {
		return "", ErrInvalid
	}
	return resolved, nil
}

func validateExecutionArgv(root, runtimeHome, secretsDir string, argv []string) error {
	for _, arg := range argv[1:] {
		value := arg
		if idx := strings.IndexByte(arg, '='); idx >= 0 && strings.HasPrefix(arg, "-") {
			value = arg[idx+1:]
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		if hasDeniedPathComponents(value) {
			return ErrDenied
		}
		if secretsDir != "" && (pathInsideOrEqual(value, secretsDir) || pathsOverlap(value, secretsDir)) && looksLikePath(value) {
			return ErrDenied
		}
		if runtimeHome != "" && (pathInsideOrEqual(value, runtimeHome) || pathsOverlap(value, runtimeHome)) && looksLikePath(value) {
			return ErrDenied
		}
		for _, home := range hostHomeDirectories() {
			if norm := normalizeComparePath(value); norm == home {
				return ErrDenied
			}
		}
		if root != "" && filepath.IsAbs(value) {
			resolved, err := filepath.EvalSymlinks(value)
			if err == nil {
				if isDeniedCredentialPath(resolved, secretsDir, runtimeHome) {
					return ErrDenied
				}
			}
		}
	}
	return nil
}

func looksLikePath(value string) bool {
	return filepath.IsAbs(value) || strings.ContainsAny(value, `/\`)
}

func prepareIsolatedRuntimeHome(cfg *LocalAdapterConfig, secretsDir string) (string, func(), error) {
	var home string
	ephemeral := false
	cleanup := func() {}
	if cfg != nil && cfg.RuntimeHome != "" {
		resolved, err := validateRuntimeHome(cfg.Root, cfg.RuntimeHome, secretsDir)
		if err != nil {
			return "", cleanup, err
		}
		home = resolved
	} else {
		ephemeral = true
		dir, err := os.MkdirTemp("", "cc-runtime-home-*")
		if err != nil {
			return "", cleanup, fmt.Errorf("provision runtime home: %w", err)
		}
		cleanup = func() { _ = os.RemoveAll(dir) }
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			resolved = dir
		}
		if cfg != nil && cfg.Root != "" && pathsOverlap(cfg.Root, resolved) {
			cleanup()
			return "", func() {}, errors.New("ephemeral runtime home overlaps workspace")
		}
		if secretsDir != "" && pathsOverlap(secretsDir, resolved) {
			cleanup()
			return "", func() {}, errors.New("ephemeral runtime home overlaps secret store")
		}
		if cfg != nil && cfg.Isolation != nil && cfg.Isolation.Mode == IsolationContainer {
			home = filepath.Join(resolved, "home")
			if err := os.MkdirAll(home, 0o700); err != nil {
				cleanup()
				return "", func() {}, fmt.Errorf("prepare container runtime home: %w", err)
			}
		} else {
			home = resolved
		}
	}
	for _, sub := range []string{
		filepath.Join(home, "tmp"),
		filepath.Join(home, ".config"),
		filepath.Join(home, ".cache"),
		filepath.Join(home, ".local", "share"),
		filepath.Join(home, ".local", "state"),
		filepath.Join(home, "appdata", "roaming"),
		filepath.Join(home, "appdata", "local"),
	} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			cleanup()
			return "", func() {}, fmt.Errorf("prepare runtime home dir: %w", err)
		}
	}
	if err := prepareIsolatedRuntimeHomeOwnership(home, cfg, ephemeral); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("prepare runtime home ownership: %w", err)
	}
	return home, cleanup, nil
}

func isolatedEnvironment(runtimeHome string) []string {
	tmp := filepath.Join(runtimeHome, "tmp")
	xdgConfig := filepath.Join(runtimeHome, ".config")
	xdgData := filepath.Join(runtimeHome, ".local", "share")
	xdgState := filepath.Join(runtimeHome, ".local", "state")
	xdgCache := filepath.Join(runtimeHome, ".cache")
	codexHome := filepath.Join(runtimeHome, ".codex-isolated")
	claudeDir := filepath.Join(runtimeHome, ".claude-isolated")
	geminiHome := filepath.Join(runtimeHome, ".gemini-isolated")

	if runtime.GOOS == "windows" {
		sysroot := os.Getenv("SystemRoot")
		if sysroot == "" {
			sysroot = `C:\Windows`
		}
		return []string{
			"SystemRoot=" + sysroot,
			"windir=" + sysroot,
			"PATH=" + filepath.Join(sysroot, "System32"),
			"HOME=" + runtimeHome,
			"USERPROFILE=" + runtimeHome,
			"TMPDIR=" + tmp,
			"TEMP=" + tmp,
			"TMP=" + tmp,
			"APPDATA=" + filepath.Join(runtimeHome, "appdata", "roaming"),
			"LOCALAPPDATA=" + filepath.Join(runtimeHome, "appdata", "local"),
			"XDG_CONFIG_HOME=" + xdgConfig,
			"XDG_DATA_HOME=" + xdgData,
			"XDG_STATE_HOME=" + xdgState,
			"XDG_CACHE_HOME=" + xdgCache,
			"CODEX_HOME=" + codexHome,
			"CLAUDE_CONFIG_DIR=" + claudeDir,
			"GEMINI_CLI_HOME=" + geminiHome,
		}
	}
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + runtimeHome,
		"USERPROFILE=" + runtimeHome,
		"TMPDIR=" + tmp,
		"TMP=" + tmp,
		"TEMP=" + tmp,
		"LANG=C",
		"LC_ALL=C",
		"XDG_CONFIG_HOME=" + xdgConfig,
		"XDG_DATA_HOME=" + xdgData,
		"XDG_STATE_HOME=" + xdgState,
		"XDG_CACHE_HOME=" + xdgCache,
		"CODEX_HOME=" + codexHome,
		"CLAUDE_CONFIG_DIR=" + claudeDir,
		"GEMINI_CLI_HOME=" + geminiHome,
	}
}

func (s *Store) secretsDir() string {
	if s == nil || s.secrets == nil {
		return ""
	}
	if dirResolver, ok := s.secrets.(*DirectorySecretResolver); ok && dirResolver != nil {
		return dirResolver.Dir
	}
	return ""
}

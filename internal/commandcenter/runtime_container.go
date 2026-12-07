// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const defaultContainerPIDsLimit = 256

// ContainerRuntimeConfig specifies a host-verified OCI container CLI
// (docker or podman) used only when a LocalAdapterConfig explicitly selects
// IsolationContainer with read-only rootfs and dropped capabilities.
type ContainerRuntimeConfig struct {
	Binary         string
	DefaultNetwork string
}

// SetContainerRuntime validates and installs the host container CLI used for
// IsolationContainer adapters. Relative paths, unknown binaries, directories,
// and paths overlapping credential stores fail closed.
func (s *Store) SetContainerRuntime(cfg ContainerRuntimeConfig) error {
	bin := strings.TrimSpace(cfg.Binary)
	if bin == "" || !filepath.IsAbs(bin) {
		return ErrInvalid
	}
	clean := filepath.Clean(bin)
	base := strings.ToLower(filepath.Base(clean))
	base = strings.TrimSuffix(base, ".exe")
	if base != "docker" && base != "podman" {
		return ErrInvalid
	}
	if isDeniedCredentialPath(clean, s.secretsDir(), "") {
		return ErrDenied
	}
	info, err := os.Stat(clean)
	if err != nil || !info.Mode().IsRegular() {
		return ErrInvalid
	}
	network := strings.TrimSpace(cfg.DefaultNetwork)
	if network == "" {
		network = "bridge"
	}
	if !validID(network) {
		return ErrInvalid
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return ErrInvalid
	}
	if isDeniedCredentialPath(resolved, s.secretsDir(), "") {
		return ErrDenied
	}
	s.mu.Lock()
	s.containerRuntime = &ContainerRuntimeConfig{
		Binary:         resolved,
		DefaultNetwork: network,
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) containerRuntimeConfig() *ContainerRuntimeConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.containerRuntime == nil {
		return nil
	}
	cp := *s.containerRuntime
	return &cp
}

func validateContainerRuntimeBinary(rt *ContainerRuntimeConfig, secretsDir string) error {
	if rt == nil {
		return ErrUnsupported
	}
	if isDeniedCredentialPath(rt.Binary, secretsDir, "") {
		return ErrDenied
	}
	info, err := os.Stat(rt.Binary)
	if err != nil || !info.Mode().IsRegular() {
		return ErrInvalid
	}
	resolved, err := filepath.EvalSymlinks(rt.Binary)
	if err != nil {
		return ErrInvalid
	}
	if isDeniedCredentialPath(resolved, secretsDir, "") {
		return ErrDenied
	}
	return nil
}

func buildContainerRunArgs(cfg *LocalAdapterConfig, resolvedRoot, runtimeHome, program string, args []string, allowNetwork bool, rt *ContainerRuntimeConfig) ([]string, error) {
	if cfg == nil || cfg.Isolation == nil || cfg.Isolation.Mode != IsolationContainer || rt == nil {
		return nil, ErrUnsupported
	}
	if !validContainerImage(cfg.Isolation.ContainerImage) || !cfg.Isolation.ReadOnlyRootFS || !cfg.Isolation.DropAllCapabilities {
		return nil, ErrInvalid
	}
	uid, gid := cfg.Isolation.RunAsUID, cfg.Isolation.RunAsGID
	if uid <= 0 || gid <= 0 {
		return nil, ErrInvalid
	}
	relProgram, err := filepath.Rel(resolvedRoot, program)
	if err != nil || relProgram == "." || relProgram == ".." || strings.HasPrefix(relProgram, ".."+string(filepath.Separator)) || filepath.IsAbs(relProgram) {
		return nil, ErrDenied
	}
	containerProg := "/workspace/" + filepath.ToSlash(relProgram)
	networkMode := "none"
	if allowNetwork {
		networkMode = rt.DefaultNetwork
		if networkMode == "" {
			networkMode = "bridge"
		}
	}
	out := []string{
		"run",
		"--rm",
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--network=" + networkMode,
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=64m",
		"--pids-limit=" + strconv.Itoa(defaultContainerPIDsLimit),
		"--mount", "type=bind,src=" + resolvedRoot + ",dst=/workspace",
		"--mount", "type=bind,src=" + runtimeHome + ",dst=/home/runner",
		"-w", "/workspace",
		"-e", "HOME=/home/runner",
		"-e", "USERPROFILE=/home/runner",
		"-e", "XDG_CONFIG_HOME=/home/runner/.config",
		"-e", "XDG_CACHE_HOME=/home/runner/.cache",
		"-e", "XDG_DATA_HOME=/home/runner/.local/share",
	}
	if cfg.MemoryLimitBytes > 0 {
		out = append(out, "--memory="+strconv.FormatInt(cfg.MemoryLimitBytes, 10))
	}
	if cfg.CpuRatePercent > 0 {
		out = append(out, fmt.Sprintf("--cpus=%.2f", float64(cfg.CpuRatePercent)/100.0))
	}
	out = append(out, cfg.Isolation.ContainerImage, containerProg)
	out = append(out, args...)
	return out, nil
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultContainerPIDsLimit = 256
	containerNamePrefix       = "cc-exec-"
	containerNameHexLen       = 24
)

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

func containerExecutionName(executionID string) string {
	if trimmed := strings.TrimSpace(executionID); trimmed != "" {
		sum := sha256.Sum256([]byte(trimmed))
		return containerNamePrefix + hex.EncodeToString(sum[:containerNameHexLen/2])
	}
	var buf [containerNameHexLen / 2]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return containerNamePrefix + hex.EncodeToString(buf[:])
	}
	sum := sha256.Sum256([]byte(strconv.FormatInt(time.Now().UnixNano(), 10)))
	return containerNamePrefix + hex.EncodeToString(sum[:containerNameHexLen/2])
}

func validContainerName(name string) bool {
	if len(name) != len(containerNamePrefix)+containerNameHexLen || !strings.HasPrefix(name, containerNamePrefix) {
		return false
	}
	for i := len(containerNamePrefix); i < len(name); i++ {
		b := name[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

func cleanupContainerExecution(binary, runtimeHome, containerName string) {
	if strings.TrimSpace(binary) == "" || !validContainerName(containerName) {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cleanupCtx, binary, "rm", "-f", containerName)
	cmd.Env = isolatedEnvironment(runtimeHome)
	cmd.WaitDelay = 2 * time.Second
	_ = cmd.Run()
}

func buildContainerRunArgs(cfg *LocalAdapterConfig, resolvedRoot, runtimeHome, program string, args []string, allowNetwork bool, rt *ContainerRuntimeConfig, containerName string) ([]string, error) {
	if cfg == nil || cfg.Isolation == nil || cfg.Isolation.Mode != IsolationContainer || rt == nil {
		return nil, ErrUnsupported
	}
	if !validContainerImage(cfg.Isolation.ContainerImage) || !cfg.Isolation.ReadOnlyRootFS || !cfg.Isolation.DropAllCapabilities {
		return nil, ErrInvalid
	}
	if !validContainerName(containerName) {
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
		"--name", containerName,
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

// confirmContainerTermination verifies against the OCI runtime daemon that a
// previously unconfirmed container execution no longer exists before releasing
// the task fence. It never replays the workload and fails closed on daemon
// errors, matching ps rows, surviving inspect objects, or timeouts.
func (s *Store) confirmContainerTermination(ctx context.Context, execution Execution, adapter Adapter) bool {
	if adapter.Local == nil || adapter.Local.Isolation == nil || adapter.Local.Isolation.Mode != IsolationContainer {
		return false
	}
	rt := s.containerRuntimeConfig()
	if err := validateContainerRuntimeBinary(rt, s.secretsDir()); err != nil {
		return false
	}
	containerName := containerExecutionName(execution.ID)
	if !validContainerName(containerName) {
		return false
	}
	var lockFile *os.File
	var lockPath string
	lockReleased := false
	if s.lifetimeDir != "" {
		lockPath = s.localContainerLifetimeLockPath(execution.ID)
		f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
		if err == nil {
			locked, lockErr := tryLockLifetimeFile(f)
			if lockErr != nil || !locked {
				closeLifetimeLockFile(f)
				return false
			}
			lockFile = f
			defer func() {
				if !lockReleased {
					closeLifetimeLockFile(lockFile)
				}
			}()
		} else if !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	tmpHome, err := os.MkdirTemp("", "cc-ctr-confirm-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tmpHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, "tmp"), 0o700)
	env := isolatedEnvironment(tmpHome)
	// Confirmation must not inherit a tight request/read deadline that would
	// expire mid-check or right before persisting the confirmed fence, nor run
	// unboundedly. Bound the whole probe and each CLI call independently.
	confirmCtx, cancelConfirm := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancelConfirm()
	type ociResult struct {
		stdout     string
		stderr     string
		err        error
		callCtxErr error
	}
	runOCI := func(args ...string) ociResult {
		callCtx, cancelCall := context.WithTimeout(confirmCtx, 5*time.Second)
		defer cancelCall()
		cmd := exec.CommandContext(callCtx, rt.Binary, args...)
		cmd.Env = env
		cmd.WaitDelay = 2 * time.Second
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		return ociResult{stdout: stdout.String(), stderr: stderr.String(), err: runErr, callCtxErr: callCtx.Err()}
	}
	// rm -f may exit non-zero when the container is already gone; absence is
	// established by ps plus an explicit container-not-found inspect error below.
	_ = runOCI("rm", "-f", containerName)
	ps := runOCI("ps", "-a", "--filter", "name="+containerName, "--format", "{{.Names}}")
	if ps.err != nil || ps.callCtxErr != nil || confirmCtx.Err() != nil || strings.TrimSpace(ps.stdout) != "" {
		return false
	}
	ins := runOCI("inspect", "--type", "container", containerName)
	if ins.err == nil || ins.callCtxErr != nil || confirmCtx.Err() != nil {
		return false
	}
	// A bare non-zero exit is ambiguous: daemon/socket failure, permission
	// denial, and timeouts all exit non-zero too. Release the fence only when
	// the runtime explicitly reports that this container object does not exist.
	if !containerInspectNotFound(ins.stderr) {
		return false
	}
	if lockFile != nil {
		closeLifetimeLockFile(lockFile)
		lockReleased = true
		_ = os.Remove(lockPath)
	}
	return true
}

func containerInspectNotFound(stderr string) bool {
	text := strings.ToLower(stderr)
	return strings.Contains(text, "no such container") || strings.Contains(text, "no such object")
}

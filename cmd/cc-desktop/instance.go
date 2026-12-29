// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	instanceFileName     = "instance.json"
	maxInstanceFileBytes = 16 << 10
)

var hexToken64Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// InstanceInfo persists discovery metadata for a running companion server.
// WakeupToken is stored exclusively inside 0600 instance.json and never returned
// by doctor, /api/state, /api/instance, or CLI arguments.
type InstanceInfo struct {
	PID         int    `json:"pid"`
	Host        string `json:"host"`
	WakeupToken string `json:"wakeup_token"`
	StartedAt   string `json:"started_at"`
}

// PublicInstanceReport omits WakeupToken for safe inclusion in doctor output.
type PublicInstanceReport struct {
	PID       int    `json:"pid"`
	Host      string `json:"host"`
	StartedAt string `json:"started_at"`
}

// ValidateNavigableEntityID validates an optional project or task identifier
// passed via CLI flags or /desktop query parameters.
func ValidateNavigableEntityID(val, field string) (string, error) {
	if strings.ContainsAny(val, "\r\n\x00") {
		return "", fmt.Errorf("invalid control character in %s", field)
	}
	if strings.Contains(val, "ccpat_") {
		return "", fmt.Errorf("%s must not contain plaintext token material", field)
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return "", nil
	}
	if trimmed == "." || trimmed == ".." {
		return "", fmt.Errorf("invalid %s: %q", field, trimmed)
	}
	if !validIDPattern.MatchString(trimmed) {
		return "", fmt.Errorf("invalid %s: %q", field, trimmed)
	}
	return trimmed, nil
}

// ValidateDesktopPageQuery rejects credential parameters, token literals,
// invalid entity IDs, and orphan task parameters on GET /desktop.
func ValidateDesktopPageQuery(u *url.URL) (string, string, error) {
	if u == nil {
		return "", "", nil
	}
	if err := checkNoCredentialQueryParams(u); err != nil {
		return "", "", err
	}
	q := u.Query()
	for k, vals := range q {
		if strings.Contains(k, "ccpat_") {
			return "", "", errors.New("desktop query parameter name must not contain plaintext token material")
		}
		for _, v := range vals {
			if strings.Contains(v, "ccpat_") {
				return "", "", fmt.Errorf("desktop query parameter %s must not contain plaintext token material", k)
			}
		}
	}
	projectID, err := ValidateNavigableEntityID(q.Get("project"), "project")
	if err != nil {
		return "", "", err
	}
	taskID, err := ValidateNavigableEntityID(q.Get("task"), "task")
	if err != nil {
		return "", "", err
	}
	if taskID != "" && projectID == "" {
		return "", "", errors.New("task query parameter requires project")
	}
	return projectID, taskID, nil
}

// BuildDesktopOpenURL constructs a validated literal-loopback /desktop URL
// carrying optional non-secret project and task deep-link parameters.
func BuildDesktopOpenURL(host, projectID, taskID string) (string, error) {
	safeHost, err := ValidateLoopbackListenAddr(host)
	if err != nil {
		return "", err
	}
	cleanProject, err := ValidateNavigableEntityID(projectID, "project")
	if err != nil {
		return "", err
	}
	cleanTask, err := ValidateNavigableEntityID(taskID, "task")
	if err != nil {
		return "", err
	}
	if cleanTask != "" && cleanProject == "" {
		return "", errors.New("task query parameter requires project")
	}
	u := &url.URL{
		Scheme: "http",
		Host:   safeHost,
		Path:   desktopPath,
	}
	if cleanProject != "" {
		q := u.Query()
		q.Set("project", cleanProject)
		if cleanTask != "" {
			q.Set("task", cleanTask)
		}
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

func validateInstanceInfo(info InstanceInfo) (InstanceInfo, error) {
	if info.PID <= 0 {
		return InstanceInfo{}, errors.New("instance pid must be positive")
	}
	safeHost, err := ValidateLoopbackListenAddr(info.Host)
	if err != nil {
		return InstanceInfo{}, fmt.Errorf("invalid instance host: %w", err)
	}
	if !hexToken64Pattern.MatchString(info.WakeupToken) {
		return InstanceInfo{}, errors.New("invalid instance wakeup_token")
	}
	started := strings.TrimSpace(info.StartedAt)
	if started == "" || strings.ContainsAny(started, "\r\n\x00") {
		return InstanceInfo{}, errors.New("invalid instance started_at")
	}
	info.Host = safeHost
	info.StartedAt = started
	return info, nil
}

func instanceFilePath(configDir string) string {
	return filepath.Join(configDir, instanceFileName)
}

// SaveInstanceInfo persists discovery metadata atomically with mode 0600.
func SaveInstanceInfo(configDir string, info InstanceInfo) error {
	clean, err := validateInstanceInfo(info)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(instanceFilePath(configDir), append(raw, '\n'))
}

// LoadInstanceInfo strictly parses and validates instance.json.
func LoadInstanceInfo(configDir string) (InstanceInfo, error) {
	f, err := os.Open(instanceFilePath(configDir))
	if err != nil {
		return InstanceInfo{}, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxInstanceFileBytes+1))
	if err != nil {
		return InstanceInfo{}, err
	}
	if len(raw) > maxInstanceFileBytes {
		return InstanceInfo{}, errors.New("instance.json exceeds size limit")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var info InstanceInfo
	if err := dec.Decode(&info); err != nil {
		return InstanceInfo{}, fmt.Errorf("invalid instance.json: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return InstanceInfo{}, errors.New("unexpected trailing data in instance.json")
	}
	return validateInstanceInfo(info)
}

// RemoveInstanceIfOwned deletes instance.json only if its wakeup token matches.
func RemoveInstanceIfOwned(configDir, wakeupToken string) {
	if !hexToken64Pattern.MatchString(wakeupToken) {
		return
	}
	info, err := LoadInstanceInfo(configDir)
	if err != nil {
		return
	}
	if subtle.ConstantTimeCompare([]byte(info.WakeupToken), []byte(wakeupToken)) != 1 {
		return
	}
	_ = os.Remove(instanceFilePath(configDir))
}

func instanceHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ProbeRunningInstance checks whether a healthy companion described by
// instance.json is currently reachable on its validated loopback address.
// Missing files return (nil, nil); corrupt or non-loopback files return an
// error without dialing any socket; unreachable or mismatched servers return (nil, nil).
func ProbeRunningInstance(ctx context.Context, configDir string) (*InstanceInfo, error) {
	info, err := LoadInstanceInfo(configDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	safeHost, err := ValidateLoopbackListenAddr(info.Host)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+safeHost+"/api/instance", nil)
	if err != nil {
		return nil, err
	}
	req.Host = safeHost
	req.Header.Set("X-Desktop-Instance-Token", info.WakeupToken)

	resp, err := instanceHTTPClient(1500 * time.Millisecond).Do(req)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxInstanceFileBytes))
	if err != nil {
		return nil, nil
	}
	var body struct {
		OK        bool   `json:"ok"`
		PID       int    `json:"pid"`
		Host      string `json:"host"`
		StartedAt string `json:"started_at"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, nil
	}
	if !body.OK || body.Host != safeHost || body.PID != info.PID {
		return nil, nil
	}
	info.Host = safeHost
	return &info, nil
}

// RequestInstanceShutdown sends an authenticated shutdown command to a running
// companion instance and waits briefly for it to exit and remove instance.json.
func RequestInstanceShutdown(ctx context.Context, configDir string) (bool, error) {
	live, err := ProbeRunningInstance(ctx, configDir)
	if err != nil || live == nil {
		return false, err
	}
	safeHost, err := ValidateLoopbackListenAddr(live.Host)
	if err != nil {
		return false, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://"+safeHost+"/api/instance/shutdown", bytes.NewReader([]byte("{}")))
	if err != nil {
		return false, err
	}
	req.Host = safeHost
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Desktop-Instance-Token", live.WakeupToken)

	resp, err := instanceHTTPClient(2 * time.Second).Do(req)
	if err != nil {
		return false, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("instance shutdown rejected with HTTP %d", resp.StatusCode)
	}

	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		cur, probeErr := ProbeRunningInstance(ctx, configDir)
		if probeErr != nil || cur == nil {
			RemoveInstanceIfOwned(configDir, live.WakeupToken)
			return true, nil
		}
		if !sleepCtx(ctx, 40*time.Millisecond) {
			return false, ctx.Err()
		}
	}
	return false, fmt.Errorf("instance pid=%d host=%s did not exit within timeout", live.PID, safeHost)
}

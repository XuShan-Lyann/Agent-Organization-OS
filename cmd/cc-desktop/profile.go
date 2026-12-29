// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	profilesFileName         = "profiles.json"
	activeProfileFileName    = "active_profile.json"
	maxProfileListBytes      = 1 << 20
	maxLocalWorkspaceEntries = 200
)

var (
	validRefPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	validIDPattern  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

	forbiddenQueryParams = map[string]bool{
		"token":         true,
		"secret":        true,
		"cookie":        true,
		"password":      true,
		"authorization": true,
	}

	allowedWorkbenchPaths = map[string]bool{
		"/command-center":     true,
		"/command-center/app": true,
	}
)

// Profile holds non-secret desktop connection metadata only.
// Raw bearer tokens and session cookies are stored solely in SecretVault.
type Profile struct {
	ID                 string `json:"id"`
	Label              string `json:"label"`
	BaseURL            string `json:"baseUrl"`
	WorkspaceID        string `json:"workspaceId"`
	OrganizationID     string `json:"organizationId,omitempty"`
	Origin             string `json:"origin,omitempty"`
	AuthMode           string `json:"authMode"`
	CredentialRef      string `json:"credentialRef"`
	DeviceID           string `json:"deviceId"`
	DeviceLabel        string `json:"deviceLabel"`
	DefaultProjectID   string `json:"defaultProjectId,omitempty"`
	LocalWorkspaceRoot string `json:"localWorkspaceRoot,omitempty"`
	SSHTargetHint      string `json:"sshTargetHint,omitempty"`
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

// NormalizeBaseURL validates a Command Center base URL: non-loopback hosts must
// use HTTPS, and embedded credentials/query/fragments are always rejected.
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("baseUrl is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid baseUrl: %w", err)
	}
	if u.User != nil {
		return "", errors.New("baseUrl must not contain embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("baseUrl must not contain query parameters or fragments")
	}
	if u.Host == "" {
		return "", errors.New("baseUrl host is required")
	}
	switch u.Scheme {
	case "https":
		return strings.TrimRight(u.String(), "/"), nil
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("insecure baseUrl rejected for non-loopback host: %s", u.Hostname())
		}
		return strings.TrimRight(u.String(), "/"), nil
	default:
		return "", fmt.Errorf("unsupported baseUrl scheme: %s", u.Scheme)
	}
}

func normalizeOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("invalid origin: %q", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

func validateTextField(val, field string, maxLen int, required bool) (string, error) {
	if strings.ContainsAny(val, "\r\n\x00") {
		return "", fmt.Errorf("invalid control character in %s", field)
	}
	if strings.Contains(val, "ccpat_") {
		return "", fmt.Errorf("profile field %s must not contain plaintext token material", field)
	}
	trimmed := strings.TrimSpace(val)
	if required && trimmed == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if len([]rune(trimmed)) > maxLen {
		return "", fmt.Errorf("%s exceeds maximum length %d", field, maxLen)
	}
	return trimmed, nil
}

// ValidateProfile checks all invariants on a non-secret desktop Profile.
func ValidateProfile(p Profile) (Profile, error) {
	var err error
	if p.ID, err = validateTextField(p.ID, "id", 128, true); err != nil || !validIDPattern.MatchString(p.ID) {
		if err != nil {
			return Profile{}, err
		}
		return Profile{}, errors.New("invalid id")
	}
	if p.Label, err = validateTextField(p.Label, "label", 80, true); err != nil {
		return Profile{}, err
	}
	if p.BaseURL, err = NormalizeBaseURL(p.BaseURL); err != nil {
		return Profile{}, err
	}
	if p.WorkspaceID, err = validateTextField(p.WorkspaceID, "workspaceId", 128, true); err != nil || !validIDPattern.MatchString(p.WorkspaceID) {
		if err != nil {
			return Profile{}, err
		}
		return Profile{}, errors.New("invalid workspaceId")
	}
	if p.OrganizationID, err = validateTextField(p.OrganizationID, "organizationId", 128, false); err != nil {
		return Profile{}, err
	}
	if p.OrganizationID != "" && !validIDPattern.MatchString(p.OrganizationID) {
		return Profile{}, errors.New("invalid organizationId")
	}
	if p.Origin, err = normalizeOrigin(p.Origin); err != nil {
		return Profile{}, err
	}
	if p.AuthMode == "" {
		p.AuthMode = "bearer"
	}
	if p.AuthMode != "bearer" && p.AuthMode != "session" {
		return Profile{}, errors.New("authMode must be 'bearer' or 'session'")
	}
	if p.CredentialRef, err = validateTextField(p.CredentialRef, "credentialRef", 128, true); err != nil || !validRefPattern.MatchString(p.CredentialRef) {
		if err != nil {
			return Profile{}, err
		}
		return Profile{}, errors.New("invalid credentialRef")
	}
	if p.DeviceID, err = validateTextField(p.DeviceID, "deviceId", 128, true); err != nil || !validIDPattern.MatchString(p.DeviceID) {
		if err != nil {
			return Profile{}, err
		}
		return Profile{}, errors.New("invalid deviceId")
	}
	if p.DeviceLabel, err = validateTextField(p.DeviceLabel, "deviceLabel", 80, true); err != nil {
		return Profile{}, err
	}
	if p.DefaultProjectID, err = validateTextField(p.DefaultProjectID, "defaultProjectId", 128, false); err != nil {
		return Profile{}, err
	}
	if p.DefaultProjectID != "" && !validIDPattern.MatchString(p.DefaultProjectID) {
		return Profile{}, errors.New("invalid defaultProjectId")
	}
	if p.LocalWorkspaceRoot, err = validateTextField(p.LocalWorkspaceRoot, "localWorkspaceRoot", 512, false); err != nil {
		return Profile{}, err
	}
	if p.LocalWorkspaceRoot != "" && !filepath.IsAbs(p.LocalWorkspaceRoot) {
		return Profile{}, errors.New("localWorkspaceRoot must be an absolute path")
	}
	if p.SSHTargetHint, err = validateTextField(p.SSHTargetHint, "sshTargetHint", 128, false); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// DecodeStrictProfile decodes a single Profile rejecting unknown fields (such as raw tokens).
func DecodeStrictProfile(data []byte) (Profile, error) {
	if bytes.Contains(data, []byte("ccpat_")) {
		return Profile{}, errors.New("profile JSON must not contain plaintext token material")
	}
	var p Profile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Profile{}, fmt.Errorf("invalid profile JSON: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Profile{}, errors.New("unexpected trailing JSON data")
	}
	return ValidateProfile(p)
}

// ProfileStore persists validated non-secret profiles in a 0600 JSON file.
type ProfileStore struct {
	path string
}

func NewProfileStore(configDir string) *ProfileStore {
	return &ProfileStore{path: filepath.Join(configDir, profilesFileName)}
}

func (s *ProfileStore) Load() ([]Profile, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(data) > maxProfileListBytes {
		return nil, errors.New("profiles file exceeds size limit")
	}
	if bytes.Contains(data, []byte("ccpat_")) {
		return nil, errors.New("profiles file contains forbidden plaintext token material")
	}
	var raw []Profile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid profiles file: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("unexpected trailing data in profiles file")
	}
	seen := make(map[string]bool, len(raw))
	out := make([]Profile, 0, len(raw))
	for _, item := range raw {
		clean, err := ValidateProfile(item)
		if err != nil {
			return nil, err
		}
		if seen[clean.ID] {
			return nil, fmt.Errorf("duplicate profile id: %s", clean.ID)
		}
		seen[clean.ID] = true
		out = append(out, clean)
	}
	return out, nil
}

func (s *ProfileStore) Save(profiles []Profile) error {
	seen := make(map[string]bool, len(profiles))
	cleanList := make([]Profile, 0, len(profiles))
	for _, item := range profiles {
		clean, err := ValidateProfile(item)
		if err != nil {
			return err
		}
		if seen[clean.ID] {
			return fmt.Errorf("duplicate profile id: %s", clean.ID)
		}
		seen[clean.ID] = true
		cleanList = append(cleanList, clean)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(cleanList, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	return writeFileAtomic0600(s.path, payload)
}

func (s *ProfileStore) Upsert(p Profile) ([]Profile, error) {
	clean, err := ValidateProfile(p)
	if err != nil {
		return nil, err
	}
	existing, err := s.Load()
	if err != nil {
		return nil, err
	}
	updated := false
	for i := range existing {
		if existing[i].ID == clean.ID {
			existing[i] = clean
			updated = true
			break
		}
	}
	if !updated {
		existing = append(existing, clean)
	}
	if err := s.Save(existing); err != nil {
		return nil, err
	}
	return existing, nil
}

func (s *ProfileStore) activePath() string {
	return filepath.Join(filepath.Dir(s.path), activeProfileFileName)
}

func (s *ProfileStore) LoadActiveID() (string, error) {
	data, err := os.ReadFile(s.activePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	var state struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(state.ID)
	if trimmed != "" && !validIDPattern.MatchString(trimmed) {
		return "", errors.New("invalid active profile id")
	}
	return trimmed, nil
}

func (s *ProfileStore) SaveActiveID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		if err := os.Remove(s.activePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if !validIDPattern.MatchString(trimmed) {
		return errors.New("invalid active profile id")
	}
	raw, err := json.Marshal(struct {
		ID string `json:"id"`
	}{ID: trimmed})
	if err != nil {
		return err
	}
	return writeFileAtomic0600(s.activePath(), append(raw, '\n'))
}

func (s *ProfileStore) Delete(id string) (Profile, []Profile, bool, error) {
	trimmed := strings.TrimSpace(id)
	if !validIDPattern.MatchString(trimmed) {
		return Profile{}, nil, false, errors.New("invalid profile id")
	}
	existing, err := s.Load()
	if err != nil {
		return Profile{}, nil, false, err
	}
	var removed Profile
	found := false
	remaining := make([]Profile, 0, len(existing))
	for _, item := range existing {
		if item.ID == trimmed {
			removed = item
			found = true
			continue
		}
		remaining = append(remaining, item)
	}
	if !found {
		return Profile{}, existing, false, nil
	}
	if err := s.Save(remaining); err != nil {
		return Profile{}, nil, false, err
	}
	return removed, remaining, true, nil
}

func checkNoCredentialQueryParams(u *url.URL) error {
	for key := range u.Query() {
		if forbiddenQueryParams[strings.ToLower(key)] {
			return fmt.Errorf("workbench URL must not embed credential query parameter: %s", key)
		}
	}
	return nil
}

// ValidateWorkbenchNavigation resolves a delivery pointer path or URL to a
// strictly same-origin Command Center workbench URL without credential params.
func ValidateWorkbenchNavigation(baseURL, target string) (string, error) {
	normalizedBase, err := NormalizeBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	baseParsed, err := url.Parse(normalizedBase)
	if err != nil {
		return "", err
	}
	baseOrigin := baseParsed.Scheme + "://" + baseParsed.Host

	trimmed := strings.TrimSpace(target)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", errors.New("workbench navigation target is required")
	}
	if strings.HasPrefix(trimmed, "//") {
		return "", errors.New("protocol-relative navigation rejected")
	}

	var candidate *url.URL
	if strings.HasPrefix(trimmed, "/") {
		rel, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid navigation path: %w", err)
		}
		candidate = baseParsed.ResolveReference(rel)
		if candidate.Scheme+"://"+candidate.Host != baseOrigin {
			return "", errors.New("cross-origin navigation rejected")
		}
		if err := checkNoCredentialQueryParams(candidate); err != nil {
			return "", err
		}
		// Convert canonical /projects/{p}[/tasks/{t}] delivery pointers.
		parts := strings.Split(strings.TrimPrefix(candidate.Path, "/"), "/")
		if len(parts) == 4 && parts[0] == "projects" && parts[2] == "tasks" && validIDPattern.MatchString(parts[1]) && validIDPattern.MatchString(parts[3]) {
			wb := &url.URL{Scheme: baseParsed.Scheme, Host: baseParsed.Host, Path: "/command-center"}
			q := wb.Query()
			q.Set("project", parts[1])
			q.Set("task", parts[3])
			wb.RawQuery = q.Encode()
			return wb.String(), nil
		}
		if len(parts) == 2 && parts[0] == "projects" && validIDPattern.MatchString(parts[1]) {
			wb := &url.URL{Scheme: baseParsed.Scheme, Host: baseParsed.Host, Path: "/command-center"}
			q := wb.Query()
			q.Set("project", parts[1])
			wb.RawQuery = q.Encode()
			return wb.String(), nil
		}
	} else {
		candidate, err = url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid navigation URL: %w", err)
		}
		if candidate.Scheme != "http" && candidate.Scheme != "https" {
			return "", fmt.Errorf("disallowed navigation scheme: %s", candidate.Scheme)
		}
		if candidate.User != nil {
			return "", errors.New("workbench URL must not contain embedded credentials")
		}
		if candidate.Scheme+"://"+candidate.Host != baseOrigin {
			return "", errors.New("cross-origin navigation rejected")
		}
		if err := checkNoCredentialQueryParams(candidate); err != nil {
			return "", err
		}
	}

	if !allowedWorkbenchPaths[candidate.Path] {
		return "", fmt.Errorf("disallowed workbench path: %s", candidate.Path)
	}
	return candidate.String(), nil
}

// LocalEntry describes a directory item in the user's configured local workspace.
// File contents are never read by the desktop companion.
type LocalEntry struct {
	Name      string `json:"name"`
	IsDir     bool   `json:"is_dir"`
	Size      int64  `json:"size"`
	Protected bool   `json:"protected"`
}

func isProtectedFilename(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, ".env") || strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519") {
		return true
	}
	if strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".p12") || strings.HasSuffix(lower, ".pfx") {
		return true
	}
	return strings.Contains(lower, "secret") || strings.Contains(lower, "credential")
}

// ValidateLocalWorkspacePath verifies that rel stays inside the absolute root
// directory (including after resolving symlinks on existing paths).
func ValidateLocalWorkspacePath(root, rel string) (string, error) {
	trimmedRoot := strings.TrimSpace(root)
	if trimmedRoot == "" || strings.ContainsRune(trimmedRoot, 0) {
		return "", errors.New("local workspace root is required")
	}
	if !filepath.IsAbs(trimmedRoot) {
		return "", errors.New("local workspace root must be absolute")
	}
	if strings.ContainsRune(rel, 0) {
		return "", errors.New("relative path contains NUL byte")
	}
	cleanRel := strings.TrimSpace(rel)
	if cleanRel != "" && filepath.IsAbs(cleanRel) {
		return "", errors.New("relative path must not be absolute")
	}

	absRoot := filepath.Clean(trimmedRoot)
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	candidate := filepath.Clean(filepath.Join(realRoot, cleanRel))
	relCheck, err := filepath.Rel(realRoot, candidate)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", errors.New("path escapes local workspace root")
	}
	if realTarget, err := filepath.EvalSymlinks(candidate); err == nil {
		realRel, err := filepath.Rel(realRoot, realTarget)
		if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
			return "", errors.New("symlink escapes local workspace root")
		}
		return realTarget, nil
	}
	return candidate, nil
}

// ListLocalWorkspaceEntries performs a read-only metadata listing capped at 200 entries.
func ListLocalWorkspaceEntries(root, rel string) ([]LocalEntry, error) {
	target, err := ValidateLocalWorkspacePath(root, rel)
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	sort.Slice(dirEntries, func(i, j int) bool {
		return dirEntries[i].Name() < dirEntries[j].Name()
	})
	limit := len(dirEntries)
	if limit > maxLocalWorkspaceEntries {
		limit = maxLocalWorkspaceEntries
	}
	out := make([]LocalEntry, 0, limit)
	for _, entry := range dirEntries[:limit] {
		var size int64
		if !entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 {
			if info, infoErr := entry.Info(); infoErr == nil {
				size = info.Size()
			}
		}
		out = append(out, LocalEntry{
			Name:      entry.Name(),
			IsDir:     entry.IsDir(),
			Size:      size,
			Protected: isProtectedFilename(entry.Name()),
		})
	}
	return out, nil
}

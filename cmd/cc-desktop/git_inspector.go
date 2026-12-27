// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/the-open-agent/openagent/internal/commandcenter/gitdiagnostics"
)

const (
	gitCommandTimeout   = 5 * time.Second
	maxGitWorktreeBytes = 256 << 10
	maxGitStatusBytes   = 1 << 20
	maxGitDiffBytes     = 256 << 10
	maxUntrackedPreview = 64 << 10
)

// GitWorktreeItem represents one read-only entry from `git worktree list --porcelain`.
type GitWorktreeItem struct {
	Path      string `json:"path"`
	Head      string `json:"head,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Bare      bool   `json:"bare,omitempty"`
	Detached  bool   `json:"detached,omitempty"`
	Locked    bool   `json:"locked,omitempty"`
	IsCurrent bool   `json:"is_current"`
}

// GitFileChange is a strictly read-only file change parsed by gitdiagnostics.ParsePorcelainV1Z.
type GitFileChange struct {
	Status       string `json:"status"`
	Path         string `json:"path"`
	OriginalPath string `json:"original_path,omitempty"`
	Protected    bool   `json:"protected"`
	Staged       bool   `json:"staged"`
	Unstaged     bool   `json:"unstaged"`
	Untracked    bool   `json:"untracked"`
}

// LocalGitSnapshot describes local Git worktrees and working-tree status for the ADE inspector.
type LocalGitSnapshot struct {
	Configured          bool              `json:"configured"`
	Root                string            `json:"root,omitempty"`
	ActiveWorktree      string            `json:"active_worktree,omitempty"`
	IsGitRepo           bool              `json:"is_git_repo"`
	GitAvailable        bool              `json:"git_available"`
	Branch              string            `json:"branch,omitempty"`
	Head                string            `json:"head,omitempty"`
	Worktrees           []GitWorktreeItem `json:"worktrees"`
	Changes             []GitFileChange   `json:"changes"`
	DiagnosticAuthority string            `json:"diagnostic_authority"`
}

// LocalGitDiff carries a redacted, read-only unified diff (never content of protected files).
type LocalGitDiff struct {
	Worktree  string `json:"worktree"`
	Path      string `json:"path"`
	Protected bool   `json:"protected"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Staged    bool   `json:"staged"`
	Diff      string `json:"diff"`
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int64
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		l.truncated = true
		return len(p), nil
	}
	remain := l.limit - int64(l.buf.Len())
	if remain <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if int64(len(p)) > remain {
		_, _ = l.buf.Write(p[:remain])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func runReadOnlyGit(ctx context.Context, dir string, maxBytes int64, args ...string) ([]byte, bool, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, false, err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", dir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(cmdCtx, "git", fullArgs...)
	cmd.Env = append(os.Environ(),
		"GIT_OPTIONAL_LOCKS=0",
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
	)
	stdout := &limitedBuffer{limit: maxBytes}
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, stdout.truncated, err
		}
		return nil, stdout.truncated, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.buf.Bytes(), stdout.truncated, nil
}

func canonicalPath(p string) string {
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	return cleaned
}

func parseGitWorktrees(raw []byte) []GitWorktreeItem {
	var out []GitWorktreeItem
	var cur *GitWorktreeItem
	flush := func() {
		if cur != nil && cur.Path != "" {
			cur.Path = canonicalPath(cur.Path)
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &GitWorktreeItem{Path: strings.TrimPrefix(line, "worktree ")}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			branch := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(branch, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			cur.Detached = true
		case strings.HasPrefix(line, "locked"):
			cur.Locked = true
		}
	}
	flush()
	return out
}

func resolveAllowedWorktree(ctx context.Context, rootDir, requestedWorktree string) (string, []GitWorktreeItem, bool, bool, error) {
	realRoot, err := ValidateLocalWorkspacePath(rootDir, "")
	if err != nil {
		return "", nil, false, false, err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return realRoot, nil, false, false, nil
	}
	raw, _, err := runReadOnlyGit(ctx, realRoot, maxGitWorktreeBytes, "worktree", "list", "--porcelain")
	if err != nil {
		return realRoot, nil, true, false, nil
	}
	items := parseGitWorktrees(raw)
	if len(items) == 0 {
		items = []GitWorktreeItem{{Path: realRoot}}
	}

	activeWT := realRoot
	if req := strings.TrimSpace(requestedWorktree); req != "" {
		if !filepath.IsAbs(req) {
			return "", nil, true, true, errors.New("requested worktree path must be absolute")
		}
		cand := canonicalPath(req)
		matched := false
		for _, item := range items {
			if strings.EqualFold(item.Path, cand) || item.Path == cand {
				// Require exact case match on case-sensitive paths; on Windows drive/name casing can vary.
				if item.Path == cand || filepath.VolumeName(item.Path) != "" {
					activeWT = item.Path
					matched = true
					break
				}
			}
		}
		if !matched {
			return "", nil, true, true, errors.New("requested worktree is not linked to the configured repository")
		}
	} else {
		bestLen := -1
		for _, item := range items {
			rel, relErr := filepath.Rel(item.Path, realRoot)
			if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				if len(item.Path) > bestLen {
					bestLen = len(item.Path)
					activeWT = item.Path
				}
			}
		}
	}

	for i := range items {
		items[i].IsCurrent = items[i].Path == activeWT
	}
	return activeWT, items, true, true, nil
}

// InspectLocalGitWorkspace returns read-only worktrees, HEAD/branch info, and strict porcelain v1 -z changes.
func InspectLocalGitWorkspace(ctx context.Context, rootDir, requestedWorktree string, secrets ...string) (LocalGitSnapshot, error) {
	if strings.TrimSpace(rootDir) == "" {
		return LocalGitSnapshot{
			Configured:          false,
			Worktrees:           []GitWorktreeItem{},
			Changes:             []GitFileChange{},
			DiagnosticAuthority: gitdiagnostics.DiagnosticOnly,
		}, nil
	}
	activeWT, worktrees, gitAvail, isRepo, err := resolveAllowedWorktree(ctx, rootDir, requestedWorktree)
	if err != nil {
		return LocalGitSnapshot{}, err
	}
	snap := LocalGitSnapshot{
		Configured:          true,
		Root:                canonicalPath(rootDir),
		ActiveWorktree:      activeWT,
		GitAvailable:        gitAvail,
		IsGitRepo:           isRepo,
		Worktrees:           worktrees,
		Changes:             []GitFileChange{},
		DiagnosticAuthority: gitdiagnostics.DiagnosticOnly,
	}
	if !gitAvail || !isRepo {
		return snap, nil
	}
	if snap.Worktrees == nil {
		snap.Worktrees = []GitWorktreeItem{}
	}

	if branchRaw, _, bErr := runReadOnlyGit(ctx, activeWT, 4096, "rev-parse", "--abbrev-ref", "HEAD"); bErr == nil {
		snap.Branch = strings.TrimSpace(string(branchRaw))
	}
	if headRaw, _, hErr := runReadOnlyGit(ctx, activeWT, 4096, "rev-parse", "HEAD"); hErr == nil {
		snap.Head = strings.TrimSpace(string(headRaw))
	}

	statusRaw, truncated, err := runReadOnlyGit(ctx, activeWT, maxGitStatusBytes, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return LocalGitSnapshot{}, fmt.Errorf("read git status: %w", err)
	}
	if truncated {
		return LocalGitSnapshot{}, errors.New("git status output exceeded 1 MiB limit")
	}
	parsed, err := gitdiagnostics.ParsePorcelainV1Z(statusRaw)
	if err != nil {
		return LocalGitSnapshot{}, fmt.Errorf("parse git status: %w", err)
	}
	changes := make([]GitFileChange, 0, len(parsed))
	for _, ch := range parsed {
		prot := isProtectedFilename(filepath.Base(ch.Path))
		if ch.OriginalPath != "" && isProtectedFilename(filepath.Base(ch.OriginalPath)) {
			prot = true
		}
		untracked := ch.Status == "??"
		staged := !untracked && ch.Status[0] != ' '
		unstaged := !untracked && ch.Status[1] != ' '
		changes = append(changes, GitFileChange{
			Status:       ch.Status,
			Path:         RedactSensitivePatterns(ch.Path, secrets...),
			OriginalPath: RedactSensitivePatterns(ch.OriginalPath, secrets...),
			Protected:    prot,
			Staged:       staged,
			Unstaged:     unstaged,
			Untracked:    untracked,
		})
	}
	snap.Changes = changes
	return snap, nil
}

func isUntrackedGitFile(ctx context.Context, activeWT, slashRel string) (bool, error) {
	raw, _, err := runReadOnlyGit(ctx, activeWT, maxGitStatusBytes,
		"--literal-pathspecs", "status", "--porcelain=v1", "-z", "-uall", "--", slashRel)
	if err != nil {
		return false, err
	}
	parsed, err := gitdiagnostics.ParsePorcelainV1Z(raw)
	if err != nil {
		return false, err
	}
	for _, ch := range parsed {
		if ch.Status == "??" && ch.Path == slashRel {
			return true, nil
		}
	}
	return false, nil
}

// ReadLocalGitDiff returns a redacted, read-only unified diff for one file in an allowed worktree.
func ReadLocalGitDiff(ctx context.Context, rootDir, requestedWorktree, relPath string, staged bool, secrets ...string) (LocalGitDiff, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.ContainsRune(trimmed, 0) {
		return LocalGitDiff{}, errors.New("invalid relative file path")
	}
	slashRel := filepath.ToSlash(trimmed)
	if filepath.IsAbs(trimmed) || strings.HasPrefix(slashRel, "/") {
		return LocalGitDiff{}, errors.New("file path must be relative to the worktree")
	}
	if strings.TrimSpace(rootDir) == "" {
		return LocalGitDiff{}, errors.New("local workspace root is not configured")
	}

	activeWT, _, gitAvail, isRepo, err := resolveAllowedWorktree(ctx, rootDir, requestedWorktree)
	if err != nil {
		return LocalGitDiff{}, err
	}
	if !gitAvail || !isRepo {
		return LocalGitDiff{}, errors.New("local workspace is not a Git repository")
	}

	targetPath, err := ValidateLocalWorkspacePath(activeWT, filepath.FromSlash(slashRel))
	if err != nil {
		return LocalGitDiff{}, err
	}
	if isProtectedFilename(filepath.Base(slashRel)) || isProtectedFilename(filepath.Base(targetPath)) {
		return LocalGitDiff{
			Worktree:  activeWT,
			Path:      slashRel,
			Protected: true,
			Staged:    staged,
		}, nil
	}

	args := []string{"--literal-pathspecs", "-c", "core.quotepath=false", "diff"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--no-ext-diff", "--no-color", "--unified=3", "--", slashRel)
	raw, truncated, err := runReadOnlyGit(ctx, activeWT, maxGitDiffBytes, args...)
	if err != nil {
		return LocalGitDiff{}, fmt.Errorf("read git diff: %w", err)
	}

	result := LocalGitDiff{
		Worktree:  activeWT,
		Path:      slashRel,
		Staged:    staged,
		Truncated: truncated,
	}

	if len(bytes.TrimSpace(raw)) > 0 {
		if bytes.IndexByte(raw, 0) >= 0 {
			result.Binary = true
			return result, nil
		}
		result.Diff = RedactSensitivePatterns(string(raw), secrets...)
		return result, nil
	}

	// Untracked file preview (working tree only, verified against literal git status).
	if !staged {
		untracked, statusErr := isUntrackedGitFile(ctx, activeWT, slashRel)
		if statusErr != nil {
			return LocalGitDiff{}, fmt.Errorf("check git file status: %w", statusErr)
		}
		if untracked {
			info, statErr := os.Stat(targetPath)
			if statErr == nil && !info.IsDir() {
				f, openErr := os.Open(targetPath)
				if openErr == nil {
					defer f.Close()
					buf, readErr := io.ReadAll(io.LimitReader(f, maxUntrackedPreview+1))
					if readErr == nil {
						if int64(len(buf)) > maxUntrackedPreview {
							buf = buf[:maxUntrackedPreview]
							result.Truncated = true
						}
						if bytes.IndexByte(buf, 0) >= 0 {
							result.Binary = true
							return result, nil
						}
						normalized := strings.ReplaceAll(string(buf), "\r\n", "\n")
						lines := strings.Split(normalized, "\n")
						if len(lines) > 0 && lines[len(lines)-1] == "" {
							lines = lines[:len(lines)-1]
						}
						var b strings.Builder
						fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", slashRel, len(lines))
						for _, line := range lines {
							b.WriteByte('+')
							b.WriteString(line)
							b.WriteByte('\n')
						}
						result.Diff = RedactSensitivePatterns(b.String(), secrets...)
					}
				}
			}
		}
	}
	return result, nil
}

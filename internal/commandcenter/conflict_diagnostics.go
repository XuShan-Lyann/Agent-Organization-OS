// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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
//
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"bytes"
	"container/list"
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/the-open-agent/openagent/internal/commandcenter/gitdiagnostics"
)

// Stable read-only Git and file-scope conflict diagnostic codes.
const (
	ConflictUnknownTask                = "conflict-unknown-task"
	ConflictUnverifiedRepoIdentity     = "conflict-unverified-repo-identity"
	ConflictRepoIdentityMismatch       = "conflict-repo-identity-mismatch"
	ConflictInvalidCommitID            = "conflict-invalid-commit-id"
	ConflictInvalidGitStatus           = "conflict-invalid-git-status"
	ConflictInvalidPath                = "conflict-invalid-path"
	ConflictMergeUnmergedEntry         = "conflict-merge-unmerged-entry"
	ConflictUndeclaredFileModification = "conflict-undeclared-file-modification"
	ConflictUntrackedFilePresent       = "conflict-untracked-file-present"
	ConflictFileScopeOverlap           = "conflict-file-scope-overlap"
	ConflictBaseCommitDrift            = "conflict-base-commit-drift"
	ConflictStaleReviewCommit          = "conflict-stale-review-commit"
	ConflictUnverifiableReviewCommit   = "conflict-review-commit-unverifiable"
	DefaultRepoKeyCacheCapacity        = 512
)

// GitStatusRecord represents a single NUL-delimited record from
// `git status --porcelain=v1 -z`.
type GitStatusRecord struct {
	IndexStatus    byte   `json:"index_status"`
	WorktreeStatus byte   `json:"worktree_status"`
	XY             string `json:"xy"`
	Path           string `json:"path"`
	OriginPath     string `json:"origin_path,omitempty"`
}

// IsUntracked reports whether the record represents an untracked path ("??").
func (r GitStatusRecord) IsUntracked() bool {
	return r.XY == "??"
}

// IsIgnored reports whether the record represents an ignored path ("!!").
func (r GitStatusRecord) IsIgnored() bool {
	return r.XY == "!!"
}

// IsUnmerged reports whether the porcelain XY code indicates an unresolved
// merge conflict.
func (r GitStatusRecord) IsUnmerged() bool {
	switch r.XY {
	case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
		return true
	default:
		return false
	}
}

// ParsePorcelainV1Records parses NUL-delimited `git status --porcelain=v1 -z`
// output into structured records. Entries shorter than 4 bytes or malformed
// (byte 2 != ' ') are skipped; rename/copy entries ('R'/'C') consume
// the subsequent NUL-delimited origin path. This lenient helper must not be
// used to establish whether an observation is complete or clean. Conflict
// diagnosis uses the strict gitdiagnostics parser instead.
func ParsePorcelainV1Records(stdout []byte) []GitStatusRecord {
	if len(stdout) == 0 {
		return make([]GitStatusRecord, 0)
	}
	parts := bytes.Split(stdout, []byte{0})
	records := make([]GitStatusRecord, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 4 || entry[2] != ' ' {
			continue
		}
		x := entry[0]
		y := entry[1]
		rec := GitStatusRecord{
			IndexStatus:    x,
			WorktreeStatus: y,
			XY:             string(entry[:2]),
			Path:           string(entry[3:]),
		}
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(parts) {
				i++
				if len(parts[i]) > 0 {
					rec.OriginPath = string(parts[i])
				}
			}
		}
		records = append(records, rec)
	}
	return records
}

// IsFullGitObjectID reports whether ref is strictly a full 40-character SHA-1
// or 64-character SHA-256 hexadecimal Git object ID. Short hashes, branch
// names, ref suffixes, whitespace and the zero sentinel are rejected. It does
// not verify the existence or type of that object.
func IsFullGitObjectID(ref string) bool {
	_, err := gitdiagnostics.NormalizeObjectID(ref)
	return err == nil
}

// NormalizeFullGitObjectID validates and lowercases a full Git commit object ID.
func NormalizeFullGitObjectID(ref string) (string, bool) {
	id, err := gitdiagnostics.NormalizeObjectID(ref)
	return id, err == nil
}

// CanonicalRepoIdentity distinguishes a verified Git common-dir repository key
// from an unverified caller-path fallback, with explicit local vs WSL
// namespace isolation.
type CanonicalRepoIdentity struct {
	Verified     bool   `json:"verified"`
	Namespace    string `json:"namespace,omitempty"`
	CommonDir    string `json:"common_dir,omitempty"`
	CanonicalKey string `json:"canonical_key,omitempty"`
	FallbackPath string `json:"fallback_path,omitempty"`
}

// ReadGitCommonDir parses the stdout of
// `git rev-parse --path-format=absolute --git-common-dir` and normalizes it
// into a CanonicalRepoIdentity. It selects the last non-empty line that is not
// "-". When stdout yields no valid common dir, Verified is false and
// FallbackPath preserves the caller path without fabricating a verified key.
func ReadGitCommonDir(stdout string, repoPath string) CanonicalRepoIdentity {
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	rawDir := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "-" {
			continue
		}
		rawDir = trimmed
	}
	if rawDir == "" {
		return CanonicalRepoIdentity{
			Verified:     false,
			FallbackPath: strings.TrimSpace(repoPath),
		}
	}

	resolved := resolveCommonDir(rawDir, strings.TrimSpace(repoPath))
	ns, normPath := canonicalizeHostPath(resolved)
	return CanonicalRepoIdentity{
		Verified:     true,
		Namespace:    ns,
		CommonDir:    normPath,
		CanonicalKey: ns + ":" + normPath,
	}
}

func resolveCommonDir(rawDir, repoPath string) string {
	if isAbsoluteOrUNCPath(rawDir) || repoPath == "" {
		return rawDir
	}
	sep := "/"
	if strings.Contains(repoPath, `\`) && !strings.Contains(repoPath, "/") {
		sep = `\`
	}
	return strings.TrimRight(repoPath, `/\`) + sep + rawDir
}

func isAbsoluteOrUNCPath(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return true
	}
	return false
}

func canonicalizeHostPath(raw string) (string, string) {
	slash := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	lower := strings.ToLower(slash)

	for _, prefix := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(lower, prefix) {
			rest := slash[len(prefix):]
			idx := strings.IndexByte(rest, '/')
			var distro, inner string
			if idx < 0 {
				distro = strings.ToLower(rest)
				inner = "/"
			} else {
				distro = strings.ToLower(rest[:idx])
				inner = path.Clean("/" + rest[idx+1:])
			}
			return "wsl:" + distro, inner
		}
	}

	if len(slash) >= 2 && ((slash[0] >= 'a' && slash[0] <= 'z') || (slash[0] >= 'A' && slash[0] <= 'Z')) && slash[1] == ':' {
		drive := strings.ToLower(slash[:2])
		tail := slash[2:]
		if tail == "" {
			tail = "/"
		}
		cleaned := path.Clean("/" + strings.TrimLeft(tail, "/"))
		return "local", drive + strings.ToLower(cleaned)
	}

	return "local", path.Clean(slash)
}

// RepoKeyCache is a bounded concurrency-safe LRU cache for verified
// CanonicalRepoIdentity lookups. Unverified or cancelled lookups are never
// cached.
type RepoKeyCache struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	entries  map[string]*list.Element
}

type repoKeyCacheEntry struct {
	lookupKey string
	identity  CanonicalRepoIdentity
}

// NewRepoKeyCache creates a bounded LRU cache (defaults to 512 entries).
func NewRepoKeyCache(capacity int) *RepoKeyCache {
	if capacity <= 0 {
		capacity = DefaultRepoKeyCacheCapacity
	}
	return &RepoKeyCache{
		capacity: capacity,
		order:    list.New(),
		entries:  make(map[string]*list.Element, capacity),
	}
}

// Get retrieves a cached verified identity and promotes it as most recently used.
func (c *RepoKeyCache) Get(lookupKey string) (CanonicalRepoIdentity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[lookupKey]
	if !ok {
		return CanonicalRepoIdentity{}, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(repoKeyCacheEntry).identity, true
}

// Put stores a verified repository identity unless ctx is cancelled or the
// identity is unverified. Returns true if the value was cached.
func (c *RepoKeyCache) Put(ctx context.Context, lookupKey string, id CanonicalRepoIdentity) bool {
	if lookupKey == "" || !id.Verified || id.CanonicalKey == "" {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[lookupKey]; ok {
		elem.Value = repoKeyCacheEntry{lookupKey: lookupKey, identity: id}
		c.order.MoveToFront(elem)
		return true
	}
	if c.order.Len() >= c.capacity {
		oldest := c.order.Back()
		if oldest != nil {
			c.order.Remove(oldest)
			delete(c.entries, oldest.Value.(repoKeyCacheEntry).lookupKey)
		}
	}
	elem := c.order.PushFront(repoKeyCacheEntry{lookupKey: lookupKey, identity: id})
	c.entries[lookupKey] = elem
	return true
}

// Len returns the current number of cached verified repository identities.
func (c *RepoKeyCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// TaskWorkspaceSnapshot captures the read-only Git and declared file-scope
// state associated with one task.
type TaskWorkspaceSnapshot struct {
	TaskID            string                `json:"task_id"`
	Active            bool                  `json:"active"`
	RepoIdentity      CanonicalRepoIdentity `json:"repo_identity"`
	BaseCommit        string                `json:"base_commit"`
	HeadCommit        string                `json:"head_commit,omitempty"`
	ReviewBoundCommit string                `json:"review_bound_commit,omitempty"`
	DeclaredPaths     []string              `json:"declared_paths,omitempty"`
	PorcelainV1       []byte                `json:"porcelain_v1,omitzero"` // nil is unavailable; non-nil empty is an observation.
}

// ConflictDiagnosticInput configures pure offline file-scope and Git version
// conflict diagnosis.
type ConflictDiagnosticInput struct {
	Snapshots             []TaskWorkspaceSnapshot `json:"snapshots"`
	RequireCleanUntracked bool                    `json:"require_clean_untracked,omitempty"`
}

// ConflictFinding is a single deterministic read-only conflict finding.
type ConflictFinding struct {
	Code        string `json:"code"`
	TaskID      string `json:"task_id,omitempty"`
	OtherTaskID string `json:"other_task_id,omitempty"`
	Path        string `json:"path,omitempty"`
	Message     string `json:"message"`
}

// PathOverlap lists a normalized path touched or declared by multiple active tasks.
type PathOverlap struct {
	Path    string   `json:"path"`
	TaskIDs []string `json:"task_ids"`
}

// ConflictDiagnosticReport summarizes read-only Git, file-scope, and stale
// review conflict findings without modifying any task graph or store state.
type ConflictDiagnosticReport struct {
	Clean            bool              `json:"clean"` // No findings in supplied observations, not authorization or merge safety.
	SideEffects      bool              `json:"side_effects"`
	Authority        string            `json:"authority"`
	OverlappingPaths []PathOverlap     `json:"overlapping_paths"`
	StaleReviewTasks []string          `json:"stale_review_tasks,omitempty"`
	Findings         []ConflictFinding `json:"findings"`
}

// DiagnoseWorkspaceConflicts performs pure read-only diagnostics over task
// repository identities, full commit IDs, porcelain v1 dirty/unmerged records,
// declared file scopes, concurrent file overlaps, base-commit drift, and stale
// review commit bindings.
func DiagnoseWorkspaceConflicts(in ConflictDiagnosticInput) ConflictDiagnosticReport {
	report := ConflictDiagnosticReport{
		SideEffects:      false,
		Authority:        DiagnosticAuthorityNonAuthoritative,
		OverlappingPaths: make([]PathOverlap, 0),
		Findings:         make([]ConflictFinding, 0),
	}

	type analyzedSnapshot struct {
		snap          TaskWorkspaceSnapshot
		normBase      string
		normHead      string
		declaredExact map[string]bool
		declaredDirs  []string
		effective     []string // exact files + directory scopes ("dir/")
	}

	analyzed := make([]analyzedSnapshot, 0, len(in.Snapshots))
	var firstVerifiedKey string
	var firstVerifiedTask string

	for _, snap := range in.Snapshots {
		item := analyzedSnapshot{
			snap:          snap,
			declaredExact: make(map[string]bool),
		}

		if !snap.RepoIdentity.Verified || snap.RepoIdentity.CanonicalKey == "" {
			report.Findings = append(report.Findings, ConflictFinding{
				Code:    ConflictUnverifiedRepoIdentity,
				TaskID:  snap.TaskID,
				Message: fmt.Sprintf("task %s repository identity is unverified (caller path fallback cannot substitute for git-common-dir)", snap.TaskID),
			})
		} else if firstVerifiedKey == "" {
			firstVerifiedKey = snap.RepoIdentity.CanonicalKey
			firstVerifiedTask = snap.TaskID
		} else if snap.RepoIdentity.CanonicalKey != firstVerifiedKey {
			report.Findings = append(report.Findings, ConflictFinding{
				Code:        ConflictRepoIdentityMismatch,
				TaskID:      snap.TaskID,
				OtherTaskID: firstVerifiedTask,
				Message:     fmt.Sprintf("task %s canonical repo key %q differs from task %s key %q", snap.TaskID, snap.RepoIdentity.CanonicalKey, firstVerifiedTask, firstVerifiedKey),
			})
		}

		if normBase, ok := NormalizeFullGitObjectID(snap.BaseCommit); !ok {
			report.Findings = append(report.Findings, ConflictFinding{
				Code:    ConflictInvalidCommitID,
				TaskID:  snap.TaskID,
				Message: fmt.Sprintf("task %s base_commit %q must be a full 40- or 64-character hex commit ID", snap.TaskID, snap.BaseCommit),
			})
		} else {
			item.normBase = normBase
		}

		if snap.HeadCommit != "" {
			if normHead, ok := NormalizeFullGitObjectID(snap.HeadCommit); !ok {
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictInvalidCommitID,
					TaskID:  snap.TaskID,
					Message: fmt.Sprintf("task %s head_commit %q must be a full 40- or 64-character hex commit ID", snap.TaskID, snap.HeadCommit),
				})
			} else {
				item.normHead = normHead
			}
		}

		if snap.ReviewBoundCommit != "" {
			normReview, ok := NormalizeFullGitObjectID(snap.ReviewBoundCommit)
			if !ok {
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictInvalidCommitID,
					TaskID:  snap.TaskID,
					Message: fmt.Sprintf("task %s review_bound_commit %q must be a full 40- or 64-character hex commit ID", snap.TaskID, snap.ReviewBoundCommit),
				})
			} else if item.normHead == "" {
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictUnverifiableReviewCommit,
					TaskID:  snap.TaskID,
					Message: fmt.Sprintf("task %s review commit cannot be compared without a valid current head_commit", snap.TaskID),
				})
			} else if len(normReview) != len(item.normHead) {
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictUnverifiableReviewCommit,
					TaskID:  snap.TaskID,
					Message: fmt.Sprintf("task %s review and head commits use different object formats; their versions cannot be compared", snap.TaskID),
				})
			} else if normReview != item.normHead {
				report.StaleReviewTasks = append(report.StaleReviewTasks, snap.TaskID)
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictStaleReviewCommit,
					TaskID:  snap.TaskID,
					Message: fmt.Sprintf("task %s review is bound to stale commit %s while head commit is %s", snap.TaskID, normReview, item.normHead),
				})
			}
		}

		effectiveSet := make(map[string]bool)
		for _, rawPath := range snap.DeclaredPaths {
			norm, isDir, ok := normalizeScopePath(rawPath)
			if !ok {
				report.Findings = append(report.Findings, ConflictFinding{
					Code:    ConflictInvalidPath,
					TaskID:  snap.TaskID,
					Path:    rawPath,
					Message: fmt.Sprintf("task %s declared path %q is invalid or escapes repository root", snap.TaskID, rawPath),
				})
				continue
			}
			if isDir {
				item.declaredDirs = append(item.declaredDirs, norm)
				effectiveSet[norm] = true
			} else {
				item.declaredExact[norm] = true
				effectiveSet[norm] = true
			}
		}

		hasDeclaredScope := len(item.declaredExact) > 0 || len(item.declaredDirs) > 0
		changes, statusErr := gitdiagnostics.ParsePorcelainV1Z(snap.PorcelainV1)
		if snap.PorcelainV1 == nil {
			statusErr = fmt.Errorf("Git status observation is unavailable")
		}
		if statusErr != nil {
			report.Findings = append(report.Findings, ConflictFinding{
				Code:    ConflictInvalidGitStatus,
				TaskID:  snap.TaskID,
				Message: statusErr.Error(),
			})
			changes = nil
		}
		for _, change := range changes {
			rec := GitStatusRecord{
				IndexStatus: change.Status[0], WorktreeStatus: change.Status[1],
				XY: change.Status, Path: change.Path, OriginPath: change.OriginalPath,
			}
			if rec.IsIgnored() {
				continue
			}
			touched := []string{rec.Path}
			if rec.OriginPath != "" {
				touched = append(touched, rec.OriginPath)
			}
			for _, raw := range touched {
				norm, _, ok := normalizeScopePath(raw)
				if !ok {
					report.Findings = append(report.Findings, ConflictFinding{
						Code:    ConflictInvalidPath,
						TaskID:  snap.TaskID,
						Path:    raw,
						Message: fmt.Sprintf("task %s porcelain path %q is invalid or escapes repository root", snap.TaskID, raw),
					})
					continue
				}
				if rec.IsUnmerged() {
					report.Findings = append(report.Findings, ConflictFinding{
						Code:    ConflictMergeUnmergedEntry,
						TaskID:  snap.TaskID,
						Path:    norm,
						Message: fmt.Sprintf("task %s has unmerged git conflict entry (%s) at %s", snap.TaskID, rec.XY, norm),
					})
				}
				if rec.IsUntracked() {
					if in.RequireCleanUntracked || (hasDeclaredScope && !pathWithinScope(norm, item.declaredExact, item.declaredDirs)) {
						report.Findings = append(report.Findings, ConflictFinding{
							Code:    ConflictUntrackedFilePresent,
							TaskID:  snap.TaskID,
							Path:    norm,
							Message: fmt.Sprintf("task %s has untracked file %s outside clean scope", snap.TaskID, norm),
						})
					}
				} else if hasDeclaredScope && !pathWithinScope(norm, item.declaredExact, item.declaredDirs) {
					report.Findings = append(report.Findings, ConflictFinding{
						Code:    ConflictUndeclaredFileModification,
						TaskID:  snap.TaskID,
						Path:    norm,
						Message: fmt.Sprintf("task %s modified undeclared path %s (%s)", snap.TaskID, norm, rec.XY),
					})
				}
				effectiveSet[norm] = true
			}
		}

		for p := range effectiveSet {
			item.effective = append(item.effective, p)
		}
		sort.Strings(item.effective)
		analyzed = append(analyzed, item)
	}

	// Cross-task overlap & base-commit drift across concurrent active tasks.
	overlapTasks := make(map[string]map[string]bool)
	driftReported := make(map[string]bool)

	for i := 0; i < len(analyzed); i++ {
		if !analyzed[i].snap.Active {
			continue
		}
		for j := i + 1; j < len(analyzed); j++ {
			if !analyzed[j].snap.Active {
				continue
			}
			a, b := analyzed[i], analyzed[j]
			overlaps := overlappingScopes(a.effective, b.effective)
			if len(overlaps) == 0 {
				continue
			}
			for _, ov := range overlaps {
				if overlapTasks[ov] == nil {
					overlapTasks[ov] = make(map[string]bool)
				}
				overlapTasks[ov][a.snap.TaskID] = true
				overlapTasks[ov][b.snap.TaskID] = true
				report.Findings = append(report.Findings, ConflictFinding{
					Code:        ConflictFileScopeOverlap,
					TaskID:      a.snap.TaskID,
					OtherTaskID: b.snap.TaskID,
					Path:        ov,
					Message:     fmt.Sprintf("active tasks %s and %s have overlapping file scope at %s", a.snap.TaskID, b.snap.TaskID, ov),
				})
			}
			if a.normBase != "" && b.normBase != "" && a.normBase != b.normBase {
				pairKey := a.snap.TaskID + "\x00" + b.snap.TaskID
				if !driftReported[pairKey] {
					driftReported[pairKey] = true
					report.Findings = append(report.Findings, ConflictFinding{
						Code:        ConflictBaseCommitDrift,
						TaskID:      a.snap.TaskID,
						OtherTaskID: b.snap.TaskID,
						Path:        overlaps[0],
						Message:     fmt.Sprintf("overlapping active tasks %s (base %s) and %s (base %s) diverge on base commit", a.snap.TaskID, a.normBase, b.snap.TaskID, b.normBase),
					})
				}
			}
		}
	}

	ovPaths := make([]string, 0, len(overlapTasks))
	for p := range overlapTasks {
		ovPaths = append(ovPaths, p)
	}
	sort.Strings(ovPaths)
	for _, p := range ovPaths {
		ids := make([]string, 0, len(overlapTasks[p]))
		for id := range overlapTasks[p] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		report.OverlappingPaths = append(report.OverlappingPaths, PathOverlap{
			Path:    p,
			TaskIDs: ids,
		})
	}

	report.StaleReviewTasks = uniqueSortedStrings(report.StaleReviewTasks)
	report.Clean = len(report.Findings) == 0
	return report
}

func normalizeScopePath(raw string) (string, bool, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, false
	}
	replaced := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if replaced == "" || strings.HasPrefix(replaced, "/") {
		return "", false, false
	}
	if len(replaced) >= 2 && ((replaced[0] >= 'a' && replaced[0] <= 'z') || (replaced[0] >= 'A' && replaced[0] <= 'Z')) && replaced[1] == ':' {
		return "", false, false
	}
	isDir := strings.HasSuffix(replaced, "/")
	cleaned := path.Clean(replaced)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false, false
	}
	if isDir {
		return cleaned + "/", true, true
	}
	return cleaned, false, true
}

func pathWithinScope(target string, exact map[string]bool, dirs []string) bool {
	if exact[target] {
		return true
	}
	for _, dir := range dirs {
		if strings.HasPrefix(target, dir) {
			return true
		}
	}
	return false
}

func overlappingScopes(a, b []string) []string {
	seen := make(map[string]bool)
	for _, pa := range a {
		for _, pb := range b {
			if ov, ok := scopeIntersection(pa, pb); ok {
				seen[ov] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func scopeIntersection(a, b string) (string, bool) {
	if a == b {
		return a, true
	}
	aDir := strings.HasSuffix(a, "/")
	bDir := strings.HasSuffix(b, "/")
	if aDir && strings.HasPrefix(b, a) {
		return b, true
	}
	if bDir && strings.HasPrefix(a, b) {
		return a, true
	}
	return "", false
}

func uniqueSortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

// ProjectConflictDiagnosticRequest configures Store-backed read-only conflict
// diagnosis for a project's live task graph and objective evidence.
type ProjectConflictDiagnosticRequest struct {
	Snapshots             []TaskWorkspaceSnapshot `json:"snapshots"`
	RequireCleanUntracked bool                    `json:"require_clean_untracked,omitempty"`
}

func isActiveConflictState(state State) bool {
	switch state {
	case Claimed, Running, AwaitingReview, Handoff, CancelRequested:
		return true
	default:
		return false
	}
}

// DiagnoseProjectConflicts performs strictly read-only conflict diagnosis
// against a project's live TaskGraph and TaskFacts. It inherits Human read
// authorization, performs zero DB/event/file mutations, executes no external
// commands, and never alters task states or DAG edges.
func (s *Store) DiagnoseProjectConflicts(ctx context.Context, p Principal, project string, req ProjectConflictDiagnosticRequest) (ConflictDiagnosticReport, error) {
	graph, err := s.TaskGraph(ctx, p, project)
	if err != nil {
		return ConflictDiagnosticReport{}, err
	}

	taskMap := make(map[string]Task, len(graph.Tasks))
	for _, task := range graph.Tasks {
		taskMap[task.ID] = task
	}

	enriched := make([]TaskWorkspaceSnapshot, 0, len(req.Snapshots))
	var extraFindings []ConflictFinding
	var staleReviewTasks []string

	for _, snap := range req.Snapshots {
		task, exists := taskMap[snap.TaskID]
		if !exists {
			extraFindings = append(extraFindings, ConflictFinding{
				Code:    ConflictUnknownTask,
				TaskID:  snap.TaskID,
				Message: fmt.Sprintf("task %s does not exist in project %s", snap.TaskID, project),
			})
			continue
		}
		snap.Active = isActiveConflictState(task.State)
		enriched = append(enriched, snap)

		if task.ArtifactVersion > 0 {
			facts, err := s.TaskFacts(ctx, p, project, task.ID)
			if err != nil {
				return ConflictDiagnosticReport{}, err
			}
			for _, rev := range facts.ObjectiveEvidence.Reviews {
				if rev.ArtifactVersion != task.ArtifactVersion || rev.ArtifactHash != task.ArtifactHash {
					staleReviewTasks = append(staleReviewTasks, task.ID)
					extraFindings = append(extraFindings, ConflictFinding{
						Code:    FindingStaleReviewBinding,
						TaskID:  task.ID,
						Message: fmt.Sprintf("task %s has stale review bound to artifact version %d hash %q against current version %d hash %q", task.ID, rev.ArtifactVersion, rev.ArtifactHash, task.ArtifactVersion, task.ArtifactHash),
					})
					break
				}
			}
		}
	}

	report := DiagnoseWorkspaceConflicts(ConflictDiagnosticInput{
		Snapshots:             enriched,
		RequireCleanUntracked: req.RequireCleanUntracked,
	})
	report.Findings = append(report.Findings, extraFindings...)
	report.StaleReviewTasks = uniqueSortedStrings(append(report.StaleReviewTasks, staleReviewTasks...))
	report.SideEffects = false
	report.Authority = DiagnosticAuthorityNonAuthoritative
	report.Clean = len(report.Findings) == 0
	return report, nil
}

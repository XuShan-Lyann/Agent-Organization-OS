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
	"context"
	"strings"
	"testing"
)

func TestParsePorcelainV1RecordsHandlesRenamesCopiesUnmergedAndMalformed(t *testing.T) {
	// Include malformed short entry ("ab"), normal modify, rename with origin,
	// copy with origin, unmerged conflict, and untracked file.
	raw := []byte("ab\x00 M internal/commandcenter/store.go\x00R  internal/new.go\x00internal/old.go\x00C  docs/copy.md\x00docs/src.md\x00UU conflict.go\x00?? scratch.txt\x00")
	records := ParsePorcelainV1Records(raw)
	if len(records) != 5 {
		t.Fatalf("len(records) = %d, want 5: %+v", len(records), records)
	}
	if records[0].XY != " M" || records[0].Path != "internal/commandcenter/store.go" || records[0].OriginPath != "" {
		t.Fatalf("records[0] = %+v", records[0])
	}
	if records[1].XY != "R " || records[1].Path != "internal/new.go" || records[1].OriginPath != "internal/old.go" {
		t.Fatalf("records[1] = %+v", records[1])
	}
	if records[2].XY != "C " || records[2].Path != "docs/copy.md" || records[2].OriginPath != "docs/src.md" {
		t.Fatalf("records[2] = %+v", records[2])
	}
	if !records[3].IsUnmerged() || records[3].Path != "conflict.go" {
		t.Fatalf("records[3] = %+v, want unmerged", records[3])
	}
	if !records[4].IsUntracked() || records[4].Path != "scratch.txt" {
		t.Fatalf("records[4] = %+v, want untracked", records[4])
	}
}

func TestReadGitCommonDirNamespacesAndUnverifiedFallback(t *testing.T) {
	// Uses last non-empty, non-"-" line; distinguishes local Windows vs WSL namespaces.
	winID := ReadGitCommonDir("-\n\nC:\\Repo\\Project\\.git\r\n", `C:\Repo\Project`)
	if !winID.Verified || winID.Namespace != "local" || winID.CanonicalKey != "local:c:/repo/project/.git" {
		t.Fatalf("winID = %+v", winID)
	}
	wslID := ReadGitCommonDir(`\\wsl.localhost\Ubuntu\home\dev\Repo\.git`+"\n", "")
	if !wslID.Verified || wslID.Namespace != "wsl:ubuntu" || wslID.CanonicalKey != "wsl:ubuntu:/home/dev/Repo/.git" {
		t.Fatalf("wslID = %+v", wslID)
	}
	if winID.CanonicalKey == wslID.CanonicalKey {
		t.Fatalf("expected distinct canonical keys across local and WSL namespaces")
	}

	// Relative common dir resolves against repoPath.
	relID := ReadGitCommonDir(".git\n", "/srv/openagent")
	if !relID.Verified || relID.CanonicalKey != "local:/srv/openagent/.git" {
		t.Fatalf("relID = %+v", relID)
	}

	// Empty or "-" output must never fabricate a verified identity.
	fallback := ReadGitCommonDir("  \n-\n", "/srv/unverified")
	if fallback.Verified || fallback.CanonicalKey != "" || fallback.FallbackPath != "/srv/unverified" {
		t.Fatalf("fallback = %+v", fallback)
	}

	// LRU cache skips unverified or cancelled entries and enforces capacity.
	cache := NewRepoKeyCache(2)
	if cache.Put(ctx, "fallback", fallback) {
		t.Fatalf("cache stored unverified identity")
	}
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if cache.Put(cancelledCtx, "cancelled", winID) {
		t.Fatalf("cache stored cancelled lookup")
	}
	if !cache.Put(ctx, "k1", winID) || !cache.Put(ctx, "k2", wslID) {
		t.Fatalf("cache failed to store verified identities")
	}
	if _, ok := cache.Get("k1"); !ok {
		t.Fatalf("expected k1 hit")
	}
	if !cache.Put(ctx, "k3", relID) {
		t.Fatalf("cache failed to store k3")
	}
	if cache.Len() != 2 {
		t.Fatalf("cache.Len() = %d, want 2", cache.Len())
	}
	if _, ok := cache.Get("k2"); ok {
		t.Fatalf("expected k2 to be evicted as LRU")
	}
}

func TestIsFullGitObjectID(t *testing.T) {
	sha1 := strings.Repeat("a1b2c3d4", 5)   // 40 chars
	sha256 := strings.Repeat("0f1e2d3c", 8) // 64 chars
	if !IsFullGitObjectID(sha1) || !IsFullGitObjectID(strings.ToUpper(sha1)) {
		t.Fatalf("expected valid 40-char SHA-1")
	}
	if !IsFullGitObjectID(sha256) {
		t.Fatalf("expected valid 64-char SHA-256")
	}
	for _, bad := range []string{"", "deadbeef", "HEAD", "refs/heads/main", sha1 + "0", sha1[:39] + "g", " " + sha1} {
		if IsFullGitObjectID(bad) {
			t.Fatalf("IsFullGitObjectID(%q) = true, want false", bad)
		}
	}
}

func TestDiagnoseWorkspaceConflictsDetectsOverlapDriftDirtyTreeAndStaleReview(t *testing.T) {
	repo := ReadGitCommonDir("/srv/openagent/.git\n", "/srv/openagent")
	otherRepo := ReadGitCommonDir(`\\wsl.localhost\Ubuntu\srv\openagent\.git`+"\n", "")
	baseA := strings.Repeat("a", 40)
	baseB := strings.Repeat("b", 40)
	headA := strings.Repeat("c", 40)
	staleReviewCommit := strings.Repeat("d", 40)

	clean := DiagnoseWorkspaceConflicts(ConflictDiagnosticInput{
		Snapshots: []TaskWorkspaceSnapshot{
			{
				TaskID:            "task-1",
				Active:            true,
				RepoIdentity:      repo,
				BaseCommit:        baseA,
				HeadCommit:        headA,
				ReviewBoundCommit: headA,
				DeclaredPaths:     []string{"internal/teamtemplate/"},
				PorcelainV1:       []byte(" M internal/teamtemplate/contracts.go\x00"),
			},
			{
				TaskID:        "task-2",
				Active:        true,
				RepoIdentity:  repo,
				BaseCommit:    baseA,
				DeclaredPaths: []string{"docs/testing.md"},
				PorcelainV1:   []byte(" M docs/testing.md\x00"),
			},
		},
		RequireCleanUntracked: true,
	})
	if !clean.Clean || clean.SideEffects || clean.Authority != DiagnosticAuthorityNonAuthoritative || len(clean.Findings) != 0 {
		t.Fatalf("clean report = %+v", clean)
	}

	dirty := DiagnoseWorkspaceConflicts(ConflictDiagnosticInput{
		Snapshots: []TaskWorkspaceSnapshot{
			{
				TaskID:            "task-1",
				Active:            true,
				RepoIdentity:      repo,
				BaseCommit:        baseA,
				HeadCommit:        headA,
				ReviewBoundCommit: staleReviewCommit,
				DeclaredPaths:     []string{"internal/commandcenter/"},
				// Rename touches origin path shared with task-2, plus undeclared file, unmerged file, and untracked file.
				PorcelainV1: []byte("R  internal/commandcenter/new.go\x00internal/commandcenter/shared.go\x00 M README.md\x00UU internal/commandcenter/conflict.go\x00?? temp.log\x00"),
			},
			{
				TaskID:        "task-2",
				Active:        true,
				RepoIdentity:  otherRepo,
				BaseCommit:    baseB,
				DeclaredPaths: []string{"internal/commandcenter/shared.go", "../escape.txt"},
			},
			{
				TaskID:       "task-3",
				Active:       false,
				RepoIdentity: ReadGitCommonDir("-\n", "/fallback"),
				BaseCommit:   "shortsha",
			},
		},
		RequireCleanUntracked: true,
	})
	if dirty.Clean || dirty.SideEffects {
		t.Fatalf("dirty report unexpectedly clean: %+v", dirty)
	}
	codes := make(map[string]bool, len(dirty.Findings))
	for _, f := range dirty.Findings {
		codes[f.Code] = true
	}
	for _, want := range []string{
		ConflictFileScopeOverlap,
		ConflictBaseCommitDrift,
		ConflictRepoIdentityMismatch,
		ConflictUnverifiedRepoIdentity,
		ConflictInvalidCommitID,
		ConflictInvalidPath,
		ConflictMergeUnmergedEntry,
		ConflictUndeclaredFileModification,
		ConflictUntrackedFilePresent,
		ConflictStaleReviewCommit,
	} {
		if !codes[want] {
			t.Fatalf("missing conflict code %q in findings %+v", want, dirty.Findings)
		}
	}
	if len(dirty.OverlappingPaths) != 1 || dirty.OverlappingPaths[0].Path != "internal/commandcenter/shared.go" {
		t.Fatalf("OverlappingPaths = %+v", dirty.OverlappingPaths)
	}
	if len(dirty.StaleReviewTasks) != 1 || dirty.StaleReviewTasks[0] != "task-1" {
		t.Fatalf("StaleReviewTasks = %+v", dirty.StaleReviewTasks)
	}
}

func TestDiagnoseWorkspaceConflictsReviewRequiresComparableHead(t *testing.T) {
	repo := ReadGitCommonDir("/synthetic/repo/.git\n", "/synthetic/repo")
	sha1 := strings.Repeat("a", 40)
	otherSHA1 := strings.Repeat("b", 40)
	sha256 := strings.Repeat("c", 64)
	for _, tc := range []struct {
		name        string
		head        string
		review      string
		wantClean   bool
		wantUnknown bool
		wantStale   bool
		wantInvalid bool
	}{
		{name: "without-review", wantClean: true},
		{name: "missing-head", review: sha1, wantUnknown: true},
		{name: "invalid-head", head: "HEAD", review: sha1, wantUnknown: true, wantInvalid: true},
		{name: "different-object-formats", head: sha256, review: sha1, wantUnknown: true},
		{name: "same-object", head: strings.ToUpper(sha1), review: sha1, wantClean: true},
		{name: "different-comparable-object", head: otherSHA1, review: sha1, wantStale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := DiagnoseWorkspaceConflicts(ConflictDiagnosticInput{Snapshots: []TaskWorkspaceSnapshot{{
				TaskID:            "synthetic-task",
				RepoIdentity:      repo,
				BaseCommit:        sha1,
				HeadCommit:        tc.head,
				ReviewBoundCommit: tc.review,
				PorcelainV1:       []byte{},
			}}})
			codes := make(map[string]bool)
			for _, finding := range report.Findings {
				codes[finding.Code] = true
			}
			if report.Clean != tc.wantClean || report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative ||
				codes["conflict-review-commit-unverifiable"] != tc.wantUnknown ||
				codes[ConflictStaleReviewCommit] != tc.wantStale ||
				codes[ConflictInvalidCommitID] != tc.wantInvalid ||
				(len(report.StaleReviewTasks) > 0) != tc.wantStale {
				t.Fatalf("unexpected diagnostic report: %+v", report)
			}
		})
	}
}

func TestDiagnoseProjectConflictsIsReadOnlyAndDetectsLiveOverlapsAndStaleReviews(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store

	t1 := mustTask(t)(s.CreateTask(ctx, operator, "create-conflict-1", "demo", NewTask{
		ID:         "conflict-t1",
		Title:      "Task 1",
		Objective:  "Edit commandcenter store",
		Acceptance: "Tests pass",
		Budget:     20,
	}))
	t2 := mustTask(t)(s.CreateTask(ctx, operator, "create-conflict-2", "demo", NewTask{
		ID:         "conflict-t2",
		Title:      "Task 2",
		Objective:  "Parallel edit overlapping path",
		Acceptance: "Tests pass",
		Budget:     20,
	}))
	r1 := start(t, s, t1)
	r2 := start(t, s, t2)

	// Submit v1 for t1, reject, revise, submit v2 so t1 has a stale v1 review record.
	p1 := []byte("v1 payload")
	sub1 := mustTask(t)(s.SubmitResult(ctx, mock, "submit-c1-v1", "demo", r1.ID, Result{
		LeaseCommand: LeaseCommand{Version: r1.Version, LeaseID: r1.LeaseID},
		ArtifactHash: contentHash(p1),
		Evidence:     "unit-tests",
		Usage:        1,
	}))
	rej1 := mustTask(t)(s.Review(ctx, operator, "reject-c1-v1", "demo", sub1.ID, Review{
		Version:         sub1.Version,
		ArtifactVersion: 1,
		ArtifactHash:    sub1.ArtifactHash,
		Approve:         false,
		Reason:          "needs fix",
	}))
	rev1 := mustTask(t)(s.RequestRevision(ctx, operator, "revise-c1-v1", "demo", rej1.ID, Revision{
		Version: rej1.Version,
		Reason:  "retry v2",
	}))
	c1v2 := mustTask(t)(s.Claim(ctx, mock, "claim-c1-v2", "demo", rev1.ID, Claim{Version: rev1.Version, LeaseSeconds: 60}))
	r1v2 := mustTask(t)(s.Start(ctx, mock, "start-c1-v2", "demo", rev1.ID, LeaseCommand{Version: c1v2.Version, LeaseID: c1v2.LeaseID}))
	p2 := []byte("v2 payload")
	sub2 := mustTask(t)(s.SubmitResult(ctx, mock, "submit-c1-v2", "demo", r1v2.ID, Result{
		LeaseCommand: LeaseCommand{Version: r1v2.Version, LeaseID: r1v2.LeaseID},
		ArtifactHash: contentHash(p2),
		Evidence:     "unit-tests",
		Usage:        1,
	}))

	repo := ReadGitCommonDir("/srv/openagent/.git\n", "/srv/openagent")
	baseA := strings.Repeat("1", 40)
	baseB := strings.Repeat("2", 40)
	req := ProjectConflictDiagnosticRequest{
		Snapshots: []TaskWorkspaceSnapshot{
			{
				TaskID:        sub2.ID,
				RepoIdentity:  repo,
				BaseCommit:    baseA,
				DeclaredPaths: []string{"internal/commandcenter/store.go"},
				PorcelainV1:   []byte(" M internal/commandcenter/store.go\x00"),
			},
			{
				TaskID:        r2.ID,
				RepoIdentity:  repo,
				BaseCommit:    baseB,
				DeclaredPaths: []string{"internal/commandcenter/"},
				PorcelainV1:   []byte(" M internal/commandcenter/store.go\x00"),
			},
			{
				TaskID:       "unknown-task",
				RepoIdentity: repo,
				BaseCommit:   baseA,
			},
		},
	}

	// Mock cannot read project conflict diagnostics (Human-only).
	if _, err := s.DiagnoseProjectConflicts(ctx, mock, "demo", req); err != ErrDenied {
		t.Fatalf("DiagnoseProjectConflicts(mock) = %v, want ErrDenied", err)
	}

	viewer := secondHuman(t, s, "conflict-viewer", RoleViewer)
	eventsBefore, err := s.Events(ctx, viewer, "demo", 0, 200)
	eventsBefore = must(t, eventsBefore, err)
	graphBefore, err := s.TaskGraph(ctx, viewer, "demo")
	graphBefore = must(t, graphBefore, err)

	report, err := s.DiagnoseProjectConflicts(ctx, viewer, "demo", req)
	if err != nil {
		t.Fatalf("DiagnoseProjectConflicts() = %v", err)
	}
	if report.Clean || report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative {
		t.Fatalf("report = %+v", report)
	}
	codes := make(map[string]bool, len(report.Findings))
	for _, f := range report.Findings {
		codes[f.Code] = true
	}
	for _, want := range []string{
		ConflictFileScopeOverlap,
		ConflictBaseCommitDrift,
		ConflictUnknownTask,
		FindingStaleReviewBinding,
	} {
		if !codes[want] {
			t.Fatalf("missing expected code %q in %+v", want, report.Findings)
		}
	}

	// Prove strict read-only guarantee: zero new events and zero task state/version changes.
	eventsAfter, err := s.Events(ctx, viewer, "demo", 0, 200)
	eventsAfter = must(t, eventsAfter, err)
	if len(eventsAfter) != len(eventsBefore) {
		t.Fatalf("DiagnoseProjectConflicts mutated events: before=%d after=%d", len(eventsBefore), len(eventsAfter))
	}
	graphAfter, err := s.TaskGraph(ctx, viewer, "demo")
	graphAfter = must(t, graphAfter, err)
	if len(graphAfter.Tasks) != len(graphBefore.Tasks) || len(graphAfter.Dependencies) != len(graphBefore.Dependencies) {
		t.Fatalf("DiagnoseProjectConflicts mutated task graph")
	}
	gotT1 := mustTask(t)(s.GetTask(ctx, viewer, "demo", sub2.ID))
	gotT2 := mustTask(t)(s.GetTask(ctx, viewer, "demo", r2.ID))
	if gotT1.State != AwaitingReview || gotT1.Version != sub2.Version || gotT2.State != Running || gotT2.Version != r2.Version {
		t.Fatalf("DiagnoseProjectConflicts mutated task states: t1=%+v t2=%+v", gotT1, gotT2)
	}
}

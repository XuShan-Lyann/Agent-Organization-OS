//go:build !skipCi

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

package gitdiagnostics

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/the-open-agent/openagent/internal/testenv"
)

// Only this integration fixture invokes Git. It creates its own repository,
// uses synthetic files, and ignores user/system Git configuration.
func TestCompareRealGitWorktreeFixtures(t *testing.T) {
	git := testenv.RequireBinary(t, "git")
	root := t.TempDir()
	worktree := t.TempDir()
	emptyConfig := t.TempDir()
	env := make([]string, 0)
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(variable), "GIT_") {
			env = append(env, variable)
		}
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(emptyConfig, "config"))
	run := func(dir string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		prefix := []string{"--no-optional-locks", "-c", "core.hooksPath=" + emptyConfig, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}
		cmd := exec.CommandContext(ctx, git, append(prefix, args...)...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("synthetic git %s: %v", args[0], err)
		}
		return out
	}
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(root, "init", "--quiet", "--template="+emptyConfig, "--initial-branch=fixture", "--object-format=sha1")
	write(root, "old file.txt", "synthetic original\n")
	write(root, "shared.txt", "synthetic common base\n")
	run(root, "add", "--", "old file.txt", "shared.txt")
	run(root, "commit", "--quiet", "-m", "synthetic baseline")
	run(root, "worktree", "add", "--quiet", "--detach", worktree, "HEAD")
	run(root, "mv", "--", "old file.txt", "renamed file.txt")
	write(root, "shared.txt", "left synthetic change\n")
	write(worktree, "old file.txt", "right synthetic change\n")
	write(worktree, "shared.txt", "right synthetic change\n")

	style := POSIX
	if runtime.GOOS == "windows" {
		style = Windows
	}
	capture := func(dir string) Snapshot {
		t.Helper()
		common := strings.TrimRight(string(run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")), "\r\n")
		commit := strings.TrimRight(string(run(dir, "rev-parse", "HEAD")), "\r\n")
		return Snapshot{
			Repository: RepositoryIdentity{Namespace: "synthetic-host", Style: style, CommonDir: common},
			CommitID:   commit,
			Porcelain:  run(dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--renames"),
		}
	}
	left, right := capture(root), capture(worktree)
	changes, err := ParsePorcelainV1Z(left.Porcelain)
	if err != nil {
		t.Fatal(err)
	}
	var foundRename bool
	for _, change := range changes {
		if change == (Change{Status: "R ", Path: "renamed file.txt", OriginalPath: "old file.txt"}) {
			foundRename = true
		}
	}
	if !foundRename {
		t.Fatal("fixture did not emit the requested staged rename")
	}
	got, err := CompareSnapshots(left, right)
	want := []Overlap{
		{LeftPath: "old file.txt", RightPath: "old file.txt", Kind: ExactPath},
		{LeftPath: "shared.txt", RightPath: "shared.txt", Kind: ExactPath},
	}
	if err != nil || !got.SameRepository || got.Version != SameID || got.SideEffects || !reflect.DeepEqual(got.Overlaps, want) {
		t.Fatalf("real fixture comparison = %+v, %v", got, err)
	}
	for _, item := range []struct {
		dir    string
		before Snapshot
	}{{root, left}, {worktree, right}} {
		after := capture(item.dir)
		if after.Repository != item.before.Repository || after.CommitID != item.before.CommitID || !bytes.Equal(after.Porcelain, item.before.Porcelain) {
			t.Fatal("diagnosis changed a fixture observation")
		}
	}
}

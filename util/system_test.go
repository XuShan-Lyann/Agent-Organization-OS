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

package util

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/the-open-agent/openagent/internal/cli"
	"github.com/the-open-agent/openagent/internal/testenv"
)

func TestGetVersionInfoFromBuildSkipsDefaultMetadata(t *testing.T) {
	oldVersion, oldCommit := cli.Version, cli.Commit
	defer func() {
		cli.Version, cli.Commit = oldVersion, oldCommit
	}()

	cli.Version = "dev"
	cli.Commit = "unknown"

	versionInfo, ok := GetVersionInfoFromBuild()
	if ok {
		t.Fatal("expected default build metadata to be ignored")
	}
	if versionInfo.Version != "" || versionInfo.CommitId != "" || versionInfo.CommitOffset != -1 {
		t.Fatalf("unexpected fallback version info: %+v", versionInfo)
	}
}

func TestGetVersionInfoFromBuildUsesInjectedMetadata(t *testing.T) {
	oldVersion, oldCommit := cli.Version, cli.Commit
	defer func() {
		cli.Version, cli.Commit = oldVersion, oldCommit
	}()

	cli.Version = "2.18.3"
	cli.Commit = "abc123"

	versionInfo, ok := GetVersionInfoFromBuild()
	if !ok {
		t.Fatal("expected injected build metadata to be used")
	}
	if versionInfo.Version != "2.18.3" {
		t.Fatalf("expected version %q, got %q", "2.18.3", versionInfo.Version)
	}
	if versionInfo.CommitId != "abc123" {
		t.Fatalf("expected commit %q, got %q", "abc123", versionInfo.CommitId)
	}
	if versionInfo.CommitOffset != -1 {
		t.Fatalf("expected unknown commit offset -1, got %d", versionInfo.CommitOffset)
	}
}

func TestGetVersionInfoFromBuildUsesCommitWhenVersionIsDefault(t *testing.T) {
	oldVersion, oldCommit := cli.Version, cli.Commit
	defer func() {
		cli.Version, cli.Commit = oldVersion, oldCommit
	}()

	cli.Version = "dev"
	cli.Commit = "21c2b6283e3c0b716c4d711723b83aaedcfbf32b"

	versionInfo, ok := GetVersionInfoFromBuild()
	if !ok {
		t.Fatal("expected injected commit metadata to be used")
	}
	if versionInfo.Version != "21c2b628" {
		t.Fatalf("expected version to fall back to short commit %q, got %q", "21c2b628", versionInfo.Version)
	}
	if versionInfo.CommitId != "21c2b6283e3c0b716c4d711723b83aaedcfbf32b" {
		t.Fatalf("expected full commit ID, got %q", versionInfo.CommitId)
	}
}

func TestNormalizeVersionInfoVersionFallsBackToShortCommit(t *testing.T) {
	version := normalizeVersionInfoVersion("", "abcdef1234567890")
	if version != "abcdef12" {
		t.Fatalf("expected short commit version %q, got %q", "abcdef12", version)
	}
}

func TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable(t *testing.T) {
	versionInfo, err := GetVersionInfo()
	if err != nil {
		t.Skipf("git metadata is not available in this test checkout: %v", err)
	}
	if versionInfo.CommitId == "" {
		t.Fatal("expected git commit ID")
	}
	if versionInfo.Version == "" {
		t.Fatalf("expected display version to fall back to commit ID: %+v", versionInfo)
	}
}

func TestGetVersionInfoGitObjectFormats(t *testing.T) {
	binary := testenv.RequireBinary(t, "git")
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			root, empty := t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "conf"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "conf", "app.conf"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			var env []string
			for _, item := range os.Environ() {
				if !strings.HasPrefix(strings.ToUpper(item), "GIT_") {
					env = append(env, item)
				}
			}
			env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
			run := func(args ...string) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				flags := []string{
					"-c", "core.hooksPath=" + empty, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
					"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
				}
				cmd := exec.CommandContext(ctx, binary, append(flags, args...)...)
				cmd.Env = env
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("fixture git %s: %v", args[0], err)
				}
				return strings.TrimSpace(string(out))
			}
			run("init", "--template="+empty, "--initial-branch=main", "--object-format="+format)
			// Neither another repository supplied by the caller nor its config
			// should determine the version of the running application.
			t.Setenv("GIT_DIR", empty)
			check := func(tag string, offset int) {
				t.Helper()
				id := run("rev-parse", "HEAD")
				if tag == "" {
					tag = id[:8]
				}
				want := VersionInfo{Version: tag, CommitId: id, CommitOffset: offset}
				got, err := GetVersionInfo()
				if err != nil || got == nil || *got != want {
					t.Fatalf("GetVersionInfo = %+v, %v, want %+v", got, err, want)
				}
			}
			run("commit", "--allow-empty", "-m", "base")
			check("", 1)
			run("tag", "v1")
			check("v1", 0)
			run("checkout", "-b", "topic")
			run("commit", "--allow-empty", "-m", "topic")
			run("tag", "-a", "v-topic", "-m", "topic tag")
			check("v-topic", 0)
			run("checkout", "main")
			run("commit", "--allow-empty", "-m", "main")
			run("merge", "--no-ff", "topic", "-m", "merge")
			// The first parent reaches v1 before the tagged second parent.
			check("v1", 2)
			run("tag", "-a", "release/v2", "-m", "release")
			run("commit", "--allow-empty", "-m", "next")
			check("release/v2", 1)
			t.Setenv("PATH", empty)
			if format == "sha1" {
				check("release/v2", 1)
			} else if got, err := GetVersionInfo(); err == nil || got == nil || *got != (VersionInfo{CommitOffset: -1}) {
				t.Fatalf("missing Git must leave build/file fallback available: %+v, %v", got, err)
			}
		})
	}
}

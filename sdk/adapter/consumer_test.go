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

package adapter_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	adapterModule  = "github.com/the-open-agent/openagent"
	consumerModule = "example.invalid/cc-adapter-consumer"
)

// TestExternalGoAdapterConsumerBuildsOffline verifies the public SDK from a
// genuinely separate Go module. No dependency download, Go workspace, remote
// repository, real connector or execution runtime is involved.
func TestExternalGoAdapterConsumerBuildsOffline(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(repo, "sdk", "adapter", "testdata", "external-consumer")
	consumer := t.TempDir()
	for _, name := range []string{"go.mod", "main.go"} {
		data, err := os.ReadFile(filepath.Join(fixture, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(consumer, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("external Go consumer acceptance requires the installed Go toolchain: %v", err)
	}
	// The module cache is empty and no private/direct VCS lookup is permitted.
	// Reuse only the standard local Go build cache for practical CI runtimes.
	env := append(os.Environ(),
		"GOENV=off", "GO111MODULE=on", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local",
		"GOPROXY=off", "GOSUMDB=off", "GONOPROXY=none", "GONOSUMDB=none", "GOPRIVATE=none", "GOVCS=*:off",
		"GOMODCACHE="+t.TempDir(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH,
	)
	run := func(program string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = consumer
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("external consumer %s %v: %v\n%s", filepath.Base(program), args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// The replacement is intentionally local, not an assertion of published
	// version availability. It exercises module-boundary imports only.
	run(goTool, "mod", "edit", "-replace="+adapterModule+"="+repo)
	var resolved struct {
		Path    string
		Version string
		Replace *struct{ Dir string }
	}
	if err := json.Unmarshal([]byte(run(goTool, "list", "-mod=readonly", "-m", "-json", adapterModule)), &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Path != adapterModule || resolved.Version != "v0.0.0" || resolved.Replace == nil {
		t.Fatalf("unexpected local module resolution: %+v", resolved)
	}
	if filepath.Clean(resolved.Replace.Dir) != filepath.Clean(repo) {
		t.Fatalf("module resolved outside the checked-out SDK: %q", resolved.Replace.Dir)
	}
	deps := strings.Fields(run(goTool, "list", "-mod=readonly", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "."))
	sort.Strings(deps)
	want := []string{consumerModule, adapterModule + "/sdk/adapter"}
	sort.Strings(want)
	if !reflect.DeepEqual(deps, want) {
		t.Fatalf("SDK dependency graph changed: got %v, want %v", deps, want)
	}
	binary := filepath.Join(consumer, "adapter-consumer")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	run(goTool, "build", "-mod=readonly", "-p", "1", "-o", binary, ".")
	if got := run(binary); got != "adapter SDK consumer ready" {
		t.Fatalf("consumer startup: %q", got)
	}
}

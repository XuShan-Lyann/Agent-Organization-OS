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

// Package testenv contains capability probes shared by integration tests.
//
// Integration tests are still guarded by the `skipCi` build tag, which keeps
// them out of the default CI gate. When a developer runs the full suite
// (`go test ./...` without `skipCi`) on a machine that has no MySQL, browser,
// ffmpeg or model credential, these helpers turn the missing dependency into an
// explicit, named skip instead of a panic deep inside production code.
package testenv

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/beego/beego"
	_ "github.com/go-sql-driver/mysql"

	"github.com/the-open-agent/openagent/conf"
)

// LoadAppConfig loads conf/app.conf by walking up from the current working
// directory. `go test` runs each package with its own directory as the working
// directory, so a fixed "../conf/app.conf" only works for top-level packages;
// walking up keeps the helper usable from nested packages too.
func LoadAppConfig() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for {
		candidate := filepath.Join(dir, "conf", "app.conf")
		if _, err := os.Stat(candidate); err == nil {
			return beego.LoadAppConfig("ini", candidate)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return fmt.Errorf("conf/app.conf not found above %q", mustGetwd())
}

// MySQLSkipReason returns an empty string when the configured MySQL server
// accepts a connection, otherwise a human-readable reason suitable for
// t.Skipf. It deliberately uses a short timeout: an unreachable database must
// not turn a unit-test run into a multi-minute hang.
func MySQLSkipReason() string {
	if err := LoadAppConfig(); err != nil {
		return err.Error()
	}

	dsn := conf.GetConfigDataSourceName()
	if dsn == "" {
		return "dataSourceName is empty"
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return err.Error()
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return err.Error()
	}
	return ""
}

// RequireMySQL skips the calling test when the configured MySQL instance is not
// reachable. The test keeps its assertions; it is merely not applicable on a
// host without the database.
func RequireMySQL(t *testing.T) {
	t.Helper()
	if reason := MySQLSkipReason(); reason != "" {
		t.Skipf("MySQL integration test skipped: %s", reason)
	}
}

// RequireBinary skips the calling test when name cannot be resolved on PATH,
// and returns the resolved absolute path otherwise.
func RequireBinary(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed or not on PATH: %v", name, err)
	}
	return path
}

// RequirePath skips the calling test when path does not exist.
func RequirePath(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Skipf("required test data %q is not available: %v", path, err)
	}
}

// RequireChromium locates a local browser for synthetic rendering tests. A
// missing installation is an explicit integration-layer skip, not a pass.
func RequireChromium(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("CHROME_PATH"); path != "" {
		RequirePath(t, path)
		return path
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "msedge"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				candidates = append(candidates, filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	case "darwin":
		candidates = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	t.Skip("Chrome/Chromium/Edge is not installed; rendered browser integration test skipped")
	return ""
}

func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "<unknown>"
	}
	return wd
}

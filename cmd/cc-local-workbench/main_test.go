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

package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

const testHost = "127.0.0.1:14001"

func openTestWorkbench(t *testing.T, path string) (*workbench, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newWorkbench(db, testHost, filepath.Join("..", "..", "web", "public"))
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	return app, db
}

func request(app *workbench, method, path, host, origin string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

func TestLocalRecordsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records.db")
	app, db := openTestWorkbench(t, path)
	form := url.Values{"csrf": {app.csrf}, "title": {"Manual record"}, "notes": {"<script>unsafe text</script>"}}
	if w := request(app, http.MethodPost, "/records", testHost, "http://"+testHost, form); w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	app, db = openTestWorkbench(t, path)
	defer db.Close()
	w := request(app, http.MethodGet, appPath, testHost, "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Manual record") || !strings.Contains(w.Body.String(), "&lt;script&gt;unsafe text&lt;/script&gt;") {
		t.Fatalf("record missing or not escaped: %d", w.Code)
	}
	if w := request(app, http.MethodPost, "/records/complete", testHost, "http://"+testHost, url.Values{"csrf": {app.csrf}, "id": {"1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("complete: %d", w.Code)
	}
	var completed int
	if err := db.QueryRow(`SELECT completed FROM manual_records WHERE id = 1`).Scan(&completed); err != nil || completed != 1 {
		t.Fatalf("completed=%d, error=%v", completed, err)
	}
}

func TestLocalInstallationAssets(t *testing.T) {
	app, db := openTestWorkbench(t, filepath.Join(t.TempDir(), "records.db"))
	defer db.Close()
	for path, contentType := range map[string]string{
		appPath: "text/html; charset=utf-8", "/workbench.webmanifest": "application/manifest+json",
		"/workbench.css": "text/css; charset=utf-8", "/install.js": "text/javascript; charset=utf-8",
		"/command-center-icon-192.png": "image/png", "/command-center-icon-512.png": "image/png",
		"/healthz": "text/plain; charset=utf-8",
	} {
		w := request(app, http.MethodGet, path, testHost, "", nil)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != contentType || w.Body.Len() == 0 {
			t.Errorf("asset %s: status=%d type=%s bytes=%d", path, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("unexpected cache policy for %s", path)
		}
	}
	w := request(app, http.MethodGet, "/workbench.webmanifest", testHost, "", nil)
	var m struct {
		ID       string `json:"id"`
		StartURL string `json:"start_url"`
		Display  string `json:"display"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m.ID != "/command-center/local-workbench" || m.StartURL != appPath || m.Display != "standalone" {
		t.Fatalf("invalid manifest: %+v, %v", m, err)
	}
}

func TestHostAndFormProtection(t *testing.T) {
	app, db := openTestWorkbench(t, filepath.Join(t.TempDir(), "records.db"))
	defer db.Close()
	valid := url.Values{"csrf": {app.csrf}, "title": {"Manual record"}}
	for _, c := range []struct {
		name, method, path, host, origin string
		form                             url.Values
		want                             int
	}{
		{"foreign host", http.MethodGet, appPath, "example.invalid", "", nil, 403},
		{"foreign origin", http.MethodPost, "/records", testHost, "https://example.invalid", valid, 403},
		{"missing token", http.MethodPost, "/records", testHost, "", url.Values{"title": {"foo"}}, 403},
		{"invalid title", http.MethodPost, "/records", testHost, "", url.Values{"csrf": {app.csrf}, "title": {"  "}}, 400},
		{"oversized body", http.MethodPost, "/records", testHost, "", url.Values{"csrf": {app.csrf}, "title": {strings.Repeat("a", 17<<10)}}, 400},
		{"unknown path", http.MethodGet, "/unknown", testHost, "", nil, 404},
		{"no original API", http.MethodPost, "/api/command-center/v1/projects", testHost, "", valid, 404},
	} {
		t.Run(c.name, func(t *testing.T) {
			if w := request(app, c.method, c.path, c.host, c.origin, c.form); w.Code != c.want {
				t.Fatalf("status=%d want=%d", w.Code, c.want)
			}
		})
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM manual_records`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected records: %d, %v", n, err)
	}
}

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

package embedsupport

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCommandCenterEmbeddedWebAppAssets(t *testing.T) {
	previous := webFS
	t.Cleanup(func() { webFS = previous })
	const manifest = `{"name":"Fixture","start_url":"/command-center/app"}`
	const html = `<!doctype html><html><body>Fixture app</body></html>`
	webFS = fstest.MapFS{
		"command-center.webmanifest": &fstest.MapFile{Data: []byte(manifest)},
		"index.html":                 &fstest.MapFile{Data: []byte(html)},
	}
	for _, encoding := range []string{"identity", "gzip"} {
		for _, fixture := range []struct{ path, mime, body string }{
			{"/command-center.webmanifest", "application/manifest+json", manifest},
			{"/command-center/app", "text/html", html},
		} {
			t.Run(encoding+fixture.path, func(t *testing.T) {
				r := httptest.NewRequest(http.MethodGet, fixture.path, nil)
				r.Header.Set("Accept-Encoding", encoding)
				w := httptest.NewRecorder()
				ServeEmbedded(w, r, fixture.path)
				if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), fixture.mime) {
					t.Fatalf("status=%d content-type=%q", w.Code, w.Header().Get("Content-Type"))
				}
				var body io.Reader = w.Body
				if encoding == "gzip" {
					reader, err := gzip.NewReader(w.Body)
					if err != nil {
						t.Fatal(err)
					}
					defer reader.Close()
					body = reader
				}
				actual, err := io.ReadAll(body)
				if err != nil || string(actual) != fixture.body {
					t.Fatalf("body=%q err=%v", actual, err)
				}
			})
		}
	}
}

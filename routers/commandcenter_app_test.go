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

package routers

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCommandCenterManifestStaticContentType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "command-center.webmanifest")
	const content = `{"name":"Fixture","start_url":"/command-center/app"}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/command-center.webmanifest", nil)
			request.Header.Set("Accept-Encoding", encoding)
			result := httptest.NewRecorder()
			makeGzipResponse(result, request, path)
			if result.Code != http.StatusOK || result.Header().Get("Content-Type") != "application/manifest+json" {
				t.Fatalf("status=%d content-type=%q", result.Code, result.Header().Get("Content-Type"))
			}
			var body io.Reader = result.Body
			if encoding == "gzip" {
				reader, err := gzip.NewReader(result.Body)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body = reader
			}
			actual, err := io.ReadAll(body)
			if err != nil || string(actual) != content {
				t.Fatalf("manifest=%s err=%v", actual, err)
			}
		})
	}
}

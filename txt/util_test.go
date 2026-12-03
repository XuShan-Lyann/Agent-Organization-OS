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

package txt

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadSignedURLToTempFile(t *testing.T) {
	const signedURL = "https://example.com/handbook.md?sig=example/signature&expires=123#section"
	filename, err := downloadToTempFile(signedURL, func(got string) (*bytes.Buffer, error) {
		if got != signedURL {
			t.Fatalf("download URL changed: %q", got)
		}
		return bytes.NewBufferString("Equipment allowance: USD 480"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filename)
	if strings.ContainsAny(filepath.Base(filename), "?:&#/\\") {
		t.Fatalf("URL characters in temporary filename: %q", filename)
	}
	content, err := os.ReadFile(filename)
	if err != nil || string(content) != "Equipment allowance: USD 480" {
		t.Fatalf("unexpected downloaded content %q: %v", content, err)
	}
	// A closed file can be removed immediately on Windows.
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
}

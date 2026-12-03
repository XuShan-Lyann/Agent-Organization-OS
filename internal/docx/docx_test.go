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

package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "round-trip.docx")
	content := "第一段 <tag> & \"quoted\"\nsecond line\n\nfourth"
	if err := Write(path, content); err != nil {
		t.Fatalf("Write: %v", err)
	}
	paragraphs, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(paragraphs) != 4 {
		t.Fatalf("paragraph count = %d, want 4", len(paragraphs))
	}
	want := []string{"第一段 <tag> & \"quoted\"", "second line", "", "fourth"}
	for i, paragraph := range paragraphs {
		if paragraph.Text != want[i] {
			t.Errorf("paragraph %d = %q, want %q", i, paragraph.Text, want[i])
		}
		if paragraph.Runs != 1 {
			t.Errorf("paragraph %d runs = %d, want 1", i, paragraph.Runs)
		}
	}
	text, err := ExtractTextFile(path)
	if err != nil {
		t.Fatalf("ExtractTextFile: %v", err)
	}
	if text != content+"\n" {
		t.Fatalf("ExtractTextFile = %q, want %q", text, content+"\n")
	}
}

func TestWritePackageParts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parts.docx")
	if err := Write(path, "hello"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("zip.OpenReader: %v", err)
	}
	defer archive.Close()
	parts := map[string]bool{}
	for _, file := range archive.File {
		parts[file.Name] = true
	}
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/_rels/document.xml.rels"} {
		if !parts[name] {
			t.Errorf("missing package part %q", name)
		}
	}
	document, err := archive.Open("word/document.xml")
	if err != nil {
		t.Fatalf("open document.xml: %v", err)
	}
	defer document.Close()
	body, err := io.ReadAll(document)
	if err != nil {
		t.Fatalf("read document.xml: %v", err)
	}
	var parsed struct {
		XMLName xml.Name
	}
	if err := xml.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("document.xml is not XML: %v", err)
	}
	if parsed.XMLName.Local != "document" {
		t.Fatalf("root element = %q, want document", parsed.XMLName.Local)
	}
}

func TestReadRunsTabsAndBreaks(t *testing.T) {
	body := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>Hello</w:t></w:r><w:r><w:t xml:space="preserve"> world</w:t><w:tab/><w:t>tabbed</w:t><w:br/><w:t>next</w:t></w:r></w:p>
<w:p><w:hyperlink><w:r><w:t>linked</w:t></w:r></w:hyperlink></w:p>
</w:body></w:document>`
	packageReader, packageSize := zipPackage(t, "word/document.xml", body)
	paragraphs, err := Read(packageReader, packageSize)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(paragraphs) != 2 {
		t.Fatalf("paragraph count = %d, want 2", len(paragraphs))
	}
	if paragraphs[0].Text != "Hello world\ttabbed\nnext" {
		t.Errorf("first paragraph = %q", paragraphs[0].Text)
	}
	if paragraphs[0].Runs != 2 {
		t.Errorf("first paragraph runs = %d, want 2", paragraphs[0].Runs)
	}
	if paragraphs[1].Text != "linked" {
		t.Errorf("second paragraph = %q, want linked", paragraphs[1].Text)
	}
}

func TestReadMissingDocumentPart(t *testing.T) {
	packageReader, packageSize := zipPackage(t, "word/styles.xml", "<styles/>")
	if _, err := Read(packageReader, packageSize); err == nil {
		t.Fatal("Read succeeded without word/document.xml")
	}
}

func TestReadRejectsNonZip(t *testing.T) {
	if _, err := Read(bytes.NewReader([]byte("not a zip")), 9); err == nil {
		t.Fatal("Read accepted a non-zip payload")
	}
}

func TestExtractTextFileMissing(t *testing.T) {
	if _, err := ExtractTextFile(filepath.Join(t.TempDir(), "missing.docx")); err == nil {
		t.Fatal("ExtractTextFile accepted a missing path")
	}
}

// zipPackage builds an in-memory docx package for parser tests. archive/zip
// requires an io.ReaderAt, so the bytes are materialised before reading.
func zipPackage(t *testing.T, name, content string) (*bytes.Reader, int64) {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	part, err := writer.Create(name)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := io.Copy(part, strings.NewReader(content)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	data := buffer.Bytes()
	return bytes.NewReader(data), int64(len(data))
}

// ExtractTextFile is a test-only convenience wrapper that keeps the size and
// reader handling out of each case.
func ExtractTextFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	return ExtractText(file, info.Size())
}

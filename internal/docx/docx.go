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

// Package docx provides the small subset of WordprocessingML the agent needs:
// reading paragraph text from a .docx package and writing a plain-text .docx.
// It intentionally has no dependency on a third-party Word library.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Paragraph is one w:p element. Runs counts the w:r children so callers can
// preserve the historical spacing behaviour of the text extractor.
type Paragraph struct {
	Text string
	Runs int
}

// Open reads the paragraphs of a .docx file.
func Open(path string) ([]Paragraph, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	return Read(file, info.Size())
}

// Read reads the paragraphs of a .docx package from r.
func Read(r io.ReaderAt, size int64) ([]Paragraph, error) {
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("open docx package: %w", err)
	}
	var document *zip.File
	for _, file := range archive.File {
		if file.Name == "word/document.xml" {
			document = file
			break
		}
	}
	if document == nil {
		return nil, errors.New("docx: word/document.xml is missing")
	}
	body, err := document.Open()
	if err != nil {
		return nil, fmt.Errorf("open word/document.xml: %w", err)
	}
	defer body.Close()
	return decodeParagraphs(body)
}

// ExtractText reads a .docx package and returns one line per paragraph. A
// trailing newline is included when the document is not empty.
func ExtractText(r io.ReaderAt, size int64) (string, error) {
	paragraphs, err := Read(r, size)
	if err != nil {
		return "", err
	}
	if len(paragraphs) == 0 {
		return "", nil
	}
	var text strings.Builder
	for _, paragraph := range paragraphs {
		text.WriteString(paragraph.Text)
		text.WriteByte('\n')
	}
	return text.String(), nil
}

func decodeParagraphs(r io.Reader) ([]Paragraph, error) {
	decoder := xml.NewDecoder(r)
	var paragraphs []Paragraph
	var current Paragraph
	paragraphDepth := 0
	inText := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode word/document.xml: %w", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			switch value.Name.Local {
			case "p":
				if paragraphDepth == 0 {
					current = Paragraph{}
				}
				paragraphDepth++
			case "r":
				if paragraphDepth > 0 {
					current.Runs++
				}
			case "t":
				inText = true
			case "tab":
				if paragraphDepth > 0 {
					current.Text += "\t"
				}
			case "br", "cr":
				if paragraphDepth > 0 {
					current.Text += "\n"
				}
			}
		case xml.CharData:
			if inText {
				current.Text += string(value)
			}
		case xml.EndElement:
			switch value.Name.Local {
			case "t":
				inText = false
			case "p":
				if paragraphDepth > 0 {
					paragraphDepth--
					if paragraphDepth == 0 {
						paragraphs = append(paragraphs, current)
					}
				}
			}
		}
	}
	return paragraphs, nil
}

const contentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`

const packageRelationships = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

const documentRelationships = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"></Relationships>`

const documentHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`

const documentFooter = `</w:body></w:document>`

// Write creates a .docx file containing one paragraph per line of content.
func Write(path, content string) error {
	var document bytes.Buffer
	document.WriteString(documentHeader)
	for _, line := range strings.Split(content, "\n") {
		document.WriteString(`<w:p><w:r><w:t xml:space="preserve">`)
		if err := xml.EscapeText(&document, []byte(line)); err != nil {
			return fmt.Errorf("encode paragraph: %w", err)
		}
		document.WriteString(`</w:t></w:r></w:p>`)
	}
	document.WriteString(documentFooter)

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(file)
	writeErr := writePart(writer, "[Content_Types].xml", contentTypes)
	if writeErr == nil {
		writeErr = writePart(writer, "_rels/.rels", packageRelationships)
	}
	if writeErr == nil {
		writeErr = writePart(writer, "word/document.xml", document.String())
	}
	if writeErr == nil {
		writeErr = writePart(writer, "word/_rels/document.xml.rels", documentRelationships)
	}
	if closeErr := writer.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		// Best effort: do not leave a half-written package behind.
		_ = os.Remove(path)
		return writeErr
	}
	return nil
}

func writePart(writer *zip.Writer, name, content string) error {
	part, err := writer.Create(name)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

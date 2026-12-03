// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package split

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

type MarkdownSplitProvider struct {
	tokenSize func(string) (int, error)
}

func NewMarkdownSplitProvider() (*MarkdownSplitProvider, error) {
	return &MarkdownSplitProvider{}, nil
}

type markdownSection struct {
	key     string
	content string
}

// extractMarkdownSections walks the document once and returns sections in
// document order. ExtractMarkdownTree historically returned a map, which made
// SplitText emit sections in random order because Go map iteration is
// randomized. Keeping an ordered slice as the source of truth fixes that
// without changing the public tree API.
func extractMarkdownSections(markdownText string) []markdownSection {
	numberedHeadingPattern := regexp.MustCompile(`^(\d+(\.\d+)*\.)\s+(.+)$`)
	hashHeadingPattern := regexp.MustCompile(`^(#{1,6})\s+(.+)$`)

	lines := strings.Split(markdownText, "\n")
	sections := []markdownSection{}

	var currentKey string
	var currentContent []string
	var path []string

	flush := func() {
		content := strings.TrimSpace(strings.Join(currentContent, "\n"))
		if currentKey == "" {
			// Text before the first heading belongs to a virtual root only when
			// it actually contains something. An empty root entry used to make
			// every document look like it had one extra section.
			if content != "" {
				sections = append(sections, markdownSection{key: "root", content: content})
			}
		} else {
			sections = append(sections, markdownSection{key: currentKey, content: content})
		}
		currentContent = nil
	}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var isHeading bool
		var level int
		var title string

		if m := hashHeadingPattern.FindStringSubmatch(line); m != nil {
			title = fmt.Sprintf("%s %s", m[1], m[2])
			level = len(m[1])
			isHeading = true
		} else if m := numberedHeadingPattern.FindStringSubmatch(line); m != nil {
			title = fmt.Sprintf("%s %s", m[1], m[3])
			level = strings.Count(m[1], ".")
			isHeading = true
		}

		if isHeading {
			flush()

			// update path by level
			if level == len(path)+1 {
				// normal level up
				path = append(path, title)
			} else if level == len(path) {
				// same level, replace the last layer
				path[len(path)-1] = title
			} else if level < len(path) {
				// return to parent level
				path = path[:level-1]
				path = append(path, title)
			} else {
				path = append(path, title)
			}

			currentKey = strings.Join(path, " > ")
			currentContent = []string{}
		} else {
			currentContent = append(currentContent, line)
		}
	}

	flush()
	return sections
}

func ExtractMarkdownTree(markdownText string) map[string]string {
	result := make(map[string]string)
	for _, section := range extractMarkdownSections(markdownText) {
		result[section.key] = section.content
	}
	return result
}

func isMarkdownTableSeparator(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "|") {
		return false
	}
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	for _, cell := range strings.Split(trimmed, "|") {
		cell = strings.TrimSpace(cell)
		if cell == "" || !strings.Contains(cell, "-") {
			return false
		}
		if strings.Trim(cell, "-: ") != "" {
			return false
		}
	}
	return true
}

func isMarkdownTableRow(line string) bool {
	return strings.Contains(line, "|")
}

func isHTMLTableStart(line string) bool {
	return strings.Contains(strings.ToLower(line), "<table")
}

func isHTMLTableEnd(line string) bool {
	return strings.Contains(strings.ToLower(line), "</table>")
}

func ExtractTablesAndRemainder(markdownText string) (string, []string, error) {
	lines := strings.Split(strings.ReplaceAll(markdownText, "\r\n", "\n"), "\n")
	tables := []string{}
	remainder := make([]string, 0, len(lines))

	for i := 0; i < len(lines); {
		// HTML tables must be captured before any line trimming so their
		// indentation survives.
		if isHTMLTableStart(lines[i]) {
			end := -1
			for j := i; j < len(lines); j++ {
				if isHTMLTableEnd(lines[j]) {
					end = j
					break
				}
			}
			if end >= 0 {
				tables = append(tables, strings.Join(lines[i:end+1], "\n"))
				i = end + 1
				continue
			}
		}

		// Standard and borderless Markdown tables both have a header row
		// followed by a delimiter row such as |---|:---:|. Consume every
		// following piped row so a table is never cut after its first data row.
		if i+1 < len(lines) && isMarkdownTableRow(lines[i]) && !isMarkdownTableSeparator(lines[i]) && isMarkdownTableSeparator(lines[i+1]) {
			end := i + 2
			for end < len(lines) && isMarkdownTableRow(lines[end]) && !isMarkdownTableSeparator(lines[end]) {
				end++
			}
			tables = append(tables, strings.Join(lines[i:end], "\n"))
			i = end
			continue
		}

		remainder = append(remainder, lines[i])
		i++
	}

	return strings.Join(remainder, "\n"), tables, nil
}

func ExtractTablesWithContext(markdownText string, contextKey string) (string, []string, error) {
	remainder, tables, err := ExtractTablesAndRemainder(markdownText)
	if err != nil {
		return "", nil, err
	}

	tablesWithContext := make([]string, len(tables))
	for i, table := range tables {
		tablesWithContext[i] = contextKey + "\n\n" + table
	}

	return remainder, tablesWithContext, nil
}

func (p *MarkdownSplitProvider) SplitText(text string) ([]string, error) {
	// Extract tables once from the whole document before walking headings.
	// Extracting inside each section used to leak heading context into table
	// chunks and split a single table across adjacent sections.
	remainder, tables, err := ExtractTablesAndRemainder(text)
	if err != nil {
		return nil, err
	}

	sections := []string{}
	tokenizerUnavailable := false
	for _, heading := range extractMarkdownSections(remainder) {
		if strings.TrimSpace(heading.content) == "" {
			continue
		}

		var textSections []string
		if !tokenizerUnavailable {
			textSplitter, err := NewDefaultSplitProvider("markdown")
			if err != nil {
				return nil, err
			}
			textSplitter.tokenSize = p.tokenSize
			textSections, err = textSplitter.SplitText(heading.content)
			tokenizerUnavailable = err != nil
		}
		if tokenizerUnavailable {
			// Do not retry an unavailable tokenizer for every heading. Use a
			// conservative byte bound for prose chunks, preserving valid UTF-8.
			textSections = splitMarkdownByApproximateTokens(heading.content, 210)
		}

		for _, section := range textSections {
			if strings.TrimSpace(section) != "" {
				sections = append(sections, heading.key+"\n\n"+strings.TrimSpace(section))
			}
		}
	}

	for _, table := range tables {
		sections = append(sections, strings.TrimSpace(table))
	}

	return sections, nil
}

func splitMarkdownByApproximateTokens(text string, maxTokens int) []string {
	if maxTokens < utf8.UTFMax {
		return nil
	}
	// Byte-level BPE tokens cover at least one byte each. A UTF-8 byte limit
	// avoids assuming four characters per token for CJK and other scripts.
	maxBytes := maxTokens
	var sections []string
	var current strings.Builder
	flush := func() {
		if value := strings.TrimSpace(current.String()); value != "" {
			sections = append(sections, value)
		}
		current.Reset()
	}
	for _, line := range strings.Split(strings.ToValidUTF8(text, "\uFFFD"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if current.Len() > 0 && current.Len()+1+len(line) > maxBytes {
			flush()
		}
		for len(line) > maxBytes {
			cut := maxBytes
			for !utf8.RuneStart(line[cut]) {
				cut--
			}
			sections = append(sections, line[:cut])
			line = line[cut:]
		}
		if line != "" {
			if current.Len() > 0 {
				current.WriteByte('\n')
			}
			current.WriteString(line)
		}
	}
	flush()
	return sections
}

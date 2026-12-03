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
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func markdownTestProvider(t *testing.T) *MarkdownSplitProvider {
	t.Helper()
	p, err := NewMarkdownSplitProvider()
	if err != nil {
		t.Fatal(err)
	}
	// The structural tests exercise the same splitter without downloading a
	// tokenizer vocabulary or depending on an already-populated cache.
	p.tokenSize = func(text string) (int, error) { return len(text), nil }
	return p
}

func TestSplit(t *testing.T) {
	p := markdownTestProvider(t)

	text := `# Section 1

Here is a standard Markdown table:

| Header1 | Header2 | Header3 |
|---------|---------|---------|
| A1      | B1      | C1      |
| A2      | B2      | C2      |

# Section 2

This is the content of the second section.

1. **The first point**

   This is the first sentence of the content below the first point.

2. **The second point**

   This is the first sentence of the content below the second point.

A borderless Markdown table:
Some text before

Data1 | Data2
:-----|:-----
More data1 | More data2

There is also an HTML table:
<table>
    <tr>
        <td>Cell 1</td>
        <td>Cell 2</td>
    </tr>
</table>
`

	textSections, err := p.SplitText(text)
	if err != nil {
		panic(err)
	}
	targetSections := []string{
		"# Section 1\n\nHere is a standard Markdown table:",
		"# Section 2\n\nThis is the content of the second section.",
		"1. **The first point**\n\nThis is the first sentence of the content below the first point.",
		"2. **The second point**\n\nThis is the first sentence of the content below the second point.\nA borderless Markdown table:\nSome text before\nThere is also an HTML table:",
		"| Header1 | Header2 | Header3 |\n|---------|---------|---------|\n| A1      | B1      | C1      |\n| A2      | B2      | C2      |",
		"Data1 | Data2\n:-----|:-----\nMore data1 | More data2",
		"<table>\n    <tr>\n        <td>Cell 1</td>\n        <td>Cell 2</td>\n    </tr>\n</table>",
	}

	if !reflect.DeepEqual(textSections, targetSections) {
		panic(fmt.Errorf("markdown test failed: did not get the expected result"))
	}
}

func TestExtractMarkdownTree(t *testing.T) {
	text := `# main title

This is the content of the main title.

## sub title 1

This is the content of the sub title 1.

### sub title 1.1

This is the content of the sub title 1.1.

## sub title 2

This is the content of the sub title 2.

Second paragraph.

# another main title

This is the content of the another main title.

## another sub title

This is the content of the another sub title.
`

	headingsMap := ExtractMarkdownTree(text)

	expectedMap := map[string]string{
		"# main title":                                      "This is the content of the main title.",
		"# main title > ## sub title 1":                     "This is the content of the sub title 1.",
		"# main title > ## sub title 1 > ### sub title 1.1": "This is the content of the sub title 1.1.",
		"# main title > ## sub title 2":                     "This is the content of the sub title 2.\nSecond paragraph.",
		"# another main title":                              "This is the content of the another main title.",
		"# another main title > ## another sub title":       "This is the content of the another sub title.",
	}

	if len(headingsMap) != len(expectedMap) {
		t.Fatalf("Expected %d headings, got %d", len(expectedMap), len(headingsMap))
	}

	for key, expectedValue := range expectedMap {
		if value, exists := headingsMap[key]; !exists {
			t.Errorf("Expected key '%s' not found in result", key)
		} else if value != expectedValue {
			t.Errorf("For key '%s':\nExpected:\n%s\nGot:\n%s", key, expectedValue, value)
		}
	}
}

func TestExtractTablesAndRemainderPreservesWholeTables(t *testing.T) {
	text := `Before.

| A | B |
|---|---|
| 1 | 2 |
| 3 | 4 |

Between.

X | Y
:--|:--
5 | 6

After.

<table>
    <tr>
        <td>Cell</td>
    </tr>
</table>`

	remainder, tables, err := ExtractTablesAndRemainder(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 3 {
		t.Fatalf("expected 3 tables, got %d: %#v", len(tables), tables)
	}
	if !strings.Contains(tables[0], "| 3 | 4 |") {
		t.Errorf("standard table lost its trailing row: %q", tables[0])
	}
	if !strings.Contains(tables[2], "\n    <tr>") {
		t.Errorf("HTML table indentation was not preserved: %q", tables[2])
	}
	if strings.Contains(remainder, "| A | B |") || strings.Contains(remainder, "5 | 6") || strings.Contains(remainder, "<table>") {
		t.Errorf("table rows leaked into remainder: %q", remainder)
	}
	for _, prose := range []string{"Before.", "Between.", "After."} {
		if !strings.Contains(remainder, prose) {
			t.Errorf("remainder lost prose %q: %q", prose, remainder)
		}
	}
}

func TestSplitTextIsDeterministic(t *testing.T) {
	p := markdownTestProvider(t)

	text := `# One

First.

# Two

Second.

| A | B |
|---|---|
| 1 | 2 |`

	want, err := p.SplitText(text)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		got, err := p.SplitText(text)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("split order changed on iteration %d: got %#v, want %#v", i, got, want)
		}
	}
}

func TestMarkdownTokenizerUnavailableKeepsUnicodeAndBounds(t *testing.T) {
	p := markdownTestProvider(t)
	calls := 0
	p.tokenSize = func(string) (int, error) {
		calls++
		return 0, errors.New("tokenizer unavailable")
	}
	content := strings.Repeat("中文🙂", 200)
	got, err := p.SplitText("# First\n" + content + "\n# Second\nsecond document section")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("retried unavailable tokenizer %d times", calls)
	}
	if len(got) < 3 || got[len(got)-1] != "# Second\n\nsecond document section" {
		t.Fatalf("fallback lost heading order: %d sections", len(got))
	}
	var restored strings.Builder
	for _, section := range got[:len(got)-1] {
		part, ok := strings.CutPrefix(section, "# First\n\n")
		if !ok || len(part) > 210 || !utf8.ValidString(part) {
			t.Fatalf("fallback emitted invalid or oversized section: %q", section)
		}
		restored.WriteString(part)
	}
	if restored.String() != content {
		t.Fatal("fallback changed the long Unicode content")
	}
	invalid := strings.Repeat("\x80", 300)
	for _, chunk := range splitMarkdownByApproximateTokens(invalid, 210) {
		if !utf8.ValidString(chunk) || len(chunk) > 210 {
			t.Fatal("fallback did not normalize malformed UTF-8")
		}
	}
}

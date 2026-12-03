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

package tool

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestExtractHTMLTextSkipsExecutableAndChromeNodes(t *testing.T) {
	raw := `<!doctype html>
<html><head><title>Example &amp; Test</title><style>body{display:none}</style></head>
<body>
<header>site header</header>
<nav>navigation</nav>
<main><h1>Hello &amp; world</h1><p>First <b>bold</b> paragraph.</p>
<script>alert("xss")</script><noscript>enable js</noscript>
<div role="navigation">role nav</div></main>
<footer>footer text</footer>
</body></html>`
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("html.Parse: %v", err)
	}
	if got := extractHTMLTitle(root); got != "Example & Test" {
		t.Fatalf("title = %q", got)
	}
	got := extractHTMLText(root)
	for _, forbidden := range []string{"alert", "xss", "display:none", "site header", "navigation", "role nav", "footer text", "enable js"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("extracted text contains %q: %q", forbidden, got)
		}
	}
	for _, required := range []string{"Hello & world", "First", "bold", "paragraph."} {
		if !strings.Contains(got, required) {
			t.Fatalf("extracted text missing %q: %q", required, got)
		}
	}
}

func TestExtractHTMLTextHandlesMalformedMarkup(t *testing.T) {
	raw := `<div><p>one<p>two<script>never closed`
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("html.Parse: %v", err)
	}
	got := extractHTMLText(root)
	if !strings.Contains(got, "one") || !strings.Contains(got, "two") {
		t.Fatalf("malformed markup lost text: %q", got)
	}
	if strings.Contains(got, "never closed") {
		t.Fatalf("unterminated script leaked into text: %q", got)
	}
}

func TestExtractHTMLTextRejectsNilRoot(t *testing.T) {
	if got := extractHTMLText(nil); got != "" {
		t.Fatalf("extractHTMLText(nil) = %q, want empty", got)
	}
}

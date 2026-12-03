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

package routers

import (
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/beego/beego/context"
)

// PathGuardFilter rejects request paths whose meaning depends on a route
// lookup implementation. Beego v1 has no fixed release for GO-2022-0572
// (CVE-2021-30080), so the host refuses ambiguous paths before any route or
// authorization decision is made. This is a compensating control, not a claim
// that the upstream defect has been patched.
//
// The accepted form is a clean, absolute URL path with at most one trailing
// slash. Dot segments, repeated slashes, matrix parameters, backslashes,
// control characters and encoded separators are rejected with 400.
func PathGuardFilter(ctx *context.Context) {
	if isAmbiguousPath(ctx.Request) {
		ctx.Abort(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
	}
}

func isAmbiguousPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return true
	}
	p := r.URL.Path
	if p == "" || p[0] != '/' || !utf8.ValidString(p) {
		return true
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f || c == '\\' || c == ';' {
			return true
		}
	}

	raw := strings.ToLower(r.URL.EscapedPath())
	for _, encoded := range []string{"%2f", "%5c", "%00"} {
		if strings.Contains(raw, encoded) {
			return true
		}
	}

	clean := path.Clean(p)
	return clean != p && clean+"/" != p
}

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
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/beego/beego/context"
)

func TestPathGuardFilterRejectsAmbiguousPaths(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{name: "repeated slash", target: "//api/get-account"},
		{name: "inner repeated slash", target: "/api//get-account"},
		{name: "dot segment", target: "/api/../admin"},
		{name: "dot segment in middle", target: "/api/./get-account"},
		{name: "matrix parameter", target: "/api/get-account;admin=true"},
		{name: "backslash", target: "/api\\get-account"},
		{name: "encoded slash", target: "/api%2fget-account"},
		{name: "encoded backslash", target: "/api%5cget-account"},
		{name: "encoded NUL", target: "/api%00get-account"},
		{name: "double trailing slash", target: "/api/get-account//"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if !isAmbiguousPath(r) {
				t.Fatalf("isAmbiguousPath(%q) = false, want true", r.URL.Path)
			}
		})
	}
}

func TestPathGuardFilterAcceptsCanonicalPaths(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{name: "root", target: "/"},
		{name: "api", target: "/api/get-account"},
		{name: "single trailing slash", target: "/api/get-account/"},
		{name: "path with space", target: "/api/a%20b"},
		{name: "hyphen and underscore", target: "/command-center/get_account"},
		{name: "query is ignored", target: "/api/get-account?next=%2Fadmin&x=;y"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if isAmbiguousPath(r) {
				t.Fatalf("isAmbiguousPath(%q) = true, want false", r.URL.Path)
			}
		})
	}
}

func TestPathGuardFilterAbortsWithBadRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "//api/get-account", nil)
	w := httptest.NewRecorder()
	ctx := newTestContext(w, r)
	defer func() {
		if recover() == nil {
			t.Fatal("PathGuardFilter did not abort")
		}
		if ctx.Output.Status != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", ctx.Output.Status, http.StatusBadRequest)
		}
	}()
	PathGuardFilter(ctx)
}

func newTestContext(w http.ResponseWriter, r *http.Request) *context.Context {
	ctx := context.NewContext()
	ctx.Reset(w, r)
	return ctx
}

func TestPathGuardFilterDoesNotAbortCanonicalPath(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/get-account", nil)
	w := httptest.NewRecorder()
	ctx := newTestContext(w, r)
	PathGuardFilter(ctx)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
}

func TestPathGuardFilterRejectsMalformedURLObject(t *testing.T) {
	r := &http.Request{URL: &url.URL{Path: "api/get-account"}}
	if !isAmbiguousPath(r) {
		t.Fatal("isAmbiguousPath accepted a relative path")
	}
	if !isAmbiguousPath(&http.Request{URL: &url.URL{Path: "/api/\x01"}}) {
		t.Fatal("isAmbiguousPath accepted a control character")
	}
	if !isAmbiguousPath(nil) {
		t.Fatal("isAmbiguousPath(nil) = false")
	}
}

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

package commandcenter

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func hostRequest(handler http.Handler, method, endpoint, session, origin, key, body string, customize func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:14000"+HostPrefix+endpoint, strings.NewReader(body))
	if session != "" {
		r.AddCookie(&http.Cookie{Name: "test-verified-session", Value: session})
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if customize != nil {
		customize(r)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func verifyFixtureSession(r *http.Request) (SessionIdentity, error) {
	cookie, err := r.Cookie("test-verified-session")
	if err != nil || (cookie.Value != "owner" && cookie.Value != "viewer") {
		return SessionIdentity{}, ErrDenied
	}
	return SessionIdentity{Provider: "fixture", Subject: cookie.Value}, nil
}

func TestHostMountOnlyAcceptsVerifiedHumanBrowserRequests(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "host.db"))
	s = must(t, s, err)
	defer s.Close()
	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	h = must(t, h, err)
	assert := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body.String())
		}
	}
	const origin = "http://localhost:14000"
	assert(hostRequest(h, "GET", "/v1/capabilities", "", "", "", "", nil), 401)
	capsRes := hostRequest(h, "GET", "/v1/capabilities", "owner", "", "", "", nil)
	assert(capsRes, 200)
	var caps HostCapabilities
	if err := json.Unmarshal(capsRes.Body.Bytes(), &caps); err != nil || caps.SecretStore {
		t.Fatalf("host capabilities=%+v err=%v", caps, err)
	}
	assert(hostRequest(h, "GET", "/v1/organizations", "", "", "", "", nil), 401)
	assert(hostRequest(h, "GET", "/v1/organizations", "owner", "", "", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer fixture") }), 401)
	assert(hostRequest(h, "GET", "/v1/organizations?access_token=fixture", "owner", "", "", "", nil), 401)
	assert(hostRequest(h, "GET", "/v1/organizations", "owner", "", "", "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }), 403)
	assert(hostRequest(h, "POST", "/v1/organizations", "owner", "", "bootstrap", `{"name":"Personal"}`, nil), 403)
	assert(hostRequest(h, "POST", "/v1/organizations", "owner", "https://unrelated.example", "bootstrap", `{"name":"Personal"}`, nil), 403)
	assert(hostRequest(h, "POST", "/v1/organizations", "owner", origin, "bootstrap", `{"name":"Personal"}`, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }), 415)
	assert(hostRequest(h, "POST", "/v1/organizations", "owner", origin, "oversize", strings.Repeat(" ", int(MaxHostBodyBytes)+1), nil), 413)
	assert(hostRequest(h, "POST", "/v1/organizations", "owner", origin, "chunked", `{"name":"Invalid prefix"}`+strings.Repeat(" ", int(MaxHostBodyBytes)), func(r *http.Request) { r.ContentLength = -1 }), 413)
	w := hostRequest(h, "POST", "/v1/organizations", "owner", origin, "bootstrap", `{"name":"Personal"}`, nil)
	assert(w, 200)
	var org Organization
	if err := json.Unmarshal(w.Body.Bytes(), &org); err != nil || org.ID == "" {
		t.Fatalf("organization=%+v err=%v", org, err)
	}
	assert(hostRequest(h, "POST", "/v1/projects", "owner", origin, "project", `{"id":"demo","name":"Demo"}`, nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/tasks", "owner", origin, "task", `{"id":"task","title":"Document","objective":"Record notes","acceptance":"Readable","budget":10}`, nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/messages", "owner", origin, "message", `{"message_type":"message.send","text":"Fixture note"}`, nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/messages", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/messages/read-state", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/message-retention", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/message-retention", "owner", "", "retention", `{"retention_days":30,"version":0}`, nil), 403)
	assert(hostRequest(h, "POST", "/v1/projects/demo/message-retention", "owner", origin, "retention", `{"retention_days":30,"version":0}`, nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/message-retention/candidates", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "GET", "/v1/workspaces/default/notifications", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/notification-preference", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/notification-preference", "owner", "", "notify-pref", `{"mode":"muted","version":0}`, nil), 403)
	assert(hostRequest(h, "POST", "/v1/projects/demo/notification-preference", "owner", origin, "notify-pref", `{"mode":"muted","version":0}`, nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/messages/read-state", "owner", "", "read-ack", `{"cursor":1,"version":0}`, nil), 403)
	assert(hostRequest(h, "POST", "/v1/projects/demo/messages/read-state", "owner", origin, "read-ack", `{"cursor":1,"version":0}`, nil), 200)
	assert(hostRequest(h, "GET", "/v1/projects/demo/graph", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/subscriptions", "owner", origin, "sub", `{"id":"console","start_after":0}`, nil), 200)
	assert(hostRequest(h, "POST", "/v1/projects/demo/subscriptions/console/poll", "owner", origin, "", `{"limit":10}`, nil), 200)
	w = hostRequest(h, "POST", "/v1/workspaces/default/tokens", "owner", origin, "token", `{"name":"ci","scopes":["read"],"expires_in_days":7}`, nil)
	assert(w, 200)
	var created CreatedAccessToken
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Secret == "" || created.Token.ID == "" {
		t.Fatalf("token=%+v err=%v", created, err)
	}
	assert(hostRequest(h, "GET", "/v1/workspaces/default/tokens", "owner", "", "", "", nil), 200)
	assert(hostRequest(h, "POST", "/v1/workspaces/default/tokens/"+created.Token.ID+"/revoke", "owner", origin, "token-revoke", `{}`, nil), 200)
	// These are deliberately absent from the host route list, even for an
	// authenticated organization owner; internal fixtures cannot be exposed.
	for _, path := range []string{"/v1/projects/demo/mock-harnesses", "/v1/projects/demo/tasks/task/claim", "/v1/projects/demo/tasks/task/start", "/v1/projects/demo/tasks/task/result", "/v1/projects/demo/tasks/task/revision", "/v1/workspaces/default/agents"} {
		assert(hostRequest(h, "POST", path, "owner", origin, "blocked", `{}`, nil), 404)
	}
	assert(hostRequest(h, "GET", "/v1/projects/demo/graph", "viewer", "", "", "", func(r *http.Request) { r.Header.Set(OrganizationHeader, org.ID) }), 403)
	assert(hostRequest(h, "GET", "/v1/projects/demo/graph", "owner", "", "", "", func(r *http.Request) { r.Header.Set("X-Actor-ID", "arbitrary") }), 200)
}

func TestHostBodyPreparationPreservesCompleteBoundedJSON(t *testing.T) {
	const body = `{"name":"sample"}`
	r := httptest.NewRequest(http.MethodPost, "http://localhost:14000", strings.NewReader(body))
	r.ContentLength = -1
	if err := PrepareHostBody(r, MaxHostBodyBytes); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r.Body)
	if err != nil || string(data) != body || r.ContentLength != int64(len(body)) {
		t.Fatalf("body=%q length=%d err=%v", data, r.ContentLength, err)
	}
}

func TestHostPublicOriginIsExplicitAndForwardedHeadersAreNotTrusted(t *testing.T) {
	s := setup(t)
	defaultHandler, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	defaultHandler = must(t, defaultHandler, err)
	w := hostRequest(defaultHandler, "POST", "/v1/organizations", "owner", "https://localhost:14000", "bootstrap", `{"name":"Personal"}`, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") })
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "https://example.test")
	h = must(t, h, err)
	w = hostRequest(h, "POST", "/v1/organizations", "owner", "https://example.test", "bootstrap", `{"name":"Personal"}`, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := NewHostHTTPHandler(s, verifyFixtureSession, "https://example.test/path"); err == nil {
		t.Fatal("accepted invalid public origin")
	}
}

func TestHostAccountRechecksIdentityAndLocalIncarnation(t *testing.T) {
	current := HostAccount{Owner: "basic", ID: "alice", Name: "alice", CreatedAt: "2026-11-30T00:00:00Z", Active: true}
	id, err := VerifyHostAccount("openagent:basic", true, current, current)
	id = must(t, id, err)
	if id.Provider == "" || id.Subject == "" {
		t.Fatal(id)
	}
	changed := current
	changed.CreatedAt = "2026-11-30T01:00:00Z"
	_, err = VerifyHostAccount("openagent:basic", true, current, changed)
	requireError(t, err, ErrDenied)
	changed = current
	changed.Active = false
	_, err = VerifyHostAccount("openagent:basic", true, current, changed)
	requireError(t, err, ErrDenied)
	changed = current
	changed.ID = "different"
	_, err = VerifyHostAccount("casdoor:issuer", false, current, changed)
	requireError(t, err, ErrDenied)
}

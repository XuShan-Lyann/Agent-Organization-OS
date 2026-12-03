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
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestHumanSessionBoundary(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "sessions.db"))
	s = must(t, s, err)
	defer s.Close()
	owner := SessionIdentity{Provider: "verified-provider", Subject: "owner"}
	guest := SessionIdentity{Provider: "verified-provider", Subject: "guest"}
	ownerID, ownerOrg, err := sessionActor(owner)
	if err != nil {
		t.Fatal(err)
	}
	guestID, guestOrg, err := sessionActor(guest)
	if err != nil || guestID == ownerID || guestOrg == ownerOrg {
		t.Fatal("session identities must be distinct")
	}
	otherID, _, err := sessionActor(SessionIdentity{Provider: "different-provider", Subject: owner.Subject})
	if err != nil || otherID == ownerID {
		t.Fatal("provider namespace must affect identity")
	}
	// These literal authorization headers exist only in the test. Production
	// callers must pass the host's verified session callback instead.
	h := NewHumanHTTPHandler(s, func(r *http.Request) (SessionIdentity, error) {
		switch r.Header.Get("Authorization") {
		case "session-owner":
			return owner, nil
		case "session-guest":
			return guest, nil
		default:
			return SessionIdentity{}, ErrDenied
		}
	})
	call := func(method, path, auth, org, key, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", auth)
		r.Header.Set(OrganizationHeader, org)
		r.Header.Set("Idempotency-Key", key)
		// A client-supplied actor header must never select the actor.
		r.Header.Set("X-Actor-ID", ownerID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	call("GET", "/v1/me", "", "", "", "", 401)
	call("POST", "/v1/organizations", "session-owner", "", "bootstrap", `{"name":"Owner org"}`, 200)
	call("POST", "/v1/organizations", "session-guest", ownerOrg, "try-bootstrap", `{"name":"Foreign"}`, 401)
	call("GET", "/v1/projects", "session-guest", ownerOrg, "", "", 403)
	call("POST", "/v1/projects", "session-owner", "", "project", `{"id":"demo","name":"Demo"}`, 200)
	call("POST", "/v1/workspaces/default/members", "session-owner", "", "grant", `{"actor_id":"`+guestID+`","role":"viewer"}`, 200)
	w := call("GET", "/v1/projects", "session-guest", ownerOrg, "", "", 200)
	var projects []Project
	if err := json.Unmarshal(w.Body.Bytes(), &projects); err != nil || len(projects) != 1 || projects[0].ID != "demo" {
		t.Fatalf("projects=%v err=%v", projects, err)
	}
	call("POST", "/v1/projects", "session-guest", ownerOrg, "project-guest", `{"id":"guest","name":"Guest"}`, 403)
	call("POST", "/v1/projects/demo/tasks/task/claim", "session-owner", ownerOrg, "claim", `{"version":1,"lease_seconds":30}`, 403)
	call("POST", "/v1/workspaces/default/members", "session-owner", "", "revoke", `{"actor_id":"`+guestID+`","role":"none"}`, 200)
	call("GET", "/v1/projects", "session-guest", ownerOrg, "", "", 403)
}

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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func request(h http.Handler, method, path, auth, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", auth)
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDecodeRejectsNullAndEmptyBodies(t *testing.T) {
	for _, body := range []string{"", "   ", "null", " null "} {
		req := httptest.NewRequest("POST", "/v1/test", strings.NewReader(body))
		var target struct {
			Name string `json:"name"`
		}
		if err := decode(req, &target); !errors.Is(err, ErrInvalid) {
			t.Fatalf("decode(%q) err = %v, want ErrInvalid", body, err)
		}
	}
	req := httptest.NewRequest("POST", "/v1/test", strings.NewReader(`{"name":"ok"}`))
	var target struct {
		Name string `json:"name"`
	}
	if err := decode(req, &target); err != nil || target.Name != "ok" {
		t.Fatalf("valid decode = %+v err=%v", target, err)
	}
}

func TestHTTPContract(t *testing.T) {
	s := setup(t)
	// Test-only resolver; no production authentication is implemented here.
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		switch r.Header.Get("Authorization") {
		case "test-human":
			return operator, nil
		case "test-mock":
			return mock, nil
		default:
			return Principal{}, ErrDenied
		}
	})
	assert := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d want %d, body=%s", w.Code, code, w.Body.String())
		}
	}
	assert(request(h, "GET", "/v1/projects", "", "", ""), 401)
	assert(request(NewHTTPHandler(s, nil), "GET", "/v1/projects", "", "", ""), 503)
	assert(request(h, "POST", "/v1/projects", "test-mock", "project-new", `{"id":"new","name":"New"}`), 403)
	assert(request(h, "POST", "/v1/projects", "test-human", "project-new", `{"id":"new","name":"New","tenant_id":"org-b"}`), 400)
	assert(request(h, "POST", "/v1/projects", "test-human", "", `{"id":"new","name":"New"}`), 400)
	assert(request(h, "POST", "/v1/projects", "test-human", "project-new", `{"id":"new","name":"New"}`), 200)
	assert(request(h, "POST", "/v1/projects", "test-human", "project-new", `{"id":"new","name":"New"}`), 200)
	assert(request(h, "POST", "/v1/projects", "test-human", "project-new", `{"id":"other","name":"Other"}`), 409)
	assert(request(h, "GET", "/v1/workspaces/default/budget", "test-human", "", ""), 200)
	assert(request(h, "POST", "/v1/workspaces/default/budget", "test-human", "quota", `{"version":1,"limit":10}`), 200)
	assert(request(h, "POST", "/v1/projects/demo/tasks", "test-human", "new-task", `{"id":"one","title":"Task","objective":"Fixture","acceptance":"Review","budget":10}`), 200)
	assert(request(h, "POST", "/v1/projects/demo/tasks", "test-human", "over-quota", `{"id":"two","title":"Task","objective":"Fixture","acceptance":"Review","budget":1}`), 409)
	assert(request(h, "GET", "/v1/workspaces/default/budget/events", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/tasks/one/deliverables", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/graph", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/events?limit=2", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/events?limit=0", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/events?after=1&after=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/events?limit=1&limit=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/subscriptions", "test-mock", "", ""), 403)
	assert(request(h, "POST", "/v1/projects/demo/subscriptions", "test-human", "subscription", `{"id":"console","start_after":0}`), 200)
	assert(request(h, "GET", "/v1/projects/demo/subscriptions/console", "test-human", "", ""), 200)
	assert(request(h, "POST", "/v1/projects/demo/subscriptions/console/poll", "test-human", "", `{"limit":0}`), 400)
	w := request(h, "POST", "/v1/projects/demo/subscriptions/console/poll", "test-human", "", `{"limit":2}`)
	assert(w, 200)
	var batch EventBatch
	if err := json.Unmarshal(w.Body.Bytes(), &batch); err != nil || len(batch.Events) != 2 {
		t.Fatalf("batch=%+v err=%v", batch, err)
	}
	ack, err := json.Marshal(AcknowledgeEvents{Version: batch.Subscription.Version, Cursor: batch.Events[len(batch.Events)-1].Sequence})
	if err != nil {
		t.Fatal(err)
	}
	assert(request(h, "POST", "/v1/projects/demo/subscriptions/console/ack", "test-human", "ack", string(ack)), 200)
	assert(request(h, "POST", "/v1/projects/demo/tasks/one/claim", "test-mock", "claim", `{"version":1,"lease_seconds":30}`), 200)
	assert(request(h, "POST", "/v1/projects/demo/tasks/one/claim", "test-mock", "other-claim", `{"version":1,"lease_seconds":30}`), 409)
	assert(request(h, "POST", "/v1/projects/demo/tasks/one/review", "test-mock", "review", `{"version":2,"approve":true}`), 403)
}

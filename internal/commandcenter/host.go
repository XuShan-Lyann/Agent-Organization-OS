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
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
)

const (
	HostPrefix             = "/api/command-center"
	MCPPath                = HostPrefix + "/mcp"
	MaxHostBodyBytes int64 = 64 << 10
)

var ErrHostBodyTooLarge = errors.New("host request body too large")

// PrepareHostBody validates the complete size-limited request before any
// framework body-copy operation. It replaces the body only after a complete
// successful read, so an oversized or interrupted request is never truncated
// into a seemingly valid command.
func PrepareHostBody(r *http.Request, limit int64) error {
	if limit <= 0 || limit > MaxHostBodyBytes {
		return ErrInvalid
	}
	if r.ContentLength > limit {
		return ErrHostBodyTooLarge
	}
	if r.Body == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	_ = r.Body.Close()
	if int64(len(body)) > limit {
		return ErrHostBodyTooLarge
	}
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return nil
}

type HostRoute struct {
	Path    string
	Methods []string
}

// HostRoutes is the explicitly mounted human surface. Fixture claims,
// execution transitions and result submission are internal test contracts and
// are not registered in the host application's router.
func HostRoutes() []HostRoute {
	return []HostRoute{
		{"/v1/me", []string{http.MethodGet}},
		{"/v1/capabilities", []string{http.MethodGet}},
		{"/v1/organizations", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/pause", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/resume", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/archive", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/cancel", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/members", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/agents", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/agents/{agent}/runtime", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/agents/{agent}/runtime/switch", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/roles", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/roles/{role}", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/role-templates", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/role-templates/import", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/agents/{agent}/role", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/agents/{agent}/role/unbind", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/notifications", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/devices", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/devices/{device}/revoke", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/devices/{device}/deliveries", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/devices/{device}/deliveries/ack", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/budget", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/budget/events", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/subscriptions/quotas", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/subscriptions/{subscription}/quota", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/tokens", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/tokens/{token}/revoke", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/tokens/{token}/rotate", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/mcp-calls", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/mcp-calls/archive", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/mcp-calls/archive/purge", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/policies", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/proposals", []string{http.MethodGet, http.MethodPost}},
		{"/v1/workspaces/{workspace}/proposals/{proposal}/decide", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/knowledge", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/knowledge/{entry}/decide", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/knowledge/{entry}/deprecate", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/knowledge/{entry}/revoke", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/knowledge/{entry}/redact", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/knowledge/{entry}/versions", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/team-matrix", []string{http.MethodGet}},
		{"/v1/workspaces/{workspace}/teams", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/teams/{team}", []string{http.MethodPost}},
		{"/v1/workspaces/{workspace}/teams/{team}/assignments", []string{http.MethodPost}},
		{"/v1/governance-events", []string{http.MethodGet}},
		{"/v1/projects", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/pause", []string{http.MethodPost}},
		{"/v1/projects/{project}/resume", []string{http.MethodPost}},
		{"/v1/projects/{project}/archive", []string{http.MethodPost}},
		{"/v1/projects/{project}/cancel", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks", []string{http.MethodPost}},
		{"/v1/projects/{project}/knowledge", []string{http.MethodPost}},
		{"/v1/projects/{project}/graph", []string{http.MethodGet}},
		{"/v1/projects/{project}/ide-workspace", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/deliverables", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/facts", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/recovery-evidence", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/recovery-evidence/compare", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/diagnostics/evidence", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/verify", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/draft/edit", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/publish", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/dependencies", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/harness-handoff", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/harness-handoffs", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/artifacts/{version}/content", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/cancel", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/increase-budget", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/objections", []string{http.MethodGet}},
		{"/v1/projects/{project}/tasks/{task}/objections/{objection}/disposition", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/context-notes", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/retry", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/reassign", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/defer-quota", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/cancel-request", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/control", []string{http.MethodPost}},
		{"/v1/projects/{project}/tasks/{task}/control/release", []string{http.MethodPost}},
		{"/v1/projects/{project}/events", []string{http.MethodGet}},
		{"/v1/projects/{project}/replay", []string{http.MethodGet}},
		{"/v1/projects/{project}/traces", []string{http.MethodGet}},
		{"/v1/projects/{project}/metrics", []string{http.MethodGet}},
		{"/v1/projects/{project}/attention", []string{http.MethodGet}},
		{"/v1/projects/{project}/capability-stats", []string{http.MethodGet}},
		{"/v1/projects/{project}/diagnostics/conflicts", []string{http.MethodPost}},
		{"/v1/projects/{project}/messages", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/messages/{message}/redact", []string{http.MethodPost}},
		{"/v1/projects/{project}/message-retention", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/message-retention/candidates", []string{http.MethodGet}},
		{"/v1/projects/{project}/messages/read-state", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/notification-preference", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/stream", []string{http.MethodGet}},
		{"/v1/projects/{project}/subscriptions", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/subscriptions/{subscription}", []string{http.MethodGet}},
		{"/v1/projects/{project}/subscriptions/{subscription}/poll", []string{http.MethodPost}},
		{"/v1/projects/{project}/subscriptions/{subscription}/ack", []string{http.MethodPost}},
		{"/v1/projects/{project}/webhooks", []string{http.MethodGet, http.MethodPost}},
		{"/v1/projects/{project}/webhooks/{webhook}/disable", []string{http.MethodPost}},
		{"/v1/projects/{project}/webhooks/deliveries", []string{http.MethodGet}},
	}
}

func IsHostPath(p string) bool {
	return p == HostPrefix || strings.HasPrefix(p, HostPrefix+"/")
}

type HostAccount struct {
	Owner     string
	ID        string
	Name      string
	CreatedAt string
	Active    bool
}

// VerifyHostAccount binds the session to a freshly checked account. For the
// built-in provider, runtime names are not immutable IDs; the creation stamp
// is required as an additional incarnation discriminator.
func VerifyHostAccount(provider string, local bool, session, current HostAccount) (SessionIdentity, error) {
	if !session.Active || !current.Active || !validText(provider, 500) || !validText(current.Owner, 100) || !validText(current.ID, 200) || !validText(current.Name, 100) || session.Owner != current.Owner || session.ID != current.ID || session.Name != current.Name {
		return SessionIdentity{}, ErrDenied
	}
	if local && (!validText(current.CreatedAt, 100) || session.CreatedAt != current.CreatedAt) {
		return SessionIdentity{}, ErrDenied
	}
	created := ""
	if local {
		created = current.CreatedAt
	}
	// Structured encoding avoids ambiguous concatenations of account fields.
	subject, err := json.Marshal([]string{current.Owner, current.ID, created})
	if err != nil {
		return SessionIdentity{}, err
	}
	identity := SessionIdentity{Provider: provider, Subject: string(subject), AccountName: current.Name}
	if _, _, err := sessionActor(identity); err != nil {
		return SessionIdentity{}, err
	}
	return identity, nil
}

type hostOrigin struct {
	scheme string
	host   string
}

func parseHostOrigin(value string) (hostOrigin, error) {
	u, err := url.Parse(value)
	if err != nil || u == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return hostOrigin{}, ErrInvalid
	}
	return hostOrigin{scheme: u.Scheme, host: strings.ToLower(u.Host)}, nil
}

func allowedHostOrigin(r *http.Request, configured *hostOrigin) bool {
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return r.Method == http.MethodGet
	}
	if len(values) != 1 {
		return false
	}
	actual, err := parseHostOrigin(values[0])
	if err != nil {
		return false
	}
	expected := hostOrigin{scheme: "http", host: strings.ToLower(r.Host)}
	if r.TLS != nil {
		expected.scheme = "https"
	}
	// Forwarded headers do not establish trust. A TLS-terminating proxy must
	// have its public origin explicitly configured by the host operator.
	if configured != nil {
		expected = *configured
	}
	return actual == expected
}

func hasAlternativeCredentials(r *http.Request) bool {
	if len(r.Header.Values("Authorization")) != 0 {
		return true
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return true
	}
	for _, name := range []string{"accessToken", "access_token", "clientId", "clientSecret", "client_id", "client_secret"} {
		if query.Has(name) {
			return true
		}
	}
	return false
}

// NewHostHTTPHandler mounts only human record management and read/cursor
// operations, behind verified sessions and same-origin browser writes.
func NewHostHTTPHandler(store *Store, verify VerifySession, publicOrigin string) (http.Handler, error) {
	var configured *hostOrigin
	if publicOrigin != "" {
		origin, err := parseHostOrigin(publicOrigin)
		if err != nil {
			return nil, err
		}
		configured = &origin
	}
	// The outer wrapper below rejects cross-origin and fetch-site violations
	// before the request reaches the inner handler. Disabling the inner
	// WebSocket check here avoids a second, scheme-sensitive check that would
	// reject a TLS-terminating proxy's configured public origin.
	inner := http.StripPrefix(HostPrefix, newHumanHTTPHandler(store, verify, func(*http.Request) bool { return true }))
	mux := http.NewServeMux()
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			mux.Handle(method+" "+HostPrefix+route.Path, inner)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if (r.Method != http.MethodGet && r.Method != http.MethodPost) || !IsHostPath(r.URL.Path) || r.URL.RawPath != "" || path.Clean(r.URL.Path) != r.URL.Path {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		_, matched := mux.Handler(r)
		if matched == "" {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		if hasAlternativeCredentials(r) {
			writeError(w, http.StatusUnauthorized, "session_required")
			return
		}
		fetchSite := r.Header.Get("Sec-Fetch-Site")
		if (fetchSite != "" && fetchSite != "same-origin" && !(fetchSite == "none" && r.Method == http.MethodGet)) || !allowedHostOrigin(r, configured) {
			writeError(w, http.StatusForbidden, "origin_denied")
			return
		}
		if r.Method == http.MethodPost {
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "json_required")
				return
			}
			if err := PrepareHostBody(r, MaxHostBodyBytes); errors.Is(err, ErrHostBodyTooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, "body_too_large")
				return
			} else if err != nil {
				writeError(w, http.StatusBadRequest, "validation")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}), nil
}

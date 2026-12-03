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
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// SessionIdentity must originate from the host application's verified session.
// Provider must be a stable, server-selected identity namespace, and Subject
// its immutable account identifier. Neither field comes from request headers.
type SessionIdentity struct {
	Provider string
	Subject  string
	// AccountName is the provider lookup name of the verified account. It is
	// used only to re-read the account before a personal access token is
	// accepted; Subject remains the immutable identity discriminator.
	AccountName string
}

type VerifySession func(*http.Request) (SessionIdentity, error)

const OrganizationHeader = "X-Command-Center-Organization"

func sessionActor(identity SessionIdentity) (string, string, error) {
	if !validText(identity.Provider, 500) || !validText(identity.Subject, 500) || strings.ContainsRune(identity.Provider, 0) || strings.ContainsRune(identity.Subject, 0) {
		return "", "", ErrDenied
	}
	digest := sha256.Sum256([]byte(identity.Provider + "\x00" + identity.Subject))
	id := hex.EncodeToString(digest[:])
	return "user-" + id, "org-" + id, nil
}

// NewHumanHTTPHandler is a session-only integration boundary. Organization
// selection never grants membership, and personal organization creation is
// restricted to the deterministic organization id belonging to the session.
// This adapter does not issue credentials for registered mock identities.
func NewHumanHTTPHandler(store *Store, verify VerifySession) http.Handler {
	return newHumanHTTPHandler(store, verify, nil)
}

// newHumanHTTPHandler lets the host adapter opt out of the inner WebSocket
// origin check after the outer handler has enforced the configured public
// origin. Direct callers keep the default same-origin check.
func newHumanHTTPHandler(store *Store, verify VerifySession, checkOrigin func(*http.Request) bool) http.Handler {
	return newHTTPHandler(store, humanAuthenticate(verify), checkOrigin)
}

func humanAuthenticate(verify VerifySession) Authenticate {
	return func(r *http.Request) (Principal, error) {
		if verify == nil {
			return Principal{}, ErrDenied
		}
		identity, err := verify(r)
		if err != nil {
			return Principal{}, err
		}
		actor, personalOrg, err := sessionActor(identity)
		if err != nil {
			return Principal{}, err
		}
		selected := r.Header.Get(OrganizationHeader)
		if selected == "" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/stream") {
			// Browsers cannot set custom headers on a WebSocket handshake. The
			// organization is only a lookup scope, never a credential, and the
			// store still rechecks membership and project read permission.
			values := r.URL.Query()["organization"]
			if len(values) > 1 {
				return Principal{}, ErrDenied
			}
			if len(values) == 1 {
				selected = values[0]
			}
		}
		if selected == "" {
			selected = personalOrg
		}
		if !validID(selected) {
			return Principal{}, ErrDenied
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/organizations" && selected != personalOrg {
			return Principal{}, ErrDenied
		}
		return Principal{
			TenantID: selected, ActorID: actor, Kind: Human,
			HostProvider: identity.Provider, HostSubject: identity.Subject, HostName: identity.AccountName,
		}, nil
	}
}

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

package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/beego/beego/logs"
	"github.com/gorilla/websocket"
	"github.com/the-open-agent/openagent/auth"
	"github.com/the-open-agent/openagent/conf"
	"github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/object"
)

var (
	commandCenterStore          *commandcenter.Store
	commandCenterHandler        http.Handler
	commandCenterMCPHandler     http.Handler
	commandCenterWebhookHandler http.Handler
	commandCenterA2AHandler     http.Handler
	commandCenterStopRecovery   func()
)

type commandCenterSessionKey struct{}

// InitCommandCenter is called before the host begins serving requests. The
// database is independent of the host database, and the feature is opt-in.
func InitCommandCenter() error {
	if !conf.GetConfigBool("commandCenterEnabled") {
		return nil
	}
	location := conf.GetConfigString("commandCenterDatabasePath")
	if location == "" {
		location = filepath.Join("data", "commandcenter", "commandcenter.db")
	}
	location, err := filepath.Abs(location)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(location), 0o700); err != nil {
		return err
	}
	// SSH adapters and HMAC webhooks resolve credentials through a host-held
	// store. A configured directory is mounted at dial time; without it the
	// store stays nil and those features fail closed.
	var secrets commandcenter.SecretResolver
	if dir := conf.GetConfigString("commandCenterSecretsDir"); strings.TrimSpace(dir) != "" {
		resolver, err := commandcenter.NewDirectorySecretResolver(dir)
		if err != nil {
			return err
		}
		secrets = resolver
	} else {
		logs.Warn("commandcenter: commandCenterSecretsDir is not configured; SSH adapters and HMAC webhooks fail closed")
	}
	store, err := commandcenter.OpenWithSecrets(location, secrets)
	if err != nil {
		return err
	}
	if rt := strings.TrimSpace(conf.GetConfigString("commandCenterContainerRuntime")); rt != "" {
		if err := store.SetContainerRuntime(commandcenter.ContainerRuntimeConfig{Binary: rt}); err != nil {
			store.Close()
			return err
		}
	}
	store.SetActorVerifier(verifyCommandCenterActor)
	handler, err := commandcenter.NewHostHTTPHandler(store, verifyCommandCenterSession, conf.GetConfigString("commandCenterPublicOrigin"))
	if err != nil {
		store.Close()
		return err
	}
	commandCenterStore, commandCenterHandler = store, handler
	commandCenterMCPHandler = commandcenter.NewMCPHandler(store)
	commandCenterWebhookHandler = commandcenter.NewWebhookHandler(store)
	commandCenterA2AHandler = commandcenter.NewA2AHandler(store)
	commandCenterStopRecovery = store.StartAutoRecovery(context.Background(), 15*time.Second)
	return nil
}

func CloseCommandCenter() error {
	if commandCenterStopRecovery != nil {
		commandCenterStopRecovery()
		commandCenterStopRecovery = nil
	}
	if commandCenterStore != nil {
		return commandCenterStore.Close()
	}
	return nil
}

func hostAccount(user *auth.User) commandcenter.HostAccount {
	if user == nil {
		return commandcenter.HostAccount{}
	}
	return commandcenter.HostAccount{
		Owner: user.Owner, ID: user.Id, Name: user.Name, CreatedAt: user.CreatedTime,
		Active: !user.IsDeleted && !user.IsForbidden && user.Type != "anonymous-user",
	}
}

func verifyCommandCenterSession(r *http.Request) (commandcenter.SessionIdentity, error) {
	user, _ := r.Context().Value(commandCenterSessionKey{}).(*auth.User)
	session := hostAccount(user)
	if user == nil || !session.Active {
		return commandcenter.SessionIdentity{}, commandcenter.ErrDenied
	}
	if user.Owner == object.UserOwner {
		if !object.IsSigninEnabled() {
			return commandcenter.SessionIdentity{}, commandcenter.ErrDenied
		}
		fresh, err := object.GetUserByRuntimeName(user.Name)
		if err != nil || fresh == nil {
			return commandcenter.SessionIdentity{}, commandcenter.ErrDenied
		}
		current := fresh.ToCasdoorUser()
		return commandcenter.VerifyHostAccount("openagent:basic", true, session, hostAccount(&current))
	}
	issuer := conf.GetIssuer()
	if issuer == "" || !conf.IsCasdoorAvailable() {
		return commandcenter.SessionIdentity{}, commandcenter.ErrDenied
	}
	// A deleted, forbidden or replaced account must not retain access through
	// old claims. Recheck against the configured identity provider every time.
	fresh, err := auth.GetUser(user.Name)
	if err != nil || fresh == nil {
		return commandcenter.SessionIdentity{}, commandcenter.ErrDenied
	}
	return commandcenter.VerifyHostAccount("casdoor:"+issuer, false, session, hostAccount(fresh))
}

// verifyCommandCenterActor is the personal-access-token counterpart of
// verifyCommandCenterSession. A token stores the host-account incarnation that
// created it; this callback re-reads that account from its provider and
// re-runs the same owner/id/name/created-at checks. A disabled or deleted
// account therefore invalidates all of its tokens immediately, without waiting
// for the token to expire or for a workspace owner to revoke it manually.
func verifyCommandCenterActor(_ context.Context, provider, subject, name string) error {
	var fields []string
	if err := json.Unmarshal([]byte(subject), &fields); err != nil || len(fields) != 3 {
		return commandcenter.ErrDenied
	}
	if name == "" || len(name) > 500 {
		return commandcenter.ErrDenied
	}
	session := commandcenter.HostAccount{Owner: fields[0], ID: fields[1], Name: name, CreatedAt: fields[2], Active: true}
	if provider == "openagent:basic" {
		if fields[0] != object.UserOwner || !object.IsSigninEnabled() {
			return commandcenter.ErrDenied
		}
		fresh, err := object.GetUserByRuntimeName(name)
		if err != nil || fresh == nil {
			return commandcenter.ErrDenied
		}
		current := fresh.ToCasdoorUser()
		if _, err := commandcenter.VerifyHostAccount(provider, true, session, hostAccount(&current)); err != nil {
			return commandcenter.ErrDenied
		}
		return nil
	}
	if !strings.HasPrefix(provider, "casdoor:") {
		return commandcenter.ErrDenied
	}
	if strings.TrimPrefix(provider, "casdoor:") != conf.GetIssuer() || !conf.IsCasdoorAvailable() {
		return commandcenter.ErrDenied
	}
	fresh, err := auth.GetUser(name)
	if err != nil || fresh == nil {
		return commandcenter.ErrDenied
	}
	if _, err := commandcenter.VerifyHostAccount(provider, false, session, hostAccount(fresh)); err != nil {
		return commandcenter.ErrDenied
	}
	return nil
}

func commandCenterError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// CommandCenter delegates only the explicitly registered host routes. It
// takes identity from Beego's existing authenticated session, not from the
// request payload, query string or a caller-supplied actor header.
func (c *ApiController) CommandCenter() {
	if commandCenterHandler == nil {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if conf.IsDemoMode() && c.Ctx.Request.Method == http.MethodPost {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusForbidden, "demo_read_only")
		return
	}
	user := c.GetSessionUser()
	if user == nil {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusUnauthorized, "authentication_required")
		return
	}
	r := c.Ctx.Request.WithContext(context.WithValue(c.Ctx.Request.Context(), commandCenterSessionKey{}, user))
	upgrade := websocket.IsWebSocketUpgrade(c.Ctx.Request)
	commandCenterHandler.ServeHTTP(c.Ctx.ResponseWriter, r)
	if upgrade {
		// A successful upgrade hijacks the connection and writes the 101
		// response outside Beego's ResponseWriter. Tell Beego the response has
		// already started so it does not append an HTTP body to the socket.
		c.Ctx.ResponseWriter.Started = true
	}
}

// CommandCenterMCP is the external MCP surface. It has no host session: the
// handler requires a workspace-scoped bearer token, re-checks membership and
// role on every call, and writes a durable audit row for every tool call.
func (c *ApiController) CommandCenterMCP() {
	if commandCenterMCPHandler == nil {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if conf.IsDemoMode() {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusForbidden, "demo_read_only")
		return
	}
	commandCenterMCPHandler.ServeHTTP(c.Ctx.ResponseWriter, c.Ctx.Request)
	// The handler writes the complete response (including JSON-RPC errors).
	// Mark it started so Beego does not append a second body.
	c.Ctx.ResponseWriter.Started = true
}

// CommandCenterWebhook is the external inbound webhook receiver. It verifies
// bearer or HMAC-SHA256 credentials and maps external events into governed
// task creation or project messages under the webhook's budget and action cap.
func (c *ApiController) CommandCenterWebhook() {
	if commandCenterWebhookHandler == nil {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if conf.IsDemoMode() {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusForbidden, "demo_read_only")
		return
	}
	commandCenterWebhookHandler.ServeHTTP(c.Ctx.ResponseWriter, c.Ctx.Request)
	c.Ctx.ResponseWriter.Started = true
}

// CommandCenterA2A exposes the workspace team as a governed composite agent
// using the same ccpat_ workspace access tokens as MCP.
func (c *ApiController) CommandCenterA2A() {
	if commandCenterA2AHandler == nil {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if conf.IsDemoMode() {
		commandCenterError(c.Ctx.ResponseWriter, http.StatusForbidden, "demo_read_only")
		return
	}
	commandCenterA2AHandler.ServeHTTP(c.Ctx.ResponseWriter, c.Ctx.Request)
	c.Ctx.ResponseWriter.Started = true
}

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
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

// The event stream is a read-only tail of the append-only project event log.
// It never advances a durable subscription cursor, never mutates a task and
// never calls an adapter: reconnect with `after` is the whole resume protocol.
const (
	eventStreamPageSize      = 100
	eventStreamPagesPerBurst = 4
	eventStreamCatchupDelay  = 10 * time.Millisecond
	eventStreamPollInterval  = 2 * time.Second
	eventStreamPingInterval  = 20 * time.Second
	eventStreamPongTimeout   = 45 * time.Second
	eventStreamMaxAge        = 15 * time.Minute
	eventStreamWriteTimeout  = 10 * time.Second
	eventStreamHandshakeTime = 5 * time.Second
	eventStreamReadLimit     = 4 << 10
)

type streamMessage struct {
	Type            string `json:"type"`
	ProtocolVersion string `json:"protocol_version,omitempty"`
	Cursor          int64  `json:"cursor"`
	Event           *Event `json:"event,omitempty"`
}

// CheckOrigin is set per request from HTTP.checkOrigin. NewHTTPHandler defaults
// to the same-origin check so a directly mounted handler is not vulnerable to
// cross-site WebSocket hijacking; NewHostHTTPHandler opts out only after its
// outer wrapper has enforced the configured public origin.
var eventStreamUpgrader = websocket.Upgrader{
	HandshakeTimeout: eventStreamHandshakeTime,
	ReadBufferSize:   1024,
	WriteBufferSize:  4 << 10,
}

// Done closes when the store shuts down. Long-lived readers select on it so
// they stop before the database is closed.
func (s *Store) Done() <-chan struct{} { return s.done }

func (a *HTTP) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if a.store == nil || a.auth == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	select {
	case <-a.store.Done():
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	default:
	}
	p, err := a.auth(r)
	if err != nil || !validID(p.TenantID) || !validID(p.ActorID) || (p.Kind != Human && p.Kind != Mock) {
		writeError(w, http.StatusUnauthorized, "authentication_required")
		return
	}
	if err := authorize(p, Human); err != nil {
		writeError(w, http.StatusForbidden, "authorization")
		return
	}
	project := r.PathValue("project")
	after, task, err := streamQuery(r)
	if err != nil || !validID(project) {
		writeError(w, http.StatusBadRequest, "validation")
		return
	}
	ctx := r.Context()
	// Validate scope and current authorization before the upgrade so a denied
	// caller gets a normal HTTP status instead of an accepted socket.
	if task != "" {
		if _, err := a.store.GetTask(ctx, p, project, task); err != nil {
			writeStoreError(w, err)
			return
		}
	} else if _, err := a.store.Events(ctx, p, project, after, 1); err != nil {
		writeStoreError(w, err)
		return
	}
	lease, err := a.store.eventStreams.acquire(p, project)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer lease.release()
	select {
	case <-a.store.Done():
		writeError(w, http.StatusServiceUnavailable, "unavailable")
		return
	default:
	}
	upgrader := eventStreamUpgrader
	upgrader.CheckOrigin = a.checkOrigin
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	a.serveEventStream(ctx, p, project, task, after, conn, lease)
}

func streamQuery(r *http.Request) (int64, string, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", ErrInvalid
	}
	if len(query["after"]) > 1 || len(query["task"]) > 1 {
		return 0, "", ErrInvalid
	}
	after := int64(0)
	if value := query.Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			return 0, "", ErrInvalid
		}
		after = parsed
	}
	task := query.Get("task")
	if task != "" && !validID(task) {
		return 0, "", ErrInvalid
	}
	return after, task, nil
}

func (a *HTTP) serveEventStream(ctx context.Context, p Principal, project, task string, after int64, conn *websocket.Conn, lease *eventStreamLease) {
	conn.SetReadLimit(eventStreamReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(eventStreamPongTimeout))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(eventStreamPongTimeout)) })
	// The client is not expected to send application messages. Draining the
	// socket is still required so control frames (close, ping, pong) are
	// processed and a half-closed peer is detected.
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		if _, _, err := conn.ReadMessage(); err == nil {
			closeStream(conn, websocket.ClosePolicyViolation, "read only")
		}
	}()
	if err := writeStream(conn, streamMessage{Type: "ready", ProtocolVersion: ProtocolVersion, Cursor: after}); err != nil {
		return
	}
	cursor := after
	pinged := time.Now()
	timer := time.NewTimer(0)
	defer timer.Stop()
	lifetime := time.NewTimer(eventStreamMaxAge)
	defer lifetime.Stop()
	wake := lease.wake()
	stopped := func() bool {
		// Prefer the shutdown status to a concurrent cancellation/read error.
		select {
		case <-a.store.Done():
			closeStream(conn, websocket.CloseGoingAway, "store closed")
			return true
		default:
		}
		select {
		case <-a.store.Done():
			closeStream(conn, websocket.CloseGoingAway, "store closed")
			return true
		case <-lifetime.C:
			closeStream(conn, websocket.CloseServiceRestart, "renew session")
			return true
		case <-ctx.Done():
			return true
		case <-readerDone:
			return true
		default:
			return false
		}
	}
	for {
		if stopped() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-a.store.Done():
			closeStream(conn, websocket.CloseGoingAway, "store closed")
			return
		case <-readerDone:
			return
		case <-lifetime.C:
			closeStream(conn, websocket.CloseServiceRestart, "renew session")
			return
		case <-wake:
		case <-timer.C:
		}
		// Capture before the first read: changes while reading leave a closed
		// generation to trigger a follow-up. Idle polling is only a fallback
		// for permission changes and changes made in another process.
		wake = lease.wake()
		catchup := false
		for page := 0; page < eventStreamPagesPerBurst; page++ {
			if stopped() {
				return
			}
			events, err := a.store.Events(ctx, p, project, cursor, eventStreamPageSize)
			if err != nil {
				if stopped() {
					return
				}
				switch {
				case errors.Is(err, ErrDenied), errors.Is(err, ErrNotFound):
					closeStream(conn, websocket.ClosePolicyViolation, "authorization")
				default:
					closeStream(conn, websocket.CloseInternalServerErr, "internal")
				}
				return
			}
			for _, event := range events {
				if stopped() {
					return
				}
				// Advance the cursor even for filtered-out tasks so a task
				// filter cannot re-read the same page forever.
				cursor = event.Sequence
				if task != "" && event.TaskID != task {
					continue
				}
				delivered := event
				if err := writeStream(conn, streamMessage{Type: "event", ProtocolVersion: ProtocolVersion, Cursor: delivered.Sequence, Event: &delivered}); err != nil {
					return
				}
			}
			if len(events) < eventStreamPageSize {
				catchup = false
				break
			}
			catchup = true
		}
		if time.Since(pinged) >= eventStreamPingInterval {
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(eventStreamWriteTimeout)); err != nil {
				return
			}
			if err := writeStream(conn, streamMessage{Type: "heartbeat", ProtocolVersion: ProtocolVersion, Cursor: cursor}); err != nil {
				return
			}
			pinged = time.Now()
		}
		if catchup {
			// A busy project must still yield between bounded backlog bursts.
			wake = nil
			timer.Reset(eventStreamCatchupDelay)
		} else {
			timer.Reset(eventStreamPollInterval)
		}
	}
}

func writeStream(conn *websocket.Conn, message streamMessage) error {
	_ = conn.SetWriteDeadline(time.Now().Add(eventStreamWriteTimeout))
	return conn.WriteJSON(message)
}

func closeStream(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
}

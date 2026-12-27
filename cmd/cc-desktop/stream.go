// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

const (
	maxDesktopStreamFrameBytes = 64 << 10
	desktopStreamReadyTimeout  = 10 * time.Second
	desktopStreamIdleTimeout   = 45 * time.Second
)

type desktopStreamFrame struct {
	Type   string
	Cursor int64
	Event  *cc.Event
}

// parseDesktopStreamFrame applies the same wire contract as the shared
// TypeScript client while ignoring unknown object fields for forward compatibility.
func parseDesktopStreamFrame(payload []byte, expectedProjectID string) (desktopStreamFrame, error) {
	if len(payload) > maxDesktopStreamFrameBytes {
		return desktopStreamFrame{}, errors.New("stream frame exceeds 64 KiB limit")
	}
	var wire struct {
		Type            string    `json:"type"`
		ProtocolVersion string    `json:"protocol_version"`
		Cursor          *int64    `json:"cursor"`
		Event           *cc.Event `json:"event"`
	}
	if err := json.Unmarshal(payload, &wire); err != nil {
		return desktopStreamFrame{}, fmt.Errorf("invalid stream frame JSON: %w", err)
	}
	if wire.ProtocolVersion != cc.ProtocolVersion {
		return desktopStreamFrame{}, fmt.Errorf("unsupported stream protocol_version: %q", wire.ProtocolVersion)
	}
	if wire.Cursor == nil || *wire.Cursor < 0 {
		return desktopStreamFrame{}, errors.New("stream frame cursor must be a non-negative integer")
	}
	frame := desktopStreamFrame{Type: wire.Type, Cursor: *wire.Cursor, Event: wire.Event}
	switch wire.Type {
	case "ready", "heartbeat":
		if wire.Event != nil {
			return desktopStreamFrame{}, fmt.Errorf("unexpected event payload on %s frame", wire.Type)
		}
		return frame, nil
	case "event":
		if wire.Event == nil {
			return desktopStreamFrame{}, errors.New("stream event frame missing event object")
		}
		event := wire.Event
		if event.Sequence < 0 || event.Sequence != *wire.Cursor ||
			event.Version != cc.ProtocolVersion || event.ProjectID != expectedProjectID ||
			event.ID == "" || event.TraceID == "" || event.Actor == "" || event.Type == "" ||
			event.CreatedAt < 0 || event.TaskVersion < 0 {
			return desktopStreamFrame{}, errors.New("stream event frame failed field or project validation")
		}
		return frame, nil
	default:
		return desktopStreamFrame{}, fmt.Errorf("unsupported stream frame type: %q", wire.Type)
	}
}

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func desktopStreamEventFixture(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"type":             "event",
		"protocol_version": "1.0",
		"cursor":           3,
		"event": map[string]any{
			"sequence":         3,
			"event_id":         "ev-3",
			"trace_id":         "trace-3",
			"protocol_version": "1.0",
			"project_id":       "proj-1",
			"task_id":          "task-1",
			"actor":            "operator",
			"type":             "task.updated",
			"state":            "running",
			"task_version":     3,
			"created_at":       1003,
		},
	}
}

func TestParseDesktopStreamFrameAcceptsProtocolFrames(t *testing.T) {
	for _, raw := range []string{
		`{"type":"ready","protocol_version":"1.0","cursor":0}`,
		`{"type":"heartbeat","protocol_version":"1.0","cursor":7}`,
	} {
		if _, err := parseDesktopStreamFrame([]byte(raw), "proj-1"); err != nil {
			t.Fatalf("valid frame rejected: %s: %v", raw, err)
		}
	}
	raw, err := json.Marshal(desktopStreamEventFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := parseDesktopStreamFrame(raw, "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if frame.Type != "event" || frame.Cursor != 3 || frame.Event == nil || frame.Event.ID != "ev-3" {
		t.Fatalf("unexpected event frame: %+v", frame)
	}
}

func TestParseDesktopStreamFrameFailsClosed(t *testing.T) {
	foreign := desktopStreamEventFixture(t)
	foreign["event"].(map[string]any)["project_id"] = "proj-2"
	foreignRaw, err := json.Marshal(foreign)
	if err != nil {
		t.Fatal(err)
	}
	mismatched := desktopStreamEventFixture(t)
	mismatched["event"].(map[string]any)["sequence"] = 4
	mismatchedRaw, err := json.Marshal(mismatched)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string][]byte{
		"malformed JSON":    []byte(`{"type":`),
		"trailing JSON":     []byte(`{"type":"ready","protocol_version":"1.0","cursor":0} {}`),
		"missing version":   []byte(`{"type":"ready","cursor":0}`),
		"wrong version":     []byte(`{"type":"ready","protocol_version":"2.0","cursor":0}`),
		"missing cursor":    []byte(`{"type":"ready","protocol_version":"1.0"}`),
		"negative cursor":   []byte(`{"type":"ready","protocol_version":"1.0","cursor":-1}`),
		"unexpected event":  []byte(`{"type":"heartbeat","protocol_version":"1.0","cursor":0,"event":{}}`),
		"missing event":     []byte(`{"type":"event","protocol_version":"1.0","cursor":1}`),
		"foreign project":   foreignRaw,
		"sequence mismatch": mismatchedRaw,
		"oversized frame":   []byte(strings.Repeat("x", maxDesktopStreamFrameBytes+1)),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseDesktopStreamFrame(raw, "proj-1"); err == nil {
				t.Fatal("expected protocol validation error")
			}
		})
	}
}

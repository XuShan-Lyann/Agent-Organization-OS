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
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func registerDevice(t *testing.T, s *Store, id, label string, platform DevicePlatform) Device {
	t.Helper()
	device, err := s.RegisterDevice(ctx, operator, "register-"+id, DefaultWorkspace, RegisterDevice{ID: id, Label: label, Platform: platform})
	return must(t, device, err)
}

func mustDeliveries(t *testing.T, s *Store, p Principal, workspace, device string, limit int) DeviceDeliveries {
	t.Helper()
	feed, err := s.Deliveries(ctx, p, workspace, device, limit)
	return must(t, feed, err)
}

func TestDeviceRegistrationOwnershipAndRevocation(t *testing.T) {
	s := setup(t)
	devices, err := s.Devices(ctx, operator, DefaultWorkspace)
	devices = must(t, devices, err)
	if len(devices.Items) != 0 {
		t.Fatalf("devices=%+v", devices)
	}

	phone := registerDevice(t, s, "phone", "Pixel", PlatformMobile)
	if phone.ActorID != operator.ActorID || phone.WorkspaceID != DefaultWorkspace || phone.RevokedAt != 0 ||
		phone.CreatedAt != phone.LastSeenAt {
		t.Fatalf("phone=%+v", phone)
	}
	refreshed, err := s.RegisterDevice(ctx, operator, "refresh-phone", DefaultWorkspace, RegisterDevice{ID: "phone", Label: "Pixel 9", Platform: PlatformMobile})
	refreshed = must(t, refreshed, err)
	if refreshed.Label != "Pixel 9" || refreshed.CreatedAt != phone.CreatedAt {
		t.Fatalf("refreshed=%+v", refreshed)
	}

	// A device id is bound to one human. Another member of the same workspace
	// cannot take it over, and a revoked id cannot be silently revived.
	other := Principal{TenantID: operator.TenantID, ActorID: "other", Kind: Human}
	grant(t, s, DefaultWorkspace, other.ActorID, RoleViewer)
	_, err = s.RegisterDevice(ctx, other, "steal-phone", DefaultWorkspace, RegisterDevice{ID: "phone", Label: "Stolen", Platform: PlatformWeb})
	requireError(t, err, ErrDenied)
	_, err = s.RegisterDevice(ctx, mock, "mock-phone", DefaultWorkspace, RegisterDevice{ID: "mock-phone", Label: "Agent", Platform: PlatformDesktop})
	requireError(t, err, ErrDenied)
	_, err = s.RegisterDevice(ctx, operator, "bad-platform", DefaultWorkspace, RegisterDevice{ID: "tablet", Label: "Tablet", Platform: "tablet"})
	requireError(t, err, ErrInvalid)
	_, err = s.RegisterDevice(ctx, operator, "bad-label", DefaultWorkspace, RegisterDevice{ID: "tablet", Label: strings.Repeat("x", 81), Platform: PlatformWeb})
	requireError(t, err, ErrInvalid)

	revoked, err := s.RevokeDevice(ctx, operator, "revoke-phone", DefaultWorkspace, "phone")
	revoked = must(t, revoked, err)
	if revoked.RevokedAt == 0 {
		t.Fatalf("revoked=%+v", revoked)
	}
	again, err := s.RevokeDevice(ctx, operator, "revoke-phone-again", DefaultWorkspace, "phone")
	again = must(t, again, err)
	if again.RevokedAt != revoked.RevokedAt {
		t.Fatalf("revocation not idempotent: %+v vs %+v", again, revoked)
	}
	active, err := s.Devices(ctx, operator, DefaultWorkspace)
	active = must(t, active, err)
	if len(active.Items) != 0 {
		t.Fatalf("revoked device still listed as active: %+v", active.Items)
	}
	_, err = s.RegisterDevice(ctx, operator, "revive-phone", DefaultWorkspace, RegisterDevice{ID: "phone", Label: "Pixel", Platform: PlatformMobile})
	requireError(t, err, ErrInvalid)
	_, err = s.RevokeDevice(ctx, other, "other-revoke", DefaultWorkspace, "phone")
	requireError(t, err, ErrDenied)
	_, err = s.RevokeDevice(ctx, operator, "missing-revoke", DefaultWorkspace, "missing")
	requireError(t, err, ErrNotFound)
	_, err = s.Deliveries(ctx, operator, DefaultWorkspace, "phone", 0)
	requireError(t, err, ErrDenied)

	// The per-actor fan-out is capped so a stolen session cannot create an
	// unbounded push surface.
	for i := 0; i < MaxDevicesPerActor; i++ {
		registerDevice(t, s, "device-"+string(rune('a'+i/10))+string(rune('0'+i%10)), "Device", PlatformWeb)
	}
	_, err = s.RegisterDevice(ctx, operator, "one-too-many", DefaultWorkspace, RegisterDevice{ID: "overflow", Label: "Overflow", Platform: PlatformWeb})
	requireError(t, err, ErrInvalid)
	list, err := s.Devices(ctx, operator, DefaultWorkspace)
	list = must(t, list, err)
	if len(list.Items) != MaxDevicesPerActor || list.Items[0].ID != "device-a0" {
		t.Fatalf("devices=%+v", list)
	}
}

func TestDeliveryPointersFanInAndAcknowledgement(t *testing.T) {
	s := setup(t)
	takeover := create(t, s, "takeover")
	start(t, s, takeover)
	review := create(t, s, "review")
	running := start(t, s, review)
	submitted, err := s.SubmitResult(ctx, mock, "submit-review", "demo", review.ID, MockResult(running, "fixture", 2))
	submitted = must(t, submitted, err)
	registerDevice(t, s, "phone", "Pixel", PlatformMobile)

	feed := mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if feed.SideEffects || feed.DeviceID != "phone" || feed.WorkspaceID != DefaultWorkspace || len(feed.Items) != 2 {
		t.Fatalf("feed=%+v", feed)
	}
	// Severity ordering surfaces the approval before the takeover.
	if feed.Items[0].Kind != AttentionApproval || feed.Items[0].TaskID != "review" ||
		feed.Items[1].Kind != AttentionTakeover || feed.Items[1].TaskID != "takeover" {
		t.Fatalf("items=%+v", feed.Items)
	}
	if feed.Counts.Approval != 1 || feed.Counts.Takeover != 1 || feed.Counts.Alert != 0 || feed.Counts.Total != 2 {
		t.Fatalf("counts=%+v", feed.Counts)
	}
	item := feed.Items[0]
	if item.Version != submitted.Version || item.State != AwaitingReview ||
		item.Path != "/command-center?project=demo&task=review" || item.ID != "approval:demo:review:"+itoa(submitted.Version) {
		t.Fatalf("item=%+v", item)
	}
	// Delivery is content-free: it may carry a title pointer but never the
	// objective, acceptance text or artifact hash.
	encoded, err := json.Marshal(feed)
	encoded = must(t, encoded, err)
	for _, forbidden := range []string{"artifact_hash", "objective", "acceptance", "Produce a mock fixture"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("delivery leaked %q: %s", forbidden, encoded)
		}
	}

	// A truncated page still counts the whole pending set.
	page, err := s.Deliveries(ctx, operator, DefaultWorkspace, "phone", 1)
	page = must(t, page, err)
	if len(page.Items) != 1 || !page.Truncated || page.Counts.Total != 2 {
		t.Fatalf("page=%+v", page)
	}
	_, err = s.Deliveries(ctx, operator, DefaultWorkspace, "phone", MaxDeliveryItems+1)
	requireError(t, err, ErrInvalid)
	_, err = s.Deliveries(ctx, otherHuman("intruder"), DefaultWorkspace, "phone", 0)
	requireError(t, err, ErrDenied)
	_, err = s.Deliveries(ctx, operator, DefaultWorkspace, "missing", 0)
	requireError(t, err, ErrNotFound)
	_, err = s.Deliveries(ctx, mock, DefaultWorkspace, "phone", 0)
	requireError(t, err, ErrDenied)

	ack, err := s.AcknowledgeDeliveries(ctx, operator, "ack-approval", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: []string{item.ID, item.ID}})
	ack = must(t, ack, err)
	if ack.DeviceID != "phone" || ack.Acknowledged != 1 {
		t.Fatalf("ack=%+v", ack)
	}
	repeat, err := s.AcknowledgeDeliveries(ctx, operator, "ack-approval-repeat", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: []string{item.ID}})
	repeat = must(t, repeat, err)
	if repeat.Acknowledged != 0 {
		t.Fatalf("ack was not idempotent: %+v", repeat)
	}
	feed = mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if len(feed.Items) != 1 || feed.Items[0].Kind != AttentionTakeover || feed.Counts.Total != 1 {
		t.Fatalf("after ack=%+v", feed)
	}
	_, err = s.AcknowledgeDeliveries(ctx, operator, "ack-empty", DefaultWorkspace, "phone", AcknowledgeDeliveries{})
	requireError(t, err, ErrInvalid)
	_, err = s.AcknowledgeDeliveries(ctx, operator, "ack-too-many", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: make([]string, MaxDeliveryItems+1)})
	requireError(t, err, ErrInvalid)
	_, err = s.AcknowledgeDeliveries(ctx, operator, "ack-long", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: []string{strings.Repeat("k", 201)}})
	requireError(t, err, ErrInvalid)

	// A new review round produces a new pointer, so the same device pings again.
	rejected, err := s.Review(ctx, operator, "reject-review", "demo", review.ID, Review{
		Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion,
		ArtifactHash: submitted.ArtifactHash, Approve: false, Reason: "needs another pass",
	})
	rejected = must(t, rejected, err)
	feed = mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	var novelty *Delivery
	for i := range feed.Items {
		if feed.Items[i].TaskID == "review" {
			novelty = &feed.Items[i]
		}
	}
	if novelty == nil || novelty.Version != rejected.Version || novelty.Version == submitted.Version || novelty.Reason != string(Rejected) {
		t.Fatalf("novelty=%+v feed=%+v", novelty, feed)
	}
}

func TestDeliveryPointersAgreeWithAttentionAcrossSurfaces(t *testing.T) {
	s := setup(t)
	takeover := create(t, s, "takeover")
	start(t, s, takeover)
	review := create(t, s, "review")
	running := start(t, s, review)
	if _, err := s.SubmitResult(ctx, mock, "submit-review", "demo", review.ID, MockResult(running, "fixture", 2)); err != nil {
		t.Fatal(err)
	}
	registerDevice(t, s, "phone", "Pixel", PlatformMobile)

	attention, err := s.Attention(ctx, operator, "demo", AttentionRequest{})
	attention = must(t, attention, err)
	feed := mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if len(attention.Items) != len(feed.Items) {
		t.Fatalf("attention=%d delivery=%d", len(attention.Items), len(feed.Items))
	}
	// A device never gets a private projection: every pointer must be exactly
	// the same task/version/action tuple the web and MCP surfaces read.
	byKey := make(map[string]Delivery, len(feed.Items))
	for _, item := range feed.Items {
		byKey[item.ID] = item
	}
	for _, item := range attention.Items {
		pointer, ok := byKey[string(item.Kind)+":demo:"+item.TaskID+":"+itoa(item.Version)]
		if !ok {
			t.Fatalf("attention item %+v missing from delivery", item)
		}
		if pointer.ProjectID != "demo" || pointer.Reason != item.Reason || pointer.Title != item.Title ||
			pointer.State != item.State || pointer.UpdatedAt != item.UpdatedAt || !reflect.DeepEqual(pointer.Actions, item.Actions) ||
			pointer.Path != "/command-center?project=demo&task="+item.TaskID {
			t.Fatalf("pointer=%+v attention=%+v", pointer, item)
		}
	}
	if feed.Counts != attention.Counts || feed.Truncated != attention.Truncated {
		t.Fatalf("feed=%+v attention=%+v", feed, attention)
	}
}

func TestDeliverySkipsMutedProjectsAndExpiresAcknowledgements(t *testing.T) {
	s := setup(t)
	quiet := create(t, s, "quiet")
	running := start(t, s, quiet)
	if _, err := s.SubmitResult(ctx, mock, "submit-quiet", "demo", quiet.ID, MockResult(running, "fixture", 2)); err != nil {
		t.Fatal(err)
	}
	registerDevice(t, s, "phone", "Pixel", PlatformMobile)
	if _, err := s.UpdateNotificationPreference(ctx, operator, "mute", "demo", SetNotificationPreference{Mode: NotifyMuted}); err != nil {
		t.Fatal(err)
	}
	feed := mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if len(feed.Items) != 0 || feed.Counts.Total != 0 {
		t.Fatalf("muted project still delivered: %+v", feed)
	}
	if _, err := s.UpdateNotificationPreference(ctx, operator, "unmute", "demo", SetNotificationPreference{Mode: NotifyAll, Version: 1}); err != nil {
		t.Fatal(err)
	}

	original := s.now
	s.now = func() time.Time { return original().Add(time.Duration(DeliveryAckRetention+60) * time.Second) }
	defer func() { s.now = original }()
	feed = mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if len(feed.Items) != 1 {
		t.Fatalf("feed=%+v", feed)
	}
	if _, err := s.AcknowledgeDeliveries(ctx, operator, "ack-old", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: []string{feed.Items[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if feed := mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0); len(feed.Items) != 0 {
		t.Fatalf("ack did not suppress: %+v", feed)
	}
	s.now = func() time.Time {
		return original().Add(time.Duration(2*DeliveryAckRetention+120) * time.Second)
	}
	if _, err := s.AcknowledgeDeliveries(ctx, operator, "ack-cleanup", DefaultWorkspace, "phone", AcknowledgeDeliveries{IDs: []string{"keepalive"}}); err != nil {
		t.Fatal(err)
	}
	if feed := mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0); len(feed.Items) != 1 {
		t.Fatalf("expired ack kept suppressing: %+v", feed)
	}

	_, err := s.UpdateNotificationPreference(ctx, operator, "remute", "demo", SetNotificationPreference{Mode: NotifyMuted, Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	feed = mustDeliveries(t, s, operator, DefaultWorkspace, "phone", 0)
	if len(feed.Items) != 0 {
		t.Fatalf("feed=%+v", feed)
	}
}

func TestHTTPDeviceAndDeliveryContract(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	start(t, s, task)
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

	assert(request(h, "GET", "/v1/workspaces/default/devices", "", "", ""), 401)
	assert(request(h, "GET", "/v1/workspaces/default/devices", "test-mock", "", ""), 403)
	assert(request(h, "GET", "/v1/workspaces/default/devices", "test-human", "", ""), 200)
	assert(request(h, "POST", "/v1/workspaces/default/devices", "test-human", "", `{"id":"phone","label":"Pixel","platform":"mobile"}`), 400)
	assert(request(h, "POST", "/v1/workspaces/default/devices", "test-human", "phone", `{"id":"phone","label":"Pixel","platform":"tablet"}`), 400)
	assert(request(h, "POST", "/v1/workspaces/default/devices", "test-mock", "phone-mock", `{"id":"phone","label":"Pixel","platform":"mobile"}`), 403)
	w := request(h, "POST", "/v1/workspaces/default/devices", "test-human", "phone", `{"id":"phone","label":"Pixel","platform":"mobile"}`)
	assert(w, 200)
	var device Device
	if err := json.Unmarshal(w.Body.Bytes(), &device); err != nil || device.ID != "phone" || device.Platform != PlatformMobile {
		t.Fatalf("device=%+v err=%v body=%s", device, err, w.Body.String())
	}
	assert(request(h, "POST", "/v1/workspaces/default/devices", "test-human", "phone", `{"id":"phone","label":"Pixel","platform":"mobile"}`), 200)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries?limit=1", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries?limit=0", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries?limit=abc", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries?limit=1&limit=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries?after=1", "test-human", "", ""), 400)
	feed := assertJSON[DeviceDeliveries](t, request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries", "test-human", "", ""))
	if feed.Counts.Takeover != 1 || len(feed.Items) != 1 || feed.SideEffects {
		t.Fatalf("deliveries=%+v", feed)
	}
	assert(request(h, "POST", "/v1/workspaces/default/devices/phone/deliveries/ack", "test-human", "ack", `{"ids":[]}`), 400)
	assert(request(h, "POST", "/v1/workspaces/default/devices/phone/deliveries/ack", "test-human", "ack", `{"ids":["takeover:demo:one:1"]}`), 200)
	assert(request(h, "POST", "/v1/workspaces/default/devices/phone/deliveries/ack", "test-mock", "ack-mock", `{"ids":["takeover:demo:one:1"]}`), 403)
	assert(request(h, "POST", "/v1/workspaces/default/devices/phone/revoke", "test-human", "revoke", ""), 200)
	assert(request(h, "GET", "/v1/workspaces/default/devices/phone/deliveries", "test-human", "", ""), 403)
	assert(request(h, "GET", "/v1/workspaces/default/devices/missing/deliveries", "test-human", "", ""), 404)
}

func assertJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if w.Code != 200 {
		t.Fatalf("status %d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return value
}

func otherHuman(id string) Principal {
	return Principal{TenantID: operator.TenantID, ActorID: id, Kind: Human}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

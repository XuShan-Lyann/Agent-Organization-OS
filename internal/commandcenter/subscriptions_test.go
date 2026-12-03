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
	"fmt"
	"path/filepath"
	"testing"
)

func TestSubscriptionReplayAndAcknowledgement(t *testing.T) {
	s := setup(t)
	create(t, s, "one")
	original, err := s.Events(ctx, operator, "demo", 0, 100)
	original = must(t, original, err)
	sub, err := s.CreateSubscription(ctx, operator, "sub", "demo", NewSubscription{ID: "console"})
	sub = must(t, sub, err)
	if sub.Cursor != 0 || sub.DeliveredThrough != 0 || sub.Version != 1 {
		t.Fatal(sub)
	}
	_, err = s.AcknowledgeSubscription(ctx, operator, "unseen", "demo", sub.ID, AcknowledgeEvents{Version: sub.Version, Cursor: original[0].Sequence})
	requireError(t, err, ErrConflict)
	batch, err := s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 2})
	batch = must(t, batch, err)
	if len(batch.Events) != 2 || !batch.HasMore || batch.Subscription.Cursor != 0 || batch.Subscription.DeliveredThrough != original[1].Sequence {
		t.Fatal(batch)
	}
	duplicate, err := s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 2})
	duplicate = must(t, duplicate, err)
	if duplicate.Subscription != batch.Subscription || duplicate.Events[0].ID != batch.Events[0].ID {
		t.Fatal(duplicate)
	}
	ackIn := AcknowledgeEvents{Version: batch.Subscription.Version, Cursor: batch.Events[0].Sequence}
	acked, err := s.AcknowledgeSubscription(ctx, operator, "ack-first", "demo", sub.ID, ackIn)
	acked = must(t, acked, err)
	if acked.Cursor != ackIn.Cursor || acked.Version != batch.Subscription.Version+1 {
		t.Fatal(acked)
	}
	ackReplay, err := s.AcknowledgeSubscription(ctx, operator, "ack-first", "demo", sub.ID, ackIn)
	ackReplay = must(t, ackReplay, err)
	if ackReplay != acked {
		t.Fatal(ackReplay)
	}
	batch, err = s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 100})
	batch = must(t, batch, err)
	if len(batch.Events) != len(original)-1 || batch.Events[0].ID != original[1].ID || batch.HasMore {
		t.Fatal(batch)
	}
	last := batch.Events[len(batch.Events)-1].Sequence
	acked, err = s.AcknowledgeSubscription(ctx, operator, "ack-last", "demo", sub.ID, AcknowledgeEvents{Version: batch.Subscription.Version, Cursor: last})
	acked = must(t, acked, err)
	_, err = s.AcknowledgeSubscription(ctx, operator, "reverse", "demo", sub.ID, AcknowledgeEvents{Version: acked.Version, Cursor: 0})
	requireError(t, err, ErrConflict)
	empty, err := s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 100})
	empty = must(t, empty, err)
	if len(empty.Events) != 0 || empty.Subscription != acked {
		t.Fatal(empty)
	}
	actual, err := s.Events(ctx, operator, "demo", 0, 100)
	actual = must(t, actual, err)
	if len(actual) != len(original) {
		t.Fatal("polling or acknowledging created project events")
	}
}

func TestSubscriptionCursorScopeAndRevocation(t *testing.T) {
	s := setup(t)
	_, err := s.CreateProject(ctx, operator, "other", "other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	foreignEvents, err := s.Events(ctx, operator, "other", 0, 100)
	foreignEvents = must(t, foreignEvents, err)
	foreign := foreignEvents[0].Sequence
	create(t, s, "one")
	_, err = s.CreateSubscription(ctx, operator, "foreign", "demo", NewSubscription{ID: "foreign", StartAfter: foreign})
	requireError(t, err, ErrInvalid)
	viewer := Principal{TenantID: operator.TenantID, ActorID: "viewer", Kind: Human}
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleViewer)
	_, err = s.CreateSubscription(ctx, operator, "personal", "demo", NewSubscription{ID: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Subscription(ctx, viewer, "demo", "personal")
	requireError(t, err, ErrNotFound)
	in := NewSubscription{ID: "watch"}
	viewerSub, err := s.CreateSubscription(ctx, viewer, "viewer-sub", "demo", in)
	viewerSub = must(t, viewerSub, err)
	batch, err := s.PollEvents(ctx, viewer, "demo", viewerSub.ID, PollSubscription{Limit: 100})
	batch = must(t, batch, err)
	if batch.Subscription.DeliveredThrough <= foreign {
		t.Fatal("expected a global sequence gap")
	}
	_, err = s.AcknowledgeSubscription(ctx, viewer, "foreign-ack", "demo", viewerSub.ID, AcknowledgeEvents{Version: batch.Subscription.Version, Cursor: foreign})
	requireError(t, err, ErrInvalid)
	grant(t, s, DefaultWorkspace, viewer.ActorID, RoleNone)
	_, err = s.PollEvents(ctx, viewer, "demo", viewerSub.ID, PollSubscription{Limit: 100})
	requireError(t, err, ErrDenied)
	_, err = s.CreateSubscription(ctx, viewer, "viewer-sub", "demo", in)
	requireError(t, err, ErrDenied)
	_, err = s.AcknowledgeSubscription(ctx, viewer, "revoked", "demo", viewerSub.ID, AcknowledgeEvents{Version: batch.Subscription.Version, Cursor: batch.Subscription.DeliveredThrough})
	requireError(t, err, ErrDenied)
}

func TestSubscriptionPersistsUnacknowledgedDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subscriptions.db")
	s, err := Open(path)
	s = must(t, s, err)
	_, err = s.CreateOrganization(ctx, operator, "org", "Organization")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateProject(ctx, operator, "project", "demo", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.CreateSubscription(ctx, operator, "sub", "demo", NewSubscription{ID: "persistent"})
	sub = must(t, sub, err)
	first, err := s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 10})
	first = must(t, first, err)
	if len(first.Events) != 1 {
		t.Fatal(first)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	s = must(t, s, err)
	defer s.Close()
	resumed, err := s.PollEvents(ctx, operator, "demo", sub.ID, PollSubscription{Limit: 10})
	resumed = must(t, resumed, err)
	if resumed.Subscription != first.Subscription || len(resumed.Events) != 1 || resumed.Events[0].ID != first.Events[0].ID {
		t.Fatal(resumed)
	}
}

func TestSubscriptionCapacity(t *testing.T) {
	s := setup(t)
	for i := range maxSubscriptions {
		id := fmt.Sprintf("sub-%d", i)
		_, err := s.CreateSubscription(ctx, operator, id, "demo", NewSubscription{ID: id})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.CreateSubscription(ctx, operator, "too-many", "demo", NewSubscription{ID: "too-many"})
	requireError(t, err, ErrSubscriptionLimit)
	all, err := s.Subscriptions(ctx, operator, "demo")
	all = must(t, all, err)
	if len(all) != maxSubscriptions {
		t.Fatal(all)
	}
}

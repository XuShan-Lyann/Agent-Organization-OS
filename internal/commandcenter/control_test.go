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
	"net/http"
	"testing"
)

// Curried helpers allow a multi-valued store call to be the sole argument.
func mustTask(t *testing.T) func(Task, error) Task {
	return func(value Task, err error) Task { return must(t, value, err) }
}

func mustEvents(t *testing.T) func([]Event, error) []Event {
	return func(value []Event, err error) []Event { return must(t, value, err) }
}

func mustDeliverables(t *testing.T) func(Deliverables, error) Deliverables {
	return func(value Deliverables, err error) Deliverables { return must(t, value, err) }
}

func hasEventType(events []Event, kind string) bool {
	for _, event := range events {
		if event.Type == kind {
			return true
		}
	}
	return false
}

func secondHuman(t *testing.T, s *Store, id string, role WorkspaceRole) Principal {
	t.Helper()
	p := Principal{TenantID: "org-a", ActorID: id, Kind: Human}
	_, err := s.SetWorkspaceRole(ctx, operator, "role-"+id, DefaultWorkspace, id, role)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHandoffBlocksAutomaticWritesUntilExplicitRelease(t *testing.T) {
	s := setup(t)
	task := create(t, s, "handoff-task")
	running := start(t, s, task)

	taken := mustTask(t)(s.TakeControl(ctx, operator, "take", "demo", task.ID, HandoffRequest{Version: running.Version, Reason: "human debugging"}))
	if taken.State != Handoff || taken.PriorState != Running || taken.ControlOwner != operator.ActorID || taken.ControlLeaseID == "" || taken.ControlExpires == 0 {
		t.Fatal(taken)
	}
	_, err := s.SubmitResult(ctx, mock, "blocked-result", "demo", task.ID, MockResult(taken, "fixture", 1))
	requireError(t, err, ErrDenied)
	_, err = s.Start(ctx, mock, "blocked-start", "demo", task.ID, LeaseCommand{taken.Version, taken.LeaseID})
	requireError(t, err, ErrDenied)

	ownerView := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	if ownerView.ControlLeaseID != taken.ControlLeaseID || ownerView.LeaseID != "" {
		t.Fatal(ownerView)
	}
	viewer := secondHuman(t, s, "viewer", RoleViewer)
	viewerView := mustTask(t)(s.GetTask(ctx, viewer, "demo", task.ID))
	if viewerView.ControlLeaseID != "" {
		t.Fatalf("control lease leaked to viewer: %+v", viewerView)
	}

	released := mustTask(t)(s.ReleaseControl(ctx, operator, "release", "demo", task.ID, HandoffRelease{Version: taken.Version, LeaseID: taken.ControlLeaseID, Reason: "resume fixture"}))
	if released.State != Running || released.ControlOwner != "" || released.ControlLeaseID != "" || released.PriorState != "" {
		t.Fatal(released)
	}
	result := MockResult(released, "fixture", 1)
	review := mustTask(t)(s.SubmitResult(ctx, mock, "result-after-release", "demo", task.ID, result))
	if review.State != AwaitingReview {
		t.Fatal(review)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "task.control_taken") || !hasEventType(events, "task.control_released") {
		t.Fatal(events)
	}
}

func TestHandoffRequiresOwnerLeaseAndFreshVersion(t *testing.T) {
	s := setup(t)
	task := create(t, s, "handoff-auth")
	running := start(t, s, task)
	viewer := secondHuman(t, s, "read-only", RoleViewer)

	_, err := s.TakeControl(ctx, viewer, "viewer-take", "demo", task.ID, HandoffRequest{running.Version, "not allowed"})
	requireError(t, err, ErrDenied)
	_, err = s.TakeControl(ctx, operator, "empty-reason", "demo", task.ID, HandoffRequest{running.Version, "  "})
	requireError(t, err, ErrInvalid)

	taken := mustTask(t)(s.TakeControl(ctx, operator, "take-auth", "demo", task.ID, HandoffRequest{running.Version, "inspect"}))
	replay := mustTask(t)(s.TakeControl(ctx, operator, "take-auth", "demo", task.ID, HandoffRequest{running.Version, "inspect"}))
	if replay != taken {
		t.Fatalf("replay changed result: %+v vs %+v", taken, replay)
	}
	_, err = s.TakeControl(ctx, operator, "take-auth", "demo", task.ID, HandoffRequest{running.Version, "different reason"})
	requireError(t, err, ErrConflict)

	operator2 := secondHuman(t, s, "operator-two", RoleOperator)
	_, err = s.ReleaseControl(ctx, operator2, "other-release", "demo", task.ID, HandoffRelease{taken.Version, taken.ControlLeaseID, "not owner"})
	requireError(t, err, ErrDenied)
	_, err = s.ReleaseControl(ctx, operator, "wrong-lease", "demo", task.ID, HandoffRelease{taken.Version, "wrong-lease", "not owner"})
	requireError(t, err, ErrDenied)
	_, err = s.ReleaseControl(ctx, operator, "stale-version", "demo", task.ID, HandoffRelease{running.Version, taken.ControlLeaseID, "stale"})
	requireError(t, err, ErrConflict)

	_, err = s.SetWorkspaceRole(ctx, operator, "revoke", DefaultWorkspace, operator2.ActorID, RoleNone)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ReleaseControl(ctx, operator2, "revoked-release", "demo", task.ID, HandoffRelease{taken.Version, taken.ControlLeaseID, "revoked"})
	requireError(t, err, ErrDenied)
}

func TestCancellationHandshake(t *testing.T) {
	s := setup(t)
	task := create(t, s, "cancel-ack")
	running := start(t, s, task)
	before := budgetSnapshot(t, s)

	requested := mustTask(t)(s.RequestCancel(ctx, operator, "cancel-request", "demo", task.ID, Versioned{running.Version}))
	if requested.State != CancelRequested || requested.LeaseID == "" {
		t.Fatal(requested)
	}
	if after := budgetSnapshot(t, s); after != before {
		t.Fatalf("budget changed before acknowledgement: %+v -> %+v", before, after)
	}
	_, err := s.SubmitResult(ctx, mock, "result-after-request", "demo", task.ID, MockResult(requested, "fixture", 1))
	requireError(t, err, ErrConflict)

	unknown := mustTask(t)(s.AcknowledgeCancellation(ctx, mock, "cancel-unknown", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, false, "worker did not answer"}))
	if unknown.State != CancelRequested {
		t.Fatal(unknown)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "task.cancel_requested") || !hasEventType(events, "task.cancellation_unknown") {
		t.Fatal(events)
	}

	cancelled := mustTask(t)(s.Cancel(ctx, operator, "force-cancel", "demo", task.ID, Versioned{unknown.Version}))
	if cancelled.State != Cancelled || cancelled.LeaseID != "" {
		t.Fatal(cancelled)
	}
	if after := budgetSnapshot(t, s); after.Reserved != 0 || after.Spent != 0 || after.Available != DefaultWorkspaceBudget {
		t.Fatal(after)
	}
	_, err = s.AcknowledgeCancellation(ctx, mock, "late-ack", "demo", task.ID, CancellationAck{LeaseCommand{unknown.Version, unknown.LeaseID}, true, ""})
	requireError(t, err, ErrConflict)
}

func TestCancellationAcknowledgementReleasesBudgetOnlyOnAck(t *testing.T) {
	s := setup(t)
	task := create(t, s, "cancel-confirmed")
	running := start(t, s, task)
	requested := mustTask(t)(s.RequestCancel(ctx, operator, "request", "demo", task.ID, Versioned{running.Version}))

	_, err := s.AcknowledgeCancellation(ctx, mock, "wrong-lease", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, "other-lease"}, true, ""})
	requireError(t, err, ErrDenied)
	_, err = s.AcknowledgeCancellation(ctx, operator, "human-ack", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, true, ""})
	requireError(t, err, ErrDenied)
	_, err = s.AcknowledgeCancellation(ctx, mock, "missing-reason", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, false, " "})
	requireError(t, err, ErrInvalid)

	cancelled := mustTask(t)(s.AcknowledgeCancellation(ctx, mock, "ack", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, true, ""}))
	if cancelled.State != Cancelled || cancelled.Claimant != "" || cancelled.LeaseID != "" {
		t.Fatal(cancelled)
	}
	events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
	if !hasEventType(events, "task.cancellation_ack") || hasEventType(events, "task.cancellation_unknown") {
		t.Fatal(events)
	}
	if after := budgetSnapshot(t, s); after.Reserved != 0 || after.Spent != 0 || after.Available != DefaultWorkspaceBudget {
		t.Fatal(after)
	}
}

func TestCancellationCannotBypassHumanHandoff(t *testing.T) {
	s := setup(t)
	task := create(t, s, "handoff-cancel")
	running := start(t, s, task)
	taken := mustTask(t)(s.TakeControl(ctx, operator, "take", "demo", task.ID, HandoffRequest{running.Version, "take over"}))
	requested := mustTask(t)(s.RequestCancel(ctx, operator, "request", "demo", task.ID, Versioned{taken.Version}))
	if requested.State != CancelRequested {
		t.Fatal(requested)
	}
	_, err := s.AcknowledgeCancellation(ctx, mock, "blocked-ack", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, true, ""})
	requireError(t, err, ErrDenied)

	released := mustTask(t)(s.ReleaseControl(ctx, operator, "release", "demo", task.ID, HandoffRelease{Version: requested.Version, LeaseID: requested.ControlLeaseID, Reason: "resume cancellation"}))
	if released.State != CancelRequested || released.ControlOwner != "" {
		t.Fatal(released)
	}
	cancelled := mustTask(t)(s.AcknowledgeCancellation(ctx, mock, "ack", "demo", task.ID, CancellationAck{LeaseCommand{released.Version, released.LeaseID}, true, ""}))
	if cancelled.State != Cancelled {
		t.Fatal(cancelled)
	}
}

func TestHostAllowlistExposesHumanControlButNotFixtureCommands(t *testing.T) {
	allowed := make(map[string]bool)
	for _, route := range HostRoutes() {
		for _, method := range route.Methods {
			allowed[method+" "+route.Path] = true
		}
	}
	for _, path := range []string{
		"/v1/projects/{project}/tasks/{task}/cancel",
		"/v1/projects/{project}/tasks/{task}/cancel-request",
		"/v1/projects/{project}/tasks/{task}/control",
		"/v1/projects/{project}/tasks/{task}/control/release",
	} {
		if !allowed[http.MethodPost+" "+path] {
			t.Fatalf("missing human route %s", path)
		}
	}
	for _, path := range []string{
		"/v1/projects/{project}/tasks/{task}/cancellation-ack",
		"/v1/projects/{project}/tasks/{task}/claim",
		"/v1/projects/{project}/tasks/{task}/start",
		"/v1/projects/{project}/tasks/{task}/result",
	} {
		if allowed[http.MethodPost+" "+path] {
			t.Fatalf("fixture command exposed to host: %s", path)
		}
	}
}

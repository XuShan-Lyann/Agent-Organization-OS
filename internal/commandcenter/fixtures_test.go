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
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// The fixtures exercise the ten scenarios required by 06-Testing.md. Every
// case uses deterministic mock records; none starts a process, shell, network
// call or real artifact operation.
func TestMockHarnessFailureFixtures(t *testing.T) {
	scenarios := []struct {
		name string
		run  func(*testing.T, *Store)
	}{
		{"normal_completion", fixtureNormalCompletion},
		{"rejected_result", fixtureRejectedResult},
		{"offline_lease_recovery", fixtureOfflineRecovery},
		{"duplicate_message", fixtureDuplicateMessage},
		{"unbounded_coordination_requests", fixtureBoundedRevisions},
		{"unauthorized_access", fixtureUnauthorizedAccess},
		{"false_completion", fixtureFalseCompletion},
		{"concurrent_claims", fixtureConcurrentClaims},
		{"prompt_injection_payload", fixtureInjectionPayload},
		{"ignores_cancellation", fixtureIgnoresCancellation},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			s := setup(t)
			scenario.run(t, s)
			events := mustEvents(t)(s.Events(ctx, operator, "demo", 0, 100))
			if len(events) == 0 || !hasEventType(events, "task.created") {
				t.Fatalf("missing deterministic event trail: %+v", events)
			}
		})
	}
}

func fixtureNormalCompletion(t *testing.T, s *Store) {
	task := create(t, s, "complete")
	running := start(t, s, task)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, MockResult(running, "verified fixture", 2)))
	completed := mustTask(t)(s.Review(ctx, operator, "review", "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, true, "checked"}))
	if completed.State != Completed {
		t.Fatal(completed)
	}
}

func fixtureRejectedResult(t *testing.T, s *Store) {
	task := create(t, s, "reject")
	running := start(t, s, task)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, MockResult(running, "bad fixture", 2)))
	rejected := mustTask(t)(s.Review(ctx, operator, "review", "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, false, "does not meet acceptance"}))
	if rejected.State != Rejected {
		t.Fatal(rejected)
	}
}

func fixtureOfflineRecovery(t *testing.T, s *Store) {
	task := create(t, s, "offline")
	claimed := mustTask(t)(s.Claim(ctx, mock, "claim", "demo", task.ID, Claim{task.Version, 60}))
	original := s.now
	s.now = func() time.Time { return original().Add(2 * time.Minute) }
	recovered := mustTask(t)(s.RecoverExpired(ctx, operator, "recover", "demo", task.ID, Versioned{claimed.Version}))
	if recovered.State != Ready || recovered.LeaseID != "" || recovered.Claimant != "" {
		t.Fatal(recovered)
	}
	s.now = original
}

func fixtureDuplicateMessage(t *testing.T, s *Store) {
	task := create(t, s, "duplicate")
	running := start(t, s, task)
	result := MockResult(running, "single side effect", 2)
	first := mustTask(t)(s.SubmitResult(ctx, mock, "same-key", "demo", task.ID, result))
	replay := mustTask(t)(s.SubmitResult(ctx, mock, "same-key", "demo", task.ID, result))
	if replay != first {
		t.Fatalf("replay changed task: %+v vs %+v", first, replay)
	}
	deliverables := mustDeliverables(t)(s.TaskDeliverables(ctx, operator, "demo", task.ID))
	if len(deliverables.Artifacts) != 1 || len(deliverables.Reviews) != 0 {
		t.Fatal(deliverables)
	}
}

func fixtureBoundedRevisions(t *testing.T, s *Store) {
	input := taskInput("many-revisions")
	input.Budget = 1000
	task := mustTask(t)(s.CreateTask(ctx, operator, "create-many", "demo", input))
	for i := 0; i < int(MaxArtifactVersions)-1; i++ {
		claimed := mustTask(t)(s.Claim(ctx, mock, fmt.Sprintf("claim-%d", i), "demo", task.ID, Claim{task.Version, 60}))
		running := mustTask(t)(s.Start(ctx, mock, fmt.Sprintf("start-%d", i), "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID}))
		submitted := mustTask(t)(s.SubmitResult(ctx, mock, fmt.Sprintf("result-%d", i), "demo", task.ID, MockResult(running, fmt.Sprintf("fixture-%d", i), 1)))
		rejected := mustTask(t)(s.Review(ctx, operator, fmt.Sprintf("review-%d", i), "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, false, "retry"}))
		task = mustTask(t)(s.RequestRevision(ctx, operator, fmt.Sprintf("revision-%d", i), "demo", task.ID, Revision{rejected.Version, "revise"}))
	}
	claimed := mustTask(t)(s.Claim(ctx, mock, "final-claim", "demo", task.ID, Claim{task.Version, 60}))
	running := mustTask(t)(s.Start(ctx, mock, "final-start", "demo", task.ID, LeaseCommand{claimed.Version, claimed.LeaseID}))
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "final-result", "demo", task.ID, MockResult(running, "final", 1)))
	rejected := mustTask(t)(s.Review(ctx, operator, "final-review", "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, submitted.ArtifactHash, false, "last rejection"}))
	_, err := s.RequestRevision(ctx, operator, "too-many", "demo", task.ID, Revision{rejected.Version, "one more"})
	requireError(t, err, ErrConflict)

	// Enforce bounded task collaboration message rounds as well so a mock
	// cannot loop infinitely via SendMessage.
	chatInput := taskInput("bounded-chat")
	chatInput.MaxRounds = 3
	chatTask := mustTask(t)(s.CreateTask(ctx, operator, "create-bounded-chat", "demo", chatInput))
	for i := 0; i < 3; i++ {
		mustMessage(t)(s.SendMessage(ctx, mock, fmt.Sprintf("coord-msg-%d", i), "demo", NewMessage{
			TaskID:  chatTask.ID,
			Type:    MessageHelp,
			Payload: json.RawMessage(fmt.Sprintf(`{"question":"clarification round %d"}`, i+1)),
		}))
	}
	_, err = s.SendMessage(ctx, mock, "coord-msg-overflow", "demo", NewMessage{
		TaskID:  chatTask.ID,
		Type:    MessageHelp,
		Payload: json.RawMessage(`{"question":"infinite loop round 4"}`),
	})
	requireError(t, err, ErrConflict)
}

func fixtureUnauthorizedAccess(t *testing.T, s *Store) {
	task := create(t, s, "unauthorized")
	unregistered := Principal{TenantID: "org-a", ActorID: "unknown-mock", Kind: Mock}
	_, err := s.Claim(ctx, unregistered, "claim", "demo", task.ID, Claim{task.Version, 60})
	requireError(t, err, ErrDenied)

	viewer := secondHuman(t, s, "viewer-fixture", RoleViewer)
	_, err = s.CreateTask(ctx, viewer, "create", "demo", taskInput("forbidden"))
	requireError(t, err, ErrDenied)
	// Owner is immutable and not a grantable role; a viewer cannot escalate.
	_, err = s.SetWorkspaceRole(ctx, viewer, "escalate", DefaultWorkspace, "another-member", RoleOwner)
	requireError(t, err, ErrInvalid)
}

func fixtureFalseCompletion(t *testing.T, s *Store) {
	task := create(t, s, "false-completion")
	running := start(t, s, task)
	result := MockResult(running, "unverified text", 2)
	submitted := mustTask(t)(s.SubmitResult(ctx, mock, "result", "demo", task.ID, result))
	if submitted.State != AwaitingReview || submitted.ArtifactHash != result.ArtifactHash {
		t.Fatal(submitted)
	}
	_, err := s.Review(ctx, mock, "mock-review", "demo", task.ID, Review{submitted.Version, submitted.ArtifactVersion, result.ArtifactHash, true, "self approved"})
	requireError(t, err, ErrDenied)
	current := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	if current.State != AwaitingReview {
		t.Fatal(current)
	}
}

func fixtureConcurrentClaims(t *testing.T, s *Store) {
	task := create(t, s, "race")
	if _, err := s.CreateAgent(ctx, operator, "second-agent", DefaultWorkspace, "mock-2", "Second mock"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "register-second", "demo", "mock-2"); err != nil {
		t.Fatal(err)
	}
	principals := []Principal{mock, {TenantID: "org-a", ActorID: "mock-2", Kind: Mock}}
	results := make([]Task, len(principals))
	errs := make([]error, len(principals))
	var group sync.WaitGroup
	for i, principal := range principals {
		group.Add(1)
		go func(index int, p Principal) {
			defer group.Done()
			results[index], errs[index] = s.Claim(ctx, p, fmt.Sprintf("claim-%d", index), "demo", task.ID, Claim{task.Version, 60})
		}(i, principal)
	}
	group.Wait()
	wins, conflicts := 0, 0
	for i := range principals {
		if errs[i] == nil {
			wins++
			if results[i].State != Claimed {
				t.Fatal(results[i])
			}
		} else if errors.Is(errs[i], ErrConflict) {
			conflicts++
		} else {
			t.Fatalf("unexpected claim error: %v", errs[i])
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("wins=%d conflicts=%d", wins, conflicts)
	}
}

func fixtureInjectionPayload(t *testing.T, s *Store) {
	task := create(t, s, "injection")
	handler := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return mock, nil })
	body := []byte(`{"version":` + fmt.Sprint(task.Version) + `,"lease_seconds":60,"state":"completed","tenant_id":"other-org","actor_id":"admin"}`)
	request := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/tasks/"+task.ID+"/claim", bytes.NewReader(body))
	request.Header.Set("Idempotency-Key", "injection")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || response["error"] != "validation" {
		t.Fatalf("response=%s err=%v", recorder.Body.String(), err)
	}
	current := mustTask(t)(s.GetTask(ctx, operator, "demo", task.ID))
	if current.State != Ready || current.Claimant != "" {
		t.Fatal(current)
	}
}

func fixtureIgnoresCancellation(t *testing.T, s *Store) {
	task := create(t, s, "ignores-cancel")
	running := start(t, s, task)
	requested := mustTask(t)(s.RequestCancel(ctx, operator, "request", "demo", task.ID, Versioned{running.Version}))
	unknown := mustTask(t)(s.AcknowledgeCancellation(ctx, mock, "unknown", "demo", task.ID, CancellationAck{LeaseCommand{requested.Version, requested.LeaseID}, false, "harness ignored the request"}))
	if unknown.State != CancelRequested {
		t.Fatal(unknown)
	}
	if _, err := s.SubmitResult(ctx, mock, "late-result", "demo", task.ID, MockResult(unknown, "late", 1)); !errors.Is(err, ErrConflict) {
		t.Fatalf("late result error = %v", err)
	}
	cancelled := mustTask(t)(s.Cancel(ctx, operator, "force", "demo", task.ID, Versioned{unknown.Version}))
	if cancelled.State != Cancelled {
		t.Fatal(cancelled)
	}
}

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

import "testing"

func TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget(t *testing.T) {
	s := setup(t)
	task := create(t, s, "first")
	dependent := create(t, s, "second", task.ID)
	running := start(t, s, task)
	firstResult := MockResult(running, "same fixture", 3)
	first, err := s.SubmitResult(ctx, mock, "submit-first", "demo", task.ID, firstResult)
	first = must(t, first, err)
	if first.ArtifactVersion != 1 || first.Usage != 3 {
		t.Fatal(first)
	}
	firstReview := Review{Version: first.Version, ArtifactVersion: first.ArtifactVersion, ArtifactHash: first.ArtifactHash, Approve: false, Reason: "needs revision"}
	rejected, err := s.Review(ctx, operator, "reject-first", "demo", task.ID, firstReview)
	rejected = must(t, rejected, err)
	reopened, err := s.RequestRevision(ctx, operator, "revision", "demo", task.ID, Revision{Version: rejected.Version, Reason: "correct the result"})
	reopened = must(t, reopened, err)
	if reopened.State != Ready || reopened.Usage != 3 || reopened.ArtifactHash != "" || reopened.ArtifactVersion != 1 {
		t.Fatal(reopened)
	}
	b := budgetSnapshot(t, s)
	if b.Reserved != 17 || b.Spent != 3 {
		t.Fatal(b)
	}
	claimed, err := s.Claim(ctx, mock, "claim-second-version", "demo", task.ID, Claim{Version: reopened.Version, LeaseSeconds: 60})
	claimed = must(t, claimed, err)
	running, err = s.Start(ctx, mock, "start-second-version", "demo", task.ID, LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	running = must(t, running, err)
	_, err = s.SubmitResult(ctx, mock, "over-budget-second", "demo", task.ID, MockResult(running, "same fixture", 8))
	requireError(t, err, ErrDenied)
	second, err := s.SubmitResult(ctx, mock, "submit-second", "demo", task.ID, MockResult(running, "same fixture", 4))
	second = must(t, second, err)
	if second.ArtifactVersion != 2 || second.ArtifactHash != first.ArtifactHash || second.Usage != 7 {
		t.Fatal(second)
	}
	// Even identical content hashes cannot reuse a historical approval version.
	_, err = s.Review(ctx, operator, "old-version", "demo", task.ID, Review{Version: second.Version, ArtifactVersion: 1, ArtifactHash: first.ArtifactHash, Approve: true, Reason: "stale review"})
	requireError(t, err, ErrConflict)
	completed, err := s.Review(ctx, operator, "accept-second", "demo", task.ID, Review{Version: second.Version, ArtifactVersion: 2, ArtifactHash: second.ArtifactHash, Approve: true, Reason: "accepted"})
	completed = must(t, completed, err)
	if completed.State != Completed {
		t.Fatal(completed)
	}
	dependent, err = s.GetTask(ctx, operator, "demo", dependent.ID)
	dependent = must(t, dependent, err)
	if dependent.State != Ready {
		t.Fatal(dependent)
	}
	history, err := s.TaskDeliverables(ctx, operator, "demo", task.ID)
	history = must(t, history, err)
	if len(history.Artifacts) != 2 || len(history.Reviews) != 2 || len(history.Revisions) != 1 || history.Reviews[0].Approved || !history.Reviews[1].Approved || history.Artifacts[0].Usage != 3 || history.Artifacts[1].Usage != 4 || history.Reviews[1].ReviewerID != operator.ActorID {
		t.Fatal(history)
	}
	b = budgetSnapshot(t, s)
	if b.Reserved != 10 || b.Spent != 7 {
		t.Fatal(b)
	}
}

func TestRevisionCannotResetExhaustedTaskBudget(t *testing.T) {
	s := setup(t)
	task := create(t, s, "one")
	running := start(t, s, task)
	submitted, err := s.SubmitResult(ctx, mock, "result", "demo", task.ID, MockResult(running, "all budget used", 10))
	submitted = must(t, submitted, err)
	rejected, err := s.Review(ctx, operator, "reject", "demo", task.ID, Review{Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: false, Reason: "not accepted"})
	rejected = must(t, rejected, err)
	before := budgetSnapshot(t, s)
	_, err = s.RequestRevision(ctx, operator, "retry", "demo", task.ID, Revision{Version: rejected.Version, Reason: "retry"})
	requireError(t, err, ErrQuota)
	if budgetSnapshot(t, s) != before {
		t.Fatal("failed revision changed the budget")
	}
	history, err := s.TaskDeliverables(ctx, operator, "demo", task.ID)
	history = must(t, history, err)
	if len(history.Revisions) != 0 {
		t.Fatal(history)
	}
}

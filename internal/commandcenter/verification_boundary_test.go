// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestLatestVerificationControlsReviewAndDependencyRelease(t *testing.T) {
	s := setup(t)
	adapter, program := registerNamedLocalAdapter(t, s, "fixture-verifier")
	marker := filepath.Join(filepath.Dir(program), "out.txt")
	spec := taskInput("verify")
	spec.Verifier = &VerifierSpec{AdapterCheck: &VerifierAdapterCheck{AdapterID: adapter.ID, Argv: []string{program, "append", marker}}}
	task := mustTask(t)(s.CreateTask(ctx, operator, "create", "demo", spec))
	child := create(t, s, "child", task.ID)
	sub := submitCustomResult(t, s, "result", start(t, s, task), []byte("same artifact"), "synthetic")
	check := VerifyTaskInput{Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: sub.ArtifactHash}
	verify := func(key string) VerificationRecord {
		t.Helper()
		return mustVerification(t)(s.VerifyTask(ctx, operator, key, "demo", task.ID, check))
	}
	approve := func() (Task, error) {
		return s.Review(ctx, operator, "approve", "demo", task.ID, Review{sub.Version, sub.ArtifactVersion, sub.ArtifactHash, true, "ready"})
	}
	first := verify("first")
	if !first.Passed {
		t.Fatal("first check did not pass")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	failed := verify("second")
	if failed.Passed || failed.Sequence <= first.Sequence || verify("first").ID != first.ID {
		t.Fatal("recheck or receipt order incorrect")
	}
	if _, err := approve(); err != ErrVerification {
		t.Fatalf("approval after failed recheck: %v", err)
	}
	point, err := s.TaskRecoveryEvidence(ctx, operator, "demo", task.ID)
	if err != nil || point.Verification != nil || point.Review != nil || point.TaskState != AwaitingReview {
		t.Fatalf("invalid checkpoint after failure: %v", err)
	}
	if got := mustTask(t)(s.GetTask(ctx, operator, "demo", child.ID)); got.State != Blocked || got.Version != child.Version {
		t.Fatal("failed check released child")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	latest := verify("third")
	if !latest.Passed || latest.Sequence <= failed.Sequence {
		t.Fatal("verification did not recover")
	}
	if got := mustTask(t)(approve()); got.State != Completed {
		t.Fatal(got.State)
	}
	point, err = s.TaskRecoveryEvidence(ctx, operator, "demo", task.ID)
	if err != nil || point.Verification == nil || point.Verification.VerificationID != latest.ID || point.Review == nil {
		t.Fatal("approval and recovery checkpoint disagree")
	}
	if got := mustTask(t)(s.GetTask(ctx, operator, "demo", child.ID)); got.State != Ready {
		t.Fatal(got.State)
	}
}

func TestVerifierExpectedNormalExitCode(t *testing.T) {
	s := setup(t)
	a, program := registerNamedLocalAdapter(t, s, "exit-check")
	for i, tc := range []struct {
		expected, actual int
		ok               bool
	}{{0, 0, true}, {3, 3, true}, {255, 255, true}, {3, 0, false}, {0, 3, false}, {3, 4, false}} {
		id := "exit-" + strconv.Itoa(i)
		in := taskInput(id)
		in.Verifier = &VerifierSpec{AdapterCheck: &VerifierAdapterCheck{AdapterID: a.ID, Argv: []string{program, "fail", strconv.Itoa(tc.actual)}, ExpectedExitCode: tc.expected}}
		task := mustTask(t)(s.CreateTask(ctx, operator, "create-"+id, "demo", in))
		sub := submitCustomResult(t, s, "submit-"+id, start(t, s, task), []byte("fixture"), "synthetic")
		rec := mustVerification(t)(s.VerifyTask(ctx, operator, "verify-"+id, "demo", id, VerifyTaskInput{Version: sub.Version, ArtifactVersion: sub.ArtifactVersion, ArtifactHash: sub.ArtifactHash}))
		if rec.ExitCode != tc.actual || rec.Passed != tc.ok {
			t.Errorf("expected=%d actual=%d recorded=%d passed=%t", tc.expected, tc.actual, rec.ExitCode, rec.Passed)
		}
	}
}

func TestVerifierRejectsNonProcessFailuresAndUnconfirmedExits(t *testing.T) {
	for _, o := range []executionOutcome{
		{State: ExecutionFailed, ExitCode: 0},
		{State: ExecutionFailed, ExitCode: 3},
		{State: ExecutionFailed, ExitCode: 3, processExited: true, TerminationUnknown: true},
		{State: ExecutionSucceeded, TerminationUnknown: true},
		{State: ExecutionCancelled, ExitCode: 3, processExited: true},
		{State: ExecutionTimedOut, ExitCode: 3, processExited: true},
		{State: ExecutionAuthRequired, ExitCode: 3},
		{State: ExecutionQuotaExhausted, ExitCode: 3},
	} {
		if verifierExitMatches(o, o.ExitCode) {
			t.Fatalf("admitted %s exit=%d unknown=%v", o.State, o.ExitCode, o.TerminationUnknown)
		}
	}
}

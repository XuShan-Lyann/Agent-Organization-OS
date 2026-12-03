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
	"errors"
	"strings"
	"testing"
)

func TestPurePrincipalValidation(t *testing.T) {
	for _, id := range []string{"", ".", "..", "org/other", "contains space", strings.Repeat("a", 101)} {
		if validID(id) {
			t.Errorf("accepted invalid identifier %q", id)
		}
	}
	if !validID("org-1.workspace_2") {
		t.Fatal("rejected valid identifier")
	}
	if err := authorize(Principal{TenantID: "org-a", ActorID: "human", Kind: Human}, Human); err != nil {
		t.Fatal(err)
	}
	if err := authorize(Principal{TenantID: "org-a", ActorID: "mock", Kind: Mock}, Human); err != ErrDenied {
		t.Fatalf("expected denial, got %v", err)
	}
}

func TestPureWorkspaceRolePolicy(t *testing.T) {
	tests := []struct {
		role                WorkspaceRole
		read, write, review bool
	}{
		{RoleOwner, true, true, true},
		{RoleOperator, true, true, false},
		{RoleReviewer, true, false, true},
		{RoleViewer, true, false, false},
		{RoleNone, false, false, false},
		{WorkspaceRole("unknown"), false, false, false},
	}
	for _, tc := range tests {
		if roleAllows(tc.role, readPermission) != tc.read || roleAllows(tc.role, writePermission) != tc.write || roleAllows(tc.role, reviewPermission) != tc.review {
			t.Errorf("unexpected permissions for %q", tc.role)
		}
	}
}

func TestPureSessionIdentityNamespace(t *testing.T) {
	a, org, err := sessionActor(SessionIdentity{Provider: "provider-a", Subject: "account"})
	if err != nil || !validID(a) || !validID(org) {
		t.Fatalf("identity=%q organization=%q err=%v", a, org, err)
	}
	b, otherOrg, err := sessionActor(SessionIdentity{Provider: "provider-b", Subject: "account"})
	if err != nil || a == b || org == otherOrg {
		t.Fatal("identity provider must namespace IDs")
	}
	if _, _, err := sessionActor(SessionIdentity{Provider: "provider\x00other", Subject: "account"}); err != ErrDenied {
		t.Fatalf("expected invalid namespace denial, got %v", err)
	}
}

func TestValidTextRejectsControlCharacters(t *testing.T) {
	if !validText("line one\nline two\r\n\tindented", 100) {
		t.Fatal("rejected meaningful multi-line text")
	}
	for _, value := range []string{"nul\x00byte", "bell\x07", "escape\x1b", "del\x7f"} {
		if validText(value, 100) {
			t.Fatalf("accepted control character in %q", value)
		}
	}
	if validText("   \n\t ", 100) {
		t.Fatal("accepted whitespace-only text")
	}
}

func TestCreateTaskRejectsControlCharacters(t *testing.T) {
	s := setup(t)
	valid := NewTask{ID: "control-task", Title: "Title", Objective: "Objective", Acceptance: "Acceptance", Budget: 1}
	for name, mutate := range map[string]func(*NewTask){
		"title":      func(in *NewTask) { in.Title = "bad\x00title" },
		"objective":  func(in *NewTask) { in.Objective = "bad\x07objective" },
		"acceptance": func(in *NewTask) { in.Acceptance = "bad\x1bacceptance" },
	} {
		in := valid
		mutate(&in)
		_, err := s.CreateTask(ctx, operator, "control-"+name, "demo", in)
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s error = %v, want ErrInvalid", name, err)
		}
	}
}

func TestPureMockFixtureHash(t *testing.T) {
	task := Task{Version: 3, LeaseID: "fixture-lease"}
	a := MockResult(task, "fixture", 2)
	b := MockResult(task, "fixture", 2)
	c := MockResult(task, "different", 2)
	if a != b || a.ArtifactHash == c.ArtifactHash || !validHash(a.ArtifactHash) || a.Version != task.Version || a.LeaseID != task.LeaseID {
		t.Fatal("mock fixture is not deterministic or lost its task version")
	}
	if validHash(strings.ToUpper(a.ArtifactHash)) {
		t.Fatal("accepted a noncanonical hash")
	}
}

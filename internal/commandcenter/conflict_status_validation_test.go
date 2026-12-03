// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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
//
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiagnoseWorkspaceConflictsRequiresCompleteStatusObservation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		raw   []byte
		clean bool
	}{
		{"observed-empty", []byte{}, true},
		{"missing", nil, false},
		{"truncated", []byte(" M file"), false},
		{"missing-rename-source", []byte("R  renamed\x00"), false},
		{"invalid-status", []byte("Z? file\x00"), false},
		{"partial-record-list", []byte(" M file\x00?"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := TaskWorkspaceSnapshot{
				TaskID:        "synthetic-task",
				Active:        true,
				RepoIdentity:  ReadGitCommonDir("/synthetic/repo/.git\n", "/synthetic/repo"),
				BaseCommit:    strings.Repeat("a", 40),
				DeclaredPaths: []string{"file"},
				PorcelainV1:   tc.raw,
			}
			report := DiagnoseWorkspaceConflicts(ConflictDiagnosticInput{Snapshots: []TaskWorkspaceSnapshot{snapshot}})
			if report.Clean != tc.clean || report.SideEffects || report.Authority != DiagnosticAuthorityNonAuthoritative {
				t.Fatalf("diagnostic report = %+v, expected clean hint %v", report, tc.clean)
			}
			if !tc.clean {
				found := false
				for _, finding := range report.Findings {
					if finding.Code == "conflict-invalid-git-status" && finding.TaskID == snapshot.TaskID {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing invalid/unavailable observation diagnostic: %+v", report.Findings)
				}
			}
		})
	}
}

func TestTaskWorkspaceSnapshotJSONDistinguishesMissingAndObservedEmpty(t *testing.T) {
	for _, raw := range [][]byte{nil, {}, []byte(" M file\x00")} {
		before := TaskWorkspaceSnapshot{PorcelainV1: raw}
		encoded, err := json.Marshal(before)
		if err != nil {
			t.Fatal(err)
		}
		var after TaskWorkspaceSnapshot
		if err := json.Unmarshal(encoded, &after); err != nil {
			t.Fatal(err)
		}
		if (after.PorcelainV1 == nil) != (raw == nil) || string(after.PorcelainV1) != string(raw) {
			t.Fatal("snapshot serialization lost missing/observed-empty distinction")
		}
	}
}

func TestConflictDiagnosticRejectsZeroObjectID(t *testing.T) {
	for _, size := range []int{40, 64} {
		id := strings.Repeat("0", size)
		if IsFullGitObjectID(id) {
			t.Fatal("zero Git sentinel accepted as object ID")
		}
		if _, ok := NormalizeFullGitObjectID(id); ok {
			t.Fatal("zero Git sentinel normalized as object ID")
		}
	}
}

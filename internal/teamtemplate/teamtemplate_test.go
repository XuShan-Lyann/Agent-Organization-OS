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

package teamtemplate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validTemplate() Template {
	return Template{
		Schema: Schema,
		ID:     "demo-team",
		Name:   "Demo team",
		Roles: []Role{
			{ID: "lead", Name: "Lead", Kind: "human"},
			{ID: "worker", Name: "Worker", Kind: "agent"},
		},
		Tasks: []Task{
			{ID: "scope", Title: "Scope", Objective: "Define scope", Acceptance: "Human approves", OwnerRole: "lead"},
			{ID: "build", Title: "Build", Objective: "Build it", Acceptance: "Tests pass", OwnerRole: "worker", Dependencies: []string{"scope"}, Budget: 5},
		},
	}
}

func TestValidateAcceptsTemplate(t *testing.T) {
	if err := validTemplate().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsCycle(t *testing.T) {
	value := validTemplate()
	value.Tasks[0].Dependencies = []string{"build"}
	err := value.Validate()
	if err == nil || !strings.Contains(err.Error(), "dependency cycle") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateRejectsUnknownDependencyAndRole(t *testing.T) {
	value := validTemplate()
	value.Tasks[1].Dependencies = []string{"missing"}
	value.Tasks[1].OwnerRole = "nobody"
	err := value.Validate()
	if err == nil || !strings.Contains(err.Error(), "unknown task missing") || !strings.Contains(err.Error(), "owner_role is not declared") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateRejectsDuplicateTaskAndUnassignedRole(t *testing.T) {
	value := validTemplate()
	value.Roles = append(value.Roles, Role{ID: "reviewer", Name: "Reviewer", Kind: "human"})
	value.Tasks = append(value.Tasks, value.Tasks[1])
	err := value.Validate()
	if err == nil || !strings.Contains(err.Error(), "duplicate task build") || !strings.Contains(err.Error(), "role reviewer is not assigned") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	body := `{"schema":"openagent.team/v1","id":"demo-team","name":"Demo","roles":[],"tasks":[],"extra":true}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsInvalidSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	body := `{"schema":"wrong","id":"demo-team","name":"Demo","roles":[],"tasks":[]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "schema must be") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsTrailingContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	body := `{"schema":"openagent.team/v1","id":"demo-team","name":"Demo","roles":[],"tasks":[]} {}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "trailing JSON content") {
		t.Fatalf("error = %v", err)
	}
}

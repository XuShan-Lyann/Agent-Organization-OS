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

// Package teamtemplate defines the portable team template format. It validates
// structure only; it does not create organizations, tasks or agents.
package teamtemplate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const Schema = "openagent.team/v1"

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

type Template struct {
	Schema      string `json:"schema"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Roles       []Role `json:"roles"`
	Tasks       []Task `json:"tasks"`
}

type Role struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	Responsibilities []string `json:"responsibilities,omitempty"`
}

type Task struct {
	ID                 string                `json:"id"`
	Title              string                `json:"title"`
	Objective          string                `json:"objective"`
	Acceptance         string                `json:"acceptance"`
	OwnerRole          string                `json:"owner_role"`
	Dependencies       []string              `json:"dependencies,omitempty"`
	Budget             int64                 `json:"budget,omitempty"`
	Mode               EvidenceMode          `json:"evidence_mode,omitempty"`
	Produces           []ProducedArtifact    `json:"produces,omitempty"`
	Consumes           ConsumesBoundary      `json:"consumes,omitzero"` // Keep omitted distinct from [] and explicit null.
	AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria,omitempty"`
}

// Load reads one template with unknown fields rejected, so a typo cannot be
// silently ignored during review.
func Load(path string) (Template, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Template{}, err
	}
	var value Template
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return Template{}, fmt.Errorf("%s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return Template{}, fmt.Errorf("%s: trailing JSON content", path)
		}
		return Template{}, fmt.Errorf("%s: trailing JSON content: %w", path, err)
	}
	if err := value.Validate(); err != nil {
		return Template{}, fmt.Errorf("%s: %w", path, err)
	}
	return value, nil
}

func (t Template) Validate() error {
	var issues []string
	if t.Schema != Schema {
		issues = append(issues, "schema must be "+Schema)
	}
	if !idPattern.MatchString(t.ID) {
		issues = append(issues, "template id must match "+idPattern.String())
	}
	if strings.TrimSpace(t.Name) == "" {
		issues = append(issues, "name is required")
	}
	if len(t.Tasks) == 0 {
		issues = append(issues, "at least one task is required")
	}
	roles := make(map[string]Role, len(t.Roles))
	humans, agents := 0, 0
	for index, role := range t.Roles {
		if !idPattern.MatchString(role.ID) {
			issues = append(issues, fmt.Sprintf("roles[%d].id is invalid", index))
			continue
		}
		if _, exists := roles[role.ID]; exists {
			issues = append(issues, "duplicate role "+role.ID)
			continue
		}
		switch role.Kind {
		case "human":
			humans++
		case "agent":
			agents++
		default:
			issues = append(issues, fmt.Sprintf("role %s kind must be human or agent", role.ID))
		}
		if strings.TrimSpace(role.Name) == "" {
			issues = append(issues, "role "+role.ID+" name is required")
		}
		roles[role.ID] = role
	}
	if humans == 0 {
		issues = append(issues, "at least one human role is required")
	}
	if agents == 0 {
		issues = append(issues, "at least one agent role is required")
	}

	tasks := make(map[string]Task, len(t.Tasks))
	usedRoles := make(map[string]bool, len(t.Roles))
	for index, task := range t.Tasks {
		if !idPattern.MatchString(task.ID) {
			issues = append(issues, fmt.Sprintf("tasks[%d].id is invalid", index))
			continue
		}
		if _, exists := tasks[task.ID]; exists {
			issues = append(issues, "duplicate task "+task.ID)
			continue
		}
		if strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Objective) == "" || strings.TrimSpace(task.Acceptance) == "" {
			issues = append(issues, "task "+task.ID+" needs title, objective and acceptance")
		}
		if task.Budget < 0 {
			issues = append(issues, "task "+task.ID+" budget must not be negative")
		}
		if _, exists := roles[task.OwnerRole]; !exists {
			issues = append(issues, "task "+task.ID+" owner_role is not declared")
		} else {
			usedRoles[task.OwnerRole] = true
		}
		seen := make(map[string]bool, len(task.Dependencies))
		for _, dependency := range task.Dependencies {
			if dependency == task.ID {
				issues = append(issues, "task "+task.ID+" depends on itself")
			}
			if seen[dependency] {
				issues = append(issues, "task "+task.ID+" repeats dependency "+dependency)
			}
			seen[dependency] = true
		}
		tasks[task.ID] = task
	}
	for _, task := range t.Tasks {
		for _, dependency := range task.Dependencies {
			if _, exists := tasks[dependency]; !exists {
				issues = append(issues, "task "+task.ID+" depends on unknown task "+dependency)
			}
		}
	}
	for _, role := range t.Roles {
		if !usedRoles[role.ID] {
			issues = append(issues, "role "+role.ID+" is not assigned to any task")
		}
	}
	if cycle := findCycle(tasks); cycle != "" {
		issues = append(issues, "dependency cycle: "+cycle)
	} else {
		for _, issue := range DiagnoseContractBoundaries(t) {
			issues = append(issues, issue.String())
		}
		for _, issue := range DiagnoseAcceptance(t) {
			issues = append(issues, issue.String())
		}
	}
	if len(issues) > 0 {
		return fmt.Errorf("%s", strings.Join(issues, "; "))
	}
	return nil
}

func findCycle(tasks map[string]Task) string {
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := make(map[string]int, len(tasks))
	var stack []string
	var visit func(string) string
	visit = func(id string) string {
		switch state[id] {
		case visiting:
			return strings.Join(append(stack, id), " -> ")
		case done:
			return ""
		}
		state[id] = visiting
		stack = append(stack, id)
		for _, dependency := range tasks[id].Dependencies {
			if _, exists := tasks[dependency]; !exists {
				continue
			}
			if cycle := visit(dependency); cycle != "" {
				return cycle
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return ""
	}
	for id := range tasks {
		if state[id] == unvisited {
			if cycle := visit(id); cycle != "" {
				return cycle
			}
		}
	}
	return ""
}

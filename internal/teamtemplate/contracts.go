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

package teamtemplate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// EvidenceMode declares the evidence strength produced or required at a
// contract boundary.
type EvidenceMode string

const (
	EvidenceModeFixture  EvidenceMode = "fixture"
	EvidenceModeArtifact EvidenceMode = "artifact"
	EvidenceModeLive     EvidenceMode = "live"
)

// ConsumesState distinguishes an omitted consumes field from an explicit empty
// list and an explicit JSON null.
type ConsumesState int

const (
	ConsumesUndeclared ConsumesState = iota
	ConsumesExplicitEmpty
	ConsumesExplicitNull
	ConsumesDeclared
)

// ConsumesBoundary captures the three-way consumes declaration state along with
// any declared artifact inputs.
type ConsumesBoundary struct {
	State ConsumesState
	Items []ConsumedArtifact
}

// ExplicitEmptyConsumes constructs a ConsumesBoundary explicitly declaring no
// upstream artifact inputs.
func ExplicitEmptyConsumes() ConsumesBoundary {
	return ConsumesBoundary{State: ConsumesExplicitEmpty, Items: []ConsumedArtifact{}}
}

// ExplicitNullConsumes constructs a ConsumesBoundary representing an explicit
// JSON null declaration.
func ExplicitNullConsumes() ConsumesBoundary {
	return ConsumesBoundary{State: ConsumesExplicitNull}
}

// DeclaredConsumes constructs a ConsumesBoundary with explicit consumed
// artifacts.
func DeclaredConsumes(items ...ConsumedArtifact) ConsumesBoundary {
	if len(items) == 0 {
		return ExplicitEmptyConsumes()
	}
	copied := make([]ConsumedArtifact, len(items))
	copy(copied, items)
	return ConsumesBoundary{State: ConsumesDeclared, Items: copied}
}

func (c *ConsumesBoundary) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		c.State = ConsumesExplicitNull
		c.Items = nil
		return nil
	}
	var items []ConsumedArtifact
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&items); err != nil {
		return err
	}
	if len(items) == 0 {
		c.State = ConsumesExplicitEmpty
		c.Items = []ConsumedArtifact{}
		return nil
	}
	c.State = ConsumesDeclared
	c.Items = items
	return nil
}

func (c ConsumesBoundary) MarshalJSON() ([]byte, error) {
	switch c.State {
	case ConsumesExplicitNull:
		return []byte("null"), nil
	case ConsumesExplicitEmpty:
		return []byte("[]"), nil
	case ConsumesDeclared:
		return json.Marshal(c.Items)
	default:
		if len(c.Items) > 0 {
			return json.Marshal(c.Items)
		}
		return []byte("null"), nil
	}
}

// ProducedArtifact declares a typed artifact output and the interface terms it
// provides to downstream tasks.
type ProducedArtifact struct {
	ID       string   `json:"id"`
	Provides []string `json:"provides,omitempty"`
}

// ConsumedArtifact declares a typed dependency on an upstream task's artifact.
type ConsumedArtifact struct {
	ArtifactID   string       `json:"artifact_id"`
	Producer     string       `json:"producer"`
	EvidenceMode EvidenceMode `json:"evidence_mode"`
	Requires     []string     `json:"requires,omitempty"`
}

// AcceptanceCriterion defines one structured, addressable acceptance check.
type AcceptanceCriterion struct {
	ID       string `json:"id"`
	Flow     string `json:"flow,omitempty"`
	Action   string `json:"action,omitempty"`
	Expected string `json:"expected"`
}

// ContractIssue is a read-only diagnostic finding for contract boundaries or
// structured acceptance declarations.
type ContractIssue struct {
	Code       string `json:"code"`
	TaskID     string `json:"task_id,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
	ProducerID string `json:"producer_id,omitempty"`
	Message    string `json:"message"`
}

func (i ContractIssue) String() string {
	if i.TaskID != "" {
		return fmt.Sprintf("[%s] task %s: %s", i.Code, i.TaskID, i.Message)
	}
	return fmt.Sprintf("[%s] %s", i.Code, i.Message)
}

// Stable diagnostic reason codes for contract boundary and acceptance checks.
const (
	CodeInvalidEvidenceMode              = "invalid-evidence-mode"
	CodeInvalidArtifactID                = "invalid-artifact-id"
	CodeDuplicateArtifactProducer        = "duplicate-artifact-producer"
	CodeDuplicateProvidedItem            = "duplicate-provided-item"
	CodeEmptyProvidedItem                = "empty-provided-item"
	CodeExplicitNullConsumes             = "explicit-null-consumes"
	CodeUndeclaredArtifact               = "undeclared-artifact"
	CodeProducerMismatch                 = "producer-mismatch"
	CodeNonUpstreamArtifact              = "non-upstream-artifact"
	CodeMissingProvidedInterface         = "missing-provided-interface"
	CodeFixtureRequiresLiveEvidence      = "fixture-requires-live-evidence"
	CodeReviewRequiresUndeclaredArtifact = "review-requires-undeclared-artifact"
	CodeReviewRequiresNonUpstream        = "review-requires-non-upstream-artifact"
	CodeInvalidAcceptanceID              = "invalid-acceptance-id"
	CodeDuplicateAcceptanceID            = "duplicate-acceptance-id"
	CodeEmptyAcceptanceExpected          = "empty-acceptance-expected"
	CodeGenericAcceptanceExpected        = "generic-acceptance-expected"
)

// ReviewBoundaryRequest represents a read-only review demand evaluated against
// a task's declared contract boundary.
type ReviewBoundaryRequest struct {
	RequiredArtifacts   []string `json:"required_artifacts,omitempty"`
	RequireLiveEvidence bool     `json:"require_live_evidence,omitempty"`
}

// GraphProjection is a deterministic read-only projection of a valid acyclic
// team template DAG.
type GraphProjection struct {
	Waves        map[string]int      `json:"waves"`
	OrderedWaves [][]string          `json:"ordered_waves"`
	Upstream     map[string][]string `json:"upstream"`
	Downstream   map[string][]string `json:"downstream"`
}

func validEvidenceMode(mode EvidenceMode) bool {
	switch mode {
	case EvidenceModeFixture, EvidenceModeArtifact, EvidenceModeLive:
		return true
	default:
		return false
	}
}

// ProjectGraph computes deterministic topological waves and transitive
// upstream/downstream closures without mutating the template. It fails closed
// on unknown dependencies or cycles rather than falling back to wave 0.
func ProjectGraph(t Template) (GraphProjection, error) {
	tasks := make(map[string]Task, len(t.Tasks))
	order := make([]string, 0, len(t.Tasks))
	for _, task := range t.Tasks {
		if _, exists := tasks[task.ID]; exists {
			return GraphProjection{}, fmt.Errorf("duplicate task %s", task.ID)
		}
		tasks[task.ID] = task
		order = append(order, task.ID)
	}
	for _, task := range t.Tasks {
		for _, dep := range task.Dependencies {
			if _, exists := tasks[dep]; !exists {
				return GraphProjection{}, fmt.Errorf("task %s depends on unknown task %s", task.ID, dep)
			}
		}
	}
	if cycle := findCycle(tasks); cycle != "" {
		return GraphProjection{}, fmt.Errorf("dependency cycle: %s", cycle)
	}

	sort.Strings(order)
	waves := make(map[string]int, len(tasks))
	var waveOf func(string) int
	waveOf = func(id string) int {
		if w, ok := waves[id]; ok {
			return w
		}
		maxDep := -1
		for _, dep := range tasks[id].Dependencies {
			if dw := waveOf(dep); dw > maxDep {
				maxDep = dw
			}
		}
		w := maxDep + 1
		waves[id] = w
		return w
	}

	maxWave := -1
	for _, id := range order {
		if w := waveOf(id); w > maxWave {
			maxWave = w
		}
	}

	orderedWaves := make([][]string, 0)
	if maxWave >= 0 {
		orderedWaves = make([][]string, maxWave+1)
		for _, id := range order {
			w := waves[id]
			orderedWaves[w] = append(orderedWaves[w], id)
		}
	}

	upstream := make(map[string][]string, len(tasks))
	reverse := make(map[string][]string, len(tasks))
	for _, id := range order {
		for _, dep := range tasks[id].Dependencies {
			reverse[dep] = append(reverse[dep], id)
		}
	}
	for _, id := range order {
		upstream[id] = collectClosure(id, func(cur string) []string {
			return tasks[cur].Dependencies
		})
	}
	downstream := make(map[string][]string, len(tasks))
	for _, id := range order {
		downstream[id] = collectClosure(id, func(cur string) []string {
			return reverse[cur]
		})
	}

	return GraphProjection{
		Waves:        waves,
		OrderedWaves: orderedWaves,
		Upstream:     upstream,
		Downstream:   downstream,
	}, nil
}

func collectClosure(start string, next func(string) []string) []string {
	visited := make(map[string]bool)
	queue := append([]string(nil), next(start)...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		queue = append(queue, next(cur)...)
	}
	out := make([]string, 0, len(visited))
	for id := range visited {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

type producerRecord struct {
	taskID   string
	provides map[string]bool
}

func indexProducers(t Template) (map[string]producerRecord, []ContractIssue) {
	producers := make(map[string]producerRecord)
	var issues []ContractIssue
	for _, task := range t.Tasks {
		if task.Mode != "" && !validEvidenceMode(task.Mode) {
			issues = append(issues, ContractIssue{
				Code:    CodeInvalidEvidenceMode,
				TaskID:  task.ID,
				Message: fmt.Sprintf("invalid evidence_mode %q", task.Mode),
			})
		}
		for _, art := range task.Produces {
			if !idPattern.MatchString(art.ID) {
				issues = append(issues, ContractIssue{
					Code:       CodeInvalidArtifactID,
					TaskID:     task.ID,
					ArtifactID: art.ID,
					Message:    fmt.Sprintf("produced artifact id %q must match %s", art.ID, idPattern.String()),
				})
				continue
			}
			if prev, exists := producers[art.ID]; exists {
				issues = append(issues, ContractIssue{
					Code:       CodeDuplicateArtifactProducer,
					TaskID:     task.ID,
					ArtifactID: art.ID,
					ProducerID: prev.taskID,
					Message:    fmt.Sprintf("artifact %s is already produced by task %s", art.ID, prev.taskID),
				})
				continue
			}
			provides := make(map[string]bool, len(art.Provides))
			for _, item := range art.Provides {
				trimmed := strings.TrimSpace(item)
				if trimmed == "" {
					issues = append(issues, ContractIssue{
						Code:       CodeEmptyProvidedItem,
						TaskID:     task.ID,
						ArtifactID: art.ID,
						Message:    fmt.Sprintf("artifact %s has an empty provides entry", art.ID),
					})
					continue
				}
				if provides[trimmed] {
					issues = append(issues, ContractIssue{
						Code:       CodeDuplicateProvidedItem,
						TaskID:     task.ID,
						ArtifactID: art.ID,
						Message:    fmt.Sprintf("artifact %s repeats provides item %q", art.ID, trimmed),
					})
					continue
				}
				provides[trimmed] = true
			}
			producers[art.ID] = producerRecord{taskID: task.ID, provides: provides}
		}
	}
	return producers, issues
}

// DiagnoseContractBoundaries performs a read-only check over typed artifact
// producers, consumers, transitive upstream reachability, provided interface
// coverage, and fixture/live evidence boundaries.
func DiagnoseContractBoundaries(t Template) []ContractIssue {
	producers, issues := indexProducers(t)
	graph, graphErr := ProjectGraph(t)
	upstreamSet := make(map[string]map[string]bool, len(t.Tasks))
	if graphErr == nil {
		for id, deps := range graph.Upstream {
			set := make(map[string]bool, len(deps))
			for _, dep := range deps {
				set[dep] = true
			}
			upstreamSet[id] = set
		}
	}

	for _, task := range t.Tasks {
		if task.Consumes.State == ConsumesExplicitNull {
			issues = append(issues, ContractIssue{
				Code:    CodeExplicitNullConsumes,
				TaskID:  task.ID,
				Message: "consumes must be omitted or an array, not explicit null",
			})
			continue
		}
		for _, consumed := range task.Consumes.Items {
			if !validEvidenceMode(consumed.EvidenceMode) {
				issues = append(issues, ContractIssue{
					Code:       CodeInvalidEvidenceMode,
					TaskID:     task.ID,
					ArtifactID: consumed.ArtifactID,
					ProducerID: consumed.Producer,
					Message:    fmt.Sprintf("consumed artifact %s has invalid evidence_mode %q", consumed.ArtifactID, consumed.EvidenceMode),
				})
			}
			if task.Mode == EvidenceModeFixture && consumed.EvidenceMode == EvidenceModeLive {
				issues = append(issues, ContractIssue{
					Code:       CodeFixtureRequiresLiveEvidence,
					TaskID:     task.ID,
					ArtifactID: consumed.ArtifactID,
					ProducerID: consumed.Producer,
					Message:    fmt.Sprintf("fixture task %s cannot require live evidence for artifact %s", task.ID, consumed.ArtifactID),
				})
			}
			prod, exists := producers[consumed.ArtifactID]
			if !exists {
				issues = append(issues, ContractIssue{
					Code:       CodeUndeclaredArtifact,
					TaskID:     task.ID,
					ArtifactID: consumed.ArtifactID,
					ProducerID: consumed.Producer,
					Message:    fmt.Sprintf("consumed artifact %s has no declared producer", consumed.ArtifactID),
				})
				continue
			}
			if consumed.Producer != prod.taskID {
				issues = append(issues, ContractIssue{
					Code:       CodeProducerMismatch,
					TaskID:     task.ID,
					ArtifactID: consumed.ArtifactID,
					ProducerID: consumed.Producer,
					Message:    fmt.Sprintf("consumed artifact %s declares producer %s, actual producer is %s", consumed.ArtifactID, consumed.Producer, prod.taskID),
				})
			}
			if graphErr == nil && !upstreamSet[task.ID][prod.taskID] {
				issues = append(issues, ContractIssue{
					Code:       CodeNonUpstreamArtifact,
					TaskID:     task.ID,
					ArtifactID: consumed.ArtifactID,
					ProducerID: prod.taskID,
					Message:    fmt.Sprintf("producer %s of artifact %s is not a transitive upstream dependency of %s", prod.taskID, consumed.ArtifactID, task.ID),
				})
			}
			for _, req := range consumed.Requires {
				trimmed := strings.TrimSpace(req)
				if trimmed == "" || !prod.provides[trimmed] {
					issues = append(issues, ContractIssue{
						Code:       CodeMissingProvidedInterface,
						TaskID:     task.ID,
						ArtifactID: consumed.ArtifactID,
						ProducerID: prod.taskID,
						Message:    fmt.Sprintf("artifact %s produced by %s does not provide required item %q", consumed.ArtifactID, prod.taskID, req),
					})
				}
			}
		}
	}
	return issues
}

// DiagnoseReviewBoundaryConflicts evaluates a reviewer's boundary demands
// against a task's declared contract and returns structured read-only conflict
// codes without mutating the template or task graph.
func DiagnoseReviewBoundaryConflicts(t Template, taskID string, req ReviewBoundaryRequest) []ContractIssue {
	var target *Task
	for i := range t.Tasks {
		if t.Tasks[i].ID == taskID {
			target = &t.Tasks[i]
			break
		}
	}
	if target == nil {
		return []ContractIssue{{
			Code:    CodeUndeclaredArtifact,
			TaskID:  taskID,
			Message: fmt.Sprintf("task %s is not declared in template", taskID),
		}}
	}

	producers, _ := indexProducers(t)
	graph, graphErr := ProjectGraph(t)
	allowedProducers := map[string]bool{taskID: true}
	if graphErr == nil {
		for _, dep := range graph.Upstream[taskID] {
			allowedProducers[dep] = true
		}
	}

	var conflicts []ContractIssue
	if req.RequireLiveEvidence && target.Mode == EvidenceModeFixture {
		conflicts = append(conflicts, ContractIssue{
			Code:    CodeFixtureRequiresLiveEvidence,
			TaskID:  taskID,
			Message: fmt.Sprintf("review demands live evidence from fixture-scoped task %s", taskID),
		})
	}
	for _, artifactID := range req.RequiredArtifacts {
		prod, exists := producers[artifactID]
		if !exists {
			conflicts = append(conflicts, ContractIssue{
				Code:       CodeReviewRequiresUndeclaredArtifact,
				TaskID:     taskID,
				ArtifactID: artifactID,
				Message:    fmt.Sprintf("review requires undeclared artifact %s", artifactID),
			})
			continue
		}
		if graphErr == nil && !allowedProducers[prod.taskID] {
			conflicts = append(conflicts, ContractIssue{
				Code:       CodeReviewRequiresNonUpstream,
				TaskID:     taskID,
				ArtifactID: artifactID,
				ProducerID: prod.taskID,
				Message:    fmt.Sprintf("review requires artifact %s from non-upstream task %s", artifactID, prod.taskID),
			})
		}
	}
	return conflicts
}

// DiagnoseAcceptance checks structured AcceptanceCriteria across a template for
// explicit unique IDs, non-empty expectations, and generic boilerplate
// expectations covering >=30% of actions (with minimum threshold 12, matching
// max(12, ceil(total*0.30))).
func DiagnoseAcceptance(t Template) []ContractIssue {
	var issues []ContractIssue
	seenIDs := make(map[string]string)
	expectedCounts := make(map[string]int)
	totalCriteria := 0

	for _, task := range t.Tasks {
		for _, criterion := range task.AcceptanceCriteria {
			totalCriteria++
			if !idPattern.MatchString(criterion.ID) {
				issues = append(issues, ContractIssue{
					Code:    CodeInvalidAcceptanceID,
					TaskID:  task.ID,
					Message: fmt.Sprintf("acceptance criterion id %q must match %s", criterion.ID, idPattern.String()),
				})
			} else if prevTask, exists := seenIDs[criterion.ID]; exists {
				issues = append(issues, ContractIssue{
					Code:    CodeDuplicateAcceptanceID,
					TaskID:  task.ID,
					Message: fmt.Sprintf("duplicate acceptance criterion id %s (already declared on task %s)", criterion.ID, prevTask),
				})
			} else {
				seenIDs[criterion.ID] = task.ID
			}

			normExpected := normalizeExpectation(criterion.Expected)
			if normExpected == "" {
				issues = append(issues, ContractIssue{
					Code:    CodeEmptyAcceptanceExpected,
					TaskID:  task.ID,
					Message: fmt.Sprintf("acceptance criterion %s requires a non-empty expected outcome", criterion.ID),
				})
				continue
			}
			expectedCounts[normExpected]++
		}
	}

	if totalCriteria > 0 {
		threshold := (totalCriteria*3 + 9) / 10
		if threshold < 12 {
			threshold = 12
		}
		keys := make([]string, 0, len(expectedCounts))
		for k := range expectedCounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if expectedCounts[k] >= threshold {
				issues = append(issues, ContractIssue{
					Code:    CodeGenericAcceptanceExpected,
					Message: fmt.Sprintf("generic expected outcome %q repeats %d/%d times (threshold %d)", k, expectedCounts[k], totalCriteria, threshold),
				})
			}
		}
	}
	return issues
}

func normalizeExpectation(raw string) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	return strings.Join(fields, " ")
}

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
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func contractTemplate() Template {
	return Template{
		Schema: Schema,
		ID:     "contract-demo",
		Name:   "Contract Demo",
		Roles: []Role{
			{ID: "lead", Name: "Lead", Kind: "human"},
			{ID: "worker", Name: "Worker", Kind: "agent"},
		},
		Tasks: []Task{
			{
				ID:         "spec",
				Title:      "Write spec",
				Objective:  "Define API contract",
				Acceptance: "Spec approved",
				OwnerRole:  "lead",
				Mode:       EvidenceModeArtifact,
				Produces: []ProducedArtifact{
					{ID: "api-spec", Provides: []string{"http.schema", "error.codes"}},
				},
				Consumes: ExplicitEmptyConsumes(),
			},
			{
				ID:           "impl",
				Title:        "Implement handler",
				Objective:    "Implement endpoints",
				Acceptance:   "Unit tests pass",
				OwnerRole:    "worker",
				Dependencies: []string{"spec"},
				Mode:         EvidenceModeArtifact,
				Produces: []ProducedArtifact{
					{ID: "handler-pkg", Provides: []string{"router.mount"}},
				},
				Consumes: DeclaredConsumes(ConsumedArtifact{
					ArtifactID:   "api-spec",
					Producer:     "spec",
					EvidenceMode: EvidenceModeArtifact,
					Requires:     []string{"http.schema"},
				}),
			},
			{
				ID:           "verify",
				Title:        "Verify delivery",
				Objective:    "Run checks",
				Acceptance:   "Checks pass",
				OwnerRole:    "lead",
				Dependencies: []string{"impl"},
				Mode:         EvidenceModeLive,
				Consumes: DeclaredConsumes(
					ConsumedArtifact{
						ArtifactID:   "api-spec",
						Producer:     "spec",
						EvidenceMode: EvidenceModeArtifact,
						Requires:     []string{"error.codes"},
					},
					ConsumedArtifact{
						ArtifactID:   "handler-pkg",
						Producer:     "impl",
						EvidenceMode: EvidenceModeArtifact,
						Requires:     []string{"router.mount"},
					},
				),
			},
		},
	}
}

func TestContractBoundariesValidTemplatePasses(t *testing.T) {
	tpl := contractTemplate()
	if err := tpl.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if issues := DiagnoseContractBoundaries(tpl); len(issues) != 0 {
		t.Fatalf("DiagnoseContractBoundaries() = %+v, want empty", issues)
	}
}

func TestConsumesBoundaryDistinguishesOmittedEmptyAndNull(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "consumes.json")
	body := `{
  "schema": "openagent.team/v1",
  "id": "tri-state",
  "name": "Tri-state consumes",
  "roles": [
    {"id": "lead", "name": "Lead", "kind": "human"},
    {"id": "worker", "name": "Worker", "kind": "agent"}
  ],
  "tasks": [
    {"id": "t-omit", "title": "Omit", "objective": "Obj", "acceptance": "Acc", "owner_role": "lead"},
    {"id": "t-empty", "title": "Empty", "objective": "Obj", "acceptance": "Acc", "owner_role": "worker", "consumes": []}
  ]
}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tpl, err := Load(path)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	if tpl.Tasks[0].Consumes.State != ConsumesUndeclared {
		t.Fatalf("omitted state = %v, want ConsumesUndeclared", tpl.Tasks[0].Consumes.State)
	}
	if tpl.Tasks[1].Consumes.State != ConsumesExplicitEmpty {
		t.Fatalf("empty state = %v, want ConsumesExplicitEmpty", tpl.Tasks[1].Consumes.State)
	}

	nullPath := filepath.Join(dir, "null-consumes.json")
	nullBody := `{
  "schema": "openagent.team/v1",
  "id": "null-state",
  "name": "Null consumes",
  "roles": [
    {"id": "lead", "name": "Lead", "kind": "human"},
    {"id": "worker", "name": "Worker", "kind": "agent"}
  ],
  "tasks": [
    {"id": "t-null", "title": "Null", "objective": "Obj", "acceptance": "Acc", "owner_role": "lead", "consumes": null},
    {"id": "t-agent", "title": "Agent", "objective": "Obj", "acceptance": "Acc", "owner_role": "worker"}
  ]
}`
	if err := os.WriteFile(nullPath, []byte(nullBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(nullPath); err == nil {
		t.Fatalf("Load(explicit null consumes) succeeded, want error")
	}
}

func TestContractBoundariesDetectsViolations(t *testing.T) {
	tpl := contractTemplate()
	// Duplicate producer + fixture requiring live + non-upstream + missing interface + undeclared artifact + producer mismatch.
	tpl.Tasks = append(tpl.Tasks, Task{
		ID:         "side-branch",
		Title:      "Independent branch",
		Objective:  "Produce parallel artifact",
		Acceptance: "Done",
		OwnerRole:  "worker",
		Mode:       EvidenceModeFixture,
		Produces: []ProducedArtifact{
			{ID: "api-spec", Provides: []string{"dup"}},
			{ID: "side-art", Provides: []string{"side.v1"}},
		},
		Consumes: DeclaredConsumes(
			ConsumedArtifact{ArtifactID: "handler-pkg", Producer: "wrong-producer", EvidenceMode: EvidenceModeLive, Requires: []string{"missing.iface"}},
			ConsumedArtifact{ArtifactID: "ghost-art", Producer: "spec", EvidenceMode: EvidenceModeArtifact},
		),
	})

	issues := DiagnoseContractBoundaries(tpl)
	codes := make(map[string]bool, len(issues))
	for _, issue := range issues {
		codes[issue.Code] = true
	}
	want := []string{
		CodeDuplicateArtifactProducer,
		CodeFixtureRequiresLiveEvidence,
		CodeProducerMismatch,
		CodeNonUpstreamArtifact,
		CodeMissingProvidedInterface,
		CodeUndeclaredArtifact,
	}
	for _, code := range want {
		if !codes[code] {
			t.Fatalf("missing expected code %q in issues %+v", code, issues)
		}
	}
}

func TestDiagnoseReviewBoundaryConflicts(t *testing.T) {
	tpl := contractTemplate()
	tpl.Tasks = append(tpl.Tasks, Task{
		ID:         "fixture-only",
		Title:      "Fixture check",
		Objective:  "Run synthetic check",
		Acceptance: "Fixture passes",
		OwnerRole:  "worker",
		Mode:       EvidenceModeFixture,
		Produces:   []ProducedArtifact{{ID: "fixture-out", Provides: []string{"synthetic"}}},
	})

	conflicts := DiagnoseReviewBoundaryConflicts(tpl, "fixture-only", ReviewBoundaryRequest{
		RequiredArtifacts:   []string{"handler-pkg", "missing-art", "fixture-out"},
		RequireLiveEvidence: true,
	})
	codes := make(map[string]bool, len(conflicts))
	for _, c := range conflicts {
		codes[c.Code] = true
	}
	for _, want := range []string{
		CodeFixtureRequiresLiveEvidence,
		CodeReviewRequiresNonUpstream,
		CodeReviewRequiresUndeclaredArtifact,
	} {
		if !codes[want] {
			t.Fatalf("missing review conflict code %q in %+v", want, conflicts)
		}
	}
	if len(conflicts) != 3 {
		t.Fatalf("len(conflicts) = %d, want 3 (own artifact fixture-out must be allowed): %+v", len(conflicts), conflicts)
	}
}

func TestDiagnoseAcceptanceEnforcesSpecificityAndUniqueIDs(t *testing.T) {
	tpl := validTemplate()
	// 12 identical generic expectations hit the max(12, ceil(total*0.30)) threshold.
	for i := 0; i < 12; i++ {
		tpl.Tasks[1].AcceptanceCriteria = append(tpl.Tasks[1].AcceptanceCriteria, AcceptanceCriterion{
			ID:       fmt.Sprintf("ac-%02d", i+1),
			Flow:     "main",
			Action:   fmt.Sprintf("step-%d", i+1),
			Expected: "Works   correctly",
		})
	}
	tpl.Tasks[0].AcceptanceCriteria = []AcceptanceCriterion{
		{ID: "ac-01", Expected: "Distinct lead check"},
		{ID: "ac-empty", Expected: "   "},
	}

	issues := DiagnoseAcceptance(tpl)
	codes := make(map[string]bool, len(issues))
	for _, issue := range issues {
		codes[issue.Code] = true
	}
	for _, want := range []string{
		CodeDuplicateAcceptanceID,
		CodeEmptyAcceptanceExpected,
		CodeGenericAcceptanceExpected,
	} {
		if !codes[want] {
			t.Fatalf("missing acceptance code %q in %+v", want, issues)
		}
	}
}

func TestProjectGraphWavesAndTransitiveClosures(t *testing.T) {
	tpl := contractTemplate()
	proj, err := ProjectGraph(tpl)
	if err != nil {
		t.Fatalf("ProjectGraph() = %v", err)
	}
	wantWaves := [][]string{{"spec"}, {"impl"}, {"verify"}}
	if !reflect.DeepEqual(proj.OrderedWaves, wantWaves) {
		t.Fatalf("OrderedWaves = %v, want %v", proj.OrderedWaves, wantWaves)
	}
	if !reflect.DeepEqual(proj.Upstream["verify"], []string{"impl", "spec"}) {
		t.Fatalf("Upstream[verify] = %v, want [impl spec]", proj.Upstream["verify"])
	}
	if !reflect.DeepEqual(proj.Downstream["spec"], []string{"impl", "verify"}) {
		t.Fatalf("Downstream[spec] = %v, want [impl verify]", proj.Downstream["spec"])
	}

	// Cycles must fail closed instead of falling back to wave 0.
	tpl.Tasks[0].Dependencies = []string{"verify"}
	if _, err := ProjectGraph(tpl); err == nil {
		t.Fatalf("ProjectGraph(cycle) succeeded, want error")
	}
}

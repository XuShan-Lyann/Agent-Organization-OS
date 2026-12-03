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
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestConsumesJSONPreservesDeclaration(t *testing.T) {
	tests := []struct {
		name     string
		boundary ConsumesBoundary
		wantJSON string
	}{
		{name: "omitted", boundary: ConsumesBoundary{}},
		{name: "empty", boundary: ExplicitEmptyConsumes(), wantJSON: "[]"},
		{name: "null", boundary: ExplicitNullConsumes(), wantJSON: "null"},
		{
			name: "declared",
			boundary: DeclaredConsumes(ConsumedArtifact{
				ArtifactID: "api-spec", Producer: "spec", EvidenceMode: EvidenceModeArtifact,
			}),
			wantJSON: `[{"artifact_id":"api-spec","producer":"spec","evidence_mode":"artifact"}]`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			value := Task{ID: "example", Consumes: tc.boundary}
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			actual, present := fields["consumes"]
			if present != (tc.wantJSON != "") || string(actual) != tc.wantJSON {
				t.Fatalf("consumes present=%t, value=%s; want %q", present, actual, tc.wantJSON)
			}
			var decoded Task
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded.Consumes, tc.boundary) {
				t.Fatalf("decoded boundary = %+v; want %+v", decoded.Consumes, tc.boundary)
			}
		})
	}
}

func TestPortableTeamTemplatesSurviveJSONRoundTrip(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "templates", "teams", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("repository team templates: %v, %v", paths, err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			value, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			assertTemplateRoundTrip(t, value)
		})
	}
	t.Run("synthetic-contract", func(t *testing.T) {
		value := contractTemplate()
		// Mix omitted, explicitly empty and declared boundaries in one valid template.
		value.Tasks[2].Consumes = ConsumesBoundary{}
		value.Tasks[1].AcceptanceCriteria = []AcceptanceCriterion{{ID: "ac-handler", Expected: "Handler passes the declared interface check"}}
		if err := value.Validate(); err != nil {
			t.Fatal(err)
		}
		assertTemplateRoundTrip(t, value)
	})
}

func assertTemplateRoundTrip(t *testing.T, value Template) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "round-trip.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	decoded, err := Load(path)
	if err != nil {
		t.Fatalf("reloading a serialized valid template: %v", err)
	}
	if !reflect.DeepEqual(value, decoded) {
		t.Fatal("round trip changed a template's fields")
	}
}

type schemaNode struct {
	Type                 string                `json:"type"`
	Ref                  string                `json:"$ref"`
	Enum                 []string              `json:"enum"`
	Required             []string              `json:"required"`
	AdditionalProperties *bool                 `json:"additionalProperties"`
	Properties           map[string]schemaNode `json:"properties"`
	Defs                 map[string]schemaNode `json:"$defs"`
	Items                *schemaNode           `json:"items"`
}

// Check the published shape without adding a JSON Schema runtime dependency.
// Cross-field and semantic rules remain covered by the Go validator tests.
func TestTeamSchemaMatchesContractJSONFields(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "templates", "team-schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var root schemaNode
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		node  schemaNode
		model any
	}{
		{"task", root.Defs["task"], Task{}},
		{"produced_artifact", root.Defs["produced_artifact"], ProducedArtifact{}},
		{"consumed_artifact", root.Defs["consumed_artifact"], ConsumedArtifact{}},
		{"acceptance_criterion", root.Defs["acceptance_criterion"], AcceptanceCriterion{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.node.Type != "object" || tc.node.AdditionalProperties == nil || *tc.node.AdditionalProperties {
				t.Fatalf("%s must be a strict object definition", tc.name)
			}
			var fields, required []string
			for _, f := range reflect.VisibleFields(reflect.TypeOf(tc.model)) {
				parts := strings.Split(f.Tag.Get("json"), ",")
				fields = append(fields, parts[0])
				if !slices.Contains(parts[1:], "omitempty") && !slices.Contains(parts[1:], "omitzero") {
					required = append(required, parts[0])
				}
			}
			var actualFields []string
			for field := range tc.node.Properties {
				actualFields = append(actualFields, field)
			}
			slices.Sort(fields)
			slices.Sort(actualFields)
			slices.Sort(required)
			slices.Sort(tc.node.Required)
			if !slices.Equal(fields, actualFields) || !slices.Equal(required, tc.node.Required) {
				t.Fatalf("schema fields=%v required=%v; want fields=%v required=%v", actualFields, tc.node.Required, fields, required)
			}
		})
	}
	for field, ref := range map[string]string{
		"produces": "#/$defs/produced_artifact", "consumes": "#/$defs/consumed_artifact", "acceptance_criteria": "#/$defs/acceptance_criterion",
	} {
		prop := root.Defs["task"].Properties[field]
		if prop.Type != "array" || prop.Items == nil || prop.Items.Ref != ref {
			t.Errorf("task.%s must be an array of %s", field, ref)
		}
	}
	for _, field := range []schemaNode{root.Defs["task"].Properties["evidence_mode"], root.Defs["consumed_artifact"].Properties["evidence_mode"]} {
		values := append([]string(nil), field.Enum...)
		slices.Sort(values)
		want := []string{string(EvidenceModeArtifact), string(EvidenceModeFixture), string(EvidenceModeLive)}
		if !slices.Equal(values, want) {
			t.Errorf("evidence_mode enum=%v; want %v", values, want)
		}
	}
}

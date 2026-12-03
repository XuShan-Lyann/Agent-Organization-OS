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

// Command skillregistry builds a deterministic index of the local skills/
// directory. It reads only SKILL.md frontmatter and never loads or executes a
// skill.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const registrySchema = "openagent.skills/v1"

type registry struct {
	Schema      string  `json:"schema"`
	GeneratedBy string  `json:"generated_by"`
	Skills      []skill `json:"skills"`
}

type skill struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	Path             string `json:"path"`
	MetadataComplete bool   `json:"metadata_complete"`
	MetadataIssue    string `json:"metadata_issue,omitempty"`
}

func main() {
	root := flag.String("root", "skills", "directory containing one subdirectory per skill")
	out := flag.String("out", "skills/registry.json", "registry path, or - for stdout")
	check := flag.Bool("check", false, "verify the existing registry is current instead of writing")
	flag.Parse()
	data, err := build(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *check {
		existing, err := os.ReadFile(*out)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if !bytes.Equal(bytes.TrimSpace(existing), bytes.TrimSpace(data)) {
			fmt.Fprintf(os.Stderr, "%s is stale; run: go run ./tools/skillregistry -root %s -out %s\n", *out, *root, *out)
			os.Exit(1)
		}
		fmt.Printf("%s is current (%d skills)\n", *out, countSkills(data))
		return
	}
	if *out == "-" {
		os.Stdout.Write(data)
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s (%d skills)\n", *out, countSkills(data))
}

func build(root string) ([]byte, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	skills := make([]skill, 0, len(entries))
	seen := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name(), "SKILL.md")
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		item := parseSkill(entry.Name(), filepath.ToSlash(path), raw)
		if previous, ok := seen[item.Name]; ok {
			return nil, fmt.Errorf("duplicate skill name %q in %s and %s", item.Name, previous, path)
		}
		seen[item.Name] = path
		skills = append(skills, item)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	value := registry{Schema: registrySchema, GeneratedBy: "go run ./tools/skillregistry", Skills: skills}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func parseSkill(fallbackName, path string, raw []byte) skill {
	item := skill{Name: fallbackName, Path: path}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	inFrontMatter := false
	frontMatterSeen := false
	descriptionMissing := true
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if index == 0 && trimmed == "---" {
			inFrontMatter = true
			frontMatterSeen = true
			continue
		}
		if inFrontMatter {
			if trimmed == "---" {
				inFrontMatter = false
				continue
			}
			if strings.HasPrefix(trimmed, "name:") {
				if value := cleanValue(strings.TrimPrefix(trimmed, "name:")); value != "" {
					item.Name = value
				}
			}
			if strings.HasPrefix(trimmed, "description:") {
				if value := cleanValue(strings.TrimPrefix(trimmed, "description:")); value != "" {
					item.Description = value
					descriptionMissing = false
				}
			}
		}
	}
	if !frontMatterSeen {
		item.MetadataIssue = "missing frontmatter"
	}
	if !descriptionMissing {
		item.MetadataComplete = item.MetadataIssue == ""
		return item
	}
	item.Description = firstParagraph(lines)
	if item.Description == "" {
		item.Description = "No description provided."
	}
	if item.MetadataIssue == "" {
		item.MetadataIssue = "missing description"
	}
	item.MetadataComplete = false
	return item
}

func cleanValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if unquoted, err := strconv.Unquote(value); err == nil {
			return strings.TrimSpace(unquoted)
		}
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return strings.TrimSpace(value[1 : len(value)-1])
	}
	return value
}

func firstParagraph(lines []string) string {
	started := false
	var parts []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "---" {
			if started {
				break
			}
			continue
		}
		if trimmed == "" {
			if started && len(parts) > 0 {
				break
			}
			continue
		}
		started = true
		parts = append(parts, trimmed)
	}
	return strings.Join(parts, " ")
}

func countSkills(data []byte) int {
	var value registry
	if err := json.Unmarshal(data, &value); err != nil {
		return 0
	}
	return len(value.Skills)
}

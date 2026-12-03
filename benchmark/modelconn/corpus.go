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

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// benchCase is one deterministic prompt with an exact-match answer. The default
// corpus is deliberately short and unambiguous so that a wrong answer indicates
// an instruction-following failure, not a grading disagreement.
type benchCase struct {
	ID       string `json:"id"`
	Prompt   string `json:"prompt"`
	Expected string `json:"expected"`
}

var defaultCorpus = []benchCase{
	{
		ID:       "arithmetic",
		Prompt:   "What is 17 multiplied by 23? Reply with the number only.",
		Expected: "391",
	},
	{
		ID:       "symbol",
		Prompt:   "Reply with the chemical symbol for gold, uppercase only.",
		Expected: "AU",
	},
	{
		ID:       "currency",
		Prompt:   "Reply with the three-letter lowercase abbreviation for the United States dollar.",
		Expected: "usd",
	},
}

func loadCorpus(path string) ([]benchCase, error) {
	if strings.TrimSpace(path) == "" {
		return append([]benchCase(nil), defaultCorpus...), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read corpus: %w", err)
	}
	var corpus []benchCase
	if err := json.Unmarshal(data, &corpus); err != nil {
		return nil, fmt.Errorf("parse corpus: %w", err)
	}
	if err := validateCorpus(corpus); err != nil {
		return nil, err
	}
	for index := range corpus {
		corpus[index].ID = strings.TrimSpace(corpus[index].ID)
		corpus[index].Prompt = strings.TrimSpace(corpus[index].Prompt)
		corpus[index].Expected = strings.TrimSpace(corpus[index].Expected)
	}
	return corpus, nil
}

func validateCorpus(corpus []benchCase) error {
	if len(corpus) == 0 {
		return fmt.Errorf("corpus must contain at least one case")
	}
	ids := make(map[string]struct{}, len(corpus))
	prompts := make(map[string]struct{}, len(corpus))
	for index, item := range corpus {
		item.ID = strings.TrimSpace(item.ID)
		item.Prompt = strings.TrimSpace(item.Prompt)
		item.Expected = strings.TrimSpace(item.Expected)
		if item.ID == "" {
			return fmt.Errorf("corpus case %d has an empty id", index)
		}
		if item.Prompt == "" {
			return fmt.Errorf("corpus case %q has an empty prompt", item.ID)
		}
		if item.Expected == "" {
			return fmt.Errorf("corpus case %q has an empty expected answer", item.ID)
		}
		if _, ok := ids[item.ID]; ok {
			return fmt.Errorf("corpus case id %q is duplicated", item.ID)
		}
		if _, ok := prompts[item.Prompt]; ok {
			return fmt.Errorf("corpus prompt for %q is duplicated", item.ID)
		}
		ids[item.ID] = struct{}{}
		prompts[item.Prompt] = struct{}{}
	}
	return nil
}

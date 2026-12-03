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
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoopbackProtocols(t *testing.T) {
	server, err := startLoopbackServer(defaultCorpus)
	if err != nil {
		t.Fatalf("start loopback: %v", err)
	}
	defer server.Close()
	connectors, err := loopbackConnectors(server.URL(), 5*time.Second)
	if err != nil {
		t.Fatalf("build connectors: %v", err)
	}
	if len(connectors) != 3 {
		t.Fatalf("connectors = %d, want 3", len(connectors))
	}
	wantProtocols := map[string]string{
		"openai":    "OpenAI Chat Completions",
		"anthropic": "Anthropic Messages",
		"bedrock":   "AWS Bedrock Converse",
	}
	for _, connector := range connectors {
		connector := connector
		t.Run(connector.Provider(), func(t *testing.T) {
			if connector.Protocol() != wantProtocols[connector.Provider()] {
				t.Fatalf("protocol = %q", connector.Protocol())
			}
			answer, usage, err := connector.Query(context.Background(), defaultCorpus[0].Prompt)
			if err != nil {
				t.Fatalf("query: %v", err)
			}
			if answer != defaultCorpus[0].Expected {
				t.Fatalf("answer = %q, want %q", answer, defaultCorpus[0].Expected)
			}
			if usage.prompt != loopbackPromptTokens || usage.completion != loopbackOutputTokens {
				t.Fatalf("usage = %+v", usage)
			}
		})
	}
}

func TestLoopbackRejectsMissingAuthentication(t *testing.T) {
	server, err := startLoopbackServer(defaultCorpus)
	if err != nil {
		t.Fatalf("start loopback: %v", err)
	}
	defer server.Close()

	cases := []struct {
		name string
		path string
	}{
		{name: "openai", path: "/chat/completions"},
		{name: "anthropic", path: "/v1/messages"},
		{name: "bedrock", path: "/model/loopback/converse"},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			response, err := http.Post(server.URL()+item.path, "application/json", strings.NewReader(`{}`))
			if err != nil {
				t.Fatalf("post: %v", err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", response.StatusCode)
			}
		})
	}

	response, err := http.Post(server.URL()+"/unknown", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("post unknown: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", response.StatusCode)
	}
}

func TestRunBenchmark(t *testing.T) {
	server, err := startLoopbackServer(defaultCorpus)
	if err != nil {
		t.Fatalf("start loopback: %v", err)
	}
	defer server.Close()
	connectors, err := loopbackConnectors(server.URL(), 5*time.Second)
	if err != nil {
		t.Fatalf("build connectors: %v", err)
	}
	const requests = 6
	results := runBenchmark(context.Background(), connectors, defaultCorpus, requests, 1, 2)
	if len(results) != len(connectors) {
		t.Fatalf("results = %d, want %d", len(results), len(connectors))
	}
	for _, result := range results {
		if result.Success != requests {
			t.Fatalf("%s success = %d, want %d", result.Provider, result.Success, requests)
		}
		if result.Errors != 0 {
			t.Fatalf("%s errors = %d, failure = %s", result.Provider, result.Errors, result.Failure)
		}
		if result.Accuracy != 1 {
			t.Fatalf("%s accuracy = %f, want 1", result.Provider, result.Accuracy)
		}
		if result.PromptTokens != loopbackPromptTokens*requests {
			t.Fatalf("%s prompt tokens = %d", result.Provider, result.PromptTokens)
		}
		if result.CompletionTokens != loopbackOutputTokens*requests {
			t.Fatalf("%s completion tokens = %d", result.Provider, result.CompletionTokens)
		}
		if result.MaxMS <= 0 {
			t.Fatalf("%s max latency = %f, want positive", result.Provider, result.MaxMS)
		}
		if result.EstimatedCostUSD != nil {
			t.Fatalf("%s loopback cost should be unset", result.Provider)
		}
	}
}

func TestLoadCorpus(t *testing.T) {
	corpus, err := loadCorpus("")
	if err != nil {
		t.Fatalf("load default: %v", err)
	}
	if len(corpus) != len(defaultCorpus) {
		t.Fatalf("default corpus length = %d", len(corpus))
	}
	if err := validateCorpus(corpus); err != nil {
		t.Fatalf("default corpus is invalid: %v", err)
	}

	dir := t.TempDir()
	validPath := filepath.Join(dir, "valid.json")
	valid := []benchCase{{ID: " one ", Prompt: " 2+2? ", Expected: " 4 "}}
	data, _ := json.Marshal(valid)
	if err := os.WriteFile(validPath, data, 0o644); err != nil {
		t.Fatalf("write valid corpus: %v", err)
	}
	corpus, err = loadCorpus(validPath)
	if err != nil {
		t.Fatalf("load valid: %v", err)
	}
	if corpus[0].ID != "one" || corpus[0].Prompt != "2+2?" || corpus[0].Expected != "4" {
		t.Fatalf("corpus was not normalized: %+v", corpus[0])
	}

	invalid := []struct {
		name  string
		cases []benchCase
		want  string
	}{
		{name: "empty", cases: nil, want: "at least one"},
		{name: "duplicate id", cases: []benchCase{{ID: "a", Prompt: "p1", Expected: "e"}, {ID: "a", Prompt: "p2", Expected: "e"}}, want: "duplicated"},
		{name: "duplicate prompt", cases: []benchCase{{ID: "a", Prompt: "p", Expected: "e"}, {ID: "b", Prompt: "p", Expected: "e"}}, want: "duplicated"},
		{name: "empty expected", cases: []benchCase{{ID: "a", Prompt: "p", Expected: " "}}, want: "empty expected"},
	}
	for _, item := range invalid {
		item := item
		t.Run(item.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "corpus.json")
			data, _ := json.Marshal(item.cases)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatalf("write corpus: %v", err)
			}
			_, err := loadCorpus(path)
			if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatalf("error = %v, want contains %q", err, item.want)
			}
		})
	}
}

func TestParseProviders(t *testing.T) {
	providers, err := parseProviders("all")
	if err != nil {
		t.Fatalf("parse all: %v", err)
	}
	if strings.Join(providers, ",") != "openai,anthropic,bedrock" {
		t.Fatalf("providers = %v", providers)
	}
	providers, err = parseProviders("bedrock, openai,bedrock")
	if err != nil {
		t.Fatalf("parse subset: %v", err)
	}
	if strings.Join(providers, ",") != "bedrock,openai" {
		t.Fatalf("providers = %v", providers)
	}
	for _, raw := range []string{"", "all,openai", "unknown", "openai,"} {
		if _, err := parseProviders(raw); err == nil {
			t.Fatalf("parseProviders(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestValidateRunOptions(t *testing.T) {
	valid := []string{"openai", "anthropic", "bedrock"}
	if err := validateRunOptions("loopback", valid, 10, 1, 2); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
	cases := []struct {
		name      string
		mode      string
		providers []string
		requests  int
		warmup    int
		batch     int
	}{
		{name: "mode", mode: "other", providers: valid, requests: 10, batch: 1},
		{name: "providers", mode: "loopback", providers: nil, requests: 10, batch: 1},
		{name: "requests low", mode: "loopback", providers: valid, requests: 0, batch: 1},
		{name: "requests high", mode: "loopback", providers: valid, requests: 10001, batch: 1},
		{name: "warmup", mode: "loopback", providers: valid, requests: 10, warmup: -1, batch: 1},
		{name: "batch low", mode: "loopback", providers: valid, requests: 10, batch: 0},
		{name: "batch high", mode: "loopback", providers: valid, requests: 10, batch: 101},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			if err := validateRunOptions(item.mode, item.providers, item.requests, item.warmup, item.batch); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestPricesFromEnv(t *testing.T) {
	const prefix = "OPENAGENT_BENCH_TEST"
	t.Setenv(prefix+"_INPUT_USD_PER_MTOK", "")
	t.Setenv(prefix+"_OUTPUT_USD_PER_MTOK", "")
	if _, _, priced, err := pricesFromEnv(prefix); err != nil || priced {
		t.Fatalf("empty prices: priced=%t err=%v", priced, err)
	}
	t.Setenv(prefix+"_INPUT_USD_PER_MTOK", "1.5")
	if _, _, _, err := pricesFromEnv(prefix); err == nil {
		t.Fatal("expected an error when only one price is set")
	}
	t.Setenv(prefix+"_OUTPUT_USD_PER_MTOK", "2")
	input, output, priced, err := pricesFromEnv(prefix)
	if err != nil || !priced || input != 1.5 || output != 2 {
		t.Fatalf("prices = %f/%f priced=%t err=%v", input, output, priced, err)
	}
	if _, err := parsePrice("-1"); err == nil {
		t.Fatal("negative price accepted")
	}
}

func TestPercentile(t *testing.T) {
	if got := percentile(nil, 0.5); got != 0 {
		t.Fatalf("empty percentile = %f", got)
	}
	values := []float64{1, 2, 3, 4, 5}
	if got := percentile(values, 0); got != 1 {
		t.Fatalf("p0 = %f", got)
	}
	if got := percentile(values, 0.5); got != 3 {
		t.Fatalf("p50 = %f", got)
	}
	if got := percentile(values, 1); got != 5 {
		t.Fatalf("p100 = %f", got)
	}
}

func TestEndpointHost(t *testing.T) {
	if got := endpointHost("https://api.example.com/v1?key=secret"); got != "api.example.com" {
		t.Fatalf("host = %q", got)
	}
	if got := endpointHost("127.0.0.1:8080"); got != "127.0.0.1:8080" {
		t.Fatalf("raw host = %q", got)
	}
}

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
	"fmt"
	"sort"
	"strings"
	"time"
)

type providerResult struct {
	Provider            string   `json:"provider"`
	Protocol            string   `json:"protocol"`
	Model               string   `json:"model"`
	Endpoint            string   `json:"endpoint"`
	Requests            int      `json:"requests"`
	Warmup              int      `json:"warmup_requests"`
	BatchSize           int      `json:"batch_size"`
	LatencyMethod       string   `json:"latency_method"`
	Success             int      `json:"success"`
	Errors              int      `json:"errors"`
	ExactMatches        int      `json:"exact_matches"`
	Accuracy            float64  `json:"accuracy"`
	SuccessRate         float64  `json:"success_rate"`
	DurationMS          float64  `json:"duration_ms"`
	Throughput          float64  `json:"requests_per_second"`
	MeanMS              float64  `json:"mean_ms"`
	P50MS               float64  `json:"p50_ms"`
	P95MS               float64  `json:"p95_ms"`
	MaxMS               float64  `json:"max_ms"`
	PromptTokens        int      `json:"prompt_tokens"`
	CompletionTokens    int      `json:"completion_tokens"`
	TotalTokens         int      `json:"total_tokens"`
	InputUSDPerMillion  *float64 `json:"input_usd_per_million,omitempty"`
	OutputUSDPerMillion *float64 `json:"output_usd_per_million,omitempty"`
	EstimatedCostUSD    *float64 `json:"estimated_cost_usd,omitempty"`
	Failure             string   `json:"failure,omitempty"`
}

type benchmarkReport struct {
	BenchmarkVersion string           `json:"benchmark_version"`
	Suite            string           `json:"suite"`
	Mode             string           `json:"mode"`
	Synthetic        bool             `json:"synthetic"`
	TokenAccounting  string           `json:"token_accounting"`
	GeneratedAt      string           `json:"generated_at"`
	GoVersion        string           `json:"go_version"`
	GOOS             string           `json:"goos"`
	GOARCH           string           `json:"goarch"`
	CPUs             int              `json:"cpus"`
	Requests         int              `json:"requests_per_provider"`
	Warmup           int              `json:"warmup_requests_per_provider"`
	BatchSize        int              `json:"batch_size"`
	Corpus           []benchCase      `json:"corpus"`
	Results          []providerResult `json:"results"`
	Note             string           `json:"note"`
}

func runBenchmark(ctx context.Context, connectors []*modelConnector, corpus []benchCase, requests, warmup, batch int) []providerResult {
	results := make([]providerResult, 0, len(connectors))
	for _, connector := range connectors {
		results = append(results, runProvider(ctx, connector, corpus, requests, warmup, batch))
	}
	return results
}

func runProvider(ctx context.Context, connector *modelConnector, corpus []benchCase, requests, warmup, batch int) providerResult {
	result := providerResult{
		Provider:      connector.Provider(),
		Protocol:      connector.Protocol(),
		Model:         connector.Model(),
		Endpoint:      connector.Endpoint(),
		Requests:      requests,
		Warmup:        warmup,
		BatchSize:     batch,
		LatencyMethod: "mean of sequential requests in a batch",
	}
	for index := 0; index < warmup; index++ {
		item := corpus[index%len(corpus)]
		_, _, _ = connector.Query(ctx, item.Prompt)
	}

	latencies := make([]float64, 0, (requests+batch-1)/batch)
	started := time.Now()
	var promptTokens, completionTokens int
	for measured := 0; measured < requests; {
		size := batch
		if remaining := requests - measured; remaining < size {
			size = remaining
		}
		batchStarted := time.Now()
		for offset := 0; offset < size; offset++ {
			item := corpus[(measured+offset)%len(corpus)]
			answer, usage, err := connector.Query(ctx, item.Prompt)
			if err != nil {
				result.Errors++
				result.Failure = err.Error()
				continue
			}
			result.Success++
			promptTokens += usage.prompt
			completionTokens += usage.completion
			if strings.TrimSpace(answer) == item.Expected {
				result.ExactMatches++
			}
		}
		latencies = append(latencies, float64(time.Since(batchStarted).Nanoseconds())/1e6/float64(size))
		measured += size
	}
	result.DurationMS = float64(time.Since(started).Nanoseconds()) / 1e6
	if result.Requests > 0 {
		result.Accuracy = float64(result.ExactMatches) / float64(result.Requests)
		result.SuccessRate = float64(result.Success) / float64(result.Requests)
	}
	if result.DurationMS > 0 {
		result.Throughput = float64(result.Success) / (result.DurationMS / 1000)
	}
	result.PromptTokens = promptTokens
	result.CompletionTokens = completionTokens
	result.TotalTokens = promptTokens + completionTokens
	if len(latencies) > 0 {
		sort.Float64s(latencies)
		result.P50MS = percentile(latencies, 0.50)
		result.P95MS = percentile(latencies, 0.95)
		result.MaxMS = latencies[len(latencies)-1]
		sum := 0.0
		for _, latency := range latencies {
			sum += latency
		}
		result.MeanMS = sum / float64(len(latencies))
	}
	if inputPrice, outputPrice, priced := connector.Pricing(); priced {
		input := inputPrice
		output := outputPrice
		cost := (float64(promptTokens)/1_000_000)*input + (float64(completionTokens)/1_000_000)*output
		result.InputUSDPerMillion = &input
		result.OutputUSDPerMillion = &output
		result.EstimatedCostUSD = &cost
	}
	return result
}

func percentile(values []float64, fraction float64) float64 {
	if len(values) == 0 {
		return 0
	}
	index := int(float64(len(values)-1) * fraction)
	if index < 0 {
		index = 0
	}
	if index >= len(values) {
		index = len(values) - 1
	}
	return values[index]
}

func validateRunOptions(mode string, providers []string, requests, warmup, batch int) error {
	if mode != "loopback" && mode != "live" {
		return fmt.Errorf("mode must be loopback or live")
	}
	if len(providers) == 0 {
		return fmt.Errorf("at least one provider is required")
	}
	for _, provider := range providers {
		switch provider {
		case "openai", "anthropic", "bedrock":
		default:
			return fmt.Errorf("unknown provider %q", provider)
		}
	}
	if requests < 1 || requests > 10000 {
		return fmt.Errorf("requests must be between 1 and 10000")
	}
	if warmup < 0 || warmup > 1000 {
		return fmt.Errorf("warmup must be between 0 and 1000")
	}
	if batch < 1 || batch > 100 {
		return fmt.Errorf("batch must be between 1 and 100")
	}
	return nil
}

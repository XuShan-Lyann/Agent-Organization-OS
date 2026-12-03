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

// Command modelconn measures the connection path to three model APIs:
// OpenAI-compatible Chat Completions, Anthropic Messages and AWS Bedrock
// Converse. Its default loopback mode uses one local HTTP server that implements
// all three wire protocols, so it runs without credentials and measures SDK,
// serialization, authentication and local HTTP overhead rather than model
// quality or internet latency. Live mode uses the real provider endpoints when
// the documented environment variables are present.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const benchmarkVersion = "1.0"

func main() {
	mode := flag.String("mode", "loopback", "loopback (synthetic local server) or live (real provider APIs)")
	providersRaw := flag.String("providers", "all", "comma-separated providers: openai,anthropic,bedrock or all")
	requests := flag.Int("requests", 100, "measured requests per provider")
	warmup := flag.Int("warmup", 5, "warm-up requests per provider, excluded from latency")
	batch := flag.Int("batch", 10, "sequential requests per latency sample; keeps sub-millisecond loopback timing above OS clock resolution")
	corpusPath := flag.String("corpus", "", "optional JSON corpus path; defaults to the embedded three-case corpus")
	jsonOutput := flag.Bool("json", false, "emit the full report as JSON on stdout")
	outputPath := flag.String("output", "", "optional path for the full JSON report")
	flag.Parse()

	providers, err := parseProviders(*providersRaw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := validateRunOptions(*mode, providers, *requests, *warmup, *batch); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	corpus, err := loadCorpus(*corpusPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := validateCorpus(corpus); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var connectors []*modelConnector
	var loopback *loopbackServer
	if *mode == "loopback" {
		loopback, err = startLoopbackServer(corpus)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer loopback.Close()
		all, err := loopbackConnectors(loopback.URL(), 10*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		connectors = filterConnectors(all, providers)
	} else {
		connectors, err = liveConnectors(providers)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}

	results := runBenchmark(ctx, connectors, corpus, *requests, *warmup, *batch)
	report := benchmarkReport{
		BenchmarkVersion: benchmarkVersion,
		Suite:            "model-connection",
		Mode:             *mode,
		Synthetic:        *mode == "loopback",
		TokenAccounting:  "provider_reported",
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		GoVersion:        runtime.Version(),
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		CPUs:             runtime.NumCPU(),
		Requests:         *requests,
		Warmup:           *warmup,
		BatchSize:        *batch,
		Corpus:           corpus,
		Results:          results,
	}
	if *mode == "loopback" {
		report.TokenAccounting = "synthetic_fixture"
		report.Note = "Every SDK talks to the same local HTTP server through its real protocol and authentication path. Token counts are fixed fixtures. This measures SDK and loopback transport overhead, not model quality, model latency or internet distance."
	} else {
		report.Note = "Live provider run. Accuracy is exact-match on the supplied corpus; token counts are provider-reported. Cost is emitted only when per-provider input/output prices are configured."
	}

	if *outputPath != "" {
		if err := writeReport(*outputPath, report); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if *jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	} else {
		printReport(report)
	}

	for _, result := range results {
		if result.Errors > 0 {
			os.Exit(1)
		}
	}
}

func parseProviders(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("providers cannot be empty")
	}
	if raw == "all" {
		return []string{"openai", "anthropic", "bedrock"}, nil
	}
	seen := make(map[string]struct{})
	providers := make([]string, 0, 3)
	for _, part := range strings.Split(raw, ",") {
		provider := strings.ToLower(strings.TrimSpace(part))
		if provider == "" {
			return nil, fmt.Errorf("providers contains an empty entry")
		}
		if provider == "all" {
			return nil, fmt.Errorf("all must be used alone")
		}
		switch provider {
		case "openai", "anthropic", "bedrock":
		default:
			return nil, fmt.Errorf("unknown provider %q", provider)
		}
		if _, ok := seen[provider]; ok {
			continue
		}
		seen[provider] = struct{}{}
		providers = append(providers, provider)
	}
	return providers, nil
}

func filterConnectors(all []*modelConnector, providers []string) []*modelConnector {
	selected := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		selected[provider] = struct{}{}
	}
	filtered := make([]*modelConnector, 0, len(providers))
	for _, connector := range all {
		if _, ok := selected[connector.Provider()]; ok {
			filtered = append(filtered, connector)
		}
	}
	return filtered
}

func writeReport(path string, report benchmarkReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create report directory: %w", err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func printReport(report benchmarkReport) {
	fmt.Printf("modelconn %s  mode=%s  token-accounting=%s  go=%s  %s/%s  cpus=%d  requests=%d  warmup=%d  batch=%d\n",
		report.BenchmarkVersion, report.Mode, report.TokenAccounting, report.GoVersion,
		report.GOOS, report.GOARCH, report.CPUs, report.Requests, report.Warmup, report.BatchSize)
	fmt.Printf("%-10s %-24s %8s %8s %8s %9s %9s %9s %10s\n",
		"provider", "protocol", "ok", "accuracy", "errors", "p50", "p95", "req/s", "tokens")
	for _, result := range report.Results {
		fmt.Printf("%-10s %-24s %8d %8.3f %8d %8.2fms %8.2fms %9.2f %10d\n",
			result.Provider, result.Protocol, result.Success, result.Accuracy, result.Errors,
			result.P50MS, result.P95MS, result.Throughput, result.TotalTokens)
	}
}

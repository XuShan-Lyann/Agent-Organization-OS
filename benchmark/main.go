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

// Command ccbench runs a reproducible control-plane benchmark against the real
// Command Center store and mock harness. It measures orchestration overhead and
// correctness, not model quality: every task result is a deterministic fixture
// and no process, shell, network or model call is made.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/the-open-agent/openagent/internal/commandcenter"
)

const benchmarkVersion = "1.0"

type config struct {
	suite   string
	tasks   int
	workers int
	workMS  int
	json    bool
}

type suiteResult struct {
	BenchmarkVersion string  `json:"benchmark_version"`
	Suite            string  `json:"suite"`
	Tasks            int     `json:"tasks"`
	Workers          int     `json:"workers"`
	HarnessMS        int     `json:"simulated_harness_ms_per_task"`
	DurationMS       float64 `json:"duration_ms"`
	Throughput       float64 `json:"tasks_per_second"`
	P50MS            float64 `json:"p50_completion_ms"`
	P95MS            float64 `json:"p95_completion_ms"`
	MaxMS            float64 `json:"max_completion_ms"`
	Events           int     `json:"events"`
	DatabaseBytes    int64   `json:"database_bytes"`
	ArtifactVersions int     `json:"artifact_versions"`
	Conflicts        int64   `json:"claim_conflicts"`
	Errors           int64   `json:"errors"`
	Correct          bool    `json:"correct"`
	Failure          string  `json:"failure,omitempty"`
	GoVersion        string  `json:"go_version"`
	GOOS             string  `json:"goos"`
	GOARCH           string  `json:"goarch"`
	CPUs             int     `json:"cpus"`
	Timestamp        string  `json:"timestamp"`
}

func main() {
	var cfg config
	flag.StringVar(&cfg.suite, "suite", "all", "benchmark suite: all, sequential, parallel, dag or quality-gate")
	flag.IntVar(&cfg.tasks, "tasks", 80, "number of tasks (adjusted upward to fill DAG chains)")
	flag.IntVar(&cfg.workers, "workers", 4, "number of mock harness workers for parallel and dag suites")
	flag.IntVar(&cfg.workMS, "work-ms", 100, "simulated harness work per task in milliseconds (no model is called)")
	flag.BoolVar(&cfg.json, "json", false, "emit machine-readable JSON")
	flag.Parse()
	if cfg.tasks < 8 {
		fmt.Fprintln(os.Stderr, "tasks must be at least 8")
		os.Exit(2)
	}
	if cfg.workers < 1 || cfg.workers > 8 {
		fmt.Fprintln(os.Stderr, "workers must be between 1 and 8")
		os.Exit(2)
	}
	if cfg.workMS < 0 || cfg.workMS > 5000 {
		fmt.Fprintln(os.Stderr, "work-ms must be between 0 and 5000")
		os.Exit(2)
	}
	if cfg.suite == "quality-gate" {
		report, err := runQualityComparison(cfg.tasks, cfg.workers, cfg.workMS)
		if err != nil {
			fmt.Fprintf(os.Stderr, "quality-gate: %v\n", err)
			os.Exit(1)
		}
		if cfg.json {
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		} else {
			fmt.Printf("ccbench %s quality-gate  go=%s  %s/%s  tasks=%d  workers=%d  simulated-work=%dms\n",
				benchmarkVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH, report.SampleSize, report.Workers, report.HarnessMS)
			fmt.Printf("quality report=%s  workload=%s\n", report.QualityReportVersion, report.WorkloadDigest)
			fmt.Printf("%-24s %6s %6s %9s %9s %9s %7s %8s %8s %7s %s\n",
				"arm", "tasks", "eval", "err_apprv", "inv_det", "rework", "human", "dup_eff", "spent", "failed", "correct")
			for _, arm := range report.Arms {
				fmt.Printf("%-24s %6d %6d %9s %9s %9d %7d %8d %8d %7d %t\n",
					arm.Arm, arm.SampleSize, arm.Coverage.Evaluated, formatQualityRate(arm.ErroneousApprovalRate), formatQualityRate(arm.InvalidEvidenceDetectionRate),
					arm.ReworkCycles, arm.HumanInterventions, arm.DuplicateBusinessSideEffects,
					arm.BudgetSpent, len(arm.FailedSamples), arm.Correct)
				if !arm.MetricsComplete {
					fmt.Printf("  incomplete: attempted=%d observed=%d execution-errors=%d not-attempted=%d state-errors=%d unexpected=%d inconsistent=%d\n",
						arm.Coverage.Attempted, arm.Coverage.StateObserved, arm.Coverage.ExecutionErrors, arm.Coverage.NotAttempted,
						arm.Coverage.StateReadErrors, arm.Coverage.UnexpectedStates, arm.Coverage.InconsistentOutcomes)
				}
			}
			fmt.Printf("unmeasurable: %v\n", report.UnmeasurableMetrics)
		}
		for _, arm := range report.Arms {
			if !arm.Correct {
				os.Exit(1)
			}
		}
		return
	}
	suites := []string{"sequential", "parallel", "dag"}
	if cfg.suite != "all" {
		suites = []string{cfg.suite}
	}
	results := make([]suiteResult, 0, len(suites))
	for _, suite := range suites {
		result, err := runSuite(suite, cfg.tasks, cfg.workers, cfg.workMS)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", suite, err)
			os.Exit(1)
		}
		results = append(results, result)
	}
	if cfg.json {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(results); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	fmt.Printf("ccbench %s  go=%s  %s/%s  cpus=%d  tasks=%d  workers=%d  simulated-work=%dms\n", benchmarkVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), cfg.tasks, cfg.workers, cfg.workMS)
	fmt.Printf("%-11s %6s %6s %10s %10s %9s %9s %7s %8s %10s %s\n", "suite", "tasks", "agents", "duration", "tasks/s", "p50", "p95", "events", "db", "conflicts", "correct")
	for _, item := range results {
		fmt.Printf("%-11s %6d %6d %9.1fms %10.2f %8.1fms %8.1fms %7d %8s %10d %t\n", item.Suite, item.Tasks, item.Workers, item.DurationMS, item.Throughput, item.P50MS, item.P95MS, item.Events, humanBytes(item.DatabaseBytes), item.Conflicts, item.Correct)
	}
}

func runSuite(name string, tasks, workers, workMS int) (suiteResult, error) {
	if name == "sequential" {
		workers = 1
	}
	result := suiteResult{BenchmarkVersion: benchmarkVersion, Suite: name, Tasks: tasks, Workers: workers, HarnessMS: workMS, GoVersion: runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, CPUs: runtime.NumCPU(), Timestamp: time.Now().UTC().Format(time.RFC3339)}
	dir, err := os.MkdirTemp("", "ccbench-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "benchmark.db")
	store, err := commandcenter.Open(path)
	if err != nil {
		return result, err
	}
	defer store.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	operator := commandcenter.Principal{TenantID: "bench", ActorID: "operator", Kind: commandcenter.Human}
	if _, err := store.CreateOrganization(ctx, operator, "org", "Benchmark organization"); err != nil {
		return result, err
	}
	if _, err := store.CreateProject(ctx, operator, "project", "bench", "Benchmark project"); err != nil {
		return result, err
	}

	agentIDs := make([]string, workers)
	agents := make([]commandcenter.Principal, workers)
	for index := 0; index < workers; index++ {
		agentIDs[index] = fmt.Sprintf("bench-mock-%02d", index)
		agents[index] = commandcenter.Principal{TenantID: "bench", ActorID: agentIDs[index], Kind: commandcenter.Mock}
		if _, err := store.CreateAgent(ctx, operator, "agent-"+agentIDs[index], commandcenter.DefaultWorkspace, agentIDs[index], "Benchmark mock"); err != nil {
			return result, err
		}
		if err := store.RegisterMock(ctx, operator, "register-"+agentIDs[index], "bench", agentIDs[index]); err != nil {
			return result, err
		}
	}

	taskIDs, err := createWorkload(ctx, store, operator, name, tasks, workers)
	if err != nil {
		return result, err
	}
	result.Tasks = len(taskIDs)

	started := time.Now()
	latencies := make([]float64, len(taskIDs))
	var conflicts, failures int64
	var wait sync.WaitGroup
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			principal := agents[worker]
			if name == "dag" {
				runDAGWorker(ctx, store, operator, principal, taskIDs, started, workMS, latencies, &conflicts, &failures)
				return
			}
			for taskIndex := worker; taskIndex < len(taskIDs); taskIndex += workers {
				if err := runOne(ctx, store, operator, principal, taskIDs[taskIndex], started, workMS, &latencies[taskIndex]); err != nil {
					atomic.AddInt64(&failures, 1)
					return
				}
			}
		}(index)
	}
	wait.Wait()
	result.DurationMS = float64(time.Since(started).Microseconds()) / 1000
	result.Conflicts = atomic.LoadInt64(&conflicts)
	result.Errors = atomic.LoadInt64(&failures)

	versions := 0
	for _, id := range taskIDs {
		task, err := store.GetTask(ctx, operator, "bench", id)
		if err != nil {
			result.Failure = err.Error()
			break
		}
		if task.State != commandcenter.Completed {
			result.Failure = fmt.Sprintf("task %s finished in %s", id, task.State)
			break
		}
		versions += int(task.ArtifactVersion)
	}
	result.ArtifactVersions = versions
	eventCount, err := countEvents(ctx, store, operator)
	if err != nil {
		result.Failure = err.Error()
	} else {
		result.Events = eventCount
	}
	if info, err := os.Stat(path); err == nil {
		result.DatabaseBytes = info.Size()
	}
	result.Correct = result.Failure == "" && result.Errors == 0 && versions == len(taskIDs)
	if result.DurationMS > 0 {
		result.Throughput = float64(len(taskIDs)) / (result.DurationMS / 1000)
	}
	sort.Float64s(latencies)
	result.P50MS = percentile(latencies, 0.50)
	result.P95MS = percentile(latencies, 0.95)
	if len(latencies) > 0 {
		result.MaxMS = latencies[len(latencies)-1]
	}
	if !result.Correct && result.Failure == "" {
		result.Failure = "benchmark invariant failed"
	}
	return result, nil
}

func createWorkload(ctx context.Context, store *commandcenter.Store, operator commandcenter.Principal, suite string, tasks, workers int) ([]string, error) {
	if suite != "dag" {
		ids := make([]string, 0, tasks)
		for index := 0; index < tasks; index++ {
			id := fmt.Sprintf("task-%03d", index)
			if _, err := store.CreateTask(ctx, operator, "create-"+id, "bench", commandcenter.NewTask{ID: id, Title: "Benchmark task", Objective: "Complete a deterministic fixture", Acceptance: "Human accepts the fixture", Budget: 10}); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, nil
	}
	chains := workers * 2
	depth := (tasks + chains - 1) / chains
	ids := make([]string, 0, chains*depth)
	for chain := 0; chain < chains; chain++ {
		dependency := ""
		for level := 0; level < depth; level++ {
			id := fmt.Sprintf("task-%02d-%02d", chain, level)
			input := commandcenter.NewTask{ID: id, Title: "Benchmark DAG task", Objective: "Complete after the previous level", Acceptance: "Human accepts the fixture", Budget: 10}
			if dependency != "" {
				input.Dependencies = []string{dependency}
			}
			if _, err := store.CreateTask(ctx, operator, "create-"+id, "bench", input); err != nil {
				return nil, err
			}
			ids = append(ids, id)
			dependency = id
		}
	}
	return ids, nil
}

func runOne(ctx context.Context, store *commandcenter.Store, operator, agent commandcenter.Principal, id string, started time.Time, workMS int, latency *float64) error {
	task, err := store.GetTask(ctx, operator, "bench", id)
	if err != nil {
		return err
	}
	claimed, err := store.Claim(ctx, agent, "claim-"+id, "bench", id, commandcenter.Claim{Version: task.Version, LeaseSeconds: 60})
	if err != nil {
		return err
	}
	running, err := store.Start(ctx, agent, "start-"+id, "bench", id, commandcenter.LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	if err != nil {
		return err
	}
	if workMS > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(workMS) * time.Millisecond):
		}
	}
	submitted, err := store.SubmitResult(ctx, agent, "result-"+id, "bench", id, commandcenter.MockResult(running, "benchmark:"+id, 1))
	if err != nil {
		return err
	}
	completed, err := store.Review(ctx, operator, "review-"+id, "bench", id, commandcenter.Review{Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "benchmark acceptance"})
	if err != nil {
		return err
	}
	if completed.State != commandcenter.Completed {
		return fmt.Errorf("task %s ended in %s", id, completed.State)
	}
	*latency = float64(time.Since(started).Microseconds()) / 1000
	return nil
}

func runDAGWorker(ctx context.Context, store *commandcenter.Store, operator, agent commandcenter.Principal, ids []string, started time.Time, workMS int, latencies []float64, conflicts, failures *int64) {
	index := make(map[string]int, len(ids))
	for position, id := range ids {
		index[id] = position
	}
	for {
		if ctx.Err() != nil {
			atomic.AddInt64(failures, 1)
			return
		}
		graph, err := store.TaskGraph(ctx, operator, "bench")
		if err != nil {
			atomic.AddInt64(failures, 1)
			return
		}
		remaining := false
		progressed := false
		for _, task := range graph.Tasks {
			if task.State == commandcenter.Completed {
				continue
			}
			remaining = true
			if task.State != commandcenter.Ready {
				continue
			}
			position, ok := index[task.ID]
			if !ok {
				continue
			}
			err := runReadyDAGTask(ctx, store, operator, agent, task, started, workMS, &latencies[position])
			if err == nil {
				progressed = true
				break
			}
			if errors.Is(err, commandcenter.ErrConflict) {
				atomic.AddInt64(conflicts, 1)
				continue
			}
			atomic.AddInt64(failures, 1)
			return
		}
		if !remaining {
			return
		}
		if !progressed {
			time.Sleep(time.Millisecond)
		}
	}
}

func runReadyDAGTask(ctx context.Context, store *commandcenter.Store, operator, agent commandcenter.Principal, task commandcenter.Task, started time.Time, workMS int, latency *float64) error {
	claimed, err := store.Claim(ctx, agent, "claim-"+task.ID, "bench", task.ID, commandcenter.Claim{Version: task.Version, LeaseSeconds: 60})
	if err != nil {
		return err
	}
	running, err := store.Start(ctx, agent, "start-"+task.ID, "bench", task.ID, commandcenter.LeaseCommand{Version: claimed.Version, LeaseID: claimed.LeaseID})
	if err != nil {
		return err
	}
	if workMS > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(workMS) * time.Millisecond):
		}
	}
	submitted, err := store.SubmitResult(ctx, agent, "result-"+task.ID, "bench", task.ID, commandcenter.MockResult(running, "benchmark:"+task.ID, 1))
	if err != nil {
		return err
	}
	completed, err := store.Review(ctx, operator, "review-"+task.ID, "bench", task.ID, commandcenter.Review{Version: submitted.Version, ArtifactVersion: submitted.ArtifactVersion, ArtifactHash: submitted.ArtifactHash, Approve: true, Reason: "benchmark acceptance"})
	if err != nil {
		return err
	}
	if completed.State != commandcenter.Completed {
		return fmt.Errorf("task %s ended in %s", task.ID, completed.State)
	}
	*latency = float64(time.Since(started).Microseconds()) / 1000
	return nil
}

func countEvents(ctx context.Context, store *commandcenter.Store, operator commandcenter.Principal) (int, error) {
	total := 0
	after := int64(0)
	for {
		events, err := store.Events(ctx, operator, "bench", after, 500)
		if err != nil {
			return total, err
		}
		total += len(events)
		if len(events) < 500 {
			return total, nil
		}
		after = events[len(events)-1].Sequence
	}
}

func percentile(values []float64, fraction float64) float64 {
	if len(values) == 0 {
		return 0
	}
	index := int(float64(len(values)-1) * fraction)
	return values[index]
}

func humanBytes(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%dB", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1fKiB", float64(size)/1024)
	}
	return fmt.Sprintf("%.1fMiB", float64(size)/(1024*1024))
}

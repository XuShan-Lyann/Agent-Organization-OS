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

package commandcenter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func mustTraces(t *testing.T) func(TraceExport, error) TraceExport {
	t.Helper()
	return func(value TraceExport, err error) TraceExport { return must(t, value, err) }
}

func mustMetrics(t *testing.T) func(MetricExport, error) MetricExport {
	t.Helper()
	return func(value MetricExport, err error) MetricExport { return must(t, value, err) }
}

func spanAttribute(t *testing.T, span OTLPSpan, key string) OTLPValue {
	t.Helper()
	for _, attribute := range span.Attributes {
		if attribute.Key == key {
			return attribute.Value
		}
	}
	t.Fatalf("span %s has no attribute %s", span.SpanID, key)
	return OTLPValue{}
}

func spanString(t *testing.T, span OTLPSpan, key string) string {
	t.Helper()
	value := spanAttribute(t, span, key)
	if value.StringValue == nil {
		t.Fatalf("attribute %s is not a string: %+v", key, value)
	}
	return *value.StringValue
}

func spanInt(t *testing.T, span OTLPSpan, key string) int64 {
	t.Helper()
	value := spanAttribute(t, span, key)
	if value.IntValue == nil {
		t.Fatalf("attribute %s is not an int: %+v", key, value)
	}
	parsed, err := strconv.ParseInt(*value.IntValue, 10, 64)
	if err != nil {
		t.Fatalf("attribute %s is not a base-10 int64 string: %q", key, *value.IntValue)
	}
	return parsed
}

func spanBool(t *testing.T, span OTLPSpan, key string) bool {
	t.Helper()
	value := spanAttribute(t, span, key)
	if value.BoolValue == nil {
		t.Fatalf("attribute %s is not a bool: %+v", key, value)
	}
	return *value.BoolValue
}

// TestExecutionSpanMapping pins the duration semantics. A cancelled row never
// had duration_ms written, and a running row has no finish at all, so neither
// may be exported as a measured zero-length success.
func TestExecutionSpanMapping(t *testing.T) {
	base := executionTraceRow{
		WorkspaceID: DefaultWorkspace, TaskID: "alpha", AdapterID: "local", ID: "exec-1",
		ExitCode: 0, RequestedBy: "mock:harness", CreatedAt: 100, StartedAt: 100,
	}
	for _, testCase := range []struct {
		name         string
		state        ExecutionState
		durationMS   int64
		finishedAt   int64
		wantEnd      int64
		wantStatus   int
		wantMeasured bool
		wantOpen     bool
	}{
		{"succeeded", ExecutionSucceeded, 250, 103, 100*nanosPerSecond + 250*nanosPerMillisecond, otlpStatusOK, true, false},
		{"failed", ExecutionFailed, 40, 101, 100*nanosPerSecond + 40*nanosPerMillisecond, otlpStatusError, true, false},
		{"timed out", ExecutionTimedOut, 5000, 105, 100*nanosPerSecond + 5000*nanosPerMillisecond, otlpStatusError, true, false},
		{"cancelled", ExecutionCancelled, 0, 104, 104 * nanosPerSecond, otlpStatusUnset, false, false},
		{"running", ExecutionRunning, 0, 0, 100 * nanosPerSecond, otlpStatusUnset, false, true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			row := base
			row.State, row.DurationMS, row.FinishedAt = testCase.state, testCase.durationMS, testCase.finishedAt
			span := executionSpan(operator, "demo", row)
			start, err := strconv.ParseInt(span.StartTimeUnixNano, 10, 64)
			if err != nil || start != 100*nanosPerSecond {
				t.Fatalf("start=%q err=%v", span.StartTimeUnixNano, err)
			}
			end, err := strconv.ParseInt(span.EndTimeUnixNano, 10, 64)
			if err != nil || end != testCase.wantEnd {
				t.Fatalf("end=%q want %d err=%v", span.EndTimeUnixNano, testCase.wantEnd, err)
			}
			if span.Status.Code != testCase.wantStatus || span.Kind != otlpSpanKindInternal || span.Name != "command_center.execution" {
				t.Fatalf("span=%+v", span)
			}
			if spanBool(t, span, "command_center.duration_measured") != testCase.wantMeasured ||
				spanBool(t, span, "command_center.open") != testCase.wantOpen {
				t.Fatalf("span=%+v", span)
			}
			if spanInt(t, span, "command_center.duration_ms") != testCase.durationMS {
				t.Fatalf("span=%+v", span)
			}
			if len(span.TraceID) != 32 || len(span.SpanID) != 16 {
				t.Fatalf("ids must be 16 and 8 bytes of hex: %+v", span)
			}
			if span.TraceID != traceIDFor(operator.TenantID, "demo", row.TaskID) {
				t.Fatalf("trace id diverged from the recorded scheme: %s", span.TraceID)
			}
			if again := executionSpan(operator, "demo", row); again.SpanID != span.SpanID || again.TraceID != span.TraceID {
				t.Fatalf("span ids must be deterministic: %+v vs %+v", again, span)
			}
		})
	}

	// A backwards clock must not produce a negative-duration span.
	skewed := base
	skewed.State, skewed.FinishedAt = ExecutionCancelled, 90
	if span := executionSpan(operator, "demo", skewed); span.EndTimeUnixNano != span.StartTimeUnixNano {
		t.Fatalf("skewed span=%+v", span)
	}

	// Runtime output and error text never leave the store, only their flags.
	leaky := base
	leaky.State, leaky.FinishedAt, leaky.HasError, leaky.OutputTruncated = ExecutionFailed, 101, 1, 1
	span := executionSpan(operator, "demo", leaky)
	if !spanBool(t, span, "command_center.has_error") || !spanBool(t, span, "command_center.output_truncated") {
		t.Fatalf("span=%+v", span)
	}
	encoded, err := json.Marshal(span)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"output":`) || strings.Contains(string(encoded), `"error":`) {
		t.Fatalf("span leaked runtime text fields: %s", encoded)
	}
}

func TestTracesExportRecordedExecutions(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	echoed, err := s.Execute(ctx, mock, "export-echo", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "hello"))
	succeeded := must(t, echoed, err)
	broken, err := s.Execute(ctx, mock, "export-fail", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "fail", "7"))
	failed := must(t, broken, err)
	if succeeded.State != ExecutionSucceeded || failed.State != ExecutionFailed {
		t.Fatalf("executions=%+v %+v", succeeded, failed)
	}

	beforeCounts := replayRowCounts(t, s)
	out := mustTraces(t)(s.Traces(ctx, operator, "demo", TraceRequest{}))
	if out.SideEffects || out.ProjectID != "demo" || out.ProtocolVersion != ProtocolVersion || out.Truncated {
		t.Fatalf("export=%+v", out)
	}
	if len(out.OTLP.ResourceSpans) != 1 || len(out.OTLP.ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("document=%+v", out.OTLP)
	}
	scope := out.OTLP.ResourceSpans[0].ScopeSpans[0]
	if scope.Scope.Name != ObservabilityScope || len(scope.Spans) != 2 {
		t.Fatalf("scope=%+v", scope)
	}
	resource := out.OTLP.ResourceSpans[0].Resource.Attributes
	found := map[string]string{}
	for _, attribute := range resource {
		if attribute.Value.StringValue != nil {
			found[attribute.Key] = *attribute.Value.StringValue
		}
	}
	if found["service.name"] != ObservabilityService || found["command_center.project_id"] != "demo" ||
		found["command_center.workspace_id"] != DefaultWorkspace || found["command_center.tenant_id"] != operator.TenantID {
		t.Fatalf("resource=%+v", found)
	}

	byID := map[string]OTLPSpan{}
	for _, span := range scope.Spans {
		byID[spanString(t, span, "command_center.execution_id")] = span
	}
	okSpan, okFound := byID[succeeded.ID]
	badSpan, badFound := byID[failed.ID]
	if !okFound || !badFound {
		t.Fatalf("spans=%+v", byID)
	}
	if okSpan.Status.Code != otlpStatusOK || badSpan.Status.Code != otlpStatusError {
		t.Fatalf("statuses=%+v %+v", okSpan.Status, badSpan.Status)
	}
	if spanInt(t, badSpan, "command_center.exit_code") != 7 || !spanBool(t, badSpan, "command_center.has_error") {
		t.Fatalf("failed span=%+v", badSpan)
	}
	if spanString(t, okSpan, "command_center.task_id") != fixture.task.ID ||
		spanString(t, okSpan, "command_center.adapter_id") != fixture.adapter.ID {
		t.Fatalf("ok span=%+v", okSpan)
	}

	// The exported trace id must be the one already recorded on the task's
	// events, not a second correlation scheme invented by the exporter.
	recorded, err := s.Events(ctx, operator, "demo", 0, 100)
	events := must(t, recorded, err)
	seen := false
	for _, event := range events {
		if event.TaskID == fixture.task.ID {
			seen = true
			if event.TraceID != okSpan.TraceID {
				t.Fatalf("event trace %s != span trace %s", event.TraceID, okSpan.TraceID)
			}
		}
	}
	if !seen {
		t.Fatal("no task events recorded")
	}

	// Executions share a second-granular created_at, so the keyset cursor must
	// break ties by id or a page would silently drop rows.
	first := mustTraces(t)(s.Traces(ctx, operator, "demo", TraceRequest{Limit: 1}))
	if len(first.OTLP.ResourceSpans[0].ScopeSpans[0].Spans) != 1 || !first.Truncated || first.NextAfterID == "" {
		t.Fatalf("first=%+v", first)
	}
	second := mustTraces(t)(s.Traces(ctx, operator, "demo", TraceRequest{Limit: 1, After: first.NextAfter, AfterID: first.NextAfterID}))
	remaining := second.OTLP.ResourceSpans[0].ScopeSpans[0].Spans
	if len(remaining) != 1 || second.Truncated {
		t.Fatalf("second=%+v", second)
	}
	firstID := spanString(t, first.OTLP.ResourceSpans[0].ScopeSpans[0].Spans[0], "command_center.execution_id")
	secondID := spanString(t, remaining[0], "command_center.execution_id")
	if firstID == secondID {
		t.Fatalf("cursor did not advance: %s", firstID)
	}
	if (firstID != succeeded.ID || secondID != failed.ID) && (firstID != failed.ID || secondID != succeeded.ID) {
		t.Fatalf("keyset walk lost or duplicated a row: %s %s", firstID, secondID)
	}
	// A non-truncated page reports no next cursor, so resume past the newest
	// recorded creation second to prove the window ends cleanly.
	empty := mustTraces(t)(s.Traces(ctx, operator, "demo", TraceRequest{After: succeeded.CreatedAt + 3600}))
	if len(empty.OTLP.ResourceSpans[0].ScopeSpans[0].Spans) != 0 || empty.Truncated {
		t.Fatalf("empty=%+v", empty)
	}

	for _, in := range []TraceRequest{{}, {Limit: 1}, {After: 1}, {After: 1, AfterID: succeeded.ID}} {
		if page := mustTraces(t)(s.Traces(ctx, operator, "demo", in)); page.SideEffects {
			t.Fatalf("export reported side effects for %+v", in)
		}
	}
	afterCounts := replayRowCounts(t, s)
	for name, n := range beforeCounts {
		if afterCounts[name] != n {
			t.Fatalf("table %s rows %d -> %d", name, n, afterCounts[name])
		}
	}
}

func TestTracesValidationAndAuthorization(t *testing.T) {
	s := setup(t)
	create(t, s, "guarded")
	_, err := s.Traces(ctx, mock, "demo", TraceRequest{})
	requireError(t, err, ErrDenied)
	outsider := Principal{TenantID: "org-a", ActorID: "outsider", Kind: Human}
	_, err = s.Traces(ctx, outsider, "demo", TraceRequest{})
	requireError(t, err, ErrDenied)
	for _, in := range []TraceRequest{
		{After: -1}, {Limit: -1}, {Limit: MaxExportSpans + 1}, {AfterID: "bad id"},
	} {
		_, err := s.Traces(ctx, operator, "demo", in)
		requireError(t, err, ErrInvalid)
	}
	_, err = s.Traces(ctx, operator, "bad project", TraceRequest{})
	requireError(t, err, ErrInvalid)
	_, err = s.Traces(ctx, operator, "missing", TraceRequest{})
	requireError(t, err, ErrNotFound)
}

func metricByName(t *testing.T, out MetricExport, name string) OTLPMetric {
	t.Helper()
	for _, resource := range out.OTLP.ResourceMetrics {
		for _, scope := range resource.ScopeMetrics {
			for _, metric := range scope.Metrics {
				if metric.Name == name {
					return metric
				}
			}
		}
	}
	t.Fatalf("metric %s absent", name)
	return OTLPMetric{}
}

func hasMetric(out MetricExport, name string) bool {
	for _, resource := range out.OTLP.ResourceMetrics {
		for _, scope := range resource.ScopeMetrics {
			for _, metric := range scope.Metrics {
				if metric.Name == name {
					return true
				}
			}
		}
	}
	return false
}

func gaugeTotal(t *testing.T, metric OTLPMetric) int64 {
	t.Helper()
	var total int64
	for _, point := range metric.Gauge.DataPoints {
		value, err := strconv.ParseInt(point.AsInt, 10, 64)
		if err != nil {
			t.Fatalf("datapoint is not an int64 string: %+v", point)
		}
		total += value
	}
	return total
}

func TestMetricsExportCostAndResourceGauges(t *testing.T) {
	fixture := newLocalFixture(t)
	s := fixture.store
	create(t, s, "extra")
	echoed, err := s.Execute(ctx, mock, "metric-echo", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", "hi"))
	must(t, echoed, err)
	broken, err := s.Execute(ctx, mock, "metric-fail", "demo", fixture.task.ID, executionRequest(fixture.task, fixture.adapter, fixture.program, "fail", "3"))
	must(t, broken, err)

	beforeCounts := replayRowCounts(t, s)
	out := mustMetrics(t)(s.Metrics(ctx, operator, "demo"))
	if out.SideEffects || out.ProjectID != "demo" || out.ProtocolVersion != ProtocolVersion || out.GeneratedAt == 0 {
		t.Fatalf("metrics=%+v", out)
	}
	if len(out.OTLP.ResourceMetrics) != 1 || len(out.OTLP.ResourceMetrics[0].ScopeMetrics) != 1 {
		t.Fatalf("document=%+v", out.OTLP)
	}

	// Every number must equal a direct reading of the same column.
	for _, check := range []struct {
		name  string
		query string
		args  []any
	}{
		{"command_center.tasks", `SELECT COUNT(*) FROM cc_task WHERE tenant_id=? AND project_id=?`, []any{operator.TenantID, "demo"}},
		{"command_center.executions", `SELECT COUNT(*) FROM cc_execution WHERE tenant_id=? AND project_id=?`, []any{operator.TenantID, "demo"}},
		{"command_center.task.budget_units", `SELECT COALESCE(SUM(budget),0) FROM cc_task WHERE tenant_id=? AND project_id=?`, []any{operator.TenantID, "demo"}},
		{"command_center.task.usage_units", `SELECT COALESCE(SUM(usage),0) FROM cc_task WHERE tenant_id=? AND project_id=?`, []any{operator.TenantID, "demo"}},
		{"command_center.events", `SELECT COALESCE(MAX(sequence),0) FROM cc_event WHERE tenant_id=? AND project_id=?`, []any{operator.TenantID, "demo"}},
		{"command_center.execution.duration_ms.total", `SELECT COALESCE(SUM(duration_ms),0) FROM cc_execution WHERE tenant_id=? AND project_id=? AND state IN ('succeeded','failed','timed_out')`, []any{operator.TenantID, "demo"}},
	} {
		var want int64
		if err := s.db.QueryRowContext(ctx, check.query, check.args...).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if got := gaugeTotal(t, metricByName(t, out, check.name)); got != want {
			t.Fatalf("%s = %d, want %d", check.name, got, want)
		}
	}
	if gaugeTotal(t, metricByName(t, out, "command_center.tasks")) != 2 {
		t.Fatalf("tasks=%+v", metricByName(t, out, "command_center.tasks"))
	}
	if metricByName(t, out, "command_center.execution.duration_ms.total").Unit != "ms" {
		t.Fatalf("duration unit=%+v", metricByName(t, out, "command_center.execution.duration_ms.total"))
	}

	// A single reading, not a series: every datapoint shares one timestamp.
	stamp := strconv.FormatInt(out.GeneratedAt*nanosPerSecond, 10)
	for _, resource := range out.OTLP.ResourceMetrics {
		for _, scope := range resource.ScopeMetrics {
			for _, metric := range scope.Metrics {
				for _, point := range metric.Gauge.DataPoints {
					if point.TimeUnixNano != stamp {
						t.Fatalf("%s point stamped %s, want %s", metric.Name, point.TimeUnixNano, stamp)
					}
				}
			}
		}
	}

	// An unconfigured budget must be absent, never reported as an exhausted zero.
	var budgetRows int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_workspace_budget WHERE tenant_id=? AND workspace_id=?`, operator.TenantID, DefaultWorkspace).Scan(&budgetRows); err != nil {
		t.Fatal(err)
	}
	present := hasMetric(out, "command_center.workspace.budget.limit_units")
	if (budgetRows > 0) != present {
		t.Fatalf("budget rows=%d present=%v", budgetRows, present)
	}
	if present {
		var limit, reserved, spent int64
		if err := s.db.QueryRowContext(ctx, `SELECT limit_units,reserved_units,spent_units FROM cc_workspace_budget WHERE tenant_id=? AND workspace_id=?`, operator.TenantID, DefaultWorkspace).Scan(&limit, &reserved, &spent); err != nil {
			t.Fatal(err)
		}
		if gaugeTotal(t, metricByName(t, out, "command_center.workspace.budget.limit_units")) != limit ||
			gaugeTotal(t, metricByName(t, out, "command_center.workspace.budget.reserved_units")) != reserved ||
			gaugeTotal(t, metricByName(t, out, "command_center.workspace.budget.spent_units")) != spent {
			t.Fatalf("workspace budget gauges diverged from the stored row")
		}
	}

	afterCounts := replayRowCounts(t, s)
	for name, n := range beforeCounts {
		if afterCounts[name] != n {
			t.Fatalf("table %s rows %d -> %d", name, n, afterCounts[name])
		}
	}
}

func TestMetricsValidationAndAuthorization(t *testing.T) {
	s := setup(t)
	create(t, s, "guarded")
	_, err := s.Metrics(ctx, mock, "demo")
	requireError(t, err, ErrDenied)
	outsider := Principal{TenantID: "org-a", ActorID: "outsider", Kind: Human}
	_, err = s.Metrics(ctx, outsider, "demo")
	requireError(t, err, ErrDenied)
	_, err = s.Metrics(ctx, operator, "bad project")
	requireError(t, err, ErrInvalid)
	_, err = s.Metrics(ctx, operator, "missing")
	requireError(t, err, ErrNotFound)
	// A project with no executions still exports a well-formed empty document.
	empty := mustMetrics(t)(s.Metrics(ctx, operator, "demo"))
	if gaugeTotal(t, metricByName(t, empty, "command_center.executions")) != 0 ||
		len(metricByName(t, empty, "command_center.executions").Gauge.DataPoints) != 0 {
		t.Fatalf("empty executions gauge=%+v", metricByName(t, empty, "command_center.executions"))
	}
}

func TestObservabilityHTTPContract(t *testing.T) {
	s := setup(t)
	create(t, s, "http-observability")
	h := NewHTTPHandler(s, func(r *http.Request) (Principal, error) {
		switch r.Header.Get("Authorization") {
		case "test-human":
			return operator, nil
		case "test-mock":
			return mock, nil
		default:
			return Principal{}, ErrDenied
		}
	})
	assert := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d want %d, body=%s", w.Code, code, w.Body.String())
		}
	}
	assert(request(h, "GET", "/v1/projects/demo/traces", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/metrics", "test-human", "", ""), 200)
	assert(request(h, "GET", "/v1/projects/demo/traces?after=1&after=2", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?after_id=a&after_id=b", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?limit=2&limit=3", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?after=abc", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?limit=abc", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?limit=9999", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces?after=-1", "test-human", "", ""), 400)
	assert(request(h, "GET", "/v1/projects/demo/traces", "test-mock", "", ""), 403)
	assert(request(h, "GET", "/v1/projects/demo/metrics", "test-mock", "", ""), 403)
	assert(request(h, "GET", "/v1/projects/missing/metrics", "test-human", "", ""), 404)

	traces := request(h, "GET", "/v1/projects/demo/traces", "test-human", "", "")
	var export TraceExport
	if err := json.Unmarshal(traces.Body.Bytes(), &export); err != nil {
		t.Fatal(err)
	}
	if export.SideEffects || len(export.OTLP.ResourceSpans) != 1 {
		t.Fatalf("export=%+v", export)
	}
	if !strings.Contains(traces.Body.String(), `"side_effects":false`) || !strings.Contains(traces.Body.String(), `"resourceSpans"`) {
		t.Fatalf("trace body=%s", traces.Body.String())
	}
	metrics := request(h, "GET", "/v1/projects/demo/metrics", "test-human", "", "")
	if !strings.Contains(metrics.Body.String(), `"side_effects":false`) || !strings.Contains(metrics.Body.String(), `"resourceMetrics"`) {
		t.Fatalf("metric body=%s", metrics.Body.String())
	}
}

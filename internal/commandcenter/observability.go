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
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
)

// Observability export bounds. A trace page is bounded so one project with a
// long execution history cannot be pulled into memory in a single request.
const (
	DefaultExportSpans = 200
	MaxExportSpans     = 500
)

// The exported document is OTLP/JSON, not a bespoke telemetry format, so a host
// can forward Export.OTLP to a collector verbatim. This package deliberately
// does not open a collector connection, run a background exporter, or add an
// OpenTelemetry dependency: producing the payload and shipping it are separate
// responsibilities, and only the first one is implemented here.
const (
	ObservabilityService = "openagent-command-center"
	ObservabilityScope   = "openagent.commandcenter"

	nanosPerSecond      = int64(1000000000)
	nanosPerMillisecond = int64(1000000)

	otlpStatusUnset = 0
	otlpStatusOK    = 1
	otlpStatusError = 2

	// INTERNAL: the Command Center runs the adapter in-process on its own
	// behalf. Claiming CLIENT would assert an RPC boundary that does not exist.
	otlpSpanKindInternal = 1
)

// traceIDFor reproduces the identifier (*Store).event already records for every
// event of a task. Executions have no trace column of their own, so the export
// derives the same value from the same inputs instead of inventing a second
// correlation scheme. The result is 16 bytes of hex, which is exactly the width
// OTLP requires for a trace id.
func traceIDFor(tenant, project, task string) string {
	sum := sha256.Sum256([]byte(tenant + ":" + project + ":" + task))
	return hex.EncodeToString(sum[:16])
}

// spanIDFor is deterministic so re-exporting the same window yields the same
// span ids and a collector de-duplicates instead of double counting.
func spanIDFor(tenant, project, task, execution string) string {
	sum := sha256.Sum256([]byte("execution:" + tenant + ":" + project + ":" + task + ":" + execution))
	return hex.EncodeToString(sum[:8])
}

// OTLPValue models the anyValue oneof. Exactly one field is set; int64 is
// encoded as a string because that is the proto3 JSON mapping OTLP/JSON uses.
type OTLPValue struct {
	StringValue *string `json:"stringValue,omitempty"`
	IntValue    *string `json:"intValue,omitempty"`
	BoolValue   *bool   `json:"boolValue,omitempty"`
}

type OTLPKeyValue struct {
	Key   string    `json:"key"`
	Value OTLPValue `json:"value"`
}

func otlpString(key, value string) OTLPKeyValue {
	return OTLPKeyValue{Key: key, Value: OTLPValue{StringValue: &value}}
}

func otlpInt(key string, value int64) OTLPKeyValue {
	encoded := strconv.FormatInt(value, 10)
	return OTLPKeyValue{Key: key, Value: OTLPValue{IntValue: &encoded}}
}

func otlpBool(key string, value bool) OTLPKeyValue {
	return OTLPKeyValue{Key: key, Value: OTLPValue{BoolValue: &value}}
}

type OTLPResource struct {
	Attributes []OTLPKeyValue `json:"attributes,omitempty"`
}

type OTLPScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type OTLPStatus struct {
	Code int `json:"code"`
}

type OTLPSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	Name              string         `json:"name"`
	Kind              int            `json:"kind"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano"`
	Attributes        []OTLPKeyValue `json:"attributes,omitempty"`
	Status            OTLPStatus     `json:"status"`
}

type OTLPScopeSpans struct {
	Scope OTLPScope  `json:"scope"`
	Spans []OTLPSpan `json:"spans"`
}

type OTLPResourceSpans struct {
	Resource   OTLPResource     `json:"resource"`
	ScopeSpans []OTLPScopeSpans `json:"scopeSpans"`
}

// OTLPTraceDocument is a complete, forwardable OTLP/JSON trace request body.
type OTLPTraceDocument struct {
	ResourceSpans []OTLPResourceSpans `json:"resourceSpans"`
}

type OTLPDataPoint struct {
	Attributes   []OTLPKeyValue `json:"attributes,omitempty"`
	TimeUnixNano string         `json:"timeUnixNano"`
	AsInt        string         `json:"asInt"`
}

type OTLPGauge struct {
	DataPoints []OTLPDataPoint `json:"dataPoints"`
}

type OTLPMetric struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Unit        string    `json:"unit,omitempty"`
	Gauge       OTLPGauge `json:"gauge"`
}

type OTLPScopeMetrics struct {
	Scope   OTLPScope    `json:"scope"`
	Metrics []OTLPMetric `json:"metrics"`
}

type OTLPResourceMetrics struct {
	Resource     OTLPResource       `json:"resource"`
	ScopeMetrics []OTLPScopeMetrics `json:"scopeMetrics"`
}

// OTLPMetricDocument is a complete, forwardable OTLP/JSON metrics request body.
type OTLPMetricDocument struct {
	ResourceMetrics []OTLPResourceMetrics `json:"resourceMetrics"`
}

// TraceRequest pages executions by a composite keyset cursor. Executions have
// no global sequence, and created_at is second-granular, so a timestamp alone
// would silently drop rows that share a second. AfterID breaks those ties.
type TraceRequest struct {
	After   int64
	AfterID string
	Limit   int
}

// TraceExport wraps the OTLP payload in the project's own envelope. The payload
// is nested rather than merged so a client can forward body.otlp unchanged:
// an OTLP receiver may reject unknown top-level fields.
type TraceExport struct {
	ProjectID       string            `json:"project_id"`
	ProtocolVersion string            `json:"protocol_version"`
	After           int64             `json:"after"`
	AfterID         string            `json:"after_id,omitempty"`
	NextAfter       int64             `json:"next_after,omitempty"`
	NextAfterID     string            `json:"next_after_id,omitempty"`
	Truncated       bool              `json:"truncated"`
	SideEffects     bool              `json:"side_effects"`
	OTLP            OTLPTraceDocument `json:"otlp"`
}

// MetricExport is a point-in-time reading, not a window: every gauge carries
// the same GeneratedAt so a collector cannot mistake staggered query times for
// a time series.
type MetricExport struct {
	ProjectID       string             `json:"project_id"`
	ProtocolVersion string             `json:"protocol_version"`
	GeneratedAt     int64              `json:"generated_at"`
	SideEffects     bool               `json:"side_effects"`
	OTLP            OTLPMetricDocument `json:"otlp"`
}

// executionTraceRow deliberately omits output and error text. Runtime logs are
// not redacted the way collaboration messages are, so exporting them would
// carry unreviewed content across the tenant boundary. Only their presence and
// truncation flags leave the store.
type executionTraceRow struct {
	WorkspaceID     string
	TaskID          string
	AdapterID       string
	ID              string
	State           ExecutionState
	ExitCode        int64
	OutputTruncated int64
	DurationMS      int64
	RequestedBy     string
	CreatedAt       int64
	StartedAt       int64
	FinishedAt      int64
	HasError        int64
}

// Traces exports recorded executions as OTLP/JSON spans.
//
// It is a pure read: no mutation, no idempotency receipt, no outbox event, no
// budget movement and no Adapter call. Exporting telemetry never re-runs work.
func (s *Store) Traces(ctx context.Context, p Principal, project string, in TraceRequest) (TraceExport, error) {
	if err := authorize(p, Human); err != nil {
		return TraceExport{}, err
	}
	if !validID(project) || in.After < 0 {
		return TraceExport{}, ErrInvalid
	}
	if in.AfterID != "" && !validID(in.AfterID) {
		return TraceExport{}, ErrInvalid
	}
	if in.Limit == 0 {
		in.Limit = DefaultExportSpans
	}
	if in.Limit < 1 || in.Limit > MaxExportSpans {
		return TraceExport{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TraceExport{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return TraceExport{}, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return TraceExport{}, err
	}
	rows, truncated, err := executionTraceRows(ctx, tx, p, project, in)
	if err != nil {
		return TraceExport{}, err
	}
	spans := make([]OTLPSpan, 0, len(rows))
	for _, row := range rows {
		spans = append(spans, executionSpan(p, project, row))
	}
	out := TraceExport{
		ProjectID:       project,
		ProtocolVersion: ProtocolVersion,
		After:           in.After,
		AfterID:         in.AfterID,
		Truncated:       truncated,
		OTLP:            traceDocument(p, project, workspace, spans),
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		out.NextAfter, out.NextAfterID = last.CreatedAt, last.ID
	}
	return out, nil
}

// executionTraceRows reads one extra row to detect truncation without a second
// counting query over the same window.
func executionTraceRows(ctx context.Context, tx *sql.Tx, p Principal, project string, in TraceRequest) ([]executionTraceRow, bool, error) {
	query := `SELECT workspace_id,task_id,adapter_id,id,state,exit_code,output_truncated,duration_ms,requested_by,created_at,started_at,finished_at,CASE WHEN error<>'' THEN 1 ELSE 0 END
FROM cc_execution WHERE tenant_id=? AND project_id=? AND (created_at>? OR (created_at=? AND id>?)) ORDER BY created_at,id LIMIT ?`
	rows, err := tx.QueryContext(ctx, query, p.TenantID, project, in.After, in.After, in.AfterID, in.Limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := make([]executionTraceRow, 0, in.Limit)
	for rows.Next() {
		var row executionTraceRow
		if err := rows.Scan(&row.WorkspaceID, &row.TaskID, &row.AdapterID, &row.ID, &row.State, &row.ExitCode, &row.OutputTruncated, &row.DurationMS, &row.RequestedBy, &row.CreatedAt, &row.StartedAt, &row.FinishedAt, &row.HasError); err != nil {
			return nil, false, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > in.Limit {
		return out[:in.Limit], true, nil
	}
	return out, false, nil
}

func traceDocument(p Principal, project, workspace string, spans []OTLPSpan) OTLPTraceDocument {
	return OTLPTraceDocument{ResourceSpans: []OTLPResourceSpans{{
		Resource: observabilityResource(p, project, workspace),
		ScopeSpans: []OTLPScopeSpans{{
			Scope: OTLPScope{Name: ObservabilityScope, Version: ProtocolVersion},
			Spans: spans,
		}},
	}}}
}

func observabilityResource(p Principal, project, workspace string) OTLPResource {
	return OTLPResource{Attributes: []OTLPKeyValue{
		otlpString("command_center.project_id", project),
		otlpString("command_center.protocol_version", ProtocolVersion),
		otlpString("command_center.tenant_id", p.TenantID),
		otlpString("command_center.workspace_id", workspace),
		otlpString("service.name", ObservabilityService),
	}}
}

// executionSpan maps one recorded execution onto a span.
//
// Duration handling is deliberately split. succeeded/failed/timed_out rows
// carry a measured duration_ms, so the span end is anchored at the recorded
// start plus that measurement, which keeps millisecond precision even though
// the stored timestamps are second-granular. A cancelled row never had its
// duration written, so its recorded zero is not a measurement and the end falls
// back to finished_at. A running row has no end at all: the span is left
// zero-length and flagged open rather than being given a fabricated finish.
func executionSpan(p Principal, project string, row executionTraceRow) OTLPSpan {
	start := row.StartedAt * nanosPerSecond
	measured := row.State == ExecutionSucceeded || row.State == ExecutionFailed || row.State == ExecutionTimedOut || row.State == ExecutionQuotaExhausted || row.State == ExecutionAuthRequired
	end := start
	switch {
	case measured:
		end = start + row.DurationMS*nanosPerMillisecond
	case row.FinishedAt > 0:
		end = row.FinishedAt * nanosPerSecond
	}
	if end < start {
		end = start
	}
	status := OTLPStatus{Code: otlpStatusUnset}
	switch row.State {
	case ExecutionSucceeded:
		status.Code = otlpStatusOK
	case ExecutionFailed, ExecutionTimedOut:
		status.Code = otlpStatusError
	}
	return OTLPSpan{
		TraceID:           traceIDFor(p.TenantID, project, row.TaskID),
		SpanID:            spanIDFor(p.TenantID, project, row.TaskID, row.ID),
		Name:              "command_center.execution",
		Kind:              otlpSpanKindInternal,
		StartTimeUnixNano: strconv.FormatInt(start, 10),
		EndTimeUnixNano:   strconv.FormatInt(end, 10),
		Status:            status,
		Attributes: []OTLPKeyValue{
			otlpString("command_center.adapter_id", row.AdapterID),
			otlpBool("command_center.duration_measured", measured),
			otlpInt("command_center.duration_ms", row.DurationMS),
			otlpString("command_center.execution_id", row.ID),
			otlpInt("command_center.exit_code", row.ExitCode),
			otlpBool("command_center.has_error", row.HasError != 0),
			otlpBool("command_center.open", row.FinishedAt == 0),
			otlpBool("command_center.output_truncated", row.OutputTruncated != 0),
			otlpString("command_center.project_id", project),
			otlpString("command_center.requested_by", row.RequestedBy),
			otlpString("command_center.state", string(row.State)),
			otlpString("command_center.task_id", row.TaskID),
			otlpString("command_center.workspace_id", row.WorkspaceID),
		},
	}
}

// Metrics exports cost and resource gauges for one project.
//
// Every number is read from a column that already exists. Nothing is estimated,
// and no counter is invented for a quantity the schema does not record. The
// workspace budget gauges are omitted entirely when the workspace has no budget
// row, because reporting zero there would claim an exhausted budget rather than
// an unconfigured one.
func (s *Store) Metrics(ctx context.Context, p Principal, project string) (MetricExport, error) {
	if err := authorize(p, Human); err != nil {
		return MetricExport{}, err
	}
	if !validID(project) {
		return MetricExport{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MetricExport{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return MetricExport{}, err
	}
	workspace, err := projectWorkspace(ctx, tx, p, project)
	if err != nil {
		return MetricExport{}, err
	}
	now := s.now().Unix()
	stamp := strconv.FormatInt(now*nanosPerSecond, 10)
	metrics := make([]OTLPMetric, 0, 10)
	appendMetric := func(metric OTLPMetric, err error) error {
		if err != nil {
			return err
		}
		metrics = append(metrics, metric)
		return nil
	}
	for _, group := range []struct {
		name        string
		description string
		attribute   string
		query       string
		args        []any
	}{
		{
			name: "command_center.tasks", description: "Tasks by current state.", attribute: "command_center.state",
			query: `SELECT state,COUNT(*) FROM cc_task WHERE tenant_id=? AND project_id=? GROUP BY state ORDER BY state`,
			args:  []any{p.TenantID, project},
		},
		{
			name: "command_center.executions", description: "Recorded executions by final state.", attribute: "command_center.state",
			query: `SELECT state,COUNT(*) FROM cc_execution WHERE tenant_id=? AND project_id=? GROUP BY state ORDER BY state`,
			args:  []any{p.TenantID, project},
		},
		{
			name: "command_center.mcp.calls", description: "Audited MCP calls attributed to this project, by outcome.", attribute: "command_center.outcome",
			query: `SELECT outcome,COUNT(*) FROM cc_mcp_call WHERE tenant_id=? AND project_id=? GROUP BY outcome ORDER BY outcome`,
			args:  []any{p.TenantID, project},
		},
	} {
		metric, err := groupedGauge(ctx, tx, stamp, group.name, group.description, "1", group.attribute, group.query, group.args...)
		if err := appendMetric(metric, err); err != nil {
			return MetricExport{}, err
		}
	}
	for _, single := range []struct {
		name        string
		description string
		unit        string
		query       string
		args        []any
	}{
		{
			name: "command_center.events", description: "Highest committed project event sequence.", unit: "1",
			query: `SELECT COALESCE(MAX(sequence),0) FROM cc_event WHERE tenant_id=? AND project_id=?`,
			args:  []any{p.TenantID, project},
		},
		{
			name: "command_center.execution.duration_ms.total", description: "Sum of measured execution durations; cancelled and running rows are excluded.", unit: "ms",
			query: `SELECT COALESCE(SUM(duration_ms),0) FROM cc_execution WHERE tenant_id=? AND project_id=? AND state IN ('succeeded','failed','timed_out')`,
			args:  []any{p.TenantID, project},
		},
		{
			name: "command_center.task.budget_units", description: "Sum of task budget units.", unit: "1",
			query: `SELECT COALESCE(SUM(budget),0) FROM cc_task WHERE tenant_id=? AND project_id=?`,
			args:  []any{p.TenantID, project},
		},
		{
			name: "command_center.task.usage_units", description: "Sum of task usage units.", unit: "1",
			query: `SELECT COALESCE(SUM(usage),0) FROM cc_task WHERE tenant_id=? AND project_id=?`,
			args:  []any{p.TenantID, project},
		},
	} {
		metric, err := singleGauge(ctx, tx, stamp, single.name, single.description, single.unit, single.query, single.args...)
		if err := appendMetric(metric, err); err != nil {
			return MetricExport{}, err
		}
	}
	budget, err := workspaceBudgetGauges(ctx, tx, p, workspace, stamp)
	if err != nil {
		return MetricExport{}, err
	}
	metrics = append(metrics, budget...)
	return MetricExport{
		ProjectID:       project,
		ProtocolVersion: ProtocolVersion,
		GeneratedAt:     now,
		OTLP: OTLPMetricDocument{ResourceMetrics: []OTLPResourceMetrics{{
			Resource: observabilityResource(p, project, workspace),
			ScopeMetrics: []OTLPScopeMetrics{{
				Scope:   OTLPScope{Name: ObservabilityScope, Version: ProtocolVersion},
				Metrics: metrics,
			}},
		}}},
	}, nil
}

func groupedGauge(ctx context.Context, tx *sql.Tx, stamp, name, description, unit, attribute, query string, args ...any) (OTLPMetric, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return OTLPMetric{}, err
	}
	defer rows.Close()
	points := make([]OTLPDataPoint, 0)
	for rows.Next() {
		var label string
		var value int64
		if err := rows.Scan(&label, &value); err != nil {
			return OTLPMetric{}, err
		}
		points = append(points, OTLPDataPoint{
			Attributes:   []OTLPKeyValue{otlpString(attribute, label)},
			TimeUnixNano: stamp,
			AsInt:        strconv.FormatInt(value, 10),
		})
	}
	if err := rows.Err(); err != nil {
		return OTLPMetric{}, err
	}
	return gaugeMetric(name, description, unit, points), nil
}

func singleGauge(ctx context.Context, tx *sql.Tx, stamp, name, description, unit, query string, args ...any) (OTLPMetric, error) {
	var value int64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
		return OTLPMetric{}, err
	}
	return gaugeMetric(name, description, unit, []OTLPDataPoint{{TimeUnixNano: stamp, AsInt: strconv.FormatInt(value, 10)}}), nil
}

func gaugeMetric(name, description, unit string, points []OTLPDataPoint) OTLPMetric {
	return OTLPMetric{Name: name, Description: description, Unit: unit, Gauge: OTLPGauge{DataPoints: points}}
}

// workspaceBudgetGauges returns nothing when the workspace has no budget row.
func workspaceBudgetGauges(ctx context.Context, tx *sql.Tx, p Principal, workspace, stamp string) ([]OTLPMetric, error) {
	var limit, reserved, spent int64
	err := tx.QueryRowContext(ctx, `SELECT limit_units,reserved_units,spent_units FROM cc_workspace_budget WHERE tenant_id=? AND workspace_id=?`, p.TenantID, workspace).Scan(&limit, &reserved, &spent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []OTLPMetric{
		gaugeMetric("command_center.workspace.budget.limit_units", "Workspace budget ceiling in cost units.", "1", []OTLPDataPoint{{TimeUnixNano: stamp, AsInt: strconv.FormatInt(limit, 10)}}),
		gaugeMetric("command_center.workspace.budget.reserved_units", "Workspace units reserved by in-flight tasks.", "1", []OTLPDataPoint{{TimeUnixNano: stamp, AsInt: strconv.FormatInt(reserved, 10)}}),
		gaugeMetric("command_center.workspace.budget.spent_units", "Workspace units already spent.", "1", []OTLPDataPoint{{TimeUnixNano: stamp, AsInt: strconv.FormatInt(spent, 10)}}),
	}, nil
}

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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	CLIOutputProtocolV1 = "cc-cli-v1"
	maxCLINameLen       = 64
	maxCLIVersionLen    = 64
)

type cliContractEnvelope struct {
	ProtocolVersion   string    `json:"protocol_version"`
	CLIVersion        string    `json:"cli_version"`
	Status            string    `json:"status"`
	ErrorClass        string    `json:"error_class,omitempty"`
	RetryAfterSeconds int64     `json:"retry_after_seconds,omitempty"`
	RetryAfter        int64     `json:"retry_after,omitempty"`
	Usage             *CLIUsage `json:"usage,omitempty"`
	Summary           string    `json:"summary,omitempty"`
}

func normalizeCLIContract(in *CLIAdapterContract) (*CLIAdapterContract, error) {
	if in == nil {
		return nil, nil
	}
	name := strings.TrimSpace(in.CLIName)
	version := strings.TrimSpace(in.LockedVersion)
	proto := strings.TrimSpace(in.OutputProtocol)
	if !validID(name) || len(name) > maxCLINameLen || !validText(version, maxCLIVersionLen) || proto != CLIOutputProtocolV1 {
		return nil, ErrInvalid
	}
	args := make([]string, 0, len(in.VersionArgs))
	if len(in.VersionArgs) > maxArgvElements {
		return nil, ErrInvalid
	}
	for _, arg := range in.VersionArgs {
		if arg == "" || len(arg) > maxArgvElementBytes || strings.ContainsRune(arg, 0) {
			return nil, ErrInvalid
		}
		args = append(args, arg)
	}
	return &CLIAdapterContract{
		CLIName:                 name,
		LockedVersion:           version,
		OutputProtocol:          proto,
		RequireStructuredOutput: in.RequireStructuredOutput,
		VersionArgs:             args,
		Program:                 strings.TrimSpace(in.Program),
	}, nil
}

func checkAdapterAdmissible(adapter Adapter, nowUnix int64) error {
	if !adapter.Enabled {
		return ErrConflict
	}
	switch adapter.Health {
	case HealthHealthy:
		if nowUnix-adapter.HealthCheckedAt > int64(maxAdapterHealthAge/time.Second) {
			return ErrUnhealthy
		}
		return nil
	case HealthAuthRequired:
		return ErrAuthRequired
	case HealthQuotaExhausted:
		return ErrQuotaExhausted
	default:
		return ErrUnhealthy
	}
}

type cliContractOutcome struct {
	State      ExecutionState
	ErrorClass string
	Error      string
	RetryAfter int64
	Usage      *CLIUsage
}

func evaluateCLIContractOutcome(contract *CLIAdapterContract, outcome executionOutcome, nowUnix int64) cliContractOutcome {
	durationMS := outcome.Duration.Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	defaultUsage := &CLIUsage{Calls: 1, Rounds: 0, DurationMS: durationMS, Estimated: true}
	if outcome.State == ExecutionCancelled || outcome.State == ExecutionTimedOut {
		return cliContractOutcome{State: outcome.State, Error: outcome.Error, Usage: defaultUsage}
	}
	if contract == nil {
		return cliContractOutcome{State: outcome.State, Error: outcome.Error}
	}
	envelope, ok, parseErr := parseCLIEnvelope(outcome.Output)
	if !ok {
		if contract.RequireStructuredOutput {
			msg := "cli output drifted from structured contract"
			if parseErr != nil {
				msg = boundedError(fmt.Errorf("%s: %w", msg, parseErr))
			}
			return cliContractOutcome{
				State:      ExecutionFailed,
				ErrorClass: "format_drift",
				Error:      msg,
				Usage:      defaultUsage,
			}
		}
		return cliContractOutcome{State: outcome.State, Error: outcome.Error, Usage: defaultUsage}
	}
	if envelope.ProtocolVersion != contract.OutputProtocol {
		return cliContractOutcome{
			State:      ExecutionFailed,
			ErrorClass: "format_drift",
			Error:      fmt.Sprintf("unsupported cli output protocol %q (want %q)", envelope.ProtocolVersion, contract.OutputProtocol),
			Usage:      defaultUsage,
		}
	}
	if envelope.CLIVersion != contract.LockedVersion {
		return cliContractOutcome{
			State:      ExecutionFailed,
			ErrorClass: "version_drift",
			Error:      fmt.Sprintf("cli version %q drifted from locked version %q", envelope.CLIVersion, contract.LockedVersion),
			Usage:      defaultUsage,
		}
	}
	usage := normalizeCLIUsage(envelope.Usage, durationMS)
	retryAfter := resolveRetryAfter(envelope.RetryAfter, envelope.RetryAfterSeconds, nowUnix)
	switch envelope.Status {
	case "ok":
		if outcome.State != ExecutionSucceeded {
			return cliContractOutcome{
				State:      ExecutionFailed,
				ErrorClass: "exit_nonzero",
				Error:      outcome.Error,
				Usage:      usage,
			}
		}
		return cliContractOutcome{State: ExecutionSucceeded, Usage: usage}
	case "auth_required":
		return cliContractOutcome{
			State:      ExecutionAuthRequired,
			ErrorClass: "auth_required",
			Error:      "cli authentication required; human re-login required in terminal",
			Usage:      usage,
		}
	case "quota_exhausted", "rate_limit":
		errClass := envelope.Status
		if envelope.ErrorClass == "rate_limit" || envelope.ErrorClass == "quota_exhausted" {
			errClass = envelope.ErrorClass
		}
		return cliContractOutcome{
			State:      ExecutionQuotaExhausted,
			ErrorClass: errClass,
			Error:      "subscription quota exhausted (" + errClass + ")",
			RetryAfter: retryAfter,
			Usage:      usage,
		}
	case "error":
		errClass := sanitizeErrorClass(envelope.ErrorClass)
		if errClass == "" {
			errClass = "cli_error"
		}
		msg := outcome.Error
		if msg == "" {
			msg = "cli reported error (" + errClass + ")"
		}
		return cliContractOutcome{
			State:      ExecutionFailed,
			ErrorClass: errClass,
			Error:      msg,
			Usage:      usage,
		}
	default:
		return cliContractOutcome{
			State:      ExecutionFailed,
			ErrorClass: "format_drift",
			Error:      fmt.Sprintf("unrecognized cli contract status %q", envelope.Status),
			Usage:      usage,
		}
	}
}

func parseCLIEnvelope(output string) (cliContractEnvelope, bool, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return cliContractEnvelope{}, false, errors.New("empty cli output")
	}
	var env cliContractEnvelope
	if strings.HasPrefix(trimmed, "{") {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err == nil {
			if err := dec.Decode(new(any)); err == nil || !strings.Contains(err.Error(), "EOF") {
				return cliContractEnvelope{}, false, errors.New("trailing json content")
			}
			return env, true, nil
		}
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		env = cliContractEnvelope{}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			// A log line starting with '{' may be truncated or unrelated. Keep
			// scanning so a valid envelope earlier in the output still wins.
			continue
		}
		if err := dec.Decode(new(any)); err == nil || !strings.Contains(err.Error(), "EOF") {
			return cliContractEnvelope{}, false, errors.New("trailing json content")
		}
		return env, true, nil
	}
	return cliContractEnvelope{}, false, errors.New("missing json contract envelope")
}

func normalizeCLIUsage(in *CLIUsage, measuredDurationMS int64) *CLIUsage {
	if in == nil {
		return &CLIUsage{Calls: 1, Rounds: 0, DurationMS: measuredDurationMS, Estimated: true}
	}
	calls := in.Calls
	if calls < 0 {
		calls = 0
	}
	rounds := in.Rounds
	if rounds < 0 {
		rounds = 0
	}
	dur := in.DurationMS
	if dur <= 0 {
		dur = measuredDurationMS
	}
	tokens := in.Tokens
	if tokens < 0 {
		tokens = 0
	}
	return &CLIUsage{
		Calls:      calls,
		Rounds:     rounds,
		DurationMS: dur,
		Tokens:     tokens,
		Estimated:  in.Estimated,
	}
}

func resolveRetryAfter(unixTS, delaySeconds, nowUnix int64) int64 {
	if unixTS > nowUnix {
		return unixTS
	}
	if delaySeconds > 0 {
		return nowUnix + delaySeconds
	}
	return 0
}

func sanitizeErrorClass(value string) string {
	cleaned := strings.TrimSpace(value)
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	for _, c := range cleaned {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return ""
	}
	return cleaned
}

func (s *Store) probeLocalCLIContract(ctx context.Context, adapter Adapter, plan adapterPlan) (AdapterHealth, string, string, int64) {
	if plan.local != nil && plan.local.Isolation != nil && plan.local.Isolation.Mode == IsolationContainer {
		if err := validateContainerRuntimeBinary(s.containerRuntimeConfig(), s.secretsDir()); err != nil {
			return HealthUnhealthy, err.Error(), "probe_error", 0
		}
	}
	if err := probeLocal(plan.local); err != nil {
		return HealthUnhealthy, err.Error(), "probe_error", 0
	}
	if adapter.CLI == nil || len(adapter.CLI.VersionArgs) == 0 {
		return HealthHealthy, fmt.Sprintf("%d declared program(s) verified inside the workspace root", len(plan.local.Programs)), "", 0
	}
	program := adapter.CLI.Program
	if program == "" {
		program = plan.local.Programs[0]
	}
	argv := append([]string{program}, adapter.CLI.VersionArgs...)
	outcome := runLocalWithOptions(ctx, plan.local, argv, 16<<10, s.secretsDir(), s.containerRuntimeConfig(), plan.network)
	redactExecutionOutcome(&outcome)
	parsed := evaluateCLIContractOutcome(adapter.CLI, outcome, s.now().Unix())
	switch parsed.State {
	case ExecutionSucceeded:
		return HealthHealthy, fmt.Sprintf("CLI %s version %s verified (%s)", adapter.CLI.CLIName, adapter.CLI.LockedVersion, adapter.CLI.OutputProtocol), "", 0
	case ExecutionAuthRequired:
		return HealthAuthRequired, parsed.Error, "auth_required", 0
	case ExecutionQuotaExhausted:
		return HealthQuotaExhausted, parsed.Error, parsed.ErrorClass, parsed.RetryAfter
	default:
		errClass := parsed.ErrorClass
		if errClass == "" {
			errClass = "probe_error"
		}
		detail := parsed.Error
		if detail == "" {
			detail = "cli contract probe failed"
		}
		return HealthUnhealthy, detail, errClass, 0
	}
}

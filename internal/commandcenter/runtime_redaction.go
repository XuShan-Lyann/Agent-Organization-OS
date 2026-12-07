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

import "regexp"

// Execution output is untrusted process text. It is redacted once, after the
// process or SSH session ends and before the outcome is persisted or returned,
// so a credential printed by a child cannot enter the execution record, audit
// timeline or API response. Rules are fixed, ordered and greedy-free: no
// runtime-configurable pattern and no caller-controlled replacement.
//
// Redaction is best-effort detection of known credential shapes, not a proof
// that arbitrary secrets are absent. Program output must still be treated as
// untrusted by every consumer.
var executionRedactionRules = []struct {
	pattern *regexp.Regexp
	label   string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`), "private_key"},
	{regexp.MustCompile(`(?:ssh-(?:ed25519|rsa)|ecdsa-sha2-nistp(?:256|384|521)|sk-(?:ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com)-cert-v01@openssh\.com\s+[A-Za-z0-9+/=]{16,}`), "ssh_certificate"},
	{regexp.MustCompile(`(?i)authorization:\s*bearer\s+[A-Za-z0-9._~+/=-]{8,}`), "authorization_header"},
	{regexp.MustCompile(`ccpat_[A-Za-z0-9_-]{8,}`), "access_token"},
	{regexp.MustCompile(`ccwhk_[A-Za-z0-9_-]{8,}`), "webhook_token"},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`), "bearer_token"},
	{regexp.MustCompile(`(?i)\b(password|secret|token|api[_-]?key)\s*[:=]\s*["']?([^\s"',;]{4,})`), "credential"},
}

func redactExecutionOutput(input string) string {
	if input == "" {
		return ""
	}
	out := input
	for _, rule := range executionRedactionRules {
		replacement := "[REDACTED:" + rule.label + "]"
		if rule.label == "credential" {
			// Keep the field name so an operator can see which kind of value
			// was hidden, never the value itself.
			replacement = "${1}=[REDACTED:credential]"
		}
		out = rule.pattern.ReplaceAllString(out, replacement)
	}
	return out
}

func redactExecutionOutcome(outcome *executionOutcome) {
	if outcome == nil {
		return
	}
	outcome.Output = redactExecutionOutput(outcome.Output)
	outcome.Error = redactExecutionOutput(outcome.Error)
}

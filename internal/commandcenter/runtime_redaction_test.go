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
	"strings"
	"testing"
)

func TestExecutionOutputRedactionRules(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
		hide  []string
	}{
		{
			name:  "access token",
			input: "auth ccpat_abcdefghijklmnop end",
			want:  []string{"[REDACTED:access_token]"},
			hide:  []string{"ccpat_abcdefghijklmnop"},
		},
		{
			name:  "webhook token",
			input: "hook ccwhk_QRSTUVWX01234567 end",
			want:  []string{"[REDACTED:webhook_token]"},
			hide:  []string{"ccwhk_QRSTUVWX01234567"},
		},
		{
			name:  "authorization header",
			input: "Authorization: Bearer abcdefghijklmnop\r\nnext",
			want:  []string{"[REDACTED:authorization_header]"},
			hide:  []string{"Bearer abcdefghijklmnop"},
		},
		{
			name:  "bearer literal",
			input: "curl -H 'Bearer ZZZZZZZZZZZZZZZZ' host",
			want:  []string{"[REDACTED:bearer_token]"},
			hide:  []string{"ZZZZZZZZZZZZZZZZ"},
		},
		{
			name:  "key value secret",
			input: "config password=hunter2secret token: ABCDEFGH",
			want:  []string{"password=[REDACTED:credential]", "token=[REDACTED:credential]"},
			hide:  []string{"hunter2secret", "ABCDEFGH"},
		},
		{
			name:  "private key block",
			input: "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----\nok",
			want:  []string{"[REDACTED:private_key]", "ok"},
			hide:  []string{"MIIEowIBAAKCAQEA"},
		},
		{
			name:  "ssh user certificate",
			input: "cert ssh-ed25519-cert-v01@openssh.com AAAAIHNzaC1lZDI1NTE5LWNlcnQtdjAxQG9wZW5zc2guY29t runner@host",
			want:  []string{"[REDACTED:ssh_certificate]", "runner@host"},
			hide:  []string{"AAAAIHNzaC1lZDI1NTE5LWNlcnQtdjAxQG9wZW5zc2guY29t"},
		},
		{
			name:  "ordinary output unchanged",
			input: "task ready version=1 artifacts=0",
			want:  []string{"task ready version=1 artifacts=0"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactExecutionOutput(tc.input)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in %q", want, got)
				}
			}
			for _, hidden := range tc.hide {
				if strings.Contains(got, hidden) {
					t.Fatalf("secret %q leaked in %q", hidden, got)
				}
			}
		})
	}
}

func TestStoredExecutionOutputIsRedacted(t *testing.T) {
	fixture := newLocalFixture(t)
	secret := "ccpat_abcdefghijklmnop"
	password := "hunter2secret"
	execution, err := fixture.store.Execute(ctx, mock, "exec-redaction", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "echo", secret+" password="+password))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(execution.Output, secret) || strings.Contains(execution.Output, password) {
		t.Fatalf("stored execution leaked credentials: %q", execution.Output)
	}
	if !strings.Contains(execution.Output, "[REDACTED:access_token]") || !strings.Contains(execution.Output, "password=[REDACTED:credential]") {
		t.Fatalf("missing redaction markers: %q", execution.Output)
	}
	stored, err := fixture.store.Executions(ctx, operator, "demo", fixture.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || strings.Contains(stored[0].Output, secret) || strings.Contains(stored[0].Output, password) {
		t.Fatalf("execution list leaked credentials: %+v", stored)
	}
}

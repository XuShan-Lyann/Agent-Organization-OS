// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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

package model

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBedrockDryRunWithCurrentSDK(t *testing.T) {
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-west-2")

	provider, err := NewAmazonBedrockModelProvider("global.anthropic.claude-sonnet-5", "test", 0.3)
	if err != nil {
		t.Fatalf("NewAmazonBedrockModelProvider: %v", err)
	}

	var out strings.Builder
	result, err := provider.QueryText("$OpenAgentDryRun$hello bedrock", &out, nil, "", nil, nil, "en")
	if err != nil {
		t.Fatalf("QueryText dry run: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("dry run wrote model output: %q", out.String())
	}
	if result == nil || result.TotalTokenCount == 0 {
		t.Fatalf("dry run returned no token accounting: %+v", result)
	}
	if result.TotalPrice != 0 {
		t.Fatalf("dry run performed paid accounting: %+v", result)
	}
}

func TestBedrockDryRunDoesNotLoadAWSConfig(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "missing-dry-run-profile")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "missing-credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	provider, err := NewAmazonBedrockModelProvider("global.anthropic.claude-sonnet-5", "", 0.3)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	short, err := provider.QueryText(DryRunPrefix+"hello", &out, nil, "", nil, nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	withPrompt, err := provider.QueryText(DryRunPrefix+"hello", &out, nil, strings.Repeat("system context ", 100), nil, nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	if withPrompt.TotalTokenCount <= short.TotalTokenCount || out.Len() != 0 {
		t.Fatalf("dry run ignored prompt or produced output: %+v, %+v", short, withPrompt)
	}
}

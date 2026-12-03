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

func TestExecutionOutputIsResumableByByteOffset(t *testing.T) {
	fixture := newLocalFixture(t)
	execution, err := fixture.store.Execute(ctx, mock, "exec-output", "demo", fixture.task.ID,
		executionRequest(fixture.task, fixture.adapter, fixture.program, "spam", "20000"))
	if err != nil {
		t.Fatal(err)
	}
	if !execution.OutputTruncated || len(execution.Output) != 16<<10 {
		t.Fatalf("output=%d truncated=%v", len(execution.Output), execution.OutputTruncated)
	}
	first, err := fixture.store.ReadExecutionOutput(ctx, operator, "demo", fixture.task.ID, execution.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Offset != 0 || first.NextOffset != executionOutputChunk || len(first.Chunk) != executionOutputChunk || !first.Finished || !first.Truncated {
		t.Fatalf("first offset=%d next=%d bytes=%d finished=%v truncated=%v", first.Offset, first.NextOffset, len(first.Chunk), first.Finished, first.Truncated)
	}
	second, err := fixture.store.ReadExecutionOutput(ctx, operator, "demo", fixture.task.ID, execution.ID, first.NextOffset)
	if err != nil {
		t.Fatal(err)
	}
	if second.Offset != first.NextOffset || second.NextOffset != len(execution.Output) || second.Chunk != "" || !second.Finished {
		t.Fatalf("second=%+v", second)
	}
	if _, err := fixture.store.ReadExecutionOutput(ctx, operator, "demo", fixture.task.ID, execution.ID, len(execution.Output)+1); err != ErrInvalid {
		t.Fatalf("past-end err=%v", err)
	}
	if _, err := fixture.store.ReadExecutionOutput(ctx, operator, "demo", fixture.task.ID, "unknown", 0); err != ErrNotFound {
		t.Fatalf("unknown err=%v", err)
	}
	if strings.Contains(first.Chunk, "ccpat_") {
		t.Fatal("redacted output reader returned a credential")
	}
}

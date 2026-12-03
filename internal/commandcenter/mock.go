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
	"crypto/sha256"
	"encoding/hex"
)

// MockResult creates a deterministic fixture. It performs no filesystem,
// process, shell, model, or network operation and cannot verify a real artifact.
func MockResult(task Task, fixture string, usage int64) Result {
	hash := sha256.Sum256([]byte(fixture))
	return Result{
		LeaseCommand: LeaseCommand{Version: task.Version, LeaseID: task.LeaseID},
		ArtifactHash: hex.EncodeToString(hash[:]),
		Evidence:     "synthetic fixture: " + fixture,
		Usage:        usage,
	}
}

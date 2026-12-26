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

import "os"

// processTree owns the OS-level boundary around one local child. The child is
// started inside that boundary so a cancellation or timeout kills descendants
// that inherited it, not only the process Go directly started.
type processTree interface {
	// attach is called immediately after Start. On Windows the child is still
	// suspended, so every descendant is created inside the job object.
	attach(*os.Process) error
	kill() error
	release() bool
}

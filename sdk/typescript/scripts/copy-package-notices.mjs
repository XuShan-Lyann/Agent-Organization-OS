// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {copyFileSync} from "node:fs";
import {fileURLToPath} from "node:url";

// Distribute the exact repository license and notice in every local tarball.
// This runs only after tsc has successfully emitted the package's dist files.
for (const name of ["LICENSE", "NOTICE"]) {
  copyFileSync(fileURLToPath(new URL(`../../../${name}`, import.meta.url)),
    fileURLToPath(new URL(`../dist/${name}`, import.meta.url)));
}

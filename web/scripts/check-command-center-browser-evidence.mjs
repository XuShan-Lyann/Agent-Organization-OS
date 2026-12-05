// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";
import {verifyRequiredGoEvidence} from "./verify-required-go-evidence.mjs";

const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/browsertest";
const parent = "TestCommandCenterResponsivePanelsInBrowser";
const sizes = [390, 768, 1280];
const children = sizes.map((size) => `${parent}/${size}px`);

// A successful process exit is not enough: go test exits zero for skipped
// tests. Require run + pass for each exact viewport and for the parent/package.
export function verifyBrowserEvidence(jsonLines) {
  verifyRequiredGoEvidence(jsonLines, {pkg, parent, children, label: "browser", childLabel: "viewport"});
  return {viewports: [...sizes], package: pkg, test: parent};
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    if (process.argv.length !== 3) {throw new Error("usage: node check-command-center-browser-evidence.mjs <go-test-json-log|->");}
    const result = verifyBrowserEvidence(readFileSync(process.argv[2] === "-" ? 0 : process.argv[2], "utf8"));
    console.log(`Browser acceptance: ${JSON.stringify(result)}`);
  } catch (error) {
    console.error(`Browser acceptance failed: ${error.message}`);
    process.exitCode = 1;
  }
}

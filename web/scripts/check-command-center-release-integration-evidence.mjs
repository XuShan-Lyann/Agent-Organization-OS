// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";
import {verifyRequiredGoEvidence} from "./verify-required-go-evidence.mjs";

const pkg = "github.com/the-open-agent/openagent/tools/ccrelease-evidence";
const parent = "TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers";
const scenarios = ["complete", "race_missing_test", "browser_missing_viewport", "linux_isolation_missing_test", "incomplete_metadata"];
const children = scenarios.map((name) => `${parent}/${name}`);

// This requires evidence of the five synthetic cross-process integration
// cases, not evidence of original remote artifacts or their authenticity.
export function verifyReleaseIntegrationEvidence(jsonLines) {
  verifyRequiredGoEvidence(jsonLines, {pkg, parent, children, label: "release integration", childLabel: "scenario"});
  return {package: pkg, test: parent, scenarios: [...scenarios]};
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    if (process.argv.length !== 3) {throw new Error("usage: node check-command-center-release-integration-evidence.mjs <go-test-json-log|->");}
    const result = verifyReleaseIntegrationEvidence(readFileSync(process.argv[2] === "-" ? 0 : process.argv[2], "utf8"));
    console.log(`Release evidence integration: ${JSON.stringify(result)}`);
  } catch (error) {
    console.error(`Release evidence integration failed: ${error.message}`);
    process.exitCode = 1;
  }
}

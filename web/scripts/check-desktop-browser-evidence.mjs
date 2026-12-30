// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";

const pkg = "github.com/the-open-agent/openagent/cmd/cc-desktop";
const browserParent = "TestDesktopWorkbenchRenderedAndAccessibilityInBrowser";
const browserSubtests = [
  "three_pane_landmarks_and_accessible_names",
  "skip_link_and_pane_toggle_shortcuts",
  "center_modes_and_split_ratios",
  "aria_tabs_and_verified_artifact_preview",
  "modal_focus_trap_and_escape_restore",
  "responsive_900px_vertical_stack",
];

const requiredDesktopTests = [
  browserParent,
  ...browserSubtests.map((name) => `${browserParent}/${name}`),
  "TestDesktopCompanionEndToEndAgainstCommandCenterLoopback",
  "TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback",
  "TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation",
  "TestCrossPlatformKeyringAdaptersAndFallback",
  "TestDesktopSingleInstanceReuseDeepLinkAndShutdown",
  "TestDesktopInstallUninstallAndReproducibleReleasePackaging",
  "TestDesktopJSContextIsolationAndRaceRegression",
];

// A zero exit code from `go test ./cmd/cc-desktop` is insufficient because a
// missing Chromium-family browser or Node runtime triggers t.Skip. Fail closed
// on any skip, failure, missing required test, or incomplete JSONL stream.
export function verifyDesktopBrowserEvidence(jsonLines) {
  const states = new Map();
  let started = false;
  let packagePassed = false;

  for (const [index, line] of jsonLines.split(/\r?\n/).entries()) {
    if (!line.trim()) {continue;}
    let event;
    try {event = JSON.parse(line);} catch {throw new Error(`invalid JSON evidence line ${index + 1}`);}
    if (!event || typeof event !== "object" || typeof event.Action !== "string") {
      throw new Error(`invalid JSON event at line ${index + 1}`);
    }
    if (event.Action === "build-fail") {throw new Error("desktop test build failed");}
    if (event.Action === "build-output") {continue;}
    if (event.Package !== pkg) {throw new Error(`unexpected package in desktop evidence: ${String(event.Package)}`);}
    if (packagePassed) {throw new Error("desktop evidence continues after package pass");}

    if (!event.Test) {
      if (event.Action === "start") {
        if (started) {throw new Error("duplicate desktop package start");}
        started = true;
      } else if (event.Action === "pass") {
        if (!started) {throw new Error("desktop package passed before start");}
        packagePassed = true;
      } else if (event.Action === "fail" || event.Action === "skip") {
        throw new Error(`desktop package ${event.Action}`);
      } else if (event.Action !== "output") {
        throw new Error(`unexpected desktop package action: ${event.Action}`);
      }
      continue;
    }

    if (!started) {throw new Error(`desktop test event before package start: ${event.Test}`);}
    const name = event.Test;
    const state = states.get(name);
    switch (event.Action) {
      case "run":
        if (state !== undefined) {throw new Error(`duplicate run: ${name}`);}
        if (name.includes("/")) {
          const parentName = name.split("/")[0];
          if (states.get(parentName) !== "run") {
            throw new Error(`subtest run without active parent: ${name}`);
          }
        }
        states.set(name, "run");
        break;
      case "pause":
        if (state !== "run") {throw new Error(`out-of-order pause: ${name}`);}
        states.set(name, "pause");
        break;
      case "cont":
        if (state !== "pause") {throw new Error(`out-of-order cont: ${name}`);}
        states.set(name, "run");
        break;
      case "pass":
        if (state !== "run") {throw new Error(`duplicate or out-of-order pass: ${name}`);}
        if (!name.includes("/")) {
          for (const [child, childState] of states.entries()) {
            if (child.startsWith(`${name}/`) && childState !== "pass") {
              throw new Error(`incomplete subtest before parent pass: ${child}`);
            }
          }
        }
        states.set(name, "pass");
        break;
      case "skip":
      case "fail":
        throw new Error(`desktop test ${event.Action}: ${name}`);
      case "output":
        if (state === undefined) {throw new Error(`output without run: ${name}`);}
        break;
      default:
        throw new Error(`unexpected action ${event.Action}: ${name}`);
    }
  }

  if (!packagePassed) {throw new Error("missing complete desktop package pass");}
  for (const [name, state] of states.entries()) {
    if (state !== "pass") {throw new Error(`missing terminal pass for desktop test: ${name}`);}
  }
  for (const required of requiredDesktopTests) {
    if (states.get(required) !== "pass") {
      throw new Error(`missing required desktop test result: ${required}`);
    }
  }

  return {
    package: pkg,
    test: browserParent,
    subtests: [...browserSubtests],
    required_passed: requiredDesktopTests.length,
    passed: states.size,
  };
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    if (process.argv.length !== 3) {
      throw new Error("usage: node check-desktop-browser-evidence.mjs <go-test-json-log|->");
    }
    const result = verifyDesktopBrowserEvidence(readFileSync(process.argv[2] === "-" ? 0 : process.argv[2], "utf8"));
    console.log(`Desktop browser acceptance: ${JSON.stringify(result)}`);
  } catch (error) {
    console.error(`Desktop browser acceptance failed: ${error.message}`);
    process.exitCode = 1;
  }
}

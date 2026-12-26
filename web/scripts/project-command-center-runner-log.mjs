// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";

const racePkg = "github.com/the-open-agent/openagent/internal/commandcenter";
const integrationPkg = "github.com/the-open-agent/openagent/tools/ccrelease-evidence";
const browserPkg = "github.com/the-open-agent/openagent/internal/commandcenter/browsertest";
const isolationPkg = "github.com/the-open-agent/openagent/internal/commandcenter/isolationtest";
const selections = new Map([
  ["race", {expected: [racePkg], targetIndex: 0}],
  ["release-integration", {expected: [integrationPkg, browserPkg], targetIndex: 0}],
  ["browser", {expected: [integrationPkg, browserPkg], targetIndex: 1}],
  ["linux-isolation", {expected: [isolationPkg, isolationPkg], targetIndex: 0}],
  ["linux-osuser-isolation", {expected: [isolationPkg, isolationPkg], targetIndex: 1}],
]);
const actions = new Set(["start", "run", "output", "pause", "cont", "pass", "skip", "fail"]);
const runnerTimestamp = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z[ \t]+(.*)$/;
const maxLogBytes = 64 * 1024 * 1024;
const windowsOnlyTest = "TestLocalAdapterMemoryQuotaTerminatesRealProcess";
const windowsOnlyReason = "memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration";

const reject = (reason, line) => {throw new Error(`runner log ${line === undefined ? "" : `line ${line}: `}${reason}`);};
const record = (value) => value !== null && typeof value === "object" && !Array.isArray(value);
const goFields = ["Action", "Package", "ImportPath"];

// The decoded GitHub job log prefixes the Go JSON events with timestamps.
// A race job has one complete package stream; the current browser job has
// the release-integration stream followed by its browser stream. All of
// those observed streams must be contiguous and ordered, even when only
// one is selected. Non-event job output is allowed outside the streams.
// This is a projection, not test acceptance or artifact/authenticity proof.
export function projectRunnerLog(input, selection) {
  const spec = selections.get(selection);
  if (!spec) {reject("unknown evidence stream");}
  if (typeof input !== "string" || Buffer.byteLength(input) > maxLogBytes) {reject("invalid or oversized input");}
  const {expected, targetIndex} = spec;
  const projected = [];
  let position = 0;
  let active;

  for (const [index, line] of input.split(/\r?\n/).entries()) {
    const lineNumber = index + 1;
    const timestamp = runnerTimestamp.exec(line);
    const payload = (timestamp ? timestamp[1] : line).trim();
    let event;
    if (payload.startsWith("{")) {
      try {
        const value = JSON.parse(payload);
        if (record(value) && goFields.some((key) => Object.hasOwn(value, key))) {event = value;}
      } catch {
        if (active || /"(?:Action|Package|ImportPath)"\s*:/.test(payload)) {reject("malformed Go JSON event", lineNumber);}
      }
    }
    if (!event) {
      if (active) {reject("interrupted Go package stream", lineNumber);}
      continue;
    }
    if (!timestamp) {reject("Go event has no runner timestamp", lineNumber);}
    if (event.Action === "build-fail") {reject("Go test build failed", lineNumber);}
    // Build diagnostics do not provide test evidence and may name arbitrary
    // dependency import paths. Never forward their opaque text.
    if (event.Action === "build-output") {
      if (position === expected.length) {reject("build event after the final package result", lineNumber);}
      continue;
    }
    const hasTest = Object.hasOwn(event, "Test");
    if (!actions.has(event.Action) || typeof event.Package !== "string" ||
      (hasTest && (typeof event.Test !== "string" || !event.Test || /[\u0000-\u001f\u007f-\u009f]/u.test(event.Test)))) {
      reject("invalid Go event fields", lineNumber);
    }
    if (event.Action === "start") {
      if (active || hasTest || position >= expected.length || event.Package !== expected[position]) {
        reject("unexpected, repeated or out-of-order package start", lineNumber);
      }
      active = event.Package;
    } else if (!active || active !== event.Package) {
      reject("event outside its expected package stream", lineNumber);
    }

    if (position === targetIndex) {
      const value = {Action: event.Action, Package: event.Package, ...(hasTest ? {Test: event.Test} : {})};
      // ccrace-evidence permits exactly this known platform skip reason.
      // Emit only the canonical string, never the surrounding test output.
      if (active === racePkg && event.Action === "output" && event.Test === windowsOnlyTest &&
        typeof event.Output === "string" && event.Output.includes(windowsOnlyReason)) {
        value.Output = windowsOnlyReason;
      }
      projected.push(JSON.stringify(value));
    }
    if (!hasTest && ["pass", "fail", "skip"].includes(event.Action)) {
      if (event.Action !== "pass") {reject("package did not pass", lineNumber);}
      active = undefined;
      position++;
    }
  }

  if (active || position !== expected.length || !projected.length) {reject("missing complete expected package streams");}
  return projected.join("\n") + "\n";
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    if (process.argv.length !== 4) {throw new Error("usage: node project-command-center-runner-log.mjs <race|release-integration|browser|linux-isolation|linux-osuser-isolation> <github-job-log|->");}
    const input = readFileSync(process.argv[3] === "-" ? 0 : process.argv[3]);
    if (input.byteLength > maxLogBytes) {reject("oversized input");}
    const text = new TextDecoder("utf-8", {fatal: true}).decode(input);
    process.stdout.write(projectRunnerLog(text, process.argv[2]));
  } catch (error) {
    console.error(`Command Center runner log projection failed: ${error.message}`);
    process.exitCode = 1;
  }
}

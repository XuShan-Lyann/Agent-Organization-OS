// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";

const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/isolationtest";
const isolationRequiredTests = [
  "TestRealDockerContainerIsolationAndCancellation",
  "TestRealOpenSSHUserCertAndProcessGroupCancellation",
];
const osuserRequiredTests = [
  "TestRealLinuxOSUserIsolationAndCancellation",
];
const allRequiredTests = [...isolationRequiredTests, ...osuserRequiredTests];

function verifyTopLevelGoSuite(jsonLines, {pkg: expectedPkg, requiredTests, label}) {
  if (typeof jsonLines !== "string" || !jsonLines.trim()) {
    throw new Error(`missing ${label} evidence log`);
  }
  const required = new Set(requiredTests);
  const states = new Map();
  let started = false;
  let packagePassed = false;
  const requireAll = () => {
    for (const name of requiredTests) {
      if (states.get(name) !== "pass") {
        throw new Error(`missing complete ${label} test result: ${name}`);
      }
    }
  };
  for (const [index, line] of jsonLines.split(/\r?\n/).entries()) {
    if (!line.trim()) {continue;}
    let event;
    try {event = JSON.parse(line);} catch {throw new Error(`invalid JSON evidence line ${index + 1} in ${label}`);}
    if (!event || typeof event !== "object" || typeof event.Action !== "string") {
      throw new Error(`invalid JSON event at line ${index + 1} in ${label}`);
    }
    if (event.Action === "build-fail") {throw new Error(`${label} test build failed`);}
    if (event.Action === "build-output") {continue;}
    if (event.Package !== expectedPkg) {throw new Error(`unexpected package in ${label} evidence`);}
    if (packagePassed) {throw new Error(`${label} evidence continues after package pass`);}
    if (!event.Test) {
      if (event.Action === "start") {
        if (started) {throw new Error(`duplicate ${label} package start`);}
        started = true;
      } else if (event.Action === "pass") {
        if (!started) {throw new Error(`${label} package passed without start`);}
        requireAll();
        packagePassed = true;
      } else if (event.Action === "fail" || event.Action === "skip") {
        throw new Error(`${label} package ${event.Action}`);
      } else if (event.Action !== "output") {
        throw new Error(`unexpected ${label} package action: ${event.Action}`);
      }
      continue;
    }
    if (!started) {throw new Error(`${label} test event before package start`);}
    const testName = event.Test;
    if (typeof testName !== "string" || !testName) {
      throw new Error(`invalid test name in ${label} evidence`);
    }
    const slashIndex = testName.indexOf("/");
    const root = slashIndex < 0 ? testName : testName.slice(0, slashIndex);
    if (!required.has(root)) {
      throw new Error(`unexpected ${label} test: ${testName}`);
    }
    const isSubtest = slashIndex >= 0;
    const state = states.get(testName) ?? "missing";
    switch (event.Action) {
      case "run":
        if (state !== "missing" || (isSubtest && states.get(root) !== "run")) {
          throw new Error(`duplicate or out-of-order run in ${label}: ${testName}`);
        }
        states.set(testName, "run");
        break;
      case "pass":
        if (state !== "run") {
          throw new Error(`duplicate or out-of-order pass in ${label}: ${testName}`);
        }
        if (!isSubtest) {
          for (const [candidate, candidateState] of states.entries()) {
            if (candidate.startsWith(`${testName}/`) && candidateState !== "pass") {
              throw new Error(`incomplete subtest before parent pass in ${label}: ${candidate}`);
            }
          }
        }
        states.set(testName, "pass");
        break;
      case "skip":
      case "fail":
        throw new Error(`${label} test ${event.Action}: ${testName}`);
      case "output":
      case "pause":
      case "cont":
        if (state === "missing") {
          throw new Error(`${event.Action} without run in ${label}: ${testName}`);
        }
        break;
      default:
        throw new Error(`unexpected action ${event.Action} in ${label}: ${testName}`);
    }
  }
  if (!packagePassed) {throw new Error(`missing complete ${label} package pass`);}
}

// Require run + pass for all three real Linux isolation tests across the two
// sequential go test JSONL streams (Docker/OpenSSH unprivileged, OSUser via sudo).
export function verifyLinuxIsolationEvidence(isolationJsonLines, osuserJsonLines) {
  verifyTopLevelGoSuite(isolationJsonLines, {
    pkg,
    requiredTests: isolationRequiredTests,
    label: "linux isolation",
  });
  verifyTopLevelGoSuite(osuserJsonLines, {
    pkg,
    requiredTests: osuserRequiredTests,
    label: "linux osuser isolation",
  });
  return {package: pkg, tests: [...allRequiredTests]};
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    let isolation;
    let osuser;
    if (process.argv.length === 3 && process.argv[2] === "--stdin-json") {
      let parsed;
      try {parsed = JSON.parse(readFileSync(0, "utf8"));} catch {throw new Error("invalid stdin JSON payload");}
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed) ||
        typeof parsed.isolation !== "string" || typeof parsed.osuser !== "string") {
        throw new Error("stdin JSON must be an object with string fields 'isolation' and 'osuser'");
      }
      isolation = parsed.isolation;
      osuser = parsed.osuser;
    } else if (process.argv.length === 4) {
      isolation = readFileSync(process.argv[2], "utf8");
      osuser = readFileSync(process.argv[3], "utf8");
    } else {
      throw new Error("usage: node check-command-center-linux-isolation-evidence.mjs <isolation.jsonl> <osuser.jsonl> | --stdin-json");
    }
    const result = verifyLinuxIsolationEvidence(isolation, osuser);
    console.log(`Linux isolation acceptance: ${JSON.stringify(result)}`);
  } catch (error) {
    console.error(`Linux isolation acceptance failed: ${error.message}`);
    process.exitCode = 1;
  }
}

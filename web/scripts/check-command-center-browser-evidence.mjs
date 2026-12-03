// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";

const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/browsertest";
const parent = "TestCommandCenterResponsivePanelsInBrowser";
const sizes = [390, 768, 1280];
const children = sizes.map((size) => `${parent}/${size}px`);

// A successful process exit is not enough: go test exits zero for skipped
// tests. Require run + pass for each exact viewport and for the parent/package.
export function verifyBrowserEvidence(jsonLines) {
  const states = new Map([parent, ...children].map((name) => [name, "missing"]));
  let started = false;
  let packagePassed = false;
  const requireChildren = () => {
    for (const name of children) {
      if (states.get(name) !== "pass") {throw new Error(`missing complete viewport result: ${name}`);}
    }
  };
  for (const [index, line] of jsonLines.split(/\r?\n/).entries()) {
    if (!line.trim()) {continue;}
    let event;
    try {event = JSON.parse(line);} catch {throw new Error(`invalid JSON evidence line ${index + 1}`);}
    if (!event || typeof event !== "object" || typeof event.Action !== "string") {throw new Error(`invalid JSON event at line ${index + 1}`);}
    if (event.Action === "build-fail") {throw new Error("browser test build failed");}
    // Build diagnostics can name dependency import paths rather than Package.
    // They provide no test evidence and cannot satisfy any gate.
    if (event.Action === "build-output") {continue;}
    if (event.Package !== pkg) {throw new Error("unexpected package in browser evidence");}
    if (packagePassed) {throw new Error("browser evidence continues after package pass");}
    if (!event.Test) {
      if (event.Action === "start") {
        if (started) {throw new Error("duplicate browser package start");}
        started = true;
      } else if (event.Action === "pass") {
        if (!started || states.get(parent) !== "pass") {throw new Error("browser package passed without a complete parent result");}
        requireChildren();
        packagePassed = true;
      } else if (event.Action === "fail" || event.Action === "skip") {
        throw new Error(`browser package ${event.Action}`);
      } else if (event.Action !== "output") {
        throw new Error(`unexpected browser package action: ${event.Action}`);
      }
      continue;
    }
    if (!started) {throw new Error("browser test event before package start");}
    if (!states.has(event.Test)) {throw new Error(`unexpected browser test: ${event.Test}`);}
    const state = states.get(event.Test);
    switch (event.Action) {
      case "run":
        if (state !== "missing" || (event.Test !== parent && states.get(parent) !== "run")) {throw new Error(`duplicate or out-of-order run: ${event.Test}`);}
        states.set(event.Test, "run");
        break;
      case "pass":
        if (state !== "run") {throw new Error(`duplicate or out-of-order pass: ${event.Test}`);}
        if (event.Test === parent) {requireChildren();}
        states.set(event.Test, "pass");
        break;
      case "skip":
      case "fail":
        throw new Error(`browser test ${event.Action}: ${event.Test}`);
      case "output":
      case "pause":
      case "cont":
        break;
      default:
        throw new Error(`unexpected action ${event.Action}: ${event.Test}`);
    }
  }
  if (!packagePassed) {throw new Error("missing complete browser package pass");}
  return {viewports: [...sizes], package: pkg, test: parent};
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    if (process.argv.length !== 3) {throw new Error("usage: node check-command-center-browser-evidence.mjs <go-test-json-log>");}
    const result = verifyBrowserEvidence(readFileSync(process.argv[2], "utf8"));
    console.log(`Browser acceptance: ${JSON.stringify(result)}`);
  } catch (error) {
    console.error(`Browser acceptance failed: ${error.message}`);
    process.exitCode = 1;
  }
}

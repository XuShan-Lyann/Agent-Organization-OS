// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Go exits zero when no tests match or when required tests skip. A release
// gate instead requires run/pass for the exact parent and each named child,
// plus a single successful package result. The inventories are supplied by
// the trusted browser and release-integration validators, not by the log.
export function verifyRequiredGoEvidence(jsonLines, {pkg, parent, children, label, childLabel}) {
  const states = new Map([parent, ...children].map((name) => [name, "missing"]));
  let started = false;
  let packagePassed = false;
  const requireChildren = () => {
    for (const name of children) {
      if (states.get(name) !== "pass") {throw new Error(`missing complete ${childLabel} result: ${name}`);}
    }
  };
  for (const [index, line] of jsonLines.split(/\r?\n/).entries()) {
    if (!line.trim()) {continue;}
    let event;
    try {event = JSON.parse(line);} catch {throw new Error(`invalid JSON evidence line ${index + 1}`);}
    if (!event || typeof event !== "object" || typeof event.Action !== "string") {throw new Error(`invalid JSON event at line ${index + 1}`);}
    if (event.Action === "build-fail") {throw new Error(`${label} test build failed`);}
    // Build diagnostics can name dependency import paths rather than Package.
    // They provide no test evidence and cannot satisfy any gate.
    if (event.Action === "build-output") {continue;}
    if (event.Package !== pkg) {throw new Error(`unexpected package in ${label} evidence`);}
    if (packagePassed) {throw new Error(`${label} evidence continues after package pass`);}
    if (!event.Test) {
      if (event.Action === "start") {
        if (started) {throw new Error(`duplicate ${label} package start`);}
        started = true;
      } else if (event.Action === "pass") {
        if (!started || states.get(parent) !== "pass") {throw new Error(`${label} package passed without a complete parent result`);}
        requireChildren();
        packagePassed = true;
      } else if (event.Action === "fail" || event.Action === "skip") {
        throw new Error(`${label} package ${event.Action}`);
      } else if (event.Action !== "output") {
        throw new Error(`unexpected ${label} package action: ${event.Action}`);
      }
      continue;
    }
    if (!started) {throw new Error(`${label} test event before package start`);}
    if (!states.has(event.Test)) {throw new Error(`unexpected ${label} test: ${event.Test}`);}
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
        throw new Error(`${label} test ${event.Action}: ${event.Test}`);
      case "output":
      case "pause":
      case "cont":
        break;
      default:
        throw new Error(`unexpected action ${event.Action}: ${event.Test}`);
    }
  }
  if (!packagePassed) {throw new Error(`missing complete ${label} package pass`);}
}

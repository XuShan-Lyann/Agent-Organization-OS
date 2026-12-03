// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import {spawnSync} from "node:child_process";
import {mkdtempSync, readFileSync, rmSync, writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {dirname, join, resolve} from "node:path";
import test from "node:test";
import {fileURLToPath} from "node:url";
import {verifyBrowserEvidence} from "../scripts/check-command-center-browser-evidence.mjs";

const pkg = "github.com/the-open-agent/openagent/internal/commandcenter/browsertest";
const parent = "TestCommandCenterResponsivePanelsInBrowser";
const sizes = [390, 768, 1280];
const event = (Action, Test) => ({Action, Package: pkg, ...(Test ? {Test} : {})});
const log = (events) => events.map((value) => JSON.stringify(value)).join("\n") + "\n";

function successfulEvents() {
  return [event("start"), event("run", parent), ...sizes.flatMap((size) => [
    event("run", `${parent}/${size}px`), event("output", `${parent}/${size}px`), event("pass", `${parent}/${size}px`),
  ]), event("pass", parent), event("pass")];
}

test("browser release evidence requires the parent, all three named viewports and package success", () => {
  assert.deepEqual(verifyBrowserEvidence(log(successfulEvents())), {viewports: sizes, package: pkg, test: parent});
});

test("browser release evidence rejects missing, skipped, or failed viewports", () => {
  const name = `${parent}/768px`;
  const complete = successfulEvents();
  assert.throws(() => verifyBrowserEvidence(log(complete.filter((e) => e.Test !== name))), /768px/);
  for (const Action of ["skip", "fail"]) {
    const changed = complete.map((e) => e.Test === name && e.Action === "pass" ? {...e, Action} : e);
    assert.throws(() => verifyBrowserEvidence(log(changed)), /768px/);
  }
  assert.throws(() => verifyBrowserEvidence(log([event("start"), event("run", parent), event("skip", parent), event("pass")])), /skip/);
});

test("browser release evidence rejects terminal-only, repeated and out-of-order results", () => {
  const name = `${parent}/390px`;
  const complete = successfulEvents();
  assert.throws(() => verifyBrowserEvidence(log(complete.filter((e) => e.Test !== name || e.Action !== "run"))), /390px/);
  const duplicate = [...complete];
  duplicate.splice(4, 0, event("pass", name));
  assert.throws(() => verifyBrowserEvidence(log(duplicate)), /390px/);
  const reordered = [...complete];
  const passIndex = reordered.findIndex((e) => e.Test === name && e.Action === "pass");
  const [pass] = reordered.splice(passIndex, 1);
  reordered.splice(2, 0, pass);
  assert.throws(() => verifyBrowserEvidence(log(reordered)), /390px/);
});

test("browser release evidence rejects a truncated package result, malformed JSON and foreign package events", () => {
  assert.throws(() => verifyBrowserEvidence(log(successfulEvents().slice(0, -1))), /package/);
  assert.throws(() => verifyBrowserEvidence(log([...successfulEvents().slice(0, -1), event("fail")])), /package/);
  assert.throws(() => verifyBrowserEvidence(log(successfulEvents()) + "not-json\n"), /JSON/);
  assert.throws(() => verifyBrowserEvidence(log([...successfulEvents(), {Action: "pass", Package: "example.invalid/not-the-browser-package"}])), /package/);
  assert.throws(() => verifyBrowserEvidence(log([{Action: "build-fail", ImportPath: pkg}])), /build/);
});

test("browser evidence CLI exits nonzero even when a skipped test leaves a green Go package", (t) => {
  const root = resolve(tmpdir());
  const temp = mkdtempSync(join(root, "cc-browser-evidence-"));
  t.after(() => {
    assert.equal(dirname(resolve(temp)), root);
    rmSync(temp, {recursive: true, force: true});
  });
  const file = join(temp, "evidence.jsonl");
  const script = fileURLToPath(new URL("../scripts/check-command-center-browser-evidence.mjs", import.meta.url));
  const run = () => spawnSync(process.execPath, [script, file], {encoding: "utf8", timeout: 5000});
  writeFileSync(file, log(successfulEvents()));
  const accepted = run();
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.match(accepted.stdout, /"viewports":\[390,768,1280\]/);
  writeFileSync(file, log([event("start"), event("run", parent), event("skip", parent), event("pass")]));
  const rejected = run();
  assert.equal(rejected.status, 1);
  assert.match(rejected.stderr, /skip/);
});

test("SDK conformance runs for every PR and backend, dependency, or packaging changes on push", () => {
  const workflow = readFileSync(new URL("../../.github/workflows/sdk-conformance.yml", import.meta.url), "utf8").replace(/\r\n/g, "\n");
  const triggers = workflow.match(/^on:\n([\s\S]*?)^jobs:/m)?.[1];
  assert.ok(triggers, "workflow must define its triggers");
  assert.match(triggers, /^  workflow_dispatch:[ \t]*$/m, "SDK checks must support manual CI verification");
  const push = triggers.match(/^  push:\n([\s\S]*?)(?=^  pull_request:)/m)?.[1];
  assert.ok(push, "workflow must run on relevant pushes");
  const paths = [...push.matchAll(/^      - "([^"]+)"$/gm)].map((entry) => entry[1]);
  for (const required of ["sdk/**", "**/*.go", "go.mod", "go.sum", "LICENSE", "NOTICE", ".github/workflows/sdk-conformance.yml"]) {
    assert.ok(paths.includes(required), `missing push trigger for ${required}`);
  }
  const pullRequest = triggers.match(/^  pull_request:[ \t]*\n([\s\S]*)$/m)?.[1];
  assert.notEqual(pullRequest, undefined, "workflow must run on pull requests");
  assert.equal(pullRequest.trim(), "", "no path or branch filter may suppress the PR SDK gate");
});

test("CI test execution has explicit time limits and fresh serial Go coverage", () => {
  const sdk = readFileSync(new URL("../../.github/workflows/sdk-conformance.yml", import.meta.url), "utf8").replace(/\r\n/g, "\n");
  const build = readFileSync(new URL("../../.github/workflows/build.yml", import.meta.url), "utf8").replace(/\r\n/g, "\n");
  for (const [job, minutes] of [["typescript", 20], ["python", 20], ["go-contract", 40]]) {
    assert.match(sdk, new RegExp(`^  ${job}:\\n    runs-on: ubuntu-latest\\n    timeout-minutes: ${minutes}$`, "m"));
  }
  assert.match(sdk, /go-version: '1\.26\.x'/);
  assert.match(sdk, /go test \.\/sdk\/adapter -tags skipCi -count=1 -timeout 15m/);
  assert.match(build, /go-tests:\n    name: Running Go tests\n    runs-on: ubuntu-latest\n    timeout-minutes: 60/);
  assert.match(build, /windows-smoke:\n    name: Windows smoke\n    runs-on: windows-latest\n    timeout-minutes: 40/);
  assert.match(build, /\.\/\.\.\. -tags skipCi -count=1 -p 1 -timeout 20m/);
  assert.match(build, /go test -race -timeout 30m -count=1 \.\/internal\/commandcenter/);
  assert.match(build, /go test \.\/\.\.\. -count=1 -vet=off -tags skipCi -p 1 -timeout 20m/);
});

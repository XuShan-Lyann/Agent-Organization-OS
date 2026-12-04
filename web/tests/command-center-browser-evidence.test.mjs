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

for (const file of ["sdk-conformance.yml", "command-center-browser.yml"]) {
  test(`${file} validates every candidate push and PR without path filters`, () => {
    const triggers = readCIWorkflow(file).match(/^on:\n([\s\S]*?)(?=^[\w-]+:)/m)?.[1];
    assert.ok(triggers, "workflow must define its triggers");
    // Requiring the bare events preserves coverage of existing feature
    // branches, includes release tags, and prevents a docs-, Go-, or
    // Web-only candidate from receiving only part of the release evidence.
    const configured = triggers.split("\n").filter((line) => line.trim() && !line.trim().startsWith("#")).sort();
    assert.deepEqual(configured, ["  pull_request:", "  push:", "  workflow_dispatch:"]);
  });
}

test("CI test execution has explicit time limits and fresh serial Go coverage", () => {
  const sdk = readFileSync(new URL("../../.github/workflows/sdk-conformance.yml", import.meta.url), "utf8").replace(/\r\n/g, "\n");
  const build = readFileSync(new URL("../../.github/workflows/build.yml", import.meta.url), "utf8").replace(/\r\n/g, "\n");
  for (const [job, runner, minutes] of [["typescript", "ubuntu-latest", 20], ["python", "ubuntu-24.04", 20], ["go-contract", "ubuntu-latest", 40]]) {
    assert.match(sdk, new RegExp(`^  ${job}:\\n    runs-on: ${runner.replaceAll(".", "\\.")}\\n    timeout-minutes: ${minutes}$`, "m"));
  }
  assert.match(sdk, /go-version: '1\.26\.x'/);
  assert.match(sdk, /go test \.\/sdk\/adapter -tags skipCi -count=1 -timeout 15m/);
  assert.match(build, /go-tests:\n    name: Running Go tests\n    runs-on: ubuntu-latest\n    timeout-minutes: 60/);
  assert.match(build, /windows-smoke:\n    name: Windows smoke\n    runs-on: windows-latest\n    timeout-minutes: 40/);
  assert.match(build, /\.\/\.\.\. -tags skipCi -count=1 -p 1 -timeout 20m/);
  assert.match(build, /go test -race -timeout 30m -count=1 -json \.\/internal\/commandcenter/);
  assert.match(build, /go test \.\/\.\.\. -count=1 -vet=off -tags skipCi -p 1 -timeout 20m/);
});

function readCIWorkflow(file) {
  return readFileSync(new URL(`../../.github/workflows/${file}`, import.meta.url), "utf8").replace(/\r\n/g, "\n");
}

function ciJobBlock(workflow, name) {
  const lines = workflow.split("\n");
  const start = lines.indexOf(`  ${name}:`);
  assert.ok(start >= 0, `missing CI job ${name}`);
  const end = lines.findIndex((line, index) => index > start && /^  [\w-]+:$/.test(line));
  return lines.slice(start, end < 0 ? undefined : end).join("\n");
}

test("CI validation jobs use the pinned checkout release with SHA-256 repository support", () => {
  // actions/checkout v7.0.1, after the SHA-256 initialization fix in v6.0.3.
  const checkout = "3d3c42e5aac5ba805825da76410c181273ba90b1";
  for (const [file, jobs] of [
    ["build.yml", ["go-tests", "windows-smoke", "frontend", "backend", "linter"]],
    ["sdk-conformance.yml", ["typescript", "python", "go-contract"]],
    ["command-center-browser.yml", ["rendered-viewports"]],
    ["dependency-audit.yml", ["audit"]],
  ]) {
    const workflow = readCIWorkflow(file);
    for (const job of jobs) {
      const block = ciJobBlock(workflow, job);
      const uses = [...block.matchAll(/uses: actions\/checkout@([^\s#]+)/g)].map((match) => match[1]);
      assert.deepEqual(uses, [checkout], `${file}/${job}: use the reviewed checkout pin`);
      assert.doesNotMatch(block, /^\s+ref:/m, `${file}/${job}: keep the triggering revision`);
    }
  }
});

test("CI push validation covers main and master without enabling fork releases", () => {
  for (const file of ["build.yml", "dependency-audit.yml"]) {
    const workflow = readCIWorkflow(file);
    const branchBlock = workflow.match(/^  push:\n    branches:\n((?:      - [^\n]+\n)+)/m)?.[1] ?? "";
    const branches = [...branchBlock.matchAll(/^      - (\S+)$/gm)].map((match) => match[1]);
    assert.deepEqual(new Set(branches), new Set(["main", "master"]), `${file}: keep both target branches`);
  }
  const build = readCIWorkflow("build.yml");
  assert.match(build, /^    tags:\n      - "v\*"$/m);
  assert.match(build, /^  pull_request:[ \t]*$/m);
  for (const job of ["github-release", "docker-release"]) {
    assert.match(ciJobBlock(build, job), /if: github\.repository == 'the-open-agent\/openagent' && startsWith\(github\.ref, 'refs\/tags\/v'\)/);
  }
});

test("Python SDK CI verifies the minimum runtime using the modern-built wheel", () => {
  const manifest = readFileSync(new URL("../../sdk/python/pyproject.toml", import.meta.url), "utf8");
  assert.match(manifest, /^requires-python = ">=3\.9"$/m);
  const python = ciJobBlock(readCIWorkflow("sdk-conformance.yml"), "python");
  assert.match(python, /^    runs-on: ubuntu-24\.04$/m);
  assert.match(python, /^        id: python-minimum\n        uses: actions\/setup-python@v5\n        with:\n          python-version: "3\.9\.25"\n      - name: Run minimum version unit tests\n        run: python -m unittest discover -s sdk\/python\/tests$/m);
  assert.deepEqual([...python.matchAll(/^          python-version: "([^"]+)"$/gm)].map(match => match[1]), ["3.9.25", "3.12"]);
  assert.equal([...python.matchAll(/^        run: python -m unittest discover -s sdk\/python\/tests$/gm)].length, 2);
  assert.match(python, /python-version: "3\.12"\n      - name: Run unit tests\n        run: python -m unittest discover -s sdk\/python\/tests/);
  assert.match(python, /run: python -m pip install 'setuptools==83\.0\.0'/);
  assert.match(python, /^      - name: Verify offline wheel installation\n        env:\n          CC_SDK_CONSUMER_PYTHON: \$\{\{ steps\.python-minimum\.outputs\.python-path \}\}\n          CC_SDK_CONSUMER_VERSION: "3\.9"\n        run: python sdk\/python\/tests\/package_test\.py -v$/m);
  assert.doesNotMatch(python, /continue-on-error:|if: false/);
});

test("Linux race CI requires complete named test evidence and keeps the JSON log on failure", () => {
  const go = ciJobBlock(readCIWorkflow("build.yml"), "go-tests");
  assert.match(go, /^    runs-on: ubuntu-latest$/m);
  assert.match(go, /^      - name: Command Center concurrency tests\n        shell: bash\n        run: \|\n          set -euo pipefail\n          go test -race -timeout 30m -count=1 -json \.\/internal\/commandcenter \| tee "\$RUNNER_TEMP\/command-center-race\.jsonl"\n          go run \.\/tools\/ccrace-evidence "\$RUNNER_TEMP\/command-center-race\.jsonl"$/m);
  assert.match(go, /^      - name: Retain Command Center race evidence\n        if: always\(\)\n        uses: actions\/upload-artifact@v4\n        with:\n          name: command-center-race-evidence\n          path: \$\{\{ runner\.temp \}\}\/command-center-race\.jsonl\n          if-no-files-found: warn$/m);
  assert.doesNotMatch(go, /continue-on-error:|if: false/);
});

test("browser acceptance renders all viewports and verifies their retained evidence without conditional skips", () => {
  const browser = ciJobBlock(readCIWorkflow("command-center-browser.yml"), "rendered-viewports");
  assert.match(browser, /^    runs-on: ubuntu-latest\n    timeout-minutes: 15$/m);
  assert.match(browser, /^      - name: Render all three browser viewports \(integration layer\)\n        shell: bash\n        run: \|\n          set -euo pipefail\n          go test -json \.\/internal\/commandcenter\/browsertest -run '\^TestCommandCenterResponsivePanelsInBrowser\$' -count=1 -v \| tee "\$RUNNER_TEMP\/command-center-browser\.jsonl"\n          node web\/scripts\/check-command-center-browser-evidence\.mjs "\$RUNNER_TEMP\/command-center-browser\.jsonl"$/m);
  assert.match(browser, /^      - name: Retain browser test evidence\n        if: always\(\)\n        uses: actions\/upload-artifact@v4\n        with:\n          name: command-center-browser-evidence\n          path: \$\{\{ runner\.temp \}\}\/command-center-browser\.jsonl\n          if-no-files-found: warn$/m);
  assert.deepEqual([...browser.matchAll(/^\s+if:\s*(.+)$/gm)].map((match) => match[1]), ["always()"]);
  assert.doesNotMatch(browser, /continue-on-error:/);
});

test("SDK CI runs both language clients against the isolated Go loopback fixture", () => {
  const go = ciJobBlock(readCIWorkflow("sdk-conformance.yml"), "go-contract");
  assert.match(go, /^      - uses: actions\/setup-node@v4\n        with:\n          node-version: 22$/m);
  assert.match(go, /^      - uses: actions\/setup-python@v5\n        with:\n          python-version: "3\.12"$/m);
  assert.match(go, /^      - name: Verify both client SDKs against isolated loopback handlers\n        run: \|\n          go test \.\/sdk\/conformance\/runner -tags skipCi -count=1 -timeout 2m\n          go run \.\/sdk\/conformance\/runner$/m);
  assert.doesNotMatch(go, /continue-on-error:|if: false/);
});

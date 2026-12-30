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

test("browser evidence CLI accepts stdin without weakening the viewport gate", () => {
  const script = fileURLToPath(new URL("../scripts/check-command-center-browser-evidence.mjs", import.meta.url));
  const run = (input) => spawnSync(process.execPath, [script, "-"], {input, encoding: "utf8", timeout: 5000});
  const accepted = run(log(successfulEvents()));
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.match(accepted.stdout, /"viewports":\[390,768,1280\]/);
  const incomplete = successfulEvents().filter((e) => e.Test !== `${parent}/768px`);
  const rejected = run(log(incomplete));
  assert.equal(rejected.status, 1);
  assert.match(rejected.stderr, /768px/);
});

const releaseIntegrationPkg = "github.com/the-open-agent/openagent/tools/ccrelease-evidence";
const releaseIntegrationParent = "TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers";
// Independent of the validator's inventory: deleting or renaming a required
// subcase must not let the new CI gate pass vacuously.
const releaseIntegrationScenarios = ["complete", "race_missing_test", "browser_missing_viewport", "linux_isolation_missing_test", "incomplete_metadata"];
const integrationEvent = (Action, Test) => ({Action, Package: releaseIntegrationPkg, ...(Test ? {Test} : {})});
const loadIntegrationVerifier = async () => (await import("../scripts/check-command-center-release-integration-evidence.mjs")).verifyReleaseIntegrationEvidence;

function successfulIntegrationEvents() {
  return [integrationEvent("start"), integrationEvent("run", releaseIntegrationParent), ...releaseIntegrationScenarios.flatMap((scenario) => {
    const name = `${releaseIntegrationParent}/${scenario}`;
    return [integrationEvent("run", name), integrationEvent("output", name), integrationEvent("pass", name)];
  }), integrationEvent("pass", releaseIntegrationParent), integrationEvent("pass")];
}

test("release integration evidence requires the complete parent and five exact scenarios", async () => {
  const verify = await loadIntegrationVerifier();
  assert.deepEqual(verify(log([{Action: "build-output", ImportPath: "example.invalid/dependency"}, ...successfulIntegrationEvents()])), {
    package: releaseIntegrationPkg, test: releaseIntegrationParent, scenarios: releaseIntegrationScenarios,
  });
});

test("release integration evidence rejects missing, skipped and failed required results even with a green package", async () => {
  const verify = await loadIntegrationVerifier();
  const complete = successfulIntegrationEvents();
  for (const scenario of releaseIntegrationScenarios) {
    const name = `${releaseIntegrationParent}/${scenario}`;
    assert.throws(() => verify(log(complete.filter((e) => e.Test !== name))), new RegExp(scenario));
    for (const Action of ["skip", "fail"]) {
      const rejected = complete.map((e) => e.Test === name && e.Action === "pass" ? {...e, Action} : e);
      assert.throws(() => verify(log(rejected)), new RegExp(scenario));
    }
  }
  assert.throws(() => verify(log([integrationEvent("start"), integrationEvent("pass")])), /parent/);
  assert.throws(() => verify(log([integrationEvent("start"), integrationEvent("run", releaseIntegrationParent), integrationEvent("skip", releaseIntegrationParent), integrationEvent("pass")])), /skip/);
  assert.throws(() => verify(log([integrationEvent("start"), integrationEvent("skip")])), /package/);
});

test("release integration evidence rejects duplicate, out-of-order, foreign and truncated event streams", async () => {
  const verify = await loadIntegrationVerifier();
  const name = `${releaseIntegrationParent}/complete`;
  const complete = successfulIntegrationEvents();
  assert.throws(() => verify(log(complete.filter((e) => e.Test !== name || e.Action !== "run"))), /complete/);
  const duplicate = [...complete];
  duplicate.splice(4, 0, integrationEvent("pass", name));
  assert.throws(() => verify(log(duplicate)), /complete/);
  const reordered = [...complete];
  reordered.splice(2, 0, integrationEvent("pass", name));
  assert.throws(() => verify(log(reordered)), /complete/);
  assert.throws(() => verify(log(complete.slice(0, -1))), /package/);
  assert.throws(() => verify(log([...complete.slice(0, -1), integrationEvent("fail")])), /package/);
  assert.throws(() => verify(log(complete) + "not-json\n"), /JSON/);
  assert.throws(() => verify(log([...complete, {Action: "pass", Package: "example.invalid/unrelated"}])), /package/);
  assert.throws(() => verify(log([{Action: "build-fail", ImportPath: releaseIntegrationPkg}])), /build/);
});

test("release integration evidence CLI requires all five scenarios on stdin", () => {
  const script = fileURLToPath(new URL("../scripts/check-command-center-release-integration-evidence.mjs", import.meta.url));
  const run = (input) => spawnSync(process.execPath, [script, "-"], {input, encoding: "utf8", timeout: 5000});
  const accepted = run(log(successfulIntegrationEvents()));
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.match(accepted.stdout, /"scenarios":\["complete","race_missing_test","browser_missing_viewport","linux_isolation_missing_test","incomplete_metadata"\]/);
  const rejected = run(log(successfulIntegrationEvents().filter((e) => e.Test !== `${releaseIntegrationParent}/incomplete_metadata`)));
  assert.equal(rejected.status, 1);
  assert.match(rejected.stderr, /incomplete_metadata/);
  assert.equal(run(log([integrationEvent("start"), integrationEvent("pass")])).status, 1);
});

// GitHub's decoded job log adds a timestamp to every emitted JSON line.
// The browser job contains two separate, mandatory Go test streams.
const racePkg = "github.com/the-open-agent/openagent/internal/commandcenter";
const runnerTime = "2026-12-06T01:02:03.1234567Z";
const runnerLine = (value) => `${runnerTime} ${typeof value === "string" ? value : JSON.stringify(value)}`;
const runnerLog = (values) => values.map(runnerLine).join("\r\n") + "\r\n";
const loadRunnerProjector = async () => (await import("../scripts/project-command-center-runner-log.mjs")).projectRunnerLog;
const browserJobLog = (integration = successfulIntegrationEvents(), browser = successfulEvents()) => runnerLog([
  "##[group]Run release integration", ...integration, "Release evidence integration: synthetic summary",
  "##[group]Run browser acceptance", ...browser, "Browser acceptance: synthetic summary",
]);

test("runner log projection separates the two browser job streams and reuses their unchanged validators", async () => {
  const project = await loadRunnerProjector();
  const verifyIntegration = await loadIntegrationVerifier();
  const integration = successfulIntegrationEvents().map((e) => ({...e, Time: runnerTime, Output: "SYNTHETIC_CREDENTIAL"}));
  const browser = successfulEvents().map((e) => ({...e, Time: runnerTime, Output: "SYNTHETIC_CREDENTIAL"}));
  const raw = browserJobLog([{Action: "build-output", ImportPath: "example.invalid/dependency", Output: "SYNTHETIC_CREDENTIAL"}, ...integration], browser);
  const integrationProjection = project(raw, "release-integration");
  const browserProjection = project(raw, "browser");
  assert.deepEqual(verifyIntegration(integrationProjection).scenarios, releaseIntegrationScenarios);
  assert.deepEqual(verifyBrowserEvidence(browserProjection).viewports, sizes);
  assert.equal(integrationProjection, log(successfulIntegrationEvents()));
  assert.equal(browserProjection, log(successfulEvents()));
  assert.doesNotMatch(integrationProjection + browserProjection, /SYNTHETIC_CREDENTIAL|"Output"|"Time"/);
});

test("runner log projection retains only the canonical race skip explanation, not opaque output", async () => {
  const project = await loadRunnerProjector();
  const name = "TestLocalAdapterMemoryQuotaTerminatesRealProcess";
  const reason = "memory quota attachment is deterministic on Windows only; other platforms reject the declaration at registration";
  const values = [
    {Action: "start", Package: racePkg},
    {Action: "run", Package: racePkg, Test: name},
    {Action: "output", Package: racePkg, Test: name, Output: `private synthetic value: ${reason} another synthetic value`},
    {Action: "skip", Package: racePkg, Test: name},
    {Action: "output", Package: racePkg, Output: "SYNTHETIC_CREDENTIAL"},
    {Action: "pass", Package: racePkg},
  ];
  const expected = values.map(({Action, Package, Test}) => ({Action, Package, ...(Test ? {Test} : {})}));
  expected[2].Output = reason;
  assert.equal(project(runnerLog(values), "race"), log(expected));
  const unexplained = values.map((e) => e.Action === "output" ? {...e, Output: "unrelated"} : e);
  assert.doesNotMatch(project(runnerLog(unexplained), "race"), /"Output"/);
});

test("runner log projection rejects malformed, interrupted, repeated, reordered or foreign Go streams", async () => {
  const project = await loadRunnerProjector();
  const integration = successfulIntegrationEvents();
  const browser = successfulEvents();
  const damaged = [
    browserJobLog(integration, [browser[0], '{"Action":"run",', ...browser.slice(1)]),
    browserJobLog(integration, [browser[0], "unstructured interruption", ...browser.slice(1)]),
    browserJobLog(integration, browser.slice(0, -1)),
    browserJobLog(integration, [...browser, ...browser]),
    browserJobLog(browser, integration),
    browserJobLog([], browser),
    browserJobLog(integration, [...browser, {Action: "fail", Package: pkg}]),
    browserJobLog(integration, [...browser, {Action: "start", Package: "example.invalid/unrelated"}]),
    browserJobLog([{Action: "build-fail", ImportPath: releaseIntegrationPkg}, ...integration], browser),
    browserJobLog(integration, [{Action: "start", Package: pkg, Test: 123}, ...browser.slice(1)]),
    browserJobLog(integration, browser) + '{"Action":"pass","Package":"' + pkg + '"}\n',
  ];
  for (const input of damaged) {
    assert.throws(() => project(input, "browser"), /runner log/i);
  }
  assert.throws(() => project(browserJobLog(), "unknown"), /runner log/i);
  assert.throws(() => project("", "race"), /runner log/i);
});

test("runner log projection never converts a missing or skipped result into acceptance", async () => {
  const project = await loadRunnerProjector();
  const verifyIntegration = await loadIntegrationVerifier();
  const browser = successfulEvents().filter((e) => e.Test !== `${parent}/768px`);
  assert.throws(() => verifyBrowserEvidence(project(browserJobLog(successfulIntegrationEvents(), browser), "browser")), /768px/);
  const integration = successfulIntegrationEvents().map((e) => e.Test === `${releaseIntegrationParent}/incomplete_metadata` && e.Action === "pass" ? {...e, Action: "skip"} : e);
  assert.throws(() => verifyIntegration(project(browserJobLog(integration), "release-integration")), /skip/);
});

test("runner log projection CLI emits only JSONL and no partial output on failure", () => {
  const script = fileURLToPath(new URL("../scripts/project-command-center-runner-log.mjs", import.meta.url));
  const run = (input) => spawnSync(process.execPath, [script, "browser", "-"], {input, encoding: "utf8", timeout: 5000});
  const accepted = run(browserJobLog());
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.equal(accepted.stdout, log(successfulEvents()));
  const rejected = run(browserJobLog(successfulIntegrationEvents(), successfulEvents().slice(0, -1)));
  assert.equal(rejected.status, 1);
  assert.equal(rejected.stdout, "");
  assert.match(rejected.stderr, /runner log/i);
});

for (const file of ["sdk-conformance.yml", "command-center-browser.yml", "command-center-linux-isolation.yml"]) {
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

test("dependency-audit validates every target branch push and PR regardless of changed paths", () => {
  const triggers = readCIWorkflow("dependency-audit.yml").match(/^on:\n([\s\S]*?)(?=^[\w-]+:)/m)?.[1];
  assert.ok(triggers, "dependency audit must define its triggers");
  const configured = triggers.split("\n").filter((line) => line.trim() && !line.trim().startsWith("#"));
  assert.deepEqual(configured, [
    "  push:", "    branches:", "      - master", "      - main",
    "  pull_request:", "  schedule:", '    - cron: "17 3 * * 1"', "  workflow_dispatch:",
  ], "keep both target branches, all PRs, the weekly scan and manual recovery without path filters");
});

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
    ["command-center-linux-isolation.yml", ["linux-isolation"]],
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

test("CI validation jobs enable check-latest on setup-go for Go 1.26 patch updates", () => {
  for (const file of ["build.yml", "sdk-conformance.yml", "command-center-browser.yml", "dependency-audit.yml", "command-center-linux-isolation.yml"]) {
    const workflow = readCIWorkflow(file);
    const setupBlocks = [...workflow.matchAll(/uses: actions\/setup-go@[^\n]+\n        with:\n((?:          [^\n]+\n)+)/g)];
    assert.ok(setupBlocks.length >= 1, `${file}: expected at least one setup-go step`);
    for (const [, withBlock] of setupBlocks) {
      assert.match(withBlock, /^          check-latest: true$/m, `${file}: setup-go must set check-latest: true`);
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

test("browser CI requires fresh release archive integration evidence before rendering", () => {
  const browser = ciJobBlock(readCIWorkflow("command-center-browser.yml"), "rendered-viewports");
  assert.match(browser, /^      - name: Verify fail-closed acceptance evidence parser\n        shell: bash\n        timeout-minutes: 5\n        run: \|\n          set -euo pipefail\n          node --test web\/tests\/command-center-browser-evidence\.test\.mjs\n          go test -json \.\/tools\/ccrelease-evidence -run '\^TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers\$' -count=1 -v -timeout 4m \| tee "\$RUNNER_TEMP\/command-center-release-integration\.jsonl"\n          node web\/scripts\/check-command-center-release-integration-evidence\.mjs "\$RUNNER_TEMP\/command-center-release-integration\.jsonl"\n      - name: Render all three browser viewports \(integration layer\)$/m);
  assert.doesNotMatch(browser, /continue-on-error:|if: false/);
});

test("SDK CI runs both language clients against the isolated Go loopback fixture", () => {
  const go = ciJobBlock(readCIWorkflow("sdk-conformance.yml"), "go-contract");
  assert.match(go, /^      - uses: actions\/setup-node@v4\n        with:\n          node-version: 22$/m);
  assert.match(go, /^      - uses: actions\/setup-python@v5\n        with:\n          python-version: "3\.12"$/m);
  assert.match(go, /^      - name: Verify both client SDKs against isolated loopback handlers\n        run: \|\n          go test \.\/sdk\/conformance\/runner -tags skipCi -count=1 -timeout 2m\n          go run \.\/sdk\/conformance\/runner$/m);
  assert.match(go, /^      - name: Verify surface clients and desktop host against isolated loopback handlers\n        shell: bash\n        run: \|\n          set -euo pipefail\n          browser="\$\(command -v google-chrome \|\| command -v google-chrome-stable \|\| command -v chromium \|\| command -v chromium-browser \|\| true\)"\n          if \[\[ -z "\$browser" \|\| ! -x "\$browser" \]\]; then\n            echo '::error::Desktop rendered accessibility verification requires an installed Chromium-family browser\.'\n            exit 1\n          fi\n          "\$browser" --version\n          export CHROME_PATH="\$browser"\n          node --test web\/tests\/command-center-browser-evidence\.test\.mjs\n          go test \.\/clients\/conformance -tags skipCi -count=1 -timeout 2m\n          go test \.\/clients\/conformance -count=1 -timeout 2m\n          go test \.\/cmd\/cc-desktop -tags skipCi -count=1 -timeout 2m\n          go test -json \.\/cmd\/cc-desktop -count=1 -v -timeout 3m \| tee "\$RUNNER_TEMP\/cc-desktop-evidence\.jsonl"\n          node web\/scripts\/check-desktop-browser-evidence\.mjs "\$RUNNER_TEMP\/cc-desktop-evidence\.jsonl"$/m);
  const ts = ciJobBlock(readCIWorkflow("sdk-conformance.yml"), "typescript");
  assert.match(ts, /^      - name: Run shared, desktop and mobile surface client tests and type check\n        run: \|\n          for dir in clients\/shared clients\/desktop clients\/mobile; do\n            npm --prefix "\$dir" test\n            npx --yes --package typescript@5\.7\.2 -c "npm --prefix \$dir run typecheck"\n          done$/m);
  assert.doesNotMatch(go, /continue-on-error:|if: false/);
});

const releaseCheckout = "Run actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1";
const releaseSHA = "a".repeat(64);
const releaseRepo = {id: 17, full_name: "synthetic-owner/synthetic-repo"};
const releaseJobSteps = {
  build: {
    "Running Go tests": ["Verify Beego compensating controls", "Tests", "Command Center concurrency tests", "Retain Command Center race evidence"],
    "Windows smoke": ["CI subset on Windows", "Vet Windows-only unsafe code"],
    "Front-end": ["Run yarn install", "Run yarn typecheck && yarn lint", "Run yarn test:command-center", "Build frontend"],
    "Back-end": ["Build"],
    "Go-Linter": ["Sync vendor tree", "golangci-lint"],
  },
  sdk: {
    typescript: ["Run unit tests and type check", "Run shared, desktop and mobile surface client tests and type check"],
    python: ["Set up minimum supported Python", "Run minimum version unit tests", "Run unit tests", "Prepare declared wheel build backend", "Verify offline wheel installation"],
    "go-contract": ["Build the governed surfaces the SDKs call", "Verify Go Adapter SDK external module consumption", "Verify both client SDKs against isolated loopback handlers", "Verify surface clients and desktop host against isolated loopback handlers"],
  },
  browser: {
    "rendered-viewports": ["Require an installed Chromium-family browser", "Install locked frontend dependencies", "Verify fail-closed acceptance evidence parser", "Render all three browser viewports (integration layer)", "Retain browser test evidence"],
  },
  audit: {
    "License matrix and vulnerability gate": ["Verify Beego compensating controls", "Verify generated license matrix is current", "Run govulncheck", "Enforce vulnerability allowlist", "Upload scan output"],
  },
  linux: {
    "linux-isolation": ["Verify Docker daemon and sshd availability", "Run real Linux Docker and OpenSSH isolation tests", "Retain Linux isolation test evidence"],
  },
};

function syntheticReleaseMetadata(sha = releaseSHA) {
  const candidate = {repository: releaseRepo.full_name, branch: "main", sha};
  const completed = {status: "completed", conclusion: "success"};
  const definitions = [
    ["build", 101, "Build", "build.yml", "command-center-race-evidence"],
    ["sdk", 102, "sdk-conformance", "sdk-conformance.yml"],
    ["browser", 103, "Command Center browser acceptance", "command-center-browser.yml", "command-center-browser-evidence"],
    ["audit", 104, "dependency-audit", "dependency-audit.yml"],
    ["linux", 105, "Command Center Linux isolation", "command-center-linux-isolation.yml", "command-center-linux-isolation-evidence"],
  ];
  const workflows = definitions.map(([key, id, name, file, artifactName]) => {
    const run = {id, name, path: `.github/workflows/${file}`, head_sha: sha, head_branch: candidate.branch,
      repository: {...releaseRepo}, head_repository: {...releaseRepo}, event: "push", run_attempt: 2, ...completed};
    const identity = {run_id: id, run_attempt: 2, head_sha: sha, head_branch: candidate.branch, workflow_name: name};
    const jobs = Object.entries(releaseJobSteps[key]).map(([jobName, steps], index) => ({
      id: id * 100 + index + 1, name: jobName, ...identity, ...completed,
      steps: [releaseCheckout, ...steps].map((step) => ({name: step, ...completed})),
    }));
    // The upstream-only publishing jobs are legitimately skipped on main.
    if (key === "build") {
      jobs.push({id: id * 100 + 99, name: "GitHub Release", ...identity, status: "completed", conclusion: "skipped", steps: []});
      jobs.push({id: id * 100 + 98, name: "Docker Release", ...identity, status: "completed", conclusion: "skipped", steps: []});
    }
    const entry = {run, jobs: {total_count: jobs.length, jobs}};
    if (artifactName) {
      entry.artifacts = {total_count: 1, artifacts: [{
        id: id * 1000, name: artifactName, expired: false, size_in_bytes: 42,
        digest: `sha256:${"b".repeat(64)}`, workflow_run: {id, repository_id: releaseRepo.id, head_repository_id: releaseRepo.id, head_branch: candidate.branch, head_sha: sha},
      }]};
    }
    return entry;
  });
  return {candidate, workflows: [workflows[2], workflows[0], workflows[4], workflows[1], workflows[3]]};
}

const releaseEntry = (manifest, name) => manifest.workflows.find((entry) => entry.run.path === `.github/workflows/${name}.yml`);
const releaseJob = (manifest, file, name) => releaseEntry(manifest, file).jobs.jobs.find((job) => job.name === name);
const releaseStep = (manifest, file, job, name) => releaseJob(manifest, file, job).steps.find((step) => step.name === name);
const releaseArtifact = (manifest, file) => releaseEntry(manifest, file).artifacts.artifacts[0];
const loadReleaseVerifier = async () => (await import("../scripts/check-command-center-release-metadata.mjs")).verifyReleaseMetadata;

test("release metadata matches all five workflows on a full SHA without asserting artifact contents", async () => {
  const verify = await loadReleaseVerifier();
  for (const sha of [releaseSHA, "a".repeat(40)]) {
    const manifest = syntheticReleaseMetadata(sha);
    releaseEntry(manifest, "sdk-conformance").run.event = "workflow_dispatch";
    releaseEntry(manifest, "dependency-audit").run.event = "workflow_dispatch";
    releaseEntry(manifest, "command-center-linux-isolation").run.event = "workflow_dispatch";
    const report = verify(manifest);
    assert.equal(report.schema, "openagent.release-metadata/v3");
    assert.equal(report.metadata_consistent, true);
    assert.equal(report.artifact_contents_verified, false);
    assert.deepEqual(report.candidate, manifest.candidate);
    assert.deepEqual(report.workflows.map((entry) => [entry.workflow, entry.run_id, entry.run_attempt, entry.required_jobs.length]), [
      ["build", 101, 2, 5], ["sdk-conformance", 102, 2, 3], ["command-center-browser", 103, 2, 1], ["dependency-audit", 104, 2, 1], ["command-center-linux-isolation", 105, 2, 1],
    ]);
    assert.deepEqual(report.artifacts.map((entry) => [entry.name, entry.id, entry.run_id, entry.digest]), [
      ["command-center-race-evidence", 101000, 101, `sha256:${"b".repeat(64)}`],
      ["command-center-browser-evidence", 103000, 103, `sha256:${"b".repeat(64)}`],
      ["command-center-linux-isolation-evidence", 105000, 105, `sha256:${"b".repeat(64)}`],
    ]);
  }
});

test("release metadata rejects absent, unsuccessful or unrelated dependency-audit evidence", async () => {
  const verify = await loadReleaseVerifier();
  const audit = (m) => releaseEntry(m, "dependency-audit");
  const job = (m) => releaseJob(m, "dependency-audit", "License matrix and vulnerability gate");
  for (const mutate of [
    (m) => {m.workflows = m.workflows.filter((entry) => entry !== audit(m));},
    (m) => {audit(m).run.head_sha = "c".repeat(64);},
    (m) => {audit(m).run.event = "schedule";},
    (m) => {audit(m).run.conclusion = "failure";},
    (m) => {job(m).conclusion = "skipped";},
    (m) => {job(m).run_attempt = 1;},
    (m) => {audit(m).jobs.total_count++;},
    (m) => {job(m).steps = job(m).steps.filter((step) => step.name !== "Verify generated license matrix is current");},
    (m) => {job(m).steps.find((step) => step.name === "Enforce vulnerability allowlist").conclusion = "skipped";},
  ]) {
    const manifest = syntheticReleaseMetadata(); mutate(manifest);
    assert.throws(() => verify(manifest), /workflow|dependency-audit|job|step/i);
  }
});

test("release metadata rejects short or mixed SHAs, PR merges, foreign repositories and duplicate workflows", async () => {
  const verify = await loadReleaseVerifier();
  for (const mutate of [
    (m) => {m.candidate.sha = "a".repeat(8);},
    (m) => {releaseEntry(m, "command-center-browser").run.head_sha = "b".repeat(64);},
    (m) => {releaseEntry(m, "sdk-conformance").run.head_branch = "feature";},
    (m) => {releaseEntry(m, "sdk-conformance").run.event = "pull_request";},
    (m) => {releaseEntry(m, "build").run.event = "workflow_dispatch";},
    (m) => {releaseEntry(m, "build").run.head_repository.full_name = "other/repo";},
    (m) => {releaseEntry(m, "command-center-browser").run.repository.id = 18;},
    (m) => {m.workflows[0] = structuredClone(m.workflows[1]);},
    (m) => {m.workflows.pop();},
  ]) {
    const manifest = syntheticReleaseMetadata(); mutate(manifest);
    assert.throws(() => verify(manifest), /candidate|workflow|repository|SHA|event|branch/i);
  }
});

test("release metadata rejects pending, skipped, missing or cross-attempt job evidence", async () => {
  const verify = await loadReleaseVerifier();
  for (const mutate of [
    (m) => {releaseEntry(m, "build").run.status = "in_progress";},
    (m) => {releaseEntry(m, "build").run.conclusion = "failure";},
    (m) => {releaseJob(m, "build", "Go-Linter").conclusion = "skipped";},
    (m) => {releaseJob(m, "build", "Running Go tests").status = "in_progress";},
    (m) => {releaseJob(m, "sdk-conformance", "python").run_attempt = 1;},
    (m) => {releaseJob(m, "sdk-conformance", "python").run_id = 101;},
    (m) => {releaseJob(m, "command-center-browser", "rendered-viewports").head_sha = "e".repeat(64);},
    (m) => {releaseEntry(m, "build").jobs.total_count++;},
    (m) => {const jobs = releaseEntry(m, "sdk-conformance").jobs; jobs.jobs.pop(); jobs.total_count--;},
    (m) => {const jobs = releaseEntry(m, "build").jobs; jobs.jobs.push(structuredClone(jobs.jobs[0])); jobs.total_count++;},
  ]) {
    const manifest = syntheticReleaseMetadata(); mutate(manifest);
    assert.throws(() => verify(manifest), /workflow|job|attempt|run|SHA/i);
  }
});

test("release metadata requires successful checkout, race, wheel, loopback and rendered-viewport steps", async () => {
  const verify = await loadReleaseVerifier();
  for (const [file, job, step] of [
    ["build", "Running Go tests", releaseCheckout],
    ["build", "Running Go tests", "Command Center concurrency tests"],
    ["build", "Front-end", "Run yarn test:command-center"],
    ["sdk-conformance", "python", "Run minimum version unit tests"],
    ["sdk-conformance", "python", "Verify offline wheel installation"],
    ["sdk-conformance", "typescript", "Run shared, desktop and mobile surface client tests and type check"],
    ["sdk-conformance", "go-contract", "Verify both client SDKs against isolated loopback handlers"],
    ["sdk-conformance", "go-contract", "Verify surface clients and desktop host against isolated loopback handlers"],
    ["command-center-browser", "rendered-viewports", "Render all three browser viewports (integration layer)"],
    ["command-center-browser", "rendered-viewports", "Retain browser test evidence"],
    ["dependency-audit", "License matrix and vulnerability gate", "Verify Beego compensating controls"],
    ["dependency-audit", "License matrix and vulnerability gate", "Verify generated license matrix is current"],
    ["dependency-audit", "License matrix and vulnerability gate", "Run govulncheck"],
    ["dependency-audit", "License matrix and vulnerability gate", "Enforce vulnerability allowlist"],
    ["dependency-audit", "License matrix and vulnerability gate", "Upload scan output"],
    ["command-center-linux-isolation", "linux-isolation", "Verify Docker daemon and sshd availability"],
    ["command-center-linux-isolation", "linux-isolation", "Run real Linux Docker and OpenSSH isolation tests"],
    ["command-center-linux-isolation", "linux-isolation", "Retain Linux isolation test evidence"],
  ]) {
    const skipped = syntheticReleaseMetadata();
    releaseStep(skipped, file, job, step).conclusion = "skipped";
    assert.throws(() => verify(skipped), /step/i);
    const missing = syntheticReleaseMetadata();
    const record = releaseJob(missing, file, job);
    record.steps = record.steps.filter((entry) => entry.name !== step);
    assert.throws(() => verify(missing), /step/i);
  }
  const embedded = syntheticReleaseMetadata();
  releaseStep(embedded, "build", "Front-end", "Build frontend").name = "Build embedded frontend";
  assert.equal(verify(embedded).metadata_consistent, true);
});

test("release metadata requires unique live artifacts tied to the same run, repository and full SHA", async () => {
  const verify = await loadReleaseVerifier();
  for (const file of ["build", "command-center-browser", "command-center-linux-isolation"]) {
    for (const mutate of [
      (m) => {releaseEntry(m, file).artifacts = {total_count: 0, artifacts: []};},
      (m) => {releaseArtifact(m, file).expired = true;},
      (m) => {releaseArtifact(m, file).size_in_bytes = 0;},
      (m) => {releaseArtifact(m, file).digest = "sha256:short";},
      (m) => {releaseArtifact(m, file).workflow_run.id = 999;},
      (m) => {releaseArtifact(m, file).workflow_run.head_sha = "c".repeat(64);},
      (m) => {releaseArtifact(m, file).workflow_run.head_repository_id = 999;},
      (m) => {const page = releaseEntry(m, file).artifacts; page.artifacts.push(structuredClone(page.artifacts[0])); page.total_count++;},
      (m) => {releaseEntry(m, file).artifacts.total_count++;},
    ]) {
      const manifest = syntheticReleaseMetadata(); mutate(manifest);
      assert.throws(() => verify(manifest), /artifact/i);
    }
  }
});

test("release metadata CLI accepts a synthetic manifest and fails closed on incomplete input", () => {
  const script = fileURLToPath(new URL("../scripts/check-command-center-release-metadata.mjs", import.meta.url));
  const run = (input) => spawnSync(process.execPath, [script, "-"], {input, encoding: "utf8", timeout: 5000});
  const accepted = run(JSON.stringify(syntheticReleaseMetadata()));
  assert.equal(accepted.status, 0, accepted.stderr);
  assert.equal(JSON.parse(accepted.stdout).artifact_contents_verified, false);
  const rejected = run(JSON.stringify({candidate: syntheticReleaseMetadata().candidate, workflows: []}));
  assert.equal(rejected.status, 1);
  assert.match(rejected.stderr, /workflow/i);
  assert.equal(run("not-json").status, 1);
});

test("release metadata --artifacts-dir verifies matching archive byte lengths and SHA-256 digests and fails closed on mismatch", async () => {
  const {createHash} = await import("node:crypto");
  const script = fileURLToPath(new URL("../scripts/check-command-center-release-metadata.mjs", import.meta.url));
  const tempDir = mkdtempSync(join(tmpdir(), "cc-release-archives-"));
  try {
    const raceZip = Buffer.from("synthetic-race-archive-payload");
    const browserZip = Buffer.from("synthetic-browser-archive-payload");
    const linuxZip = Buffer.from("synthetic-linux-isolation-archive-payload");
    writeFileSync(join(tempDir, "command-center-race-evidence.zip"), raceZip);
    writeFileSync(join(tempDir, "command-center-browser-evidence.zip"), browserZip);
    writeFileSync(join(tempDir, "command-center-linux-isolation-evidence.zip"), linuxZip);

    const manifest = syntheticReleaseMetadata();
    const raceArtifact = releaseArtifact(manifest, "build");
    raceArtifact.size_in_bytes = raceZip.byteLength;
    raceArtifact.digest = `sha256:${createHash("sha256").update(raceZip).digest("hex")}`;
    const browserArtifact = releaseArtifact(manifest, "command-center-browser");
    browserArtifact.size_in_bytes = browserZip.byteLength;
    browserArtifact.digest = `sha256:${createHash("sha256").update(browserZip).digest("hex")}`;
    const linuxArtifact = releaseArtifact(manifest, "command-center-linux-isolation");
    linuxArtifact.size_in_bytes = linuxZip.byteLength;
    linuxArtifact.digest = `sha256:${createHash("sha256").update(linuxZip).digest("hex")}`;

    const verified = spawnSync(
      process.execPath,
      [script, "-", "--artifacts-dir", tempDir],
      {input: JSON.stringify(manifest), encoding: "utf8", timeout: 5000},
    );
    assert.equal(verified.status, 0, verified.stderr);
    const report = JSON.parse(verified.stdout);
    assert.equal(report.schema, "openagent.release-metadata/v3");
    assert.equal(report.metadata_consistent, true);
    assert.equal(report.artifact_contents_verified, true);
    assert.deepEqual(report.artifacts.map((entry) => entry.verified_from_file), [true, true, true]);

    // Corrupting one byte must fail closed with non-zero exit status.
    writeFileSync(join(tempDir, "command-center-browser-evidence.zip"), Buffer.from("tampered-browser-archive-payload"));
    const tampered = spawnSync(
      process.execPath,
      [script, "-", "--artifacts-dir", tempDir],
      {input: JSON.stringify(manifest), encoding: "utf8", timeout: 5000},
    );
    assert.equal(tampered.status, 1);
    assert.match(tampered.stderr, /digest|size/i);

    // Missing archive file must fail closed when --artifacts-dir is supplied.
    rmSync(join(tempDir, "command-center-race-evidence.zip"));
    const missing = spawnSync(
      process.execPath,
      [script, "-", "--artifacts-dir", tempDir],
      {input: JSON.stringify(manifest), encoding: "utf8", timeout: 5000},
    );
    assert.equal(missing.status, 1);
  } finally {
    rmSync(tempDir, {recursive: true, force: true});
  }
});

const linuxIsolationPkg = "github.com/the-open-agent/openagent/internal/commandcenter/isolationtest";
const linuxIsolationTests = [
  "TestRealDockerContainerIsolationAndCancellation",
  "TestRealOpenSSHUserCertAndProcessGroupCancellation",
];
const linuxOSUserTests = ["TestRealLinuxOSUserIsolationAndCancellation"];
const linuxEvent = (Action, Test, Output) => ({Action, Package: linuxIsolationPkg, ...(Test ? {Test} : {}), ...(Output ? {Output} : {})});
const linuxSuiteEvents = (tests, skipName) => [
  linuxEvent("start"),
  ...tests.flatMap((name) => [
    linuxEvent("run", name),
    linuxEvent("output", name, "SYNTHETIC_CREDENTIAL"),
    linuxEvent(skipName === name ? "skip" : "pass", name),
  ]),
  linuxEvent("pass"),
];
const loadLinuxIsolationVerifier = async () => (await import("../scripts/check-command-center-linux-isolation-evidence.mjs")).verifyLinuxIsolationEvidence;

test("linux isolation evidence requires all three tests across both sequential streams", async () => {
  const verify = await loadLinuxIsolationVerifier();
  const iso = log(linuxSuiteEvents(linuxIsolationTests));
  const osuser = log(linuxSuiteEvents(linuxOSUserTests));
  assert.deepEqual(verify(iso, osuser), {
    package: linuxIsolationPkg,
    tests: [...linuxIsolationTests, ...linuxOSUserTests],
  });
  assert.throws(() => verify(log(linuxSuiteEvents(linuxIsolationTests.slice(0, 1))), osuser), /OpenSSH/);
  assert.throws(() => verify(log(linuxSuiteEvents(linuxIsolationTests, linuxIsolationTests[0])), osuser), /skip/);
  assert.throws(() => verify(iso, log(linuxSuiteEvents(linuxOSUserTests, linuxOSUserTests[0]))), /skip/);
  assert.throws(() => verify(iso, log([{Action: "start", Package: "example.invalid/other"}, {Action: "pass", Package: "example.invalid/other"}])), /package/);
  assert.throws(() => verify("", osuser), /missing/);
});

test("linux isolation evidence CLI supports file arguments and --stdin-json", () => {
  const script = fileURLToPath(new URL("../scripts/check-command-center-linux-isolation-evidence.mjs", import.meta.url));
  const iso = log(linuxSuiteEvents(linuxIsolationTests));
  const osuser = log(linuxSuiteEvents(linuxOSUserTests));
  const stdinOK = spawnSync(process.execPath, [script, "--stdin-json"], {
    input: JSON.stringify({isolation: iso, osuser}), encoding: "utf8", timeout: 5000,
  });
  assert.equal(stdinOK.status, 0, stdinOK.stderr);
  assert.match(stdinOK.stdout, /TestRealLinuxOSUserIsolationAndCancellation/);
  const stdinBad = spawnSync(process.execPath, [script, "--stdin-json"], {
    input: JSON.stringify({isolation: iso, osuser: ""}), encoding: "utf8", timeout: 5000,
  });
  assert.equal(stdinBad.status, 1);

  const tempDir = mkdtempSync(join(tmpdir(), "cc-linux-iso-"));
  try {
    const isoPath = join(tempDir, "iso.jsonl");
    const osuserPath = join(tempDir, "osuser.jsonl");
    writeFileSync(isoPath, iso);
    writeFileSync(osuserPath, osuser);
    const fileOK = spawnSync(process.execPath, [script, isoPath, osuserPath], {encoding: "utf8", timeout: 5000});
    assert.equal(fileOK.status, 0, fileOK.stderr);
    assert.match(fileOK.stdout, /TestRealDockerContainerIsolationAndCancellation/);
  } finally {
    rmSync(tempDir, {recursive: true, force: true});
  }
});

test("runner log projection separates both sequential linux isolation streams and strips output", async () => {
  const project = await loadRunnerProjector();
  const verify = await loadLinuxIsolationVerifier();
  const raw = runnerLog([
    "##[group]Run linux isolation",
    ...linuxSuiteEvents(linuxIsolationTests),
    ...linuxSuiteEvents(linuxOSUserTests),
    "Linux isolation passed",
  ]);
  const isoProj = project(raw, "linux-isolation");
  const osuserProj = project(raw, "linux-osuser-isolation");
  assert.deepEqual(verify(isoProj, osuserProj).tests, [...linuxIsolationTests, ...linuxOSUserTests]);
  assert.doesNotMatch(isoProj + osuserProj, /SYNTHETIC_CREDENTIAL|"Output"/);
  assert.throws(() => project(runnerLog(linuxSuiteEvents(linuxIsolationTests)), "linux-isolation"), /runner log/i);
});

const desktopPkg = "github.com/the-open-agent/openagent/cmd/cc-desktop";
const desktopBrowserParent = "TestDesktopWorkbenchRenderedAndAccessibilityInBrowser";
const desktopBrowserSubtests = [
  "three_pane_landmarks_and_accessible_names",
  "skip_link_and_pane_toggle_shortcuts",
  "center_modes_and_split_ratios",
  "aria_tabs_and_verified_artifact_preview",
  "modal_focus_trap_and_escape_restore",
  "responsive_900px_vertical_stack",
];
const desktopRequiredTopLevel = [
  "TestDesktopCompanionEndToEndAgainstCommandCenterLoopback",
  "TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback",
  "TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation",
  "TestCrossPlatformKeyringAdaptersAndFallback",
  "TestDesktopSingleInstanceReuseDeepLinkAndShutdown",
  "TestDesktopInstallUninstallAndReproducibleReleasePackaging",
  "TestDesktopJSContextIsolationAndRaceRegression",
];
const desktopEvent = (Action, Test) => ({Action, Package: desktopPkg, ...(Test ? {Test} : {})});
const loadDesktopBrowserVerifier = async () => (await import("../scripts/check-desktop-browser-evidence.mjs")).verifyDesktopBrowserEvidence;

function successfulDesktopEvents() {
  return [
    {Action: "build-output", ImportPath: "example.invalid/dependency"},
    desktopEvent("start"),
    desktopEvent("run", desktopBrowserParent),
    ...desktopBrowserSubtests.flatMap((name) => {
      const child = `${desktopBrowserParent}/${name}`;
      return [desktopEvent("run", child), desktopEvent("output", child), desktopEvent("pass", child)];
    }),
    desktopEvent("pass", desktopBrowserParent),
    ...desktopRequiredTopLevel.flatMap((name) => [desktopEvent("run", name), desktopEvent("pass", name)]),
    desktopEvent("run", "TestDesktopExtraHelper"),
    desktopEvent("pass", "TestDesktopExtraHelper"),
    desktopEvent("pass"),
  ];
}

test("desktop browser evidence requires zero skips, all 6 browser subtests, and required desktop host tests", async () => {
  const verify = await loadDesktopBrowserVerifier();
  const report = verify(log(successfulDesktopEvents()));
  assert.equal(report.package, desktopPkg);
  assert.equal(report.test, desktopBrowserParent);
  assert.deepEqual(report.subtests, desktopBrowserSubtests);
  assert.equal(report.required_passed, 1 + desktopBrowserSubtests.length + desktopRequiredTopLevel.length);
  assert.equal(report.passed, report.required_passed + 1);
});

test("desktop browser evidence fails closed on missing tests, any skip, failures, and malformed streams", async () => {
  const verify = await loadDesktopBrowserVerifier();
  const base = successfulDesktopEvents();
  const missingSubtest = base.filter((e) => e.Test !== `${desktopBrowserParent}/modal_focus_trap_and_escape_restore`);
  assert.throws(() => verify(log(missingSubtest)), /modal_focus_trap_and_escape_restore/);

  const missingHost = base.filter((e) => e.Test !== "TestDesktopJSContextIsolationAndRaceRegression");
  assert.throws(() => verify(log(missingHost)), /TestDesktopJSContextIsolationAndRaceRegression/);

  const skippedParent = base.map((e) => e.Test === desktopBrowserParent && e.Action === "pass" ? {...e, Action: "skip"} : e);
  assert.throws(() => verify(log(skippedParent)), /skip/);

  const skippedSubtest = base.map((e) => e.Test === `${desktopBrowserParent}/responsive_900px_vertical_stack` && e.Action === "pass" ? {...e, Action: "skip"} : e);
  assert.throws(() => verify(log(skippedSubtest)), /skip/);

  const skippedExtra = base.map((e) => e.Test === "TestDesktopExtraHelper" && e.Action === "pass" ? {...e, Action: "skip"} : e);
  assert.throws(() => verify(log(skippedExtra)), /skip/);

  const failedHost = base.map((e) => e.Test === "TestCrossPlatformKeyringAdaptersAndFallback" && e.Action === "pass" ? {...e, Action: "fail"} : e);
  assert.throws(() => verify(log(failedHost)), /fail/);

  assert.throws(() => verify(log(base.slice(0, -1))), /package pass/);
  assert.throws(() => verify(log(base) + "not-json\n"), /JSON/);
  assert.throws(() => verify(log([...base, {Action: "pass", Package: "example.invalid/foreign"}])), /package/);
  assert.throws(() => verify(log([{Action: "build-fail", ImportPath: desktopPkg}])), /build/);
  const dup = [...base];
  dup.splice(4, 0, desktopEvent("pass", `${desktopBrowserParent}/${desktopBrowserSubtests[0]}`));
  assert.throws(() => verify(log(dup)), /out-of-order|duplicate/);
});

test("desktop browser evidence CLI accepts stdin/file and exits nonzero on skipped test", () => {
  const script = fileURLToPath(new URL("../scripts/check-desktop-browser-evidence.mjs", import.meta.url));
  const stdinOK = spawnSync(process.execPath, [script, "-"], {input: log(successfulDesktopEvents()), encoding: "utf8", timeout: 5000});
  assert.equal(stdinOK.status, 0, stdinOK.stderr);
  assert.match(stdinOK.stdout, /Desktop browser acceptance:/);

  const skipped = successfulDesktopEvents().map((e) => e.Test === desktopBrowserParent && e.Action === "pass" ? {...e, Action: "skip"} : e);
  const stdinBad = spawnSync(process.execPath, [script, "-"], {input: log(skipped), encoding: "utf8", timeout: 5000});
  assert.equal(stdinBad.status, 1);
  assert.match(stdinBad.stderr, /skip/);

  const tempDir = mkdtempSync(join(tmpdir(), "cc-desktop-evidence-"));
  try {
    const file = join(tempDir, "desktop.jsonl");
    writeFileSync(file, log(successfulDesktopEvents()));
    const fileOK = spawnSync(process.execPath, [script, file], {encoding: "utf8", timeout: 5000});
    assert.equal(fileOK.status, 0, fileOK.stderr);
    assert.match(fileOK.stdout, /"required_passed":14/);
  } finally {
    rmSync(tempDir, {recursive: true, force: true});
  }
});

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {dirname, join, resolve} from "node:path";
import {fileURLToPath} from "node:url";
import test from "node:test";

const packageDir = fileURLToPath(new URL("../", import.meta.url));
const repoDir = resolve(packageDir, "../..");
const manifest = JSON.parse(readFileSync(join(packageDir, "package.json"), "utf8"));

function runNpm(args, cwd, cache) {
  assert.ok(process.env.npm_execpath, "run this test with npm run test:package");
  return execFileSync(process.execPath, [process.env.npm_execpath, "--cache", cache, "--offline", ...args], {
    cwd, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout: 60_000,
  });
}

test("npm tarball installs offline and supports native ESM and TypeScript consumers", (t) => {
  const tempRoot = resolve(tmpdir());
  const temp = mkdtempSync(join(tempRoot, "cc-sdk-package-"));
  t.after(() => {
    assert.equal(dirname(resolve(temp)), tempRoot);
    rmSync(temp, {recursive: true, force: true, maxRetries: 3, retryDelay: 100});
  });
  const cache = join(temp, "npm-cache");
  const consumer = join(temp, "consumer");
  mkdirSync(consumer);

  const [packed] = JSON.parse(runNpm(["pack", "--json", "--pack-destination", temp], packageDir, cache));
  assert.equal(packed.name, manifest.name);
  assert.equal(packed.version, manifest.version);
  assert.deepEqual(packed.files.map((file) => file.path).sort(), [
    "README.md", "dist/LICENSE", "dist/NOTICE", "dist/index.d.ts", "dist/index.js", "package.json",
  ].sort(), "the tarball must contain build artifacts and attribution, not source-only entrypoints or test files");

  writeFileSync(join(consumer, "package.json"), JSON.stringify({
    name: "cc-sdk-package-fixture", private: true, type: "module",
    scripts: {typecheck: "tsc --noEmit --strict --target ES2022 --module NodeNext --moduleResolution NodeNext --lib ES2022,DOM consumer.mts"},
  }));
  runNpm(["install", "--ignore-scripts", "--no-audit", "--no-fund", "--package-lock=false", join(temp, packed.filename)], consumer, cache);
  const installed = join(consumer, "node_modules", ...manifest.name.split("/"));
  const installedManifest = JSON.parse(readFileSync(join(installed, "package.json"), "utf8"));
  assert.equal(installedManifest.private, true, "registry publication remains disabled until release approval");
  assert.equal(Object.keys(installedManifest.dependencies ?? {}).length, 0);
  for (const file of ["LICENSE", "NOTICE"]) {
    assert.deepEqual(readFileSync(join(installed, "dist", file)), readFileSync(join(repoDir, file)));
  }

  // No type stripping, network connection, provider or real token is used.
  execFileSync(process.execPath, ["--input-type=module", "-e", `
import assert from "node:assert/strict";
import {CommandCenterClient, SDK_VERSION, newIdempotencyKey} from ${JSON.stringify(manifest.name)};
assert.equal(SDK_VERSION, ${JSON.stringify(manifest.version)});
assert.ok(newIdempotencyKey("fixture").startsWith("fixture-"));
let calls = 0;
const cc = new CommandCenterClient({baseUrl: "https://fixture.invalid/api/command-center", token: "ccpat_synthetic_package_fixture", fetch: async (url, init) => {
  calls++;
  assert.equal(url, "https://fixture.invalid/api/command-center/a2a/agent-card");
  assert.equal(init.method, "GET");
  return{status:200, headers:{get:()=>null}, text:async()=>JSON.stringify({protocol:"a2a-draft/1.0",version:"1.0",name:"Synthetic",organization_id:"fixture-org",workspace_id:"fixture-workspace",capabilities:{mcp:true,webhooks:false,async_tasks:true,human_review_required:true},authentication:{schemes:["bearer"],token_prefix:"ccpat_"},skills:[],endpoints:{mcp:"/mcp",tasks:"/a2a/tasks",agent_card:"/a2a/agent-card"}})};
}});
assert.equal((await cc.agentCard()).workspace_id,"fixture-workspace");
assert.equal(calls,1);
`], {cwd: consumer, encoding: "utf8", timeout: 10_000});

  writeFileSync(join(consumer, "consumer.mts"), `
import {CommandCenterClient, type AgentCard, SDK_VERSION} from ${JSON.stringify(manifest.name)};
const cc = new CommandCenterClient({baseUrl:"https://fixture.invalid",token:"ccpat_synthetic_package_fixture"});
const card: Promise<AgentCard> = cc.agentCard();
const version: string = SDK_VERSION;
void card; void version;
`);
  runNpm(["run", "typecheck"], consumer, cache);
});

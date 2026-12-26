// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

import {createHash} from "node:crypto";
import {lstatSync, readFileSync} from "node:fs";
import {resolve} from "node:path";
import {pathToFileURL} from "node:url";

const checkout = "Run actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1";
const requirements = [
  {
    workflow: "build", name: "Build", events: ["push"], artifact: "command-center-race-evidence",
    jobs: {
      "Running Go tests": ["Verify Beego compensating controls", "Tests", "Command Center concurrency tests", "Retain Command Center race evidence"],
      "Windows smoke": ["CI subset on Windows", "Vet Windows-only unsafe code"],
      "Front-end": ["Run yarn install", "Run yarn typecheck && yarn lint", "Run yarn test:command-center", ["Build frontend", "Build embedded frontend"]],
      "Back-end": ["Build"],
      "Go-Linter": ["Sync vendor tree", "golangci-lint"],
    },
  },
  {
    workflow: "sdk-conformance", name: "sdk-conformance", events: ["push", "workflow_dispatch"],
    jobs: {
      typescript: ["Run unit tests and type check", "Run shared, desktop and mobile surface client tests and type check"],
      python: ["Set up minimum supported Python", "Run minimum version unit tests", "Run unit tests", "Prepare declared wheel build backend", "Verify offline wheel installation"],
      "go-contract": ["Build the governed surfaces the SDKs call", "Verify Go Adapter SDK external module consumption", "Verify both client SDKs against isolated loopback handlers", "Verify surface clients and desktop host against isolated loopback handlers"],
    },
  },
  {
    workflow: "command-center-browser", name: "Command Center browser acceptance", events: ["push", "workflow_dispatch"], artifact: "command-center-browser-evidence",
    jobs: {
      "rendered-viewports": ["Require an installed Chromium-family browser", "Install locked frontend dependencies", "Verify fail-closed acceptance evidence parser", "Render all three browser viewports (integration layer)", "Retain browser test evidence"],
    },
  },
  {
    workflow: "dependency-audit", name: "dependency-audit", events: ["push", "workflow_dispatch"],
    jobs: {
      "License matrix and vulnerability gate": ["Verify Beego compensating controls", "Verify generated license matrix is current", "Run govulncheck", "Enforce vulnerability allowlist", "Upload scan output"],
    },
  },
  {
    workflow: "command-center-linux-isolation", name: "Command Center Linux isolation", events: ["push", "workflow_dispatch"], artifact: "command-center-linux-isolation-evidence",
    jobs: {
      "linux-isolation": ["Verify Docker daemon and sshd availability", "Run real Linux Docker and OpenSSH isolation tests", "Retain Linux isolation test evidence"],
    },
  },
];

const record = (value) => value !== null && typeof value === "object" && !Array.isArray(value);
const positive = (value) => Number.isSafeInteger(value) && value > 0;
const complete = (value) => value?.status === "completed" && value.conclusion === "success";
const fail = (label, reason) => {throw new Error(`${label}: ${reason}`);};
const sameRepo = (value, candidate) => record(value) && positive(value.id) &&
  typeof value.full_name === "string" && value.full_name.toLowerCase() === candidate.repository.toLowerCase();

function fullPage(page, field, label) {
  if (!record(page) || !Array.isArray(page[field]) || page.total_count !== page[field].length) {
    fail(label, "missing or incomplete API page");
  }
  return page[field];
}

function verifyRequiredStep(steps, requirement, label) {
  const names = Array.isArray(requirement) ? requirement : [requirement];
  let passed = 0;
  for (const name of names) {
    const matches = steps.filter((step) => step?.name === name);
    if (matches.length > 1) {fail(label, `duplicate step: ${name}`);}
    if (matches.length === 1 && complete(matches[0])) {passed++;}
  }
  if (passed !== 1) {fail(label, `missing unambiguous successful step: ${names.join(" or ")}`);}
}

function matchJobs(page, run, candidate, spec, seenIDs) {
  const jobs = new Map();
  for (const job of fullPage(page, "jobs", `${spec.workflow} jobs`)) {
    if (!record(job) || typeof job.name !== "string" || !job.name || !positive(job.id) ||
      seenIDs.has(job.id) || jobs.has(job.name) || job.run_id !== run.id || job.run_attempt !== run.run_attempt ||
      job.head_sha !== candidate.sha || job.head_branch !== candidate.branch || job.workflow_name !== spec.name) {
      fail(`${spec.workflow} jobs`, "duplicate job or inconsistent run, attempt, branch or SHA");
    }
    seenIDs.add(job.id);
    jobs.set(job.name, job);
  }
  return Object.entries(spec.jobs).map(([name, steps]) => {
    const job = jobs.get(name);
    const label = `${spec.workflow} job ${name}`;
    if (!complete(job)) {fail(label, "missing completed successful job");}
    if (!Array.isArray(job.steps)) {fail(label, "missing steps");}
    for (const step of [checkout, ...steps]) {verifyRequiredStep(job.steps, step, label);}
    return {name, id: job.id};
  });
}

function matchArtifact(page, run, candidate, spec, seenIDs) {
  const label = `${spec.workflow} artifact ${spec.artifact}`;
  const matches = fullPage(page, "artifacts", label).filter((artifact) => artifact?.name === spec.artifact);
  if (matches.length !== 1) {fail(label, "missing or duplicate evidence artifact");}
  const artifact = matches[0];
  if (!positive(artifact.id) || seenIDs.has(artifact.id) || artifact.expired !== false ||
    !positive(artifact.size_in_bytes) || typeof artifact.digest !== "string" || !/^sha256:[0-9a-f]{64}$/.test(artifact.digest)) {
    fail(label, "invalid, expired or undigested evidence artifact");
  }
  const source = artifact.workflow_run;
  if (!record(source) || source.id !== run.id || source.repository_id !== run.repository.id ||
    source.head_repository_id !== run.head_repository.id || source.head_branch !== candidate.branch ||
    source.head_sha !== candidate.sha) {
    fail(label, "artifact belongs to another run, repository, branch or SHA");
  }
  seenIDs.add(artifact.id);
  return {name: spec.artifact, id: artifact.id, run_id: run.id, size_in_bytes: artifact.size_in_bytes, digest: artifact.digest};
}

function verifyArtifactArchive(artifact, artifactsDir) {
  const filePath = resolve(artifactsDir, `${artifact.name}.zip`);
  let stats;
  try {
    stats = lstatSync(filePath);
  } catch {
    fail(artifact.name, `missing archive file ${filePath}`);
  }
  if (!stats.isFile() || stats.isSymbolicLink()) {
    fail(artifact.name, "archive path must be a regular file");
  }
  const bytes = readFileSync(filePath);
  if (bytes.byteLength !== artifact.size_in_bytes) {
    fail(artifact.name, `archive size mismatch: expected ${artifact.size_in_bytes}, got ${bytes.byteLength}`);
  }
  const actualDigest = `sha256:${createHash("sha256").update(bytes).digest("hex")}`;
  if (actualDigest !== artifact.digest) {
    fail(artifact.name, `archive digest mismatch: expected ${artifact.digest}, got ${actualDigest}`);
  }
  return {...artifact, verified_from_file: true};
}

// Receives REST run, latest-attempt job and artifact-list responses (or
// projections preserving every checked field) from the operator. By default
// this is an offline metadata consistency check (`artifact_contents_verified: false`).
// Pass `{artifactsDir}` (or `--artifacts-dir <dir>`) to additionally verify the
// exact byte length and SHA-256 digest of each downloaded `<name>.zip` file.
// The existing race/browser JSONL verifiers remain independently mandatory.
// The dependency-audit run and its gate steps are checked as metadata only.
export function verifyReleaseMetadata(manifest, options = {}) {
  const input = manifest?.candidate;
  if (!record(manifest) || !record(input) || typeof input.repository !== "string" ||
    !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(input.repository) || !["main", "master"].includes(input.branch) ||
    typeof input.sha !== "string" || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(input.sha)) {
    fail("candidate", "require repository, target branch and complete lowercase 40/64-character SHA");
  }
  const candidate = {repository: input.repository, branch: input.branch, sha: input.sha};
  if (!Array.isArray(manifest.workflows) || manifest.workflows.length !== requirements.length) {
    fail("workflows", "require exactly one Build, SDK, browser, dependency-audit and Linux-isolation record");
  }
  const artifactsDir = typeof options.artifactsDir === "string" && options.artifactsDir.trim() !== ""
    ? options.artifactsDir
    : undefined;
  let repositoryID;
  const runIDs = new Set();
  const jobIDs = new Set();
  const artifactIDs = new Set();
  const artifacts = [];
  const workflows = requirements.map((spec) => {
    const matches = manifest.workflows.filter((entry) => entry?.run?.path === `.github/workflows/${spec.workflow}.yml`);
    if (matches.length !== 1) {fail(spec.workflow, "missing or duplicate workflow record");}
    const {run, jobs, artifacts: artifactPage} = matches[0];
    if (!positive(run.id) || runIDs.has(run.id) || !positive(run.run_attempt) || run.name !== spec.name ||
      run.head_sha !== candidate.sha || run.head_branch !== candidate.branch || !spec.events.includes(run.event) ||
      !sameRepo(run.repository, candidate) || !sameRepo(run.head_repository, candidate) ||
      run.repository.id !== run.head_repository.id) {
      fail(spec.workflow, "workflow identity does not match candidate repository, event, branch or SHA");
    }
    if (!complete(run)) {fail(spec.workflow, "workflow run is not completed successfully");}
    if (repositoryID === undefined) {repositoryID = run.repository.id;}
    if (run.repository.id !== repositoryID) {fail(spec.workflow, "inconsistent repository identity");}
    runIDs.add(run.id);
    const requiredJobs = matchJobs(jobs, run, candidate, spec, jobIDs);
    if (spec.artifact) {
      const checked = matchArtifact(artifactPage, run, candidate, spec, artifactIDs);
      artifacts.push(artifactsDir ? verifyArtifactArchive(checked, artifactsDir) : checked);
    }
    return {workflow: spec.workflow, run_id: run.id, run_attempt: run.run_attempt, event: run.event, required_jobs: requiredJobs};
  });
  return {
    schema: "openagent.release-metadata/v3",
    metadata_consistent: true,
    artifact_contents_verified: Boolean(artifactsDir && artifacts.length > 0),
    candidate,
    workflows,
    artifacts,
  };
}

if (process.argv[1] && pathToFileURL(resolve(process.argv[1])).href === import.meta.url) {
  try {
    const args = process.argv.slice(2);
    if (args.length !== 1 && (args.length !== 3 || args[1] !== "--artifacts-dir")) {
      throw new Error("usage: node check-command-center-release-metadata.mjs <manifest.json|-> [--artifacts-dir <dir>]");
    }
    const input = readFileSync(args[0] === "-" ? 0 : args[0], "utf8");
    let manifest;
    try {manifest = JSON.parse(input.replace(/^\uFEFF/, ""));} catch {throw new Error("invalid release metadata JSON");}
    const options = args.length === 3 ? {artifactsDir: args[2]} : {};
    console.log(JSON.stringify(verifyReleaseMetadata(manifest, options)));
  } catch (error) {
    console.error(`Release metadata rejected: ${error.message}`);
    process.exitCode = 1;
  }
}

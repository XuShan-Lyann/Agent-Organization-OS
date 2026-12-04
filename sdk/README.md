# OpenAgent Command Center SDKs

Zero-runtime-dependency clients for the two documented external
surfaces: the A2A composite-team draft (`a2a-draft/1.0`) and MCP JSON-RPC 2.0
over one HTTP POST. `adapter/` is a separate Go server-side SDK for remote
connectors.

The clients are development SDKs, not published packages. Neither adds an
endpoint, a scope or any authority: every call authenticates with an existing
`ccpat_…` workspace token and passes through the same Store commands and audit
rows as the Go CLI.

| | TypeScript | Python |
|---|---|---|
| Directory | `typescript/` | `python/` |
| Runtime | Node >= 22.6 | Python >= 3.9 |
| Tests | `npm test` | `python -m unittest discover -s tests -v` |
| Type check | `tsc --noEmit` (requires a TypeScript compiler on PATH) | — |
| Local package acceptance | `npm run test:package` | `python tests/package_test.py -v` |

## Shared behaviour

- **Errors** carry a 04-Protocol §7 category, HTTP status, the server's original
  code, `retryable`, `attempts`, `trace_id` and the JSON-RPC code when present.
- **Retries** happen only for idempotent operations. `429` honours `Retry-After`
  (up to 60 s); `5xx` and transport timeouts back off from 200 ms with jitter,
  capped at 5 s. `401`, `403`, `409` and other `4xx` are never retried.
- **Idempotency**: task creation generates one key and reuses it across retries.
  `task.create` and `message.send` through `callTool` refuse to send without a
  key.
- **Correlation**: one `X-Trace-Id` per logical call, reused across attempts,
  with `X-Attempt-No` reporting the attempt.
- **Fail closed**: malformed success payloads raise `invalid_response`; the
  bearer token is never echoed in an error message.

## TypeScript

```ts
import {CommandCenterClient} from "./sdk/typescript/src/index.ts";

const cc = new CommandCenterClient({
  baseUrl: "https://host.example/api/command-center",
  token: process.env.CC_TOKEN!,
});

const card = await cc.agentCard();
const created = await cc.createTask({
  project: "sample",
  title: "Audit the archive",
  objective: "List every unverified artifact",
  acceptance: "A reviewed report",
  budget: 5,
});

await cc.callTool(
  "message.send",
  {project: "sample", message_type: "message.send", text: "Starting the audit"},
  {idempotencyKey: "msg-audit-1"},
);
```

`npm test` uses Node's built-in test runner and type stripping; the package has
no runtime dependencies.

### Local npm package

With a TypeScript compiler on `PATH`, run the following from `sdk/typescript`:

```sh
npm run typecheck
npm run test:package
npm pack --offline
```

The last command creates a local tarball; it does not upload to npm. `prepack`
compiles ES2022 JavaScript and declarations and copies the repository's
`LICENSE` and `NOTICE` into `dist/`. The publishable file list is explicit:
those four dist files, the package manifest and README. The package remains
`private: true` until publication is separately approved.

After building a tarball, install it into a consumer project by local path
(`npm install --offline --ignore-scripts --no-audit --no-fund <local-tarball>`).
Consumers can use `import {CommandCenterClient} from "@openagent/command-center-sdk"`
without relying on source TypeScript or Node type stripping. The packaging test
actually installs the archive into a temporary consumer, runs a mock read via
ordinary Node ESM, checks version and legal notices, and compiles a separate
TypeScript consumer using NodeNext resolution. No registry, real token or
server is involved in this test.

On the Windows development checkout, the existing web compiler may be used
without installing another dependency:

```powershell
$env:Path = (Resolve-Path ..\..\web\node_modules\.bin).Path + ';' + $env:Path
npm.cmd run test:package
```

## Python

```python
from openagent_command_center import CommandCenterClient

cc = CommandCenterClient("https://host.example/api/command-center", token)
card = cc.agent_card()
created = cc.create_task(
    "sample",
    "Audit the archive",
    "List every unverified artifact",
    "A reviewed report",
    budget=5,
)
cc.call_tool(
    "message.send",
    {"project": "sample", "message_type": "message.send", "text": "Starting the audit"},
    idempotency_key="msg-audit-1",
)
```

Install for local development with `pip install -e sdk/python`, or add
`sdk/python/src` to `PYTHONPATH`.

### Local Python wheel

From `sdk/python`, using an environment with pip and the declared setuptools
build backend already installed:

```sh
python -m unittest discover -s tests -v
python tests/package_test.py -v
python -m pip wheel --no-index --no-deps --no-build-isolation --wheel-dir dist .
```

The last command creates a local pure-Python `py3-none-any` wheel (it does not
publish to PyPI). On a separate consumer environment, install the wheel by its
local path with `python -m pip install --no-index --no-deps <local-wheel>`.
The acceptance test itself builds from a temporary copy of the SDK source,
checks wheel contents, README metadata and both legal files against the
repository, creates a new virtual environment and installs the real wheel
without an index. It then imports the installed distribution in Python's
isolated mode and checks version, zero runtime dependencies and one synthetic
read. No real credentials, package index or external service is used.

The package copies of `LICENSE` and `NOTICE` are intentionally checked in so
the build works outside the repository root. The test enforces equality with
the root legal text and catches drift. CI is configured to run the unit suite
on Python 3.9.25 and 3.12, build once with Python 3.12 and setuptools 83.0.0,
and install the same wheel offline in separate environments on both runtimes.
The minimum-version interpreter is selected on `ubuntu-24.04`, where its
GitHub Actions distribution is available; the package minimum and zero-runtime-
dependency contract stay unchanged. See [the Python SDK README](python/README.md)
for selecting another installed consumer interpreter in a local packaging run.

## Live conformance

`sdk/conformance/fixtures.json` is the shared scenario and expectation set for
both languages. Run the automated loopback gate from the repository root
with Go, Node.js (>=22.6) and Python (>=3.9) available:

```sh
go test ./sdk/conformance/runner -tags skipCi -count=1 -timeout 2m
go run ./sdk/conformance/runner
```

The runner creates a fresh temporary SQLite Store, starts the real MCP and
A2A HTTP handlers on a loopback-only listener, issues a synthetic token with
only `read`, `task.create` and `message.send`, and runs the existing two
language scripts using the same project and run/idempotency keys. It replaces
all `CC_*` inputs with fixture values and does not inherit provider tokens,
proxy configuration or language hooks. It requires all eight named results
per client, mutually consistent observations, and independently checks the
Store: one ready task at version 1, one message, exactly two new domain events
after the first client and no change to the domain event stream after the
second. It revokes the fixture token, verifies denial and removes the
temporary database. Missing interpreters, partial reports or mismatching
facts fail the command rather than skipping it. `-node` and `-python` select
installed interpreters when they are not the defaults on PATH.

The `go-contract` CI job runs this gate with Node 22 and Python 3.12. This
validates the SDK source clients over actual HTTP to the governed handlers,
not the full Beego host middleware, browser/device runtime or installed
package transport; the existing offline package tests stay separate.

### Manual full-host acceptance

The same two scripts can also run against an explicitly enabled development
Beego host and a scoped workspace token. This mode requires the operator to
provide the host and clean up its test records or use an isolated host:

```sh
export CC_BASE_URL='http://127.0.0.1:14000/api/command-center'
export CC_TOKEN='ccpat_…'
export CC_PROJECT='sdk-live-project'
export CC_RUN_ID='sdklive1201d'

node --experimental-strip-types sdk/typescript/tests/live.mjs
python sdk/python/tests/live.py
```

Each runner asserts the same eight scenarios: A2A `agent-card`, MCP `initialize`,
the shared required `tools/list` inventory, idempotent `task.create` followed by `getTask`,
`message.send`, `task.deliverables`, a bounded MCP `replay.get` read, and the
same window through the A2A replay endpoint. Both emit a JSON result array.

A local run against a real Beego host with isolated SQLite databases passed all
eight scenarios in both languages. The identical run id and idempotency keys
produced the same task id (`sdk-live-sdklive1201d`, state `ready`, version 1)
and the same message id in TypeScript and Python, which also demonstrates that
replay semantics agree across the clients. The token was issued through the
real host API and revoked with the temporary host; no credential is stored in
the repository.

Two fixture mistakes were found and corrected during the live run: structured
message types such as `observation` require a JSON payload rather than `text`,
and the message tool returns `message_id` rather than `id` in its structured
content. Both SDKs already classified those failures correctly; only the shared
fixtures needed correction.

## Versioning and deprecation policy

- **Semantic versioning.** Both SDKs follow semver: breaking changes require a
  major version bump, new governed surfaces may arrive in minor versions, and
  fixes ship as patches. The client version is exported as `SDK_VERSION`
  (TypeScript) / `SDK_VERSION` (Python) and sent to the server in the MCP
  `initialize` call so an operator can see which clients are still deployed.
- **Deprecation.** The server marks a deprecated surface with an HTTP
  `Deprecation` header and may announce removal with a `Sunset` header
  (RFC 8594). Both clients surface every such response through a callback
  (`onDeprecation` in TypeScript, `on_deprecation` in Python); a callback
  failure never fails the call. Deprecations are announced in this file and in
  the release notes, and remain usable until the documented `Sunset` date.
- **Removal.** A deprecated surface is removed only after its sunset date and
  never within a patch or minor release of the same major version.
- **Compatibility.** The clients validate responses against the same governed
  contract the Go host enforces; a response that no longer matches the
  documented shape fails closed with `invalid_response` rather than being
  guessed at.

## Replay

Both clients expose a typed read-only replay method that calls the governed
`replay.get` MCP tool. It accepts an event cursor, an optional task id and
independent message cursors, and rejects invalid bounds locally before any
request. The server reports `side_effects: false`; replay never re-runs work or
moves a durable cursor.

```ts
const window = await cc.replay("sample", {task: "task-1", after: 0, limit: 50});
```

```python
window = cc.replay("sample", task="task-1", after=0, limit=50)
```

`replayA2A` / `replay_a2a` read the same window through the composite-team
endpoint, with identical local bounds and response validation:

```ts
const window = await cc.replayA2A("sample", {task: "task-1", limit: 50});
```

```python
window = cc.replay_a2a("sample", task="task-1", limit=50)
```

## Remote connector adapter (Go)

[`adapter/`](adapter/README.md) is the server-side counterpart to the remote
connector client in `internal/commandcenter`. A connector implements one
`Executor`, serves four routes over pinned TLS, and gets request/response HMAC
signing, nonce replay rejection, idempotent execution, recovery reads and
cancellation from the package.

```go
handler, err := adapter.NewHandler(adapter.Config{
	Token:          token, // >= 16 bytes
	AdapterVersion: "1.0.0",
	Capabilities:   adapter.Capabilities{ForceCancel: true, MaxConcurrency: 2, FileSystem: "workspace"},
	Programs:       []string{"/usr/local/bin/my-agent"},
	Executor:       executor,
})
```

`internal/commandcenter/sdk_conformance_test.go` runs the SDK handler against
the real remote client, including pinned TLS and both signature directions. It
does not replace the release gate for a connector deployed outside the test
process.

The external Go module acceptance test is
`go test ./sdk/adapter -tags skipCi -run '^TestExternalGoAdapterConsumerBuildsOffline$' -count=1 -v`.
It builds a temporary standalone consumer with a local module replacement,
an empty module cache and no network dependency resolution. The consumer
imports the public SDK, verifies its standard-library-only dependency graph,
constructs a handler with an inert fixture, and exits. See
[`adapter/README.md`](adapter/README.md). This does not claim a public Go module
version exists.

## Not covered yet

Typed `traces`/`metrics` and `tracesA2A`/`metricsA2A` expose OTLP exports with the same bounded parameters and side-effect checks. The versioning and deprecation policy above is implemented (`SDK_VERSION`, `Deprecation`/`Sunset` callbacks) and tested in both clients. No npm/PyPI publication or generated client from a machine-readable contract exists yet. `.github/workflows/sdk-conformance.yml` runs the TypeScript and Python suites, TypeScript type checking, offline tarball and wheel acceptance, the Go contract build, external local-module consumer checks, and the eight-scenario cross-language loopback gate on every pull request and on pushes changing SDK or Go source, module dependencies, package legal notices or the workflow itself. Full Beego host acceptance remains manual. Public registry/module publication and target-branch CI acceptance remain open. See "Remaining P0 work" in
[`internal/commandcenter/README.md`](../internal/commandcenter/README.md).

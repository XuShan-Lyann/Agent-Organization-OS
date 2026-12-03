# Remote connector adapter SDK (Go)

`github.com/the-open-agent/openagent/sdk/adapter` is the server-side SDK for a
third-party remote connector. It implements the connector half of the protocol
described in `internal/commandcenter/runtime_remote.go`: a capabilities
manifest, HMAC-signed requests and responses, nonce replay rejection, idempotent
executions, recovery reads and cancellation.

It is a protocol helper, not a sandbox. It does not terminate TLS, approve
programs, isolate processes, redact output or decide whether an execution is
allowed. A connector must still run behind TLS with a certificate whose SPKI
SHA-256 is registered, and its own executor must enforce the operating-system
boundary.

## Minimal server

```go
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/the-open-agent/openagent/sdk/adapter"
)

func main() {
	handler, err := adapter.NewHandler(adapter.Config{
		Token:          []byte(loadToken()), // >= 16 bytes, never logged
		AdapterVersion: "1.0.0",
		Capabilities: adapter.Capabilities{
			ForceCancel: true, MaxConcurrency: 2, QueueDepth: 8,
			Network: false, FileSystem: "workspace",
		},
		Programs: []string{"/usr/local/bin/my-agent"},
		Executor: adapter.ExecutorFunc(func(ctx context.Context, req adapter.ExecutionRequest) adapter.ExecutionResult {
			// req.Argv has already passed the allowlist. Your executor still owns
			// process isolation, deadlines and output bounds.
			return runMyAgent(ctx, req)
		}),
		ExecutionTimeout: 5 * time.Minute,
		MaxConcurrent:    2,
	})
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: ":8443", Handler: handler, TLSConfig: tlsConfig()}
	log.Fatal(server.ListenAndServeTLS("cert.pem", "key.pem"))
}
```

`Config.PublicURL` is only needed when a reverse proxy rewrites the externally
visible URL. Without it the handler reconstructs `https://<Host><RequestURI>`,
which matches what the control plane signs for a direct connection.

## Protocol

| Method | Path | Behaviour |
| --- | --- | --- |
| `GET` | `/v1/capabilities` | Returns protocol version, adapter version, capabilities and the exact program allowlist. |
| `POST` | `/v1/executions` | Runs once per `execution_id`, blocks for the terminal record and returns it. A repeat returns the stored record. |
| `GET` | `/v1/executions/{id}` | Returns the terminal record, or `409` while it is still running. Used to recover a lost POST response. |
| `DELETE` | `/v1/executions/{id}` | Cancels the execution context and returns whether it was still running. |

Every request must carry:

- `X-CC-Timestamp`: Unix seconds, within ±60 s.
- `X-CC-Nonce`: 32 lowercase hex characters, accepted once.
- `X-CC-Signature`: `sha256=` plus the HMAC-SHA256 of
  `METHOD\nabsolute-uri\ntimestamp\nnonce\nsha256(body)`.

Every response echoes the timestamp and nonce and signs
`response\ntimestamp\nnonce\nsha256(body)`. An authentication failure returns
`401` without a signature; the control plane treats that as a failed call.

## Bounds

- Request body: 64 KiB.
- Response body: 512 KiB.
- `max_output_bytes`: 0 to 512 KiB; excess output is truncated and flagged.
- Execution IDs: 1–128 characters from `A-Z a-z 0-9 . _ : -`.
- Programs must be absolute POSIX paths without `..` segments.
- Concurrency: 1–8, default 4. A connector at its limit returns `429`.
- Retained execution records: 1,024 by default, bounded by `MaxRecords`. When
  the bound is full, the oldest completed record is evicted; a very old recovery
  read then returns `404` instead of replaying a stale record.

## Tests

```powershell
go test ./sdk/adapter -count=1
```

### External module acceptance

```powershell
go test ./sdk/adapter -tags skipCi -run '^TestExternalGoAdapterConsumerBuildsOffline$' -count=1 -v
```

This test copies `testdata/external-consumer/` into a temporary standalone
Go module, adds a local replacement for the checked-out parent module, and
disables the module proxy, checksum service, direct VCS lookup and Go
workspaces. It uses an empty module cache and `-mod=readonly`; dependency
inspection requires that the SDK imports only the standard library. It builds
and runs the tiny consumer using public types and `NewHandler` with an inert
fixture executor. The consumer does not listen on a socket, call an executor,
or run a connector. This verifies source-level external module consumption,
not the availability of a published module version.

`internal/commandcenter/sdk_conformance_test.go` additionally runs this handler
against the real remote client with pinned TLS, signature checks, manifest
negotiation and one execution. `sdk/adapter/cmd/cc-connector` plus
`internal/commandcenter/interop_gate_test.go` (`TestOutOfProcessRemoteConnectorInterop`)
further verifies out-of-process TLS+SPKI/HMAC interoperability over a real local socket.

## Status

The SDK is source-distributed with the repository and has an external-module
acceptance test. There is no published Go module version, generated language
binding or connector packaging yet. The
control plane still requires a human to register the endpoint, pin, token
reference and program allowlist; the SDK grants no authority on its own.

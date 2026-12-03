# ADR-0035: Benchmark model connections with a protocol-faithful loopback

- Status: Accepted
- Date: 2026-12-01
- Deciders: OpenAgent maintainers
- Related: `07-Roadmap.md` phase 6, ADR-0033, `benchmark/modelconn/`, `docs/model-connection-baseline.md`

## Context

ADR-0033 kept model traffic out of the control-plane benchmark and required a
separate suite with its own corpus, scorer and cost accounting before any
model-connected number could be published. Phase 6 now needs at least three
model-connected baseline comparisons.

The build environment has no provider credentials, and CI must not depend on a
paid external API. A benchmark that hand-writes HTTP requests would not test
the SDKs OpenAgent actually uses; a benchmark that measures only a generic JSON
echo would not test the three wire protocols. The suite also must not turn a
connection measurement into an accidental model-quality claim.

## Decision

`benchmark/modelconn` defines one benchmark connector per protocol:

- OpenAI Chat Completions through the OpenAI-compatible Go SDK;
- Anthropic Messages through the Anthropic Go SDK;
- AWS Bedrock Converse through the AWS SDK for Go v2.

The default `loopback` mode starts one `httptest` server that implements all
three routes and rejects missing or malformed authentication. Each connector
uses its normal SDK client, base URL and credential path, so the measured path
includes URL construction, request serialization, authentication headers,
response parsing and the local HTTP round trip.

The suite uses a small embedded corpus, exact-match scoring and fixed synthetic
token counts (32 prompt, 1 completion). It times batches of sequential requests
because a single local request is below typical host timer resolution. It
reports throughput, batch-mean percentiles, errors and token counts, and adds
cost only when the operator supplies both input and output prices.

A `live` mode reads provider endpoints, models and keys from
`OPENAGENT_BENCH_*` environment variables. It is intentionally opt-in and is
not run in CI.

The benchmark does not measure model quality, time to first token, tokens per
second, TLS or internet latency, provider rate limits or real tokenizer counts.
Loopback accuracy only proves that the response parser found the fixture answer.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Require real provider keys for the baseline | CI and contributor environments have no keys; results would not be reproducible |
| Hand-write signed HTTP requests | Would bypass the SDK paths the product uses and could hide serialization or auth regressions |
| Use one generic JSON endpoint for all three protocols | Would not exercise the three distinct request and response shapes |
| Benchmark only the production provider wrappers | Production OpenAI uses the Responses API and the wrappers add retry/telemetry layers, making a connection-only comparison harder to isolate |
| Reuse the control-plane numbers | They contain no model connection and would misstate what was measured |

## Consequences

### Positive

- The baseline runs on any machine with Go, without credentials or network.
- All three vendor SDK authentication and serialization paths are exercised.
- Live mode can produce real-provider measurements later with the same corpus
  and output schema.

### Negative / costs

- Absolute latency is dominated by loopback and says nothing about provider
  performance.
- The fixed token counts are not tokenizer measurements and cannot support a
  real cost claim.
- Fixture answers do not test reasoning quality, and the exact-match scorer is
  deliberately trivial.

### Follow-up

- Run `-mode live` with operator credentials and record provider, model, region
  and prices alongside the existing loopback baseline.
- Keep `benchmark/modelconn/results/` current when connector construction or
  timing code changes.
- Grow the corpus only with versioned prompts and expected answers; do not
  silently change the checked-in corpus between runs.
- Do not treat loopback throughput as a vendor ranking or a release gate on
  model quality.

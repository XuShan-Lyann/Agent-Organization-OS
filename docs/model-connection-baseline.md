# Model connection baseline (Phase 6)

Status: reproducible loopback baseline completed on 2026-12-01. The same CLI
also supports a live mode, but no live provider run was made because this
machine has no model API credentials.

This report answers a narrower question than a model-quality evaluation:

> Can three representative model APIs be reached through their real SDKs,
> authentication paths and wire protocols, and what is the relative client-side
> connection overhead under identical conditions?

It is **not** a model-quality, token-cost or vendor-latency benchmark. The
control-plane benchmark in [`benchmark-baseline.md`](benchmark-baseline.md)
covers orchestration; this suite covers the model connection layer. The design
choice is recorded in
[ADR-0035](adr/0035-model-connection-benchmark.md).

## Three connections

| Provider key | Protocol | SDK | Authentication exercised |
| --- | --- | --- | --- |
| `openai` | OpenAI Chat Completions | `github.com/sashabaranov/go-openai`, replaced by `github.com/casibase/go-openai v1.39.0` | `Authorization: Bearer` |
| `anthropic` | Anthropic Messages | `github.com/anthropics/anthropic-sdk-go v1.4.0` | `x-api-key` plus `anthropic-version` |
| `bedrock` | AWS Bedrock Converse | `github.com/aws/aws-sdk-go-v2/service/bedrockruntime v1.50.4` | SigV4 `Authorization` plus `X-Amz-Date` |

These are benchmark connectors built directly on the vendor SDKs. They are not
the production `model` provider wrappers: production OpenAI traffic uses the
Responses API, and the production Anthropic and Bedrock providers have their
own request and retry layers. This suite establishes a connection-layer
baseline for three protocols; it is not an end-to-end test of every production
provider.

The default loopback server implements all three routes:

- `POST /chat/completions`
- `POST /v1/messages`
- `POST /model/{modelId}/converse`

It rejects missing or malformed authentication on each route. This is
deliberate: a benchmark that bypassed the SDK and hand-wrote an unsigned HTTP
request would not exercise the connection path it claims to measure. The
loopback server checks that the SDK produced the expected authentication
material and header shape; it does not cryptographically verify the SigV4
signature.

## Environment

| Item | Value |
| --- | --- |
| Date | 2026-12-01, 10:28 UTC |
| Machine | Local Windows PC, 16 logical CPUs |
| OS | `windows/amd64` |
| Go | `go1.27.4` |
| Mode | `loopback` |
| Measured requests | 500 per provider per run |
| Warm-up requests | 20 per provider per run, excluded |
| Latency batch | 10 sequential requests per sample |
| Runs | 3 |

The batch is necessary because a single loopback request is often below the
host timer granularity. Each latency sample is the elapsed time of 10
sequential requests divided by 10. The reported `p50` and `p95` are therefore
percentiles of **batch means**, not percentiles of individual requests. The
throughput column is computed from total successful requests and total wall
time, not from the sum of batch means.

## Results

Three-run aggregate:

| Protocol | p50 batch-mean | p95 batch-mean | Throughput | Success | Exact match |
| --- | ---: | ---: | ---: | ---: | ---: |
| OpenAI Chat Completions | 0.160 ms (0.159–0.161) | 0.228 ms (0.214–0.251) | 6,419 req/s (6,298–6,628) | 1,500/1,500 | 1.000 |
| Anthropic Messages | 0.200 ms (0.200–0.200) | 0.267 ms (0.251–0.299) | 5,435 req/s (5,278–5,583) | 1,500/1,500 | 1.000 |
| AWS Bedrock Converse | 0.200 ms (0.200–0.201) | 0.318 ms (0.300–0.351) | 4,344 req/s (4,269–4,407) | 1,500/1,500 | 1.000 |

Per-run detail:

| Run | Protocol | p50 | p95 | req/s |
| --- | --- | ---: | ---: | ---: |
| 1 | OpenAI | 0.161 ms | 0.251 ms | 6,297.93 |
| 1 | Anthropic | 0.200 ms | 0.250 ms | 5,442.64 |
| 1 | Bedrock | 0.200 ms | 0.301 ms | 4,406.68 |
| 2 | OpenAI | 0.161 ms | 0.220 ms | 6,330.68 |
| 2 | Anthropic | 0.200 ms | 0.299 ms | 5,277.90 |
| 2 | Bedrock | 0.200 ms | 0.351 ms | 4,269.49 |
| 3 | OpenAI | 0.159 ms | 0.214 ms | 6,627.80 |
| 3 | Anthropic | 0.200 ms | 0.252 ms | 5,583.25 |
| 3 | Bedrock | 0.201 ms | 0.300 ms | 4,356.34 |

All three runs had zero transport errors. Each measured request used one of the
three corpus prompts, and the loopback server returned the expected fixture
answer. The token totals were 16,500 per provider per run because the fixture
reports a fixed 32 prompt tokens and 1 completion token per request. Those
counts are synthetic and must not be read as tokenizer measurements.

## What the numbers mean

Under the same local HTTP endpoint, the OpenAI client had the highest
throughput, followed by Anthropic and then Bedrock. The gap is consistent with
the amount of work each SDK does around the request: the Bedrock client signs
every request with SigV4 and uses the AWS REST-JSON protocol, while the OpenAI
client sends a small bearer-authenticated JSON body over a pooled HTTP
connection.

The absolute numbers are dominated by the local loopback and Go HTTP stack.
They are useful as a regression baseline for this machine and for catching a
large change in client-side overhead. They are not a ranking of the providers,
because no model inference happens and no TLS or wide-area network is involved.

This suite does **not** measure:

- time to first token, tokens per second, or total model latency;
- answer quality or reasoning ability;
- real provider rate limits, retries, quota behaviour or outages;
- TLS handshake, proxy, DNS or internet distance;
- real token counts or prices.

The `accuracy` field in loopback mode only proves that the response parser
found the fixture answer. It is not evidence that a model can answer the
corpus.

## Live mode

The same CLI can run against real APIs:

```powershell
go run ./benchmark/modelconn -mode live -providers all `
  -requests 50 -warmup 5 -batch 1
```

Required environment variables:

| Provider | Required | Optional |
| --- | --- | --- |
| OpenAI | `OPENAGENT_BENCH_OPENAI_MODEL`, `OPENAGENT_BENCH_OPENAI_API_KEY` or `OPENAI_API_KEY` | `OPENAGENT_BENCH_OPENAI_BASE_URL`, price variables |
| Anthropic | `OPENAGENT_BENCH_ANTHROPIC_MODEL`, `OPENAGENT_BENCH_ANTHROPIC_API_KEY` or `ANTHROPIC_API_KEY` | `OPENAGENT_BENCH_ANTHROPIC_BASE_URL`, price variables |
| Bedrock | `OPENAGENT_BENCH_BEDROCK_MODEL`, AWS credentials through the default chain | `OPENAGENT_BENCH_BEDROCK_REGION` (default `us-east-1`), price variables |

Price variables use the pattern
`OPENAGENT_BENCH_<PROVIDER>_INPUT_USD_PER_MTOK` and
`OPENAGENT_BENCH_<PROVIDER>_OUTPUT_USD_PER_MTOK`. When both are present, the
report adds `estimated_cost_usd`; when absent, cost is omitted rather than
reported as zero.

Live mode uses the OpenAI Chat Completions protocol, the Anthropic Messages
protocol and the Bedrock Converse API. A model that only supports another
protocol (for example, OpenAI Responses-only models) is out of scope for this
CLI. Live runs were not executed here because no provider credentials are
available in this environment. Supplying credentials and running the command
above is the remaining external validation step; the harness, authentication
paths and output schema are already exercised by the loopback tests.

## Reproduce

From the repository root:

```powershell
go test ./benchmark/modelconn -count=1
go vet ./benchmark/modelconn
go run ./benchmark/modelconn -requests 500 -warmup 20 -batch 10 `
  -output benchmark/modelconn/results/run-1.json
```

The checked-in files are `run-1.json`, `run-2.json` and `run-3.json` under
`benchmark/modelconn/results/`. Their SHA-256 hashes are:

| File | SHA-256 |
| --- | --- |
| `run-1.json` | `C1F37F412B739B827C197B1EB7050815961880822A0B470E63215A1D0ED90D22` |
| `run-2.json` | `8865797869B2111671BF4CC82312B8C15F3C4000CCA26B12DBF9B711D151A3A3` |
| `run-3.json` | `CDC6314358912BE35A57871A94A1DF325E480B8A9A2537236C3B14650D97A9AF` |

The report records Go version, OS, architecture, CPU count and timestamp so a
future run can be compared against the same environment. Absolute values will
move on another machine or when antivirus, a proxy or a different Go runtime is
present.

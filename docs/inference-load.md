# Inference load client

`bin/inference-load` sends bounded traffic to one gateway /inference endpoint and saves per-attempt CSV and JSON summaries. It measures client-observed CPU-only mock behavior. Backend selection remains the gateway's responsibility; the `-policy` flag declares the policy expected in responses and does not reconfigure the gateway.

## Build and run

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
make load-build
bin/inference-load -help
```

For the isolated project's running gateway, keep this in another terminal:

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  port-forward service/gateway-inference 18081:8080
```

Example for a gateway currently configured for weighted routing:

```sh
bin/inference-load \
  -url http://127.0.0.1:18081/inference \
  -policy weighted \
  -scenario balanced \
  -environment kubernetes \
  -requests 300 \
  -concurrency 4 \
  -rate 0 \
  -warmup 20 \
  -warmup-pause 1s \
  -timeout 15s \
  -seed 42 \
  -prompt-bytes 256,1024,4096 \
  -output work/inference-scheduler/load/weighted-run-1
```

Use `round_robin` or `least_queue` when that is the gateway's current policy. To change the gateway, use the [Helm policy upgrade instructions](inference-gateway.md#image-and-helm-packaging), then restart the port-forward. Successful responses with a different policy cause a failed run and retain the offending observations.

For policy comparisons, also supply `-backend-config <file>` containing the actual complete backend settings used for the run: replicas, processing/queue limits, delay coefficients and any per-pod differences. The tool saves this UTF-8 YAML/JSON/text file verbatim with its SHA-256. It does not query Kubernetes or assume chart defaults equal deployed settings. When omitted, backend configuration is explicitly `null`. A localhost URL may be a Kubernetes port-forward, so `-environment` is explicit.

The output directory must be new. Omitting `-output` creates a timestamp/PID-named directory under `work/inference-scheduler/load/`. Existing results are preserved.

## Artifacts and fields

Every run that starts creates:

| File | Contents |
| --- | --- |
| `requests.csv` | One row per measured attempt, in completion order |
| `warmup.csv` | Separate warmup rows; header only when warmup is zero |
| `summary.json` | Settings, timestamps, phase metrics, workload/CSV hashes, validation result and any run error |

The JSON report is also printed to stdout, including for interrupted or invalid runs after artifact creation. Configuration/artifact-creation failures may occur before a report exists. I/O errors are returned explicitly; a failed or partially written artifact is never accepted as a successful run.

CSV columns:

```text
policy,scenario,request_id,selected_backend,latency_ms,http_status,error,response_policy,prompt_bytes,work_units,phase,error_kind,started_at,finished_at
```

- `policy` is the requested/expected label; `response_policy` is the actual response header. `selected_backend` retains the pod namespace/name/UID and socket identity.
- `request_id` starts at 1 in each phase. Sort numerically by ID to reconstruct the planned order; arrival/completion order depends on concurrent scheduling.
- `prompt_bytes` counts UTF-8 bytes; `work_units = ceil(prompt_bytes/256)`. This generator uses ASCII `x`, so the byte length is exact.
- `http_status` is zero only if no response headers were received. A response-body timeout can have status 200 and a nonempty error; it is counted as failed.
- `error_kind` distinguishes HTTP, transport, timeout, cancellation and response-contract errors. CSV quoting preserves commas, quotes and newlines in diagnostics.
- `started_at` / `finished_at` are UTC RFC3339Nano request timestamps, added in Day 12 for event-window analysis. Latency uses the monotonic elapsed clock; UTC timestamps enable alignment with retained experiment events.

An attempt begins when a worker claims a job. A claimed request canceled before connection still gets a status-zero cancellation row. Cancellation stops scheduling; untouched planned requests become `unstarted`, not invented request rows. The tool joins workers, flushes CSV and writes the partial summary before returning.

## Metrics

Warmup and measured phases have separate counts, elapsed times, latency samples and workload digests. The measured clock starts after warmup and its configured pause. Elapsed phase time includes client scheduling and CSV processing/flush, ending after all results are collected; percentile calculation and final JSON serialization happen afterward.

- `attempts_per_second = attempted / elapsed_seconds`.
- `successful_per_second = successful / elapsed_seconds`.
- `error_rate = failed / attempted`, a fraction from 0 to 1.
- `all_attempt_latency` includes every completed observation, including HTTP errors, transport failures, timeouts and canceled attempts.
- `successful_latency` includes complete 2xx responses with valid gateway headers and response JSON.
- p50/p95 use nearest rank: sort N latencies, select `ceil(p*N)-1`, where p is 0.50 or 0.95. No samples produce JSON null latency summaries.
- `backend_counts` includes all attempts with valid selected-backend identity, including backend errors. `attempts_without_backend_identity` records unassigned/unidentified attempts. Cardinality overflow is counted explicitly and invalidates comparison eligibility.

Fast failures can raise attempted throughput while successful throughput falls. Assess successful requests/sec together with error rate and both latency distributions. These are observed client rates through the chosen network path, not real GPU throughput or GPU utilization.

## Reproducibility and data checks

`ascii-x-pcg-v1` uses a single deterministic producer and PCG(seed, stream). Measured requests use stream 1; warmup uses stream 2. Each ID selects uniformly from `-prompt-bytes`; repeated sizes can encode weights. The same seed/size list generates the same ID-to-size mapping regardless of concurrency or warmup count. This does not make network arrival order or failure timing deterministic.

Day 12 adds `-rate`: zero retains closed-loop dispatch; otherwise a global 0.1–10,000 requests/second cap spaces job handoffs, including warmup. Worker availability can lower the achieved rate. A stall does not accumulate a catch-up burst, and cancellation interrupts pacing waits. Rate is recorded in settings and must match for comparisons. The Go API also has an optional `MeasuredStart` hook, invoked promptly once before measured workers start; the benchmark uses this to anchor its failure timeline. CLI requests do not need a hook.

Each phase hashes the ordered dispatched `(request_id, prompt_bytes)` pairs as two little-endian uint64 values, and records `workload_sha256`. With the generator version, settings and seed, this describes the generated workload. CSV SHA-256 values identify the exact retained observations.

Successful responses require exactly one policy header matching `-policy`, exactly one valid backend-identity header, and JSON string `response` and `devices` fields. Duplicate/missing/invalid identities or a mismatched policy invalidate the run and stop further scheduling. Pre-dispatch error responses may legitimately omit both identity headers. At least one measured response must confirm the expected gateway policy/backend; an entirely unverified run fails rather than silently labeling all failures as a particular policy.

`valid_for_comparison` reports within-run completion and response/identity integrity. The Go summary helper `inferenceload.ValidateComparable(a, b)` adds cross-run checks: both runs must be valid, environments must be explicit/equal, supplied backend-configuration hashes must match, and scenario/count/concurrency/rate/timeouts/warmup/seed/size list/generator/workload hashes must agree. It permits different policies and gateway URLs, allowing a restarted port-forward. Supplied backend settings remain user evidence, not an attestation of a live deployment. The [Day 12 benchmark](inference-bench.md) invokes these checks before aggregating its repeated local runs.

Day 13 also accepts an explicit URL path prefix ending in `/inference`, such as a Kubernetes API Service-proxy endpoint behind a loopback `kubectl proxy`. Credential/query/fragment restrictions and response identity checks still apply. The [live integration harness](gateway-integration.md) uses this path and records `environment=kubernetes`.

Exit codes:

| Code | Meaning |
| --- | --- |
| 0 | Complete run with confirmed policy/backend; ordinary HTTP/transport failures remain measured data |
| 1 | Artifact/I/O error, response-contract violation, no measured policy confirmation or summary limit exceeded |
| 2 | Invalid command-line/configuration |
| 130 | Context/signal interruption; partial artifacts are retained where possible |

## Bounds and verification

| Resource | Limit |
| --- | --- |
| Client workers/connections | 1–128, default 8; unbuffered job handoff and result buffer of worker count |
| Measured/warmup requests | 1–1,000,000 / 0–100,000 |
| Per-request timeout | 1 ms–1 minute, default 15 seconds |
| Global dispatch rate | 0 (closed loop, default), or 0.1–10,000 requests/second |
| Prompt distribution | 1–128 entries, each 1–65,523 bytes; encoded body <=64 KiB |
| Response body/headers | 128 KiB / 16 KiB |
| Backend settings snapshot | UTF-8 text <=64 KiB |
| Summary backend identities | 1,024; additional identities stay in CSV and are counted as overflow |

CSV is streamed. Exact quantiles retain two bounded O(N) latency arrays, while request/response bodies are bounded by active workers. The client uses direct HTTP transport with no environment proxy, does not follow redirects, and adds no retry loop or idempotency headers to POSTs.

```sh
make load-test
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

Focused checks cover metric/CSV arithmetic, deterministic inputs, bounded concurrency, cancellation, errors/timeouts, header/JSON integrity, artifact preservation, failed writers, cross-run mismatch rejection, pacing/timestamps and all three real local gateway policies. The [Day 11 handoff](inference-scheduler/day-11.md) records the initial client checkpoint; [Day 12](inference-scheduler/day-12.md) adds retained repeated local comparisons; [Day 13](inference-scheduler/day-13.md) records passing Kubernetes routing/failure checks.

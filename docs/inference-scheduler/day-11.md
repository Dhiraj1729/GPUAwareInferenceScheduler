# Day 11 handoff — 16 December 2026

Implemented `cmd/inference-load` and `internal/inferenceload`. The client sends bounded, deterministic traffic through a gateway and retains every attempted request, including failures, timeouts and cancellations. It streams separate measured/warmup CSV files and saves a JSON summary with settings and artifact/workload hashes. [Usage and metric definitions](../inference-load.md).

## Implementation

- Fixed worker pool, unbuffered job handoff, worker-sized result channel and bounded HTTP connections. Prompt sizes are selected by a deterministic PCG producer, independent of worker scheduling. Warmup has a separate stream and optional settling pause.
- One CSV row per claimed attempt with expected/observed policy, actual selected backend, request ID, byte/work size, latency, HTTP status and diagnostic. Status zero means no headers were received; body failures retain a received HTTP status. Canceled/unstarted work is distinguished.
- Summaries use actual phase wall time for attempted/successful throughput, nearest-rank p50/p95 over all attempts and successful-only attempts, error fraction, status/error counts and backend counts. Empty latency distributions are null.
- Config/seed/distribution/generator/environment are saved. Optional actual backend settings are copied verbatim with a hash. Measured and warmup workload digests allow sequence checks; CSV hashes identify observations. Existing output directories are rejected.
- Successful responses require unambiguous expected policy/pod identity and the inference JSON contract. Incorrect/missing/duplicate headers, malformed successful JSON or oversized bodies invalidate the run. Ordinary HTTP/transport errors remain measured data. Entirely unconfirmed policy runs fail explicitly.
- Cancellation stops scheduling, cancels upstream requests, joins workers, flushes observations and writes a partial summary. CSV errors cancel further scheduling. `ValidateComparable` rejects invalid data or differences in workload/settings/environment/backend-config evidence before cross-policy comparison.
- Added `make load-build`, `make load-test` and the fifth native executable to `make build`. Gateway/operator/backend runtime, charts and image behavior are unchanged; the load client is a host executable in this milestone.

## Validation

- `make load-build` and `bin/inference-load -help` — passed. Outputs: `bin/inference-load`, `work/inference-scheduler/day-11/build.log`, `help.txt`.
- `make load-test` — passed focused library and CLI tests. Log: `work/inference-scheduler/day-11/focused.log`. Covers reproducibility despite changed concurrency/warmup, exact maximum encoded request size, separate warmup, quantile/error/throughput arithmetic, CSV escaping/hashes, ordinary HTTP/network/body-timeout errors, response contract/redirect safety, bounded concurrency, cancellation, writer failure, no overwrite, bounded metadata/identity maps, CLI flag/exit behavior and comparison mismatch checks.
- The focused suite retained three local integration smoke runs using the actual gateway's round_robin, least_queue and weighted policies against two actual mock HTTP backends. Each completed 12/12 successful requests with 12 CSV rows and confirmed backend/policy identity. Artifacts: `work/inference-scheduler/day-11/gateway-smoke/<policy>/{requests.csv,warmup.csv,summary.json}`. Saved settings explicitly label these local application smoke tests.
- `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — passed, exit 0. Includes formatting/vet, all Go tests, all five native executable builds, generated-file checks, Helm/shell/image checks, local API-server tests and all internal-package race checks (including the load client). Log: `work/inference-scheduler/day-11/checks.log`. Existing newer-macOS object linker warnings remain under the established SDK workaround; no test or race failure occurred.

The exact focused evidence command was:

```sh
INFERENCE_LOAD_TEST_EVIDENCE=/Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler/work/inference-scheduler/day-11/gateway-smoke make load-test
```

The evidence root must be new for another retained run. Normal `make load-test` uses temporary directories and needs no evidence variable.

## Exact changed files

| Path | Change |
| --- | --- |
| `cmd/inference-load/main.go` | Added CLI flags, signal lifecycle, JSON stdout and exit codes |
| `cmd/inference-load/main_test.go` | Added CLI input/result/cancellation tests |
| `internal/inferenceload/config.go` | Added validation, limits and backend settings snapshot |
| `internal/inferenceload/client.go` | Added bounded direct POST observations and response validation |
| `internal/inferenceload/run.go` | Added phases, worker pool, deterministic producer and artifacts |
| `internal/inferenceload/summary.go` | Added CSV, metrics and cross-run comparison guard |
| `internal/inferenceload/summary_test.go` | Added config/metric/CSV/comparison tests |
| `internal/inferenceload/run_test.go` | Added HTTP/concurrency/cancellation/artifact tests |
| `internal/inferenceload/gateway_test.go` | Added real local gateway/mock smoke checks |
| `Makefile` | Added load targets and native build |
| `README.md` | Added load-client entry point |
| `docs/inference-load.md` | Added complete usage/measurement contract |
| `docs/inference-gateway.md` | Linked load-client instructions |
| `docs/inference-scheduler/design.md` | Updated measurement status/contract |
| `docs/inference-scheduler/implementation-plan.md` | Updated current/next milestone |
| `docs/inference-scheduler/progress.md` | Added Day 11 results |
| `docs/inference-scheduler/changed-files.md` | Updated inventory |
| `docs/inference-scheduler/day-11.md` | Added this handoff |

## Limits and next checkpoint

This checkpoint proves client/CSV/summary correctness and local application integration. Its short smoke timings are not comparative benchmark evidence. The URL alone cannot identify whether traffic reaches Kubernetes, so environment and actual backend configuration must be recorded explicitly. Backend snapshots are supplied evidence; the tool does not verify deployed Kubernetes settings. Concurrency gives a deterministic ID-to-size plan, not deterministic network arrival or failure timing. Exact quantiles use O(N) memory, capped by the configured request bounds.

No project cluster resources were changed and no live benchmark was run. Source-preservation hashes and the exact changed-path inventory are retained under `work/inference-scheduler/day-11/`.

Day 12 uses this tool for repeated balanced, unequal-capacity and failure/overload runs with matching workloads/settings, retaining raw CSV and reporting dispersion. Automated live Kubernetes integration remains Day 13.

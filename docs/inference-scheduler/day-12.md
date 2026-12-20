# Day 12 handoff — 17 December 2026

Implemented a controlled local benchmark runner and repeated policy comparison reports. [Usage/scenarios/metric definitions](../inference-bench.md). Measurements use the actual gateway/mock/load code over loopback HTTP; controlled endpoint membership substitutes for Kubernetes discovery in this milestone.

## Implementation

- Added `cmd/inference-bench` / `internal/inferencebench` and `make bench-build bench-test benchmark-local`; included the sixth host executable in `make build`.
- Four fixed scenario families: balanced, unequal capacity/service time, overload and backend failure/replacement. Defaults select all three policies and three repetitions, totaling 36 runs with 240 measured attempts and 12 warmup attempts each.
- Fresh gateway/backends/transports/accounting per run; rotated policy order; identical workload seed and settings within each scenario; saved canonical settings and runtime metadata. Weighted selection retains its normal startup randomness.
- Abrupt backend connection loss, delayed endpoint removal and replacement with a new UID/socket. Retained planned/actual event times and actual client-observed recovery; rejected scenarios without healthy continuity and replacement success.
- Added optional paced dispatch to the Day 11 client (zero remains closed loop), rate-aware comparison checks, an in-process measured-start hook for event scheduling, and additive UTC start/finish CSV columns. Pacing is global, bounded and cancellation-aware, with no catch-up bursts.
- Verified raw CSV hashes, deterministic plans, counts, identities and quantiles before comparing runs. Retained raw observations and reported mean/median/range/sample SD; latency aggregates are over run-level quantiles, not pooled requests.

## Verification and measured results

Focused checks passed: order rotation, input guards, dispersion arithmetic, fixture reset, raw artifacts/comparison integrity, CSV tamper rejection, real connection loss/replacement, partial-suite retention, pacing/timestamps and cancellation.

The default **36/36-run suite passed, exit 0**, in approximately 164 seconds: 8,640 measured attempts plus 432 separate warmup attempts. All runs passed raw-artifact and cross-run settings checks. Command:

```sh
bin/inference-bench -output work/inference-scheduler/day-12/benchmark
```

Evidence: [full comparison](../../work/inference-scheduler/day-12/benchmark/comparison.md), [machine-readable comparison](../../work/inference-scheduler/day-12/benchmark/comparison.json), raw CSV/settings/events under each `runs/` directory, and `work/inference-scheduler/day-12/benchmark.log`. Nothing was retried or dropped from the suite.

Successful throughput is the per-run mean ± sample SD. Successful p95 is the median of three run-level p95 values. Error percentage is the mean across repetitions.

| Scenario | Policy | Successful requests/s | Successful p95 ms | Error % |
| --- | --- | ---: | ---: | ---: |
| balanced | round_robin | 57.54 ± 0.05 | 58.60 | 0.00 |
| balanced | least_queue | 57.51 ± 0.02 | 58.69 | 0.00 |
| balanced | weighted | 57.48 ± 0.03 | 63.73 | 0.00 |
| unequal | round_robin | 59.39 ± 0.20 | 851.24 | 2.50 |
| unequal | least_queue | 65.42 ± 0.83 | 703.93 | 1.25 |
| unequal | weighted | 72.55 ± 3.14 | 188.37 | 0.00 |
| overload | round_robin | 9.33 ± 0.00 | 122.96 | 95.83 |
| overload | least_queue | 9.33 ± 0.00 | 122.89 | 95.83 |
| overload | weighted | 9.34 ± 0.01 | 122.85 | 95.83 |
| failure | round_robin | 52.30 ± 0.05 | 95.91 | 7.92 |
| failure | least_queue | 53.44 ± 0.11 | 99.01 | 5.97 |
| failure | weighted | 53.07 ± 0.19 | 107.23 | 6.53 |

Observed interpretation:

- Balanced throughput was essentially equal; weighted had a higher median success p95 in these repetitions.
- In this unequal capacity/service-time fixture, weighted achieved about 22% more successful throughput than round robin, with lower successful p95 and no observed errors. Weighted also had greater throughput variation. This result applies to this combined fixture, not arbitrary heterogeneous deployments.
- All policies behaved almost identically under the zero-queue overload fixture. Rejections dominated (95.83%); the common conservative admission/polling behavior matters here. Attempted throughput is not successful throughput.
- During failure, least queue had the highest mean successful throughput and lowest error percentage here; weighted had the highest median success p95. Each repetition demonstrated continued healthy service and replacement success. Median replacement-to-client-success times were 53.98 ms (RR), 54.16 ms (LQ) and 55.41 ms (weighted). These small differences do not establish significance or a universal ranking.

`make bench-test` passed, as did `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` (exit 0). Full verification includes formatting/vet, all Go checks, all six native executable builds, generated-file checks, Helm/shell/image checks, temporary local API-server tests and all internal-package race checks. Logs: `work/inference-scheduler/day-12/{focused,build,checks}.log`. Existing SDK workaround linker warnings remain without test/race failures. No benchmark measurements overlapped the full verification workload.

An independent Python audit re-read all 9,072 CSV observations and checked file/workload hashes, counts, identities, latency quantiles, actual wall-time rates, error fractions, recovery timestamps and aggregate sample statistics against the saved reports. All checks passed. `verification.json`, command exit records, changed paths and original-source preservation are retained under `work/inference-scheduler/day-12/`; all 127 original project source/config/document files remain unchanged.

## Exact changed paths

- Added `cmd/inference-bench/{main.go,main_test.go}`.
- Added `internal/inferencebench/{config.go,fixture.go,run.go,analyze.go,report.go,bench_test.go}`.
- Updated `internal/inferenceload/{config.go,client.go,run.go,summary.go,run_test.go,summary_test.go}` and `cmd/inference-load/main.go` for pacing, timestamps and the measurement anchor.
- Updated `Makefile`, `README.md`, `docs/inference-load.md`, `docs/inference-scheduler/{implementation-plan,design,progress,changed-files}.md`.
- Added `docs/inference-bench.md` and `docs/inference-scheduler/day-12.md`.

## Boundaries and next checkpoint

The gateway's policy, stats, admission, timeout and failure-handling code is unchanged. No images/charts were rebuilt or project cluster resources modified. Backend snapshots are generated from the exact local fixture settings; raw identities and event schedules are retained. The original source project remains unchanged, with preservation hashes under current evidence.

This local suite does not measure Kubernetes detection/rollout timing or real GPU/model performance. The unequal fixture changes capacity and service time together. Paced backpressure and conservative reservations are part of observed behavior. Host/Go-runtime effects and weighted randomness remain; repeated runs report variation without claiming statistical significance.

Day 13 adds isolated Kubernetes integration: varied backend pools, actual EndpointSlice churn, Helm policy upgrades, overload/timeouts and retained live evidence.

# Local routing benchmark

`bin/inference-bench` runs repeatable comparisons of round robin, least queue and weighted routing using the actual gateway and bounded mock backends over loopback HTTP. It uses the [Day 11 load client](inference-load.md), creates fresh instances for every run, and retains all raw observations. This harness controls endpoint membership directly; it does not use Kubernetes or physical GPUs.

## Run

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
make bench-build
bin/inference-bench -help
bin/inference-bench -output work/inference-scheduler/bench/my-run
```

`make benchmark-local` builds and runs the default suite into a new timestamp/PID directory. The default is **36 sequential runs**: four scenarios × three policies × three repetitions, with 240 measured attempts/run, 12 warmup attempts and a one-second warmup pause. Expect a few minutes on this host. Existing result directories are rejected.

Available flags: `-output`, `-repetitions` (3–10), `-requests` (3–100,000), `-seed` (default 42), `-scenarios` and `-case-timeout` (5 seconds–15 minutes, default one minute/run). Failure needs at least 151 measured requests so pacing extends at least 500 ms past replacement. A deadline can still interrupt a run whose requests/backpressure exceed the available time; partial results are retained and the suite is marked incomplete.

For a smaller complete scenario family:

```sh
bin/inference-bench -scenarios balanced -requests 120 -repetitions 3 \
  -output work/inference-scheduler/bench/balanced-check
```

## Fixed scenarios

Prompt sizes are 256, 1,024 and 4,096 bytes, sampled by the same workload seed. Both backends accept up to 256 work units. The simulated service time is `base_ms + work_unit_ms * ceil(prompt_bytes/256)`.

| Scenario | Backend A: concurrent / queue / base ms / unit ms | Backend B | Client workers | Dispatch rate limit |
| --- | --- | --- | ---: | ---: |
| balanced | 2 / 16 / 25 / 2 | Same as A | 8 | 60/s |
| unequal | 4 / 16 / 15 / 1 | 1 / 16 / 80 / 3 | 12 | 80/s |
| overload | 1 / 0 / 90 / 2 | Same as A | 16 | 250/s |
| failure | 2 / 16 / 35 / 1 | Same as A | 8 | 60/s |

Failure events, relative to the **measured client phase start**:

1. At 750 ms, abruptly close backend B's connections and cancel its active work.
2. At 1,000 ms, remove its endpoint from the controlled membership source.
3. At 2,000 ms, start a replacement with a new pod UID/socket and add it to membership.

All gateway inference/stat timeouts, polling intervals, admission limits and algorithms use their existing defaults. There is one gateway per fresh backend pool. The unequal scenario changes both capacity and service time, so it measures that combination rather than isolating each factor.

## Fairness and checks

- The same request count, concurrency, rate, timeout, warmup, prompt list, workload seed and backend settings apply to every policy/repetition within a scenario.
- Policy order rotates by repetition: RR/LQ/W, LQ/W/RR, W/RR/LQ. With three repetitions each policy occupies each position once.
- A fresh gateway, backend pool, reservations, HTTP transports and stats state are created per run. The next run starts only after the previous fixture is closed.
- Request pacing is bounded by available workers and never catches up with a burst after a stall. This is a paced client with backpressure, not an unbounded open-loop arrival queue. Achieved throughput may be below the dispatch limit.
- Workload generation is seeded; the gateway's weighted RNG uses its normal independent startup randomness. Repetitions capture this variation.
- The runner invokes `ValidateComparable` across every run in a scenario. It additionally reads both CSV files, verifies their hashes, unique IDs, deterministic prompt plan/workload digests, policy/backend identities, counts and latency quantiles before aggregation.
- Failure runs must record all three events, successful service from healthy backend A during the outage, and a complete successful client response from the replacement. An unexercised or invalid scenario stops the suite; it is not silently reported as a successful benchmark.

## Results

| Artifact | Purpose |
| --- | --- |
| `plan.json` | Planned order, repetitions, seed, host/runtime metadata and config |
| `scenarios/*.json` | Canonical backend, load, failure-plan and common gateway settings |
| `runs/<sequence-scenario-repetition-policy>/summary.json` | Full Day 11 phase summary/settings |
| `runs/.../requests.csv`, `warmup.csv` | Per-attempt observations, including failures and UTC request start/finish times |
| `runs/.../events.json` | Planned/actual failure event times, identities and active/queued work at disconnection |
| `runs/.../endpoints.json` | Actual namespace/pod/UID/socket identities mapped to stable logical backend roles |
| `comparison.json` | Suite status, run index, per-run outage/recovery analysis and aggregate statistics |
| `comparison.md` | Reviewable rate/latency/error/recovery tables and links to raw evidence |

Aggregates report each run's attempted/successful throughput and error fraction using mean, median, min, max and **sample** standard deviation. Latency summaries aggregate run-level p50/p95 values; they do not pool requests from different repetitions. Missing success samples remain null. Backend distribution counts all assigned requests, including failures; successful counts and unassigned attempts are also retained.

Recovery is measured from replacement membership insertion to the first complete successful **client** response from that replacement, using CSV finish timestamps. The outage window is backend-down through replacement insertion. Per-run analysis retains outage-started attempts/errors and healthy-backend successful completions during that window. Event scheduling jitter is retained, so the actual windows can differ slightly across policies.

SIGINT/SIGTERM cancel the current client/fixtures and retain available CSV/partial manifests. Exit 0 means the entire requested suite completed and passed its integrity checks; 1 means experiment/artifact failure; 2 means invalid flags/config; 130 means interruption. No suite retries or data filtering discard a bad run.

## Interpretation

Compare policies **within** a scenario, alongside successful throughput, success-only latency and errors. Fast rejections can raise attempted throughput and lower all-attempt latency. Conservative reservations plus 250 ms stats polling can limit admission even when a mock slot becomes free. Different scenario families have different offered loads and are not equivalent workloads.

These are timer-based CPU-only mocks and loopback networking in one process. Host scheduling, Go runtime/GC, transport behavior, weighted randomness and event timing affect results. Three repetitions do not establish statistical significance. No real GPU utilization, model inference, Kubernetes detection latency or cluster scalability can be inferred. [Day 12 results](inference-scheduler/day-12.md) distinguish measured outcomes from these limits; Day 13 adds live Kubernetes integration.

```sh
make bench-test
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

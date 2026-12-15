# Day 8 handoff — 12 December 2026

Implemented `--policy=weighted` alongside round_robin and least_queue. The default remains round_robin. Weighted selection uses fresh backend capacity, the simulated service estimate for the incoming prompt size, and active/queued/local outstanding work units. It shares the existing readiness, max-work, bounded-admission and reservation lifecycle checks.

## What changed and why

- Added `internal/gateway/weighted.go` with the documented formula: for incoming byte-work size u, concurrent capacity C, outstanding active + queued + locally unacknowledged work O and T = max(1, base_delay_ms + work_unit_delay_ms*u), compute `W = C / (T * (1 + O/(C*u)))`. All quantities come from live valid /stats and local dispatch state, never CSV data. The 1 ms floor makes zero-delay mocks safe for weighting.
- Extended `internal/gateway/routing.go` to collect positive weights for eligible endpoints and take one cumulative-weight random draw in canonical endpoint order. Selection and local work reservation stay atomic. A per-router PCG generator is accessed under the same mutex, seeded independently at startup, and replaced with fixed seeds in tests. The weights array is bounded at the existing 256-pod pool limit. No new worker, queue, request history, dependency or seed/tuning flag was added.
- Extended policy validation and `cmd/inference-gateway/main.go` help to accept all three policies. Unsupported values still fail startup. Round robin retains cyclic first-eligible selection and least queue retains minimum count/rotating ties.
- Added `weighted_test.go` for exact weights, numerical bounds, seeded probabilities, stable reproducibility across endpoint order, local outstanding-work effects, eligibility/freshness, concurrent reservations, actual mock stats/forwarding, defaults/startup and maximum pool size. Shared retirement/replacement/concurrent membership tests in `routing_test.go` now run under all three policies.
- Updated the gateway guide with formula units and signal semantics: counts gate admission; capacity/service/work units determine weighted preference. Simulated GPU occupancy is derived from active slots and is not counted again. Mean latency is diagnostic and memory/VRAM is not modeled. This adds no real hardware telemetry.

## Exact files changed in this day

Added:

- `internal/gateway/weighted.go`
- `internal/gateway/weighted_test.go`
- `docs/inference-scheduler/day-08.md`

Updated:

- `internal/gateway/routing.go`
- `internal/gateway/routing_test.go`
- `cmd/inference-gateway/main.go`
- `README.md`
- `docs/architecture.md`
- `docs/inference-gateway.md`
- `docs/inference-scheduler/design.md`
- `docs/inference-scheduler/implementation-plan.md`
- `docs/inference-scheduler/progress.md`
- `docs/inference-scheduler/changed-files.md`

Ignored outputs: rebuilt native executables, including `bin/inference-gateway`, and `work/inference-scheduler/day-08/` evidence. No API, backend, operator, plugin, chart or dependency edits.

## Tests and commands

1. `gofmt -w cmd/inference-gateway internal/gateway` — passed.
2. `CGO_ENABLED=0 go test -count=1 -timeout=60s -v ./internal/gateway ./cmd/inference-gateway` — passed with approved local-listener/cache access. Log: `work/inference-scheduler/day-08/focused.log`. Verified exact formula terms, zero-delay floor, finite positive extreme weights, reproducibility with identical PCG seeds despite source reordering, local pending-work penalties, exclusion of unready/invalid/full/size-incompatible candidates, expiry/recovery, concurrent capacity bounds and real mock responses/headers. Shared reservation/membership suites passed under all policies.
3. Seeded probability checks used PCG seeds `(17,29)`, 1500 selections per case and constant validated observations refreshed between completed requests. Actual first-backend assignment counts from the focused log:

| Controlled input difference | Expected first-backend probability | Actual assignments |
| --- | --- | --- |
| Capacity 1 vs 3; otherwise equal | 0.25 | 359 / 1500 |
| Simulated service 10 vs 30 ms; otherwise equal | 0.75 | 1132 / 1500 |
| Six active work units vs zero | 0.20 | 278 / 1500 |
| Six queued work units vs zero | 0.20 | 278 / 1500 |
| Request size 1 unit; A: 1+10u ms, B: 20+u ms | 21/32 | 994 / 1500 |
| Request size 16 units with the same backends | 36/197 | 257 / 1500 |

These are deterministic correctness checks against explicit probabilities with a tolerance, not comparative load-test results, throughput/latency measurements or GPU benchmarks. Another test kept a 256-unit request locally in flight while backend stats still reported idle; that reservation strongly reduced its backend's probability until completion/retirement.

4. Added the 256-endpoint/single-eligible-tail boundary test after the focused pass. `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` then **passed, exit 0**, including that test and the complete gateway race suite. Full checks covered formatting/vet, all Go tests, all four native builds, generation reproducibility, strict Helm lint/render/schema checks, shell guards/syntax, local API-server admission/reconciliation/status tests and all internal-package race checks. Log: `checks.log`; exit record: `checks-exit-code`. The existing newer-macOS object linker warnings remain under the SDK workaround, without test failures.
5. Built CLI smoke: --help returned 0 and advertised all policies. round_robin, least_queue and weighted passed policy validation and rejected a deliberately invalid port before any cluster access. Bogus, uppercase WEIGHTED and removed bootstrap values failed policy validation. Log: `cli-smoke.log`.
6. Original project preservation: all 127 files in the Day 1 source/config/document SHA-256 manifest remained unchanged. Evidence: `preservation.txt`. No cluster command or mutation ran and no command used the original project's working directory.

Only documentation/evidence updates followed the passing full suite. The actual Day 8 file list is in `work/inference-scheduler/day-08/changed-files.json`; cumulative changes are in [changed-files.md](changed-files.md).

## Remaining risks and next day

Weighted routing is a probabilistic heuristic: a lower-weight eligible backend can still receive requests, and a small batch need not match expected proportions. It uses configured CPU-only delay coefficients rather than a real model/GPU performance estimator. The conservative reservation ledger can double-count work until a successful refresh retires completions, affecting weights and admission; small/zero queues and fast service can produce temporary 503s. Slow stats waves may leave samples stale and fail closed.

No live gateway pod, container build/runtime, Helm policy upgrade or comparative CSV benchmark is claimed. Native tests use fake Kubernetes discovery, local HTTP mock backends and local envtest processes. All real-GPU utilization/VRAM/performance conclusions remain out of scope.

Next is Day 9: add the separate gateway image, Helm Deployment/Service/service account and namespace-scoped EndpointSlice permissions; validate all policy values at schema and template-render time; prove policy arguments alter the pod template. Use one gateway replica/Recreate so independent reservation ledgers do not overlap during upgrades. Isolated live integration remains Day 13 and repeated comparative measurements Day 12.

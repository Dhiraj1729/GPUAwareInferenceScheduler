# Day 6 handoff — 10 December 2026

Implemented round-robin routing with fresh backend stats, atomic selection and conservative local admission accounting. The temporary `discovery_first` behavior is removed. The gateway now defaults to `--policy=round_robin`; other/unimplemented policies fail startup. This is request routing among ready pods, not Kubernetes pod placement.

## What changed and why

- Added `internal/gateway/routing.go`: sorts current endpoints, continues rotation after the last chosen identity and skips ineligible members. Cursor advancement and reservation occur under one mutex, preventing simultaneous requests from choosing based on the same free slot. List ordering and membership changes do not reset the cursor to the first pod. Round robin never ranks candidates by queue, capacity or simulated GPU occupancy.
- Added `internal/gateway/stats.go`: direct GET /stats with 500 ms timeout, 16 KiB body/16 KiB header bounds and at most eight workers. Waves are requested every 250 ms and never overlap. Individual samples expire one second after GET start. Invalid/missing/null counts cannot be interpreted as zero load; bounds and snapshot consistency are validated. Failed polls do not renew observations, while an explicit valid `ready=false` immediately excludes a pod.
- Implemented shared conservative reservations now, ahead of least queue, because common eligibility must account for requests sent since the cached backend observation. Backend active + queued + local unacknowledged requests must remain below capacity + queue capacity. Local work-unit totals are retained for the next policies. Counters are aggregate per endpoint, with no per-completed-request history. A successful poll retires only completions known before its GET began; dispatches/completions during the GET remain reserved. Completion callbacks are idempotent. Membership epochs prevent an old poll from reviving a removed/rejoined pod, and UID/IP/port replacements receive new state.
- Updated `server.go` to choose through the router and set `X-Routing-Policy: round_robin`; HTTP lifecycle owns the stats poller and its cleanup. Readiness now needs fresh discovery and valid ready stats, while momentary queue saturation does not flap readiness. No eligible backend returns 503; the existing 128-request global limit still returns 429 without queueing.
- Updated `run.go` and the entry point to validate/forward the policy flag. There are no extra tuning flags. Updated forwarding test setup so forwarding-only tests isolate stats I/O, while integration tests use the real mock /stats API.

Least-queue ranking, weighted selection, gateway image/Helm packaging and the load tool remain future milestones. The common reservation infrastructure is available for Day 7; no policy other than round robin is implemented.

## Exact files changed in this day

Added:

- `internal/gateway/routing.go`
- `internal/gateway/stats.go`
- `internal/gateway/routing_test.go`
- `internal/gateway/stats_test.go`
- `internal/gateway/round_robin_test.go`
- `docs/inference-scheduler/day-06.md`

Updated:

- `cmd/inference-gateway/main.go`
- `internal/gateway/run.go`
- `internal/gateway/server.go`
- `internal/gateway/server_test.go`
- `README.md`
- `docs/architecture.md`
- `docs/inference-gateway.md`
- `docs/inference-scheduler/design.md`
- `docs/inference-scheduler/implementation-plan.md`
- `docs/inference-scheduler/progress.md`
- `docs/inference-scheduler/changed-files.md`

Ignored outputs: rebuilt `bin/inference-gateway` and evidence in `work/inference-scheduler/day-06/`. No API, backend, operator, plugin, chart or dependency changes.

## Tests and commands

1. `gofmt -w cmd/inference-gateway internal/gateway` — passed.
2. Initial sandboxed focused tests compiled, but local HTTP test listener creation was denied; reran with approved loopback access.
3. `CGO_ENABLED=0 go test -count=1 -timeout=60s -v ./internal/gateway ./cmd/inference-gateway` — passed. Log: `work/inference-scheduler/day-06/focused.log`. Covers real GET /stats validation, body/header timeout behavior, invalid/missing/null fields, sample age from GET start, bounded workers/cancellation, no overlapping waves, expiry/failure/recovery, request-size/full/unready filtering, stable rotation without load ranking, reservation retirement/idempotency, membership changes during polls and replacement identity.
4. Local HTTP correctness test: 72 simultaneous requests through the gateway to three real CPU-only mock servers completed with exactly 24 responses from each backend; selected backend headers matched device identity and all responses reported round_robin. A separate 240-call concurrent selection test also produced equal counts, and 64 simultaneous reservations against three single-slot backends admitted only three until a successful refresh retired completions. These are correctness tests, not performance benchmarks.
5. Added a concurrent membership-refresh/selection stress test after the focused pass. `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` then **passed, exit 0**, including this test and gateway race checks. Full suite includes format/vet, all Go tests, four native builds, generated-file reproducibility, strict Helm lint/render/schema checks, shell syntax/context/ownership guards and actual local API-server admission/reconciliation/status tests. Log: `checks.log`; exit record: `checks-exit-code`. Existing newer-macOS object linker warnings remain under the known SDK workaround; there was no test/race failure.
6. Built CLI smoke: `./bin/inference-gateway --help` returned 0 and documented --policy; bogus, removed bootstrap and unimplemented least_queue values returned 1 before cluster access. Explicit round_robin passed policy validation and rejected a deliberately invalid port. Log: `cli-smoke.log`.
7. Original project preservation: all 127 files in the saved original source/config/document SHA-256 manifest remain unchanged. Evidence: `preservation.txt`. No cluster command or mutation was run.

Only documentation/evidence updates followed the passing full suite. Per-day changed-file hashes/list are in `work/inference-scheduler/day-06/changed-files.json`; the cumulative source inventory is [changed-files.md](changed-files.md).

## Remaining risks and next day

The conservative estimate can double-count in-flight work already present in backend stats, or hold a completion until a later successful poll. Small/zero queues and very short simulated service times may therefore produce temporary 503s despite an available backend slot. This deliberate tradeoff avoids claiming exact distributed queue knowledge without backend acknowledgement IDs. No real GPU utilization/memory measurement is added.

Slow stats pools can make refresh waves exceed 250 ms; ticks coalesce and individual expired samples fail closed. Readiness/eligibility now requires the existing CPU-only /stats contract. Membership changes and failures are bounded by discovery/stats freshness windows, and an already-dispatched POST is never retried.

All validation here is local (fake Kubernetes discovery, real local HTTP servers and local envtest API servers). Gateway pod/image/chart deployment remains Day 9; isolated live Kubernetes acceptance remains Day 13. The original project and cluster workloads are untouched.

Next is Day 7: rank eligible backends by active + queued + unacknowledged requests for least_queue, rotate ties, reuse this ledger and expand policy-specific concurrent/stats-refresh tests. Weighted routing remains Day 8.

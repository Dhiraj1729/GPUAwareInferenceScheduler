# Day 7 handoff — 10 December 2026

Implemented `least_queue` alongside the existing default `round_robin` policy. It selects the eligible backend with the smallest `active_requests + queued_requests + local_unacknowledged_requests` count. Equal minimum scores rotate through the existing stable endpoint cycle. This extends request routing among already-running pods; operator/default-scheduler placement logic is untouched.

## What changed and why

- `internal/gateway/routing.go`: added the LeastQueue policy constant and startup validation. The selection pass applies the same freshness, readiness, request-size and admission-capacity gates as round robin. Least queue scans every eligible backend for the lowest outstanding-request count. Traversal starts after the last selected identity and retains the first equal minimum, so equal scores rotate across requests and stats refreshes. Selection, reservation and cursor advancement remain atomic under the existing mutex. Round robin still stops at the first eligible member of its cycle.
- `cmd/inference-gateway/main.go`: help now advertises `round_robin | least_queue`. The default remains round_robin. Weighted, removed bootstrap and unknown policy values are rejected.
- `internal/gateway/least_queue_test.go`: added unequal active/queued load, request-count scoring, local dispatch accounting, ties after successful refresh, input-order changes, ineligible/stale/missing stats, bounded concurrent admission, real mock /stats/forwarding, cancellation/failure cleanup and startup/default tests.
- `internal/gateway/routing_test.go`: the existing reservation-retirement, removed/rejoined/replacement identity and concurrent membership-refresh/selection suites now run under both implemented policies. A small optional policy parameter in the test helper avoids duplicating the shared-state tests.
- Updated gateway configuration/architecture/design/progress documentation. No extra state store, tuning flag, queue, worker, metrics dependency, backend endpoint, or Kubernetes permission was introduced.

The outstanding count includes in-flight requests and completions not yet retired by a successful poll that began after their completion. This uses Day 6's aggregate ledger; a concurrent stats refresh cannot discard requests dispatched during the poll, and callbacks remain idempotent. The gateway's 128-request no-queue limit, eight stats workers, freshness windows and direct-pod forwarding behavior remain in effect.

## Exact files changed in this day

Added:

- `internal/gateway/least_queue_test.go`
- `docs/inference-scheduler/day-07.md`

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

Ignored outputs: rebuilt `bin/inference-gateway`, existing native build outputs, and `work/inference-scheduler/day-07/` evidence. No API, backend, operator, plugin, chart, dependency or cluster changes.

## Tests and commands

1. `gofmt -w cmd/inference-gateway internal/gateway` — passed.
2. `CGO_ENABLED=0 go test -count=1 -timeout=60s -v ./internal/gateway ./cmd/inference-gateway` — passed, using approved loopback access for local HTTP servers. Log: `work/inference-scheduler/day-07/focused.log`. All new least-queue tests and the expanded shared-policy suites passed; existing round-robin and forwarding tests passed.
3. A concurrent correctness test started one backend with six observed outstanding requests and the other two idle. Among 240 new assignments, that backend received 76 and the others 82 each, leaving all three at the same estimated outstanding count of 82. Another 64-call burst against three single-slot backends admitted exactly three before a successful sample retired completions. These tests establish score/reservation correctness, not throughput or hardware performance.
4. The real mock integration test sampled an active request on backend A and an idle backend B through actual GET /stats responses. It canceled the test's held A request after sampling, then confirmed the gateway selected B using that measured snapshot, preserved the inference response/device identity, and returned `X-Routing-Policy: least_queue` and the matching selected-backend header. A separate cancellation/backend-503 test checked exactly one completion and eventual reservation retirement.
5. `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — **passed, exit 0**. Log: `checks.log`; exit record: `checks-exit-code`. Includes formatting, vet, all Go tests, all four native executable builds, generation reproducibility, strict Helm lint/render/schema checks, shell syntax/context/ownership guards, local API-server admission/reconciliation/status tests and all internal-package race checks. Existing newer-macOS object linker warnings remain under the known SDK workaround, with no test/race failures.
6. Built CLI smoke: `./bin/inference-gateway --help` returned 0 and advertised both policies. Explicit round_robin/least_queue passed policy validation and rejected a deliberately invalid port before cluster access; weighted/unknown policies returned an unsupported-policy error. Log: `cli-smoke.log`.
7. Original-project source/config/document SHA-256 preservation check: all 127 files in the saved Day 1 manifest remained unchanged. Evidence: `preservation.txt`. No command used the original project as working directory, and no cluster-changing command ran.

Only documentation/evidence edits followed the passing full suite. This day's actual changed-file inventory is in `work/inference-scheduler/day-07/changed-files.json`; the cumulative inventory is [changed-files.md](changed-files.md).

## Remaining risks and next day

Least queue ranks absolute request counts. One large prompt counts the same as one small prompt; relative capacity, service time, latency, work units and simulated GPU occupancy do not contribute to this score. Request size and absolute capacity still constrain eligibility. The conservative ledger can temporarily double-count work already reported by the backend, influencing both score and admission; short service times/small queues can produce temporary 503s until a fresh successful sample retires completions.

All validation is local. No live gateway pod, Helm policy upgrade, comparative CSV benchmark or real GPU performance result is claimed. Gateway image/chart/pod packaging remains Day 9; isolated live integration remains Day 13. Simulated GPU telemetry is unchanged and is not physical GPU utilization or VRAM measurement.

Next is Day 8: implement the documented dynamic weighted formula based on capacity, service estimate for the incoming request size and outstanding work, with deterministic seeded selection tests. Keep round robin as the default and preserve both existing policies' behavior.

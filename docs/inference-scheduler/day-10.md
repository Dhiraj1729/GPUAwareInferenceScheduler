# Day 10 handoff — 15 December 2026

Added repeatable gateway failure acceptance across round robin, least queue and weighted routing. These tests exercise actual loopback HTTP for backend stats and inference, including the real bounded mock backend. Kubernetes membership is controlled with fake EndpointSlice clients; freshness boundaries use a controlled clock. No project cluster is required or mutated.

The existing runtime safeguards cover these scenarios; this checkpoint adds acceptance coverage and a focused Make target. Routing algorithms, admission thresholds, polling defaults, images, charts and API contracts are unchanged. No gateway redeployment is required for this test-only checkpoint.

## Failure matrix

Every row is exercised under all three policies:

| Scenario | Expected result and recovery |
| --- | --- |
| Backend 429, 503 or 500 | Preserve backend status/body and Retry-After, plus selected backend/policy headers. Dispatch exactly once. |
| Backend connection reset or truncated response | Return 502, release the gateway slot and retain conservative accounting until a subsequent successful stats sample. |
| Slow response headers or body | Return 504 and cancel the upstream request. A recovered backend can receive another request after fresh stats acknowledge completion. |
| Oversized backend headers/body or redirect | Return 502; never follow redirects or replay POST. |
| Failed, malformed, incomplete, oversized or slow stats | Failed samples do not renew the previous sample. Exclude the backend at the original one-second expiry; valid stats restore eligibility. |
| Explicit ready=false | Exclude immediately after the successful sample, even if earlier ready stats remain within their freshness window. |
| One failed member in a healthy pool | Continue routing to the fresh healthy member; retain gateway readiness. The failed member can rejoin after valid stats. |
| Endpoint unready, terminating or deleted during dispatch | Stop assigning new requests. An already dispatched request may finish with its original identity. |
| Replacement pod with the same name/address and a new UID | Require its own stats; do not inherit old observations/reservations. Clean up retired state after the old request completes. |
| Discovery outage while stats remain healthy | Keep still-fresh discovery only until its original five-second expiry; healthy stats cannot renew membership. Require fresh stats after observed expiry/rejoin. |
| Global gateway overload | With a one-slot test gateway, 32 simultaneous extra callers get 429/Retry-After without reaching or queuing at the backend. Readiness remains independent of saturation. |
| Client cancellation | Actual mock work is canceled, active capacity returns, gateway slots release, and fresh stats retire the completed reservation. |
| Backend overload after an idle gateway sample | Actual backend returns 429/Retry-After. Once full stats arrive, the gateway rejects with 503 without another dispatch. Both recover after load is canceled. |
| Shutdown during inference and a blocked stats poll | Stop admission and stats polling, drain the active HTTP request, close the listener and join the poller. A stalled inference reaches its request deadline and cancels upstream. |
| Invalid/oversized input or unsupported work size | Reject before upstream dispatch; consume no backend reservation and release the gateway slot. A subsequent valid request succeeds. |
| Stats worker cancellation | Against 24 endpoint identities, at most eight real HTTP stats calls run concurrently. Canceling the poller cancels those calls and prevents queued jobs from dispatching. |

Existing discovery pagination/pool-bound, nonoverlapping poll-wave, request/response boundary, membership/reservation concurrency and transport/cancellation tests remain part of the full regression suite. The new acceptance scenarios check successful recovery, not just an initial error status. No global goroutine-count assertions are used; component exits, counters, request counts, joined pollers and closed listeners provide bounded lifecycle evidence.

## Current operational limits

| Limit | Default |
| --- | --- |
| Per-backend estimated admission | active_requests + queued_requests + local reservations < capacity + queue_capacity |
| Mock processing/queue capacity | 2 active + 16 queued per pod; configurable through AIWorkload simulation values |
| Gateway active inference requests | 128; excess returns 429, with no internal inference queue |
| Stats interval / request timeout / maximum age | 250 ms / 500 ms / 1 second |
| Stats workers / response size | 8 / 16 KiB |
| Discovery interval / list timeout / maximum age | 1 second / 2 seconds / 5 seconds |
| Discovery pool | 256 pod identities, bounded pagination |
| Inference request / upstream response size | 64 KiB / 128 KiB |
| Inference timeout / default shutdown drain | 10 seconds / up to 12 seconds |

Gateway timing/concurrency values remain code defaults; this work does not introduce Helm settings for them. Backend capacity is reported by /stats. No GPU utilization percentage threshold or real GPU health inference is added. Pool membership and application failure detection are eventual; an in-flight request can fail before stats or EndpointSlices reflect a lost pod.

## Reproduce

From the project root:

```sh
make gateway-failure-test
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

The first command runs only the new failure acceptance tests with a 90-second suite timeout. The second includes formatting, vet, Go tests/builds, generation, Helm/shell/image checks, local API-server tests and internal-package race checks. Both use temporary loopback servers and may need local network/Go-cache access in a restricted runner. Neither invokes the user's Kubernetes context.

## Verification evidence

- `make gateway-failure-test` — passed, exit 0: nine test groups, 81 policy/scenario cases. Log: `work/inference-scheduler/day-10/focused.log`.
- `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — passed, exit 0. Includes formatting/vet, all Go tests, all four native executable builds, generated-file checks, three-chart Helm contracts, shell guards, four image-format test groups, local API-server admission/reconciliation/status tests, actual Helm policy desired-state upgrades and internal-package race checks. Log: `work/inference-scheduler/day-10/checks.log`. The established SDK workaround still emits newer-macOS object linker warnings; no test or race failure was reported.
- Source preservation and the exact changed-path inventory are recorded under `work/inference-scheduler/day-10/`. No runtime/image/chart/API source file was changed by this checkpoint and no cluster command was executed.

## Changed files

- `internal/gateway/failure_test.go`: forwarding/stats/discovery failures, endpoint replacement and degraded-pool recovery.
- `internal/gateway/failure_lifecycle_test.go`: actual mock overload/cancellation, HTTP shutdown, invalid-input cleanup and bounded stats worker cancellation.
- `Makefile`: `gateway-failure-test` and help text.
- `README.md`, `docs/inference-gateway.md`, `docs/inference-scheduler/{design,implementation-plan,progress,changed-files}.md`: current status, commands and evidence links.
- `docs/inference-scheduler/day-10.md`: this handoff and failure matrix.

## Scope and next checkpoint

The user reported completing the manual image/deployment/routing test steps before Day 10. This checkpoint does not collect new live Kubernetes failure evidence or comparative performance measurements. The local tests prove application behavior and controlled EndpointSlice transitions, not real kubelet failure-detection timing, node/network failures or Deployment rollouts. Historical Day 9 statements describe what was observed then and remain unchanged.

Day 11 adds the bounded load generator with one CSV row per attempted request, including failures/cancellations, latency, HTTP status and backend/policy identity. Comparative measurements remain Day 12 and automated live integration remains Day 13.

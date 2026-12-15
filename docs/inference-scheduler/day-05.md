# Day 5 handoff — 10 December 2026

Implemented the gateway application, EndpointSlice discovery and direct pod forwarding. The gateway chooses among already-running pods; it does not change the operator's pod placement or contact the backend ClusterIP. User-facing configuration and HTTP/discovery behavior are in [the gateway guide](../inference-gateway.md).

## What changed and why

- Added `cmd/inference-gateway/main.go`: required backend namespace/Service, HTTP port, explicit local kubecontext, signal handling. In a future pod it uses in-cluster service-account authentication; native execution never silently uses the host's current context.
- Added `internal/gateway/discovery.go`: one serial polling wave per second, a two-second list deadline, label/namespace scoping, ready/nonterminating Pod targets with UID, named TCP `http` ports, IPv4/IPv6 normalization, deduplication, replacement identity, immutable snapshots and five-second stale expiry. Pagination is bounded to 16 requested pages of 100 slices and a pool of 256 pods; failed/partial results never replace a good snapshot.
- Added `internal/gateway/server.go`: strict existing prompt JSON, direct HTTP forwarding to the selected IP/port, health/readiness probes and selected-backend header. Success bodies and backend errors are preserved. Requests are cancelable, response/header/body sizes and network waits are bounded, redirects are refused, and POSTs are not retried. A 128-request no-queue admission limit was brought forward from Day 6; basic timeout/response/shutdown safeguards were brought forward from Day 10 because the initial forwarding application already needs them.
- Added `internal/gateway/run.go`: wires typed namespace-scoped discovery client, HTTP listener, poller and shutdown. Both Kubernetes and backend HTTP transports close idle connections on exit.
- Added discovery/forwarding/configuration/lifecycle tests in `internal/gateway/*_test.go`; added the executable to `make build` and updated current architecture/status/guide documents.

Day 5's `discovery_first` header identifies temporary selection of the first endpoint in stable order. This is a development checkpoint, not a fourth final policy, a fair load balancer, or a performance claim. There is no backend `/stats` polling/reservation ledger yet. EndpointSlice membership drives eligibility; the backend remains authoritative for its bounded queue and prompt limits. Day 6 replaces bootstrap selection with round robin and adds common fresh-stats eligibility.

## Exact files changed in this day

Added:

- `cmd/inference-gateway/main.go`
- `internal/gateway/discovery.go`
- `internal/gateway/server.go`
- `internal/gateway/run.go`
- `internal/gateway/discovery_test.go`
- `internal/gateway/server_test.go`
- `internal/gateway/run_test.go`
- `docs/inference-gateway.md`
- `docs/inference-scheduler/day-05.md`

Updated:

- `Makefile`
- `README.md`
- `docs/architecture.md`
- `docs/inference-scheduler/design.md`
- `docs/inference-scheduler/implementation-plan.md`
- `docs/inference-scheduler/progress.md`
- `docs/inference-scheduler/changed-files.md`

Ignored build/evidence output: `bin/inference-gateway` and `work/inference-scheduler/day-05/`. No API, chart, dependency, operator, plugin or backend code changes were needed for Day 5.

## Tests and commands

1. `gofmt -w cmd/inference-gateway internal/gateway` — passed.
2. Initial sandboxed `go test ./internal/gateway ./cmd/inference-gateway` compiled but could not bind local HTTP test listeners. Retried with approved loopback access.
3. `CGO_ENABLED=0 go test -count=1 -timeout=45s -v ./internal/gateway ./cmd/inference-gateway` — passed. Log: `work/inference-scheduler/day-05/focused.log`. Covered endpoint filters and readiness, namespace/Service scoping, add/remove/replacement, dual-stack dedup, pagination/error bounds, expiry/recovery, serial polling/cancellation, snapshot isolation, direct mock-backend responses, HTTP validation/statuses, response bounds, redirect/header handling, unavailable/slow backends, upstream cancellation, admission saturation and graceful drain. Real IPv6 loopback forwarding passed on this host; it was not skipped.
4. `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — passed, exit 0. Log: `work/inference-scheduler/day-05/checks.log`; exit record: `checks-exit-code`. Ran format checks, vet, all Go tests, all four native executable builds, generation reproducibility, strict Helm lint/render/schema tests, shell guards/syntax, local API-server admission/reconciliation/status tests, and race checks including the gateway. The established SDK workaround emitted newer-macOS object linker warnings without failures.
5. Built-binary CLI smoke: `./bin/inference-gateway --help` returned 0; invalid port and missing namespace/Service returned 1 before any cluster access. Captured by the local Python subprocess harness in `cli-smoke.log`.
6. Original project preservation: compared the Day 1 SHA-256 manifest for all 127 original source/config/document files; unchanged. No commands ran with the original project as their working directory. Evidence: `preservation.txt`.

The focused command preceded small HTTP-transport/cleanup improvements; the final full suite and race checks include those final application/test changes. Only documentation/evidence updates followed the passing full suite. Fake Kubernetes clients and local API-server tests do not prove a live gateway pod deployment.

## Remaining risks and next day

No cluster start, apply, install, upgrade, node mutation or workload deletion ran. A gateway pod/image/chart does not exist yet; that remains Day 9. Pod IPs must be reachable from the gateway's execution environment, so a native Mac process outside the Minikube pod network may not reach real pod IPs. Day 13 validates live integration in the isolated project profile.

Readiness in this checkpoint requires fresh ready EndpointSlice membership; it does not yet confirm live backend stats or infer real GPU health. Dual-stack selection prefers one stable address and does not retry the other family after a dispatch failure. Failed discovery can retain a previously ready endpoint for at most five seconds after its last successful refresh. In-flight requests may finish against removed endpoints.

Next is Day 6: implement round robin with stable rotation, common eligibility from fresh backend `/stats`, and concurrent membership/selection tests. The admission bound already exists; extend its tests as policy and stats state are introduced. Least queue, weighted routing, reservation accounting and comparative CSV benchmarking follow their planned milestones.

# Request routing and simulation contract

Status: backend contract implemented in Days 3–4; gateway discovery/forwarding in Day 5; fresh stats/round robin in Day 6; least queue in Day 7; weighted routing in Day 8; image/Helm packaging in Day 9; local failure acceptance in [Day 10](day-10.md); load client in [Day 11](day-11.md); repeated local comparisons in [Day 12](day-12.md); passing real Kubernetes integration in [Day 13](day-13.md). CPU-only inference/GPU simulation throughout. Fake GPU allocation provides device identity only, never measured utilization, VRAM, throughput or real inference latency.

## Backend API and admission

POST /inference accepts exactly one JSON object `{"prompt":"hello"}`. Keep the successful JSON `{"response":"mock: hello","devices":"..."}`. Unknown fields, whitespace-only prompts and invalid JSON are 400; body limit is 64 KiB (413). Cost is `ceil(len(UTF8(prompt))/256)` work units, minimum 1; this is a byte-based simulation, not tokenization. At most 256 work units are admitted per request. A configured smaller `maxWorkUnits` rejects oversized prompts with 413 before admission.

`service_ms = baseDelayMs + workUnitDelayMs * request_work_units`. Processing uses a cancelable timer, not a busy loop. Defaults: concurrency 2, queueCapacity 16, baseDelayMs 10, workUnitDelayMs 1, maxWorkUnits 256. Bounds: concurrency 1–256, queue 0–4096, base delay 0–1000 ms, per-unit delay 0–20 ms, max work 1–256. Max service time is 6120 ms. Zero delays are allowed for compatibility/fast tests.

An immediately available slot starts work; otherwise admission joins a bounded FIFO. Full queue returns 429 and Retry-After: 1; not-ready/shutdown returns 503. A waiting canceled request removes its queue entry; cancellation after promotion releases the reserved slot exactly once. No worker goroutine per queued job: the HTTP handler waits on admission/context, and transitions promote the oldest waiter under a mutex. At most concurrency + queueCapacity valid requests remain admitted. net/http connections, JSON reads and health/stat probes are outside this admission count and have HTTP size/time bounds.

SIGINT/SIGTERM flips readiness false, rejects new inference, immediately releases queued requests with 503, drains active work up to eight seconds, and then closes connections. Readiness reflects lifecycle, not momentary saturation, to avoid kubelet flapping during load. HTTP write timeout covers admission waits plus service time; total inference lifetime is bounded at 15 seconds including time spent reading the body. Timeouts return 504 where a response can still be written. Health remains 200 while the listener runs.

Startup environment: PORT, FAKE_GPU_DEVICES as before; SIM_CONCURRENCY, SIM_QUEUE_CAPACITY, SIM_BASE_DELAY_MS, SIM_WORK_UNIT_DELAY_MS, SIM_MAX_WORK_UNITS. Parse once; reject out-of-range values. `spec.simulation` mirrors the five numeric settings using optional pointers, preserving explicit queue/delay zero. Omitted fields resolve to the same defaults in the backend and operator. Changing settings changes the owned pod template; direct edits are reconciled away.

## GET /stats (JSON, method GET only)

All state fields are captured under one lock. Stats are observations at snapshot time, not a promise of reserved capacity.

| Field | Units / semantics |
| --- | --- |
| ready | Lifecycle readiness; false during drain |
| simulation | Always true |
| active_requests / queued_requests | Counts, including a promoted request's reserved active slot |
| active_work_units / queued_work_units | Sum of prompt byte cost among active/queued admitted requests |
| capacity / queue_capacity | Maximum active / waiting request counts |
| max_work_units | Per-request eligibility limit |
| base_delay_ms / work_unit_delay_ms | Configured service-time coefficients |
| completed_requests | Work finished successfully, irrespective of client receiving the JSON |
| canceled_requests | Admitted work canceled by request context/deadline before completion |
| rejected_requests | Requests refused for configured prompt-work limit, overload or shutdown (including queued work rejected during drain); normal malformed/raw-body-size errors are excluded; the shutdown gate does not parse the body |
| mean_latency_ms | Cumulative mean admission-to-completion (queue + service) for completed requests; 0 with no completions; excludes JSON parsing/network |
| simulated_gpu_busy_percent | 100 * active_requests / capacity, 0–100; occupancy proxy only, no device/hardware measurement |
| devices | Opaque inherited fake-device identity string |

## Gateway discovery and failure handling

Day 5 implemented discovery/forwarding. Day 6 replaced the bootstrap selector with round robin and fresh stats eligibility; Day 7 added least queue and Day 8 adds weighted selection over the same shared state. See [gateway implementation and limits](../inference-gateway.md). Admission/basic network bounds were brought forward from Days 6/10; aggregate reservations were brought forward from Day 7 to make common eligibility safe under simultaneous dispatches.

Use EndpointSlice lists scoped to backend namespace and `kubernetes.io/service-name=<backendService>`; require endpoint `ready=true`, not terminating, and a Pod targetRef. Discover the named `http` port; allow IPv4/IPv6 via net.JoinHostPort. Record pod UID plus address/port as identity to avoid carrying reservations across replacement pods. Poll every 1 s, expire discovery after 5 s of no successful refresh; immediately remove endpoints absent in a successful refresh. Stale discovery fails closed. Deduplicate dual-stack representations by pod UID and choose one address deterministically.

Fetch /stats directly from pods with 500 ms timeout and a 16 KiB response limit using at most 8 workers and no per-tick overlapping poll wave. Refresh every 250 ms; expire after 1 s measured from GET start. Slow waves coalesce ticks; no catch-up fan-out. All policies use fresh ready stats for eligibility (and max-work limit / bounded full admission); round_robin rotates without ranking queue or utilization. Missing/invalid/stale stats exclude a backend; failed refresh may retain the last good sample only until expiry. No CSV data is read by the gateway.

One replica maintains assignments under one lock: outstanding work = observed backend work + conservative local unacknowledged work. Day 6 implements aggregate in-flight/completed request and work-unit counters. Before each GET /stats, capture the completed counters; on success retire only those captured completions. Retain in-flight assignments and assignments dispatched/completed during the poll until a later successful sample can safely retire them. Membership epochs discard poll results for removed/rejoined endpoints; replacements never inherit another UID/IP/port's state. This can temporarily double-count work and produce conservative 503s, especially with small queues and short service times. Backend admission is authoritative. Completion is idempotent; no per-completed-request history is retained.

Gateway maximum 128 simultaneous requests, no internal waiting queue; excess returns 429. Body 64 KiB; upstream response bounded to 128 KiB; timeout 10 s. No eligible backend -> 503; upstream connection failure -> 502; upstream timeout -> 504; propagate backend 429/503. Do not retry dispatched POSTs. Bind upstream context to the client request. Set X-Inference-Backend and X-Routing-Policy on responses; JSON compatibility is preserved. Poll loops and HTTP transports close on shutdown.

## Policies (all three implemented)

Common eligibility: current ready EndpointSlice membership, unexpired ready valid stats, request_work_units <= max_work_units, and conservatively estimated active+queued+local reservations below capacity+queue_capacity. Startup accepts `--policy=round_robin` (default), `--policy=least_queue` and `--policy=weighted`, and rejects unsupported values. Day 9 adds `charts/inference-gateway` with schema/template guards and `routing.policy: round_robin | least_queue | weighted`. The policy is a pod-template argument; changing it updates desired Deployment generation through Helm. The chart enforces one replica/Recreate; Day 13 verified actual policy pod replacement. Install in the backend Service namespace, with only list access to that namespace's EndpointSlices. It creates no backend/platform resources.

- round_robin: stable ordered rotation through eligible backends only; no load ranking.
- least_queue: smallest estimated outstanding request count (active + queued + unacknowledged dispatches). Scan the stable cycle after the last selected endpoint and keep the first equal minimum, rotating ties even when fresh samples retire previous completions. Select and reserve atomically. Scores are absolute request counts, with no work-size, delay, relative-capacity or GPU-utilization weighting; request size and capacity remain eligibility checks. Conservative double-counting can influence scores as well as admission.
- weighted: per-request cumulative-weight random choice in stable canonical endpoint order. A per-router PCG generator is accessed under the selection/reservation mutex and seeded independently at startup; tests provide deterministic seeds. For incoming request cost u, capacity C, outstanding active + queued + local unacknowledged work units O, and service estimate T = max(1, base_delay_ms + work_unit_delay_ms*u), weight `W = C / (T * (1 + O/(C*u)))`. Probability is W divided by the total eligible weight. Greater capacity and lower service cost increase preference; outstanding work reduces preference. Size affects eligibility, expected service time and backlog normalization. Request counts gate admission; work units determine the load penalty. Simulated GPU busy percentage is derived from active count and is not counted again. Mean latency is diagnostic and memory/VRAM is not modeled. This remains a CPU-only heuristic pending comparative evaluation.

## Measurement (client and local comparison runner implemented)

One CSV row per attempted request: policy, scenario, request_id, selected_backend, latency_ms, http_status, error. Include failures/timeouts (status 0 if no HTTP response). Report completed wall-time attempts/s and successful requests/s, nearest-rank p50/p95 over all attempt latencies plus successful-only latency, non-2xx/transport error rate, and per-backend counts. Use identical deterministic prompt sizes/order, fixed client concurrency, backend configuration and request count across policies. Save the seed/settings with every run, separate warmup, repeat at least three times, and report dispersion. Do not infer real GPU performance or cluster scalability from mock localhost timings. Failure timings cannot be fully deterministic across policies; retain the scenario schedule as evidence.

Day 11 implements this client as `cmd/inference-load` plus `internal/inferenceload`; see the [usage and metric contract](../inference-load.md). CSV also records observed policy, prompt bytes/work units, phase and error kind. Warmup and measured phases use independent deterministic streams. A fixed worker pool streams results; exact quantiles retain bounded O(N) latency arrays. Cancellation preserves attempted requests while reporting unstarted work separately. Runs reject response identity mismatches and save workload/CSV hashes. Cross-run comparison guards additionally require matching settings, explicit environment and supplied backend configuration.

Day 12 adds optional global pacing and UTC request timestamps, plus `cmd/inference-bench` / `internal/inferencebench`. The default local runner repeats four scenario families under three policies three times, with fresh state and rotated order. It validates raw CSV and compares settings before aggregation, retaining mean/median/range/sample SD, per-run quantiles, backend distribution and actual failure/recovery timing. Membership is controlled directly in the local fixture. Day 13 separately validates actual Kubernetes discovery/rollouts and failures using API-proxied traffic and controller-managed EndpointSlices; it makes no new cluster performance claim. See [local experiment limits](../inference-bench.md) and [live fixture boundaries](../gateway-integration.md).

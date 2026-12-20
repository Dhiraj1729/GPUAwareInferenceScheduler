# Architecture

Start with the [README block diagrams and Mac walkthrough](../README.md#project-flow). The completed copy has native ARM64 image execution, repeated local policy measurements and live Kubernetes acceptance; see [final handoff](inference-scheduler/final-handoff.md). The retained Go module is `github.com/Dhiraj1729/GpuNodeSelector`; image/context names identify this copied project separately.

## Components and ownership

| Component | Responsibility | Boundary |
| --- | --- | --- |
| AIWorkload API | Image, replicas, port, GPU product/count, resource requests and bounded simulation settings | Namespaced `ai.dhiraj.io/v1alpha1` |
| Operator | Reconcile an owned Deployment/Service, preserve unrelated metadata/Service allocations, report generation-aware status | Does not place pods, allocate device IDs or route HTTP |
| Kubernetes scheduler | Place pods using resource requests, selectors and taint tolerations | Accounts for integer `ai.dhiraj.io/gpu`; excess demand remains Pending |
| Kubelet + fake device plugin | Advertise simulated devices, allocate/release IDs, inject `FAKE_GPU_DEVICES` | Device identity/resource accounting, not GPU compute or utilization |
| Mock backend | Strict inference API, bounded active/FIFO queued work, cancelable timer simulation, coherent `/stats` | CPU-only work model; no real LLM/tokenizer/VRAM |
| Gateway | Discover ready pod endpoints, poll stats, filter capacity/freshness and select one backend | Single instance per backend Service/model pool; direct pod-IP HTTP |
| Load client | Reproducible prompt-size plan, bounded/paced requests, per-attempt CSV and summary | Records errors/cancellation; does not configure the gateway |
| Local benchmark | Fresh fixture state, rotated policy order, repeated scenarios, artifact checks and comparisons | Loopback simulation; distinct from live Kubernetes results |

Helm owns platform objects, the AIWorkload CR and the separate gateway objects. The operator owns each backend Deployment/Service through OwnerReferences; Kubernetes owns ReplicaSets/pods and garbage collection. No external resource cleanup requires a custom finalizer. `maxSurge=0,maxUnavailable=1` releases a device before replacement, which can interrupt a one-replica backend.

## Request lifecycle

1. The client reaches the gateway through its Service/port-forward or another explicitly selected path.
2. Gateway admission bounds active inference requests at 128 with no internal inference queue; excess returns 429.
3. Strict prompt JSON is limited to 64 KiB. Cost is `ceil(UTF8 bytes / 256)`, at least one work unit.
4. The router requires ready/nonterminating current membership and valid, fresh `ready=true` stats. It excludes requests above a backend's maximum work size and backends whose estimated active + queued + local reserved requests reach capacity + queue capacity.
5. Selection and reservation happen under one lock. RR rotates; least queue minimizes outstanding request counts; weighted samples using capacity, estimated service time and outstanding work.
6. Exactly one POST is sent to the selected pod IP/port. No dispatched POST retry/redirect following occurs. Backend identity and policy headers describe the dispatch; response status/body are retained within size bounds.
7. Completion releases the gateway slot and marks the local reservation completed. A later successful stats poll retires only completions known before that poll started. Cancellation propagates upstream.

Keeping completed work reserved until a safe poll is conservative: backend observations and local reservations can temporarily double-count work. This can cause 503s even shortly after a backend slot frees. The backend's own bounded queue remains authoritative. The [routing contract](inference-scheduler/design.md) gives formulas and units.

## Discovery, identity and health

The gateway lists namespace-scoped EndpointSlices selected by backend Service label every second. It requires a ready, nonterminating Pod target, named TCP `http` port and a valid IP; dual-stack addresses are deduplicated by pod UID. A failed list cannot extend the last successful snapshot beyond five seconds.

`GET /stats` goes directly to each pod with a 500 ms timeout, 16 KiB response limit and at most eight workers. Poll waves run every 250 ms without overlap; a slow wave can exceed that interval. Observations expire after one second measured from GET start. Malformed/missing counters never become an idle sample.

Identity includes namespace, pod name, UID, address and port. A replacement cannot inherit an earlier pod's stats/accounting. Membership epochs reject late results from removed/rejoined endpoints. In-flight requests may finish or fail after removal; failure detection is eventual.

Backend kubelet liveness/readiness probes call `/healthz` and `/readyz`; the gateway uses ready membership plus stats for eligibility. Gateway `/readyz` requires at least one fresh ready backend observation, independent of temporary saturation, avoiding overload-induced readiness flapping. Its service account can list EndpointSlices only in its namespace.

## Limits and lifecycle

| Limit | Current default |
| --- | --- |
| Backend processing / waiting | 2 / 16 per pod, configurable through simulation values |
| Gateway global active requests | 128; no internal waiting queue |
| Gateway request / response bodies | 64 KiB / 128 KiB |
| Inference deadline | 10 seconds |
| Stats interval / timeout / freshness | 250 ms / 500 ms / 1 second |
| Discovery interval / list timeout / freshness | 1 second / 2 seconds / 5 seconds |
| Discovery pool / stats workers | 256 pod identities / 8 workers |
| Gateway shutdown | Stop admission, drain within request timeout + 2 seconds, join pollers/close transports |

Connection failure is 502; timeout/cancellation is 504 where writable; no eligible backend is 503. Backend 429/503 and Retry-After are preserved. SIGTERM lifecycle logs expose admission stop and successful drain. The chart enforces one replica/Recreate to avoid overlapping independent ledgers during policy upgrades; brief gateway downtime is expected.

## Runtime and validation

The Mac uses a Colima 6-vCPU/8-GiB VM containing three Minikube nodes. The gateway targets the CPU worker; backend selectors/toleration target the GPU worker. The plugin is restricted to that GPU node. Node budgets are nested in the VM; the operator itself is not pinned to one specific worker.

The [Day 12 local suite](inference-scheduler/day-12.md) compares four scenario families with three repetitions/policy and raw evidence. The [Day 13 live suite](inference-scheduler/day-13.md) proves actual placement, device allocation, policy pod replacement, RBAC expiry/recovery, controller EndpointSlice churn, deadlines/cancellation and active SIGTERM drain. Its pool labels are test-managed and traffic is API-proxied; it does not prove automatic arbitrary multi-workload pooling, ingress performance, node loss or network-partition behavior.

The scope excludes physical GPU drivers/telemetry, real models, autoscaling, custom scheduling, fractional GPU/DRA management and distributed gateway coordination. These are possible follow-up projects, not dependencies of the Mac demo.

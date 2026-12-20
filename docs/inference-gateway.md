# Inference gateway — Days 5–13

The gateway is a separate Go application under `cmd/inference-gateway/` and `internal/gateway/`. It discovers already-running inference pods and forwards POST /inference directly to a pod's IP and HTTP port. The operator and Kubernetes default scheduler retain responsibility for pod creation and placement.

Day 5 implemented discovery/forwarding; Day 6 added fresh backend `/stats`, reservations and `round_robin`; Day 7 added `least_queue`. Day 8 adds `weighted`, choosing randomly in proportion to capacity, simulated service-time and outstanding-work weights. All three policies share eligibility and bounded admission. Round robin remains the default. The temporary `discovery_first` behavior has been removed. Backend admission remains authoritative for its queue/work-size limits.

Day 10 adds [failure acceptance](inference-scheduler/day-10.md). Day 11 adds the separate [inference load client](inference-load.md) for bounded traffic, per-attempt CSV and JSON summaries. Its `-policy` flag verifies the gateway's configured policy; policy changes still use a gateway Helm upgrade.

Day 12 retains repeated local comparisons. [Day 13](inference-scheduler/day-13.md) adds and passes [live Kubernetes acceptance](gateway-integration.md): actual image execution, namespace-scoped discovery, policy pod replacement, endpoint churn, expiry/recovery, overload/deadlines and active-request SIGTERM drain.

## Build and configuration

`make build` now also produces `bin/inference-gateway`. Startup flags:

| Flag | Default | Purpose |
| --- | --- | --- |
| --namespace | required | Backend Service's namespace |
| --backend-service | required | Service name used to select EndpointSlices |
| --port | 8080 | Gateway HTTP listen port, 1–65535 |
| --context | unset | Explicit kubeconfig context for local execution; unset uses in-cluster authentication only |
| --policy | round_robin | round_robin, least_queue or weighted; unsupported values fail startup |

For a future running isolated cluster, native execution would be:

```sh
./bin/inference-gateway \
  --context gpu-aware-inference-scheduler \
  --namespace ai-workloads \
  --backend-service mock-llama \
  --policy round_robin \
  --port 18081
```

Use `--policy least_queue` or `--policy weighted` in the same command to enable the respective policy. Omitting --policy continues to use round robin. Day 9 adds a separate `charts/inference-gateway` chart with `routing.policy` configuration; the existing platform and AIWorkload charts retain their ownership boundaries.

The gateway must have network access to pod IPs. A host outside the Minikube pod network may not have that access; backend Service port-forwarding cannot substitute for direct pod routing. Day 9 includes a Dockerfile target, a built Linux ARM64 image archive and a Helm package. Day 13 validated the Dockerfile-built gateway in the live project cluster, including service-account authentication and real pod routing. Only one gateway instance per backend pool is supported in v1.

In a pod, authentication uses its service account; only namespace-scoped `list` access to `discovery.k8s.io/endpointslices` is needed for this polling implementation. There are no Kubernetes writes, Pod/Node reads, Service proxy calls, or automatic fallback to the host's current kubeconfig context. Namespace/Service scoping is applied in both the API request and endpoint filtering. Local context selection leaves kubeconfig unchanged.

## Image and Helm packaging

Build both artifacts without starting a daemon or cluster:

```sh
make gateway-image gateway-chart
```

On the current ARM64 host, outputs are under `work/inference-scheduler/day-09/`:

- `images/inference-gateway-linux-arm64.tar`: OCI image layout with a Docker-save compatibility manifest, tagged `gpu-aware-inference-scheduler/inference-gateway:dev`.
- `images/inference-gateway-linux-arm64.json`: platform, image config ID, manifest/binary/archive digests and runtime-validation status.
- `charts/inference-gateway-0.1.0.tgz`: standalone chart package.
- `gateway-values.yaml` and `gateway-{round_robin,least_queue,weighted}.yaml`: this session's digest-annotated values and rendered manifests for review.

`scripts/gateway-image.py` compiles the static Linux Go executable and packages a scratch-equivalent single-binary image using Python's standard library. The archive is deterministic for identical binary/tag inputs and is reverified for blob sizes/digests, layer DiffID, platform/static ELF architecture, user, entrypoint and exact filesystem contents. The format follows the [OCI image layout](https://github.com/opencontainers/image-spec/blob/v1.1.1/image-layout.md) and [manifest/config specifications](https://github.com/opencontainers/image-spec/blob/v1.1.1/manifest.md). OCI explicitly allows a Docker-save compatibility manifest. Archive validation is not container execution or importer validation; no Docker daemon was running during this build.

The image runs as 65532:65532 and contains only `/inference-gateway`. In-cluster TLS uses the service account's projected CA/token files, so it needs neither credentials in the image nor a writable root filesystem. `deploy/docker/Dockerfile --target inference-gateway` also supports the existing Docker/BuildKit path. `make docker-build minikube-load` now includes the gateway; platform-only Helm preflight continues to verify only operator/plugin/backend images.

`PLATFORM=linux/amd64 IMAGE_TAG=day9-amd64 make gateway-image` selects an AMD64 cross-build. Use a separate tag for cross-builds; only the ARM64 archive was actually built in this checkpoint. Image/archive output names include architecture; IMAGE_TAG controls the image tag. Python 3 is now a checked prerequisite, with no pip dependencies.

The standalone chart must be installed **in the backend Service's namespace**. It owns five objects: Deployment, ClusterIP Service, ServiceAccount, Role and RoleBinding, all named from the Helm release. The default release `inference` produces `gateway-inference`; dotted release names receive a valid, distinct hashed Service name. It creates no backend or platform objects. Backend namespace is the release namespace, keeping discovery RBAC namespace-scoped; the service label selector is enforced in application code.

For a future running isolated project cluster, after building/loading platform and backend images and verifying backend readiness:

```sh
# Import the archive into the owned Docker context, then load/verify every node:
make gateway-image-load

# Use the concrete file generated during this session (or your own values):
make helm-gateway HELM_VALUES=work/inference-scheduler/day-09/gateway-values.yaml
make helm-gateway-status
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  port-forward service/gateway-inference 18081:8080
```

The import/load target checks profile/context ownership, ready topology, image tag/platform and archive checksum before mutation. The Make wrapper installs in `ai-workloads` and waits for readiness; direct Helm use supports other backend namespaces. Keep supplying the same values file on Make-driven upgrades. Empty backends or invalid images make --wait fail rather than report a ready gateway.

If loading reports `Loaded image` followed by `No such image`, rebuild with `make gateway-image`, then run `make gateway-image-load` again. Older archives omitted the normalized `io.containerd.image.name` annotation required for reliable lookup in Docker's containerd image store. The archive now includes `docker.io/gpu-aware-inference-scheduler/inference-gateway:<tag>`, and the loader checks tag lookup immediately after import. On December 15, 2026, the corrected ARM64 archive passed Docker import and config-digest verification in containerd on all three project Minikube nodes. This verifies image import, not gateway execution; the build metadata's `runtime_validated` remains false.

Change policy through a real Helm upgrade:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade inference \
  charts/inference-gateway -n ai-workloads --reuse-values \
  --set routing.policy=weighted --wait --timeout 180s
```

The policy becomes a pod-template startup argument. Schema and template guards reject unsupported values, even with --skip-schema-validation. `replicaCount` must be the integer 1; Recreate strategy avoids the usual overlapping rollout of independent ledgers. Expect a brief gateway interruption on upgrades. Do not run multiple releases/HPA instances for the same pool in v1; there is no distributed coordination.

Defaults include CPU-worker placement, requests 100m/128Mi, memory limit 256Mi, non-root UID/GID, read-only root filesystem, dropped capabilities, RuntimeDefault seccomp, HTTP health/readiness probes and a 20-second termination grace. Set `nodeSelector: {}` when the cluster has no project CPU label. Image changes to the same mutable tag need an updated `imageID` config-digest annotation; the generated values file includes it. `make helm-gateway-remove` removes only this release and its gateway objects.

Local envtest installed and upgraded an actual Helm release through all policies and verified Deployment generation changes, then uninstalled it without modifying a preexisting backend Service. Envtest runs no Deployment controller or pods. Day 13 subsequently validated actual ARM64 container execution, scheduling and Helm policy pod replacement in Kubernetes. The [Day 9 handoff](inference-scheduler/day-09.md) retains its historical packaging-only scope; [Day 13](inference-scheduler/day-13.md) records the live evidence.

## Discovery

The gateway lists EndpointSlices carrying `kubernetes.io/service-name=<backend-service>` once per second. Lists have a two-second total deadline, pages of at most 100 requested slices, a maximum of 16 pages, and a maximum accepted pool of 256 distinct pods. Exceeding a bound fails the refresh; partial results are never published. One refresh runs at a time.

An endpoint must have `ready=true`, must not be terminating or explicitly non-serving, and must identify a Pod with a UID in the backend namespace. The slice must expose exactly one named `http` TCP port. Only valid matching-family IPv4/IPv6 addresses are accepted; FQDN, unspecified, multicast, zoned and IPv4-mapped IPv6 addresses are excluded.

Duplicate/dual-stack entries are merged by pod UID. Stable selection prefers canonical IPv4 when the same pod has both families, then orders addresses/ports deterministically. The gateway does not probe address reachability or retry another address. A pod's identity includes namespace, name, UID and IP/port, so same-name replacement pods have a different identity. A successful refresh immediately removes disappeared/unready endpoints. A failed refresh may retain the last successful snapshot until it becomes five seconds old; expired discovery fails closed. Already-dispatched requests may finish against their selected pod after membership changes.

## Fresh stats and policy selection

The gateway GETs each current pod's `/stats` with a 500 ms total deadline, a 16 KiB body limit, bounded headers and at most eight workers. Refresh waves are requested every 250 ms, run serially and never overlap. Slow waves coalesce ticks; no extra workers are created to catch up. Each successful sample expires one second after its GET began, so a slow response does not gain a fresh extra lifetime on arrival. Failed, invalid or missing samples do not renew the last successful sample. A prior good sample may remain usable only until its original expiry. Explicit `ready=false` immediately excludes the backend.

The stats API must provide nonnull readiness/simulation, request/work counts, capacities, work limits, delay coefficients, latency and simulated occupancy fields. Numeric bounds and count/work/occupancy consistency are checked; missing counts cannot silently turn into an idle backend. Unknown additive fields are accepted. This version expects the CPU-only mock's `simulation=true` contract.

Selection runs under one lock with the rotation cursor and request reservations. Candidates must be current ready endpoints with valid unexpired ready stats and `request_work_units <= max_work_units`. Estimated outstanding requests are backend active + queued + local unacknowledged assignments; the estimate must be below active capacity + queue capacity. Membership/order changes do not reset the cursor to the first pod.

| Policy | Selection among eligible backends |
| --- | --- |
| round_robin | Next endpoint after the last selected identity, wrapping at the end; no queue/utilization ranking |
| least_queue | Minimum `active_requests + queued_requests + local_unacknowledged_requests`; equal scores rotate in the same stable cyclic order |
| weighted | Random choice proportional to `C / (T * (1 + O/(C*u)))`, using the incoming request's work size and each backend's capacity, delay settings and outstanding work |

For example, counts of four and one select the second backend under least queue. The selection increments its local reservation before another request can choose, so a burst does not repeatedly see the same idle cached sample. A fresh completed-request retirement and a subsequent selection use the same mutex. Least-queue scoring uses request count: one large prompt counts as one request, just like one small prompt. Request size and absolute capacity affect eligibility, while work units, delay, relative capacity, latency and simulated GPU occupancy do not rank least-queue candidates.

### Weighted formula and semantics

For incoming work size `u = ceil(UTF8_prompt_bytes/256)`, define:

- `C`: backend maximum concurrent processing slots (`capacity`).
- `T = max(1, base_delay_ms + work_unit_delay_ms*u)`: configured simulated service time in milliseconds, with a 1 ms floor for weighting even when actual simulated delay is zero.
- `O = active_work_units + queued_work_units + local_unacknowledged_work_units`: observed and conservatively reserved outstanding work.
- `W = C / (T * (1 + O/(C*u)))`: positive relative selection weight in inverse milliseconds; normalization produces dimensionless probabilities.

The probability of selecting an eligible backend is its weight divided by the sum of eligible weights. More concurrency capacity and shorter simulated service time increase preference; outstanding active, queued and local work reduces preference. Request size affects the service estimate, backlog normalization and max-work eligibility. Active/queued request counts still gate admission with the queue capacity; no additional queue-length factor duplicates the work-unit load term.

This is a probabilistic preference, so a lower-weight eligible backend can still receive requests and small batches need not match expected proportions. Weights are recomputed for each request under the reservation lock. Selection uses a stable canonical endpoint order and one cumulative-weight draw from a per-router PCG generator, seeded independently at startup. RNG access is protected by the same lock; tests replace its generator with explicit seeds before use. No seed flag, external state, extra goroutine or per-request history is added. Weight storage is bounded by the existing 256-pod discovery limit.

Simulated GPU occupancy is derived from active slots and is not counted a second time. Measured mean latency is diagnostic rather than a service estimator in this policy; the delay coefficients are known settings of the CPU-only mock. Memory/VRAM is not modeled and cannot influence eligibility or weights. The formula is a heuristic and has not yet been evaluated in comparative benchmarks or on real GPUs.

Local reservations are aggregate counters per endpoint, not a growing history of request objects. They retain in-flight work and completions not yet covered by a successful poll begun after completion. A poll retires only completions known before that GET started; it preserves dispatches/completions during the poll. Completion callbacks are idempotent. Removed endpoints are immediately excluded; an in-flight retired state survives only until its final callback, while UID/IP/port replacements receive fresh state and must obtain their own stats. Old polls cannot revive an endpoint that was observed removed/rejoined during the poll.

These estimates can temporarily double-count work already visible in backend stats and can return 503 even when a backend slot has just become free. This conservative bias is deliberate without backend request-acknowledgement IDs; it also affects least-queue scores and weighted probabilities. It particularly affects very small/zero queues and requests much shorter than the polling interval. A large pool of slow stats endpoints can also leave samples stale before the next wave; the gateway fails closed rather than creating overlapping polls.

## HTTP and bounded forwarding

| Endpoint | Behavior |
| --- | --- |
| GET /healthz | 200 while the HTTP listener is serving |
| GET /readyz | 200 when at least one current endpoint has fresh valid ready stats; otherwise 503, including shutdown; momentary queue saturation does not change readiness |
| POST /inference | Same strict prompt JSON and successful backend response body as the existing mock; direct forwarding |

The shared decoder rejects malformed JSON, unknown fields, empty prompts and multiple JSON objects with 400. Bodies over 64 KiB return 413. Wrong methods return 405/Allow, unknown paths 404. `X-Inference-Backend` identifies the selected pod incarnation/address on dispatched responses; `X-Routing-Policy` is the configured round_robin, least_queue or weighted policy.

The gateway admits at most 128 simultaneous inference requests with no internal waiting queue; excess requests return 429 with Retry-After: 1. This safety bound was brought forward from Day 6 because the forwarding application already needs bounded upstream work. Probes bypass the admission limit. Default request/upstream timeout is ten seconds, with bounded HTTP header/read/write/idle settings. Upstream response bodies are buffered up to 128 KiB before writing a status/body to the client, avoiding a partial success followed by an unreportable error.

No eligible endpoint returns 503. Connection/read failures return 502; timeout/cancellation returns 504 if the client is still connected. Backend statuses such as 429, 413 and 503, response bodies, Content-Type and Retry-After are preserved. Redirects are rejected with 502. The gateway performs no POST retry, sends no credentials/cookies/client Host or idempotency headers upstream, and does not use environment HTTP proxies. Caller cancellation propagates to the chosen pod. SIGINT/SIGTERM rejects new work, drains active requests for at most twelve seconds at default settings, then closes listeners/transports and stops discovery polling.

Readiness now requires both fresh Kubernetes endpoint membership and successful ready backend stats. All backends ineligible for this request (including full capacity, unsupported request size or stale stats) returns 503; exhausting the gateway's own 128-request limit returns 429. Existing mock GPU signals remain CPU-only simulation; the gateway adds no hardware telemetry.

## Verification

```sh
make gateway-failure-test
CGO_ENABLED=0 go test -count=1 -timeout=60s -v ./internal/gateway ./cmd/inference-gateway
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

Day 10 adds an all-policy failure acceptance matrix using real loopback HTTP for stats/inference and controlled Kubernetes EndpointSlice membership. It covers error propagation/no POST retries, slow/broken/oversized responses, failed/stale/unready stats, degraded-pool availability, endpoint replacement during dispatch, discovery expiry despite healthy stats, actual mock overload/cancellation, shutdown with active inference and blocked stats, rejected-input cleanup and bounded stats worker cancellation. Every failure group includes recovery or explicit lifecycle completion. The [Day 10 handoff](inference-scheduler/day-10.md) lists the scenarios, current limits and evidence. Runtime routing defaults are unchanged; the suite uses smaller test limits/timeouts where needed. The user reports completing the earlier manual deployment/routing steps; this checkpoint adds no new live Kubernetes failure evidence.

The SDK override is the existing workaround for this Mac's full race suite. Fake Kubernetes tests cover scoping, endpoint readiness/replacement/removal, pagination, snapshot expiry/recovery, bounds and polling lifecycle. HTTP tests forward to real local mock servers, including IPv6, and exercise overload, timeout, cancellation, redirects, response limits, header handling and graceful drain. Day 6 added concurrent rotation/membership and stats/reservation tests. Day 7 added least-queue scoring/ties/failure cleanup. Day 8 adds exact formula cases, seeded capacity/service/load/size probability checks, local work effects, reproducibility across endpoint order, concurrent weighted admission and real mock forwarding. Shared reservation/membership tests run under all three policies. These tests do not validate a live Kubernetes deployment or real GPU performance. Exact outcomes are recorded in the [Day 5](inference-scheduler/day-05.md), [Day 6](inference-scheduler/day-06.md), [Day 7](inference-scheduler/day-07.md) and [Day 8](inference-scheduler/day-08.md) handoffs.

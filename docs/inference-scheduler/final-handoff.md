# Final handoff — GPU-Aware Inference Scheduler

The fourteen implementation checkpoints are complete. Start with the [README](../../README.md): it contains Mac prerequisites, native/container builds, three-chart deployment, gateway requests, policy changes, load/benchmark commands, tests and cleanup. The [architecture](../architecture.md) explains component responsibilities; [troubleshooting](../troubleshooting.md) covers common failures.

This is a Kubernetes/operator/routing project with CPU-only inference and fake GPU identities. Scheduling, device-plugin allocation, pod discovery and lifecycle are real. Native Apple Silicon/macOS and Linux ARM64 execution are validated; other platforms and production model serving are separate work.

## Acceptance and evidence

| Capability | Evidence / reproduction |
| --- | --- |
| Isolated project identity and original-source preservation | [Audit](audit.md), current per-day SHA-256 preservation records; named context/profile guards |
| Bounded backend processing/FIFO/cancellation and coherent stats | [Backend contract](design.md), [progress](progress.md); Go/API/race checks in `make verify-local` |
| Direct ready-pod discovery/forwarding | [Day 5](day-05.md), [Day 13](day-13.md); scoped EndpointSlices, real selected pod UID/IP |
| Round robin / least queue / weighted with synchronized reservations | [Days 6](day-06.md), [7](day-07.md), [8](day-08.md); deterministic/concurrent tests and live policy headers |
| Gateway images, standalone Helm chart and policy rollout | [Day 9](day-09.md), [Day 13](day-13.md); build/load digests, live pod replacement and restricted service account |
| Failure handling and bounded resource use | [Day 10](day-10.md); `make gateway-failure-test`, full race checks and live deadline/drain evidence |
| Reproducible client and per-attempt CSV/summary | [Day 11](day-11.md), [client guide](../inference-load.md); `make load-test` |
| Repeated measurements with raw evidence/dispersion | [Day 12](day-12.md), [benchmark guide](../inference-bench.md); `make benchmark-local` |
| Real Kubernetes scheduling, allocation, RBAC, churn, deadlines and SIGTERM | [Day 13](day-13.md), [live guide](../gateway-integration.md); `make gateway-integration` after prerequisites |
| Clear Mac walkthrough and actual localhost-forwarded demo | [Day 14](day-14.md); current command/link checks and live README replay |

Milestones are implementation checkpoints, not fourteen consecutive calendar dates. Copied `docs/planning/` and historical `work/day-*` belong to the earlier placement project. They are retained for provenance, not substituted for this copy's validation.

## Measured outcomes

The Day 12 **local loopback** suite completed 36 experiments: four scenarios, three policies, three repetitions; 8,640 measured attempts plus 432 warmup attempts. In the combined unequal-capacity/service-time fixture, weighted averaged 72.55 successful requests/s versus 59.39 for round robin and 65.42 for least queue. Balanced throughput was almost equal; overload produced about 95.83% errors for all policies. In the failure fixture, least queue slightly led successful throughput/error rate, while weighted had the highest median successful p95. See the linked handoff for sample SD, latency/error tables, event timing and limitations. These results do not establish a universal policy ranking.

The Day 13 **Kubernetes acceptance** completed 108/108 normal measured routing requests, with real Helm policy pod replacement, 4.68-second discovery expiry after authorization loss, namespace RBAC isolation, old/new backend UIDs, 24 bounded overload 503s, two queued-request 504s, cancellation recovery and an active request returning 200 during SIGTERM. A request to a disappearing pod returned a bounded 504; zero-error failover is not claimed. Test namespaces were removed and original platform values restored.

The Day 14 README replay resumes the existing owned deployment and verifies native builds, chart checks, backend placement/inference, actual localhost port-forward/curl under each policy, one-backend stats inspection, and the documented weighted load smoke test. It restores the prior gateway values and stopped VM state. It is not a clean-machine Homebrew installation test or a replay of destructive cleanup.

## Repository and artifact map

```text
api/v1alpha1/                 AIWorkload API
cmd/                         manager, plugin, mock, gateway, load, benchmark entry points
internal/controller/         reconciliation and generation-aware status
internal/workload/           desired Deployment/Service builders
internal/fakegpu/             simulated kubelet device plugin
internal/mockinference/       strict HTTP API, bounded work and stats
internal/gateway/             EndpointSlice discovery, stats, policies and forwarding
internal/inferenceload/       traffic, CSV, metrics and comparison guards
internal/inferencebench/      local fixtures, experiment orchestration and reports
charts/gpu-node-selector/     platform/CRD/operator/plugin
charts/aiworkloads/           AIWorkload resource
charts/inference-gateway/     single-instance gateway and namespace-scoped RBAC
scripts/                     guarded lifecycle/build/Helm/test commands
tests/integration/           real gateway acceptance and local cleanup guards
docs/                        current guides and milestone summaries
bin/                         ignored native binaries/tools
work/inference-scheduler/    ignored raw evidence, images and benchmark reports
```

`go.mod/go.sum` and pinned generator/envtest versions are the dependency sources. The Docker builder selects Go 1.27.1; host formulae are not bottle-locked. Use [toolchain](../toolchain.md) for validated versions and the host-specific SDK workaround.

Ignored evidence is present in this workspace but may be absent from a fresh source checkout. Milestone documents retain summaries. To share raw evidence, explicitly include the desired `work/inference-scheduler/day-*` outputs as separate artifacts; publishing/deployment to a remote service is not part of this handoff.

## Operational boundaries

- One gateway replica/release per backend Service/model pool. Reservations/RNG are process-local; there is no HA or distributed reservation store. Recreate policy changes briefly interrupt service.
- Readiness and load are snapshots. Endpoint loss and failures can race selection; an already dispatched POST is never automatically retried. Stats expire in one second, discovery in five seconds; conservative double-counting may reject while a backend is becoming free.
- GPU device count/placement constraints differ from backend processing concurrency/queue limits. The mock does not measure VRAM, physical GPU use, tokens, model throughput or real inference latency.
- No automatic arbitrary multi-AIWorkload pool management. The heterogeneous live test labels fixture pods/replacements explicitly so Kubernetes can form the shared Service pool.
- Live traffic was API-proxied in Day 13 and localhost port-forwarded in Day 14. These validate those paths, not production ingress performance. Node loss, full network partitions and long-running real model execution remain unvalidated.
- Native ARM64 is the runtime evidence. Cross-build capability is not AMD64 execution evidence. The fourteen checkpoints do not certify Intel Mac portability or production readiness.
- No physical NVIDIA integration, autoscaling, custom scheduling, fractional GPU/DRA, multi-cluster management or public authentication/serving perimeter is included.

## Suggested follow-up work

1. Define a real model-server adapter and telemetry contract, then validate on actual GPU hardware.
2. Design model/pool membership and gateway coordination before adding replicas or autoscaling.
3. Add direct Service/ingress load tests, longer independent repetitions and explicit node/network fault schedules.
4. Evaluate admission polling/reservation tradeoffs using successful throughput, errors and latency together; do not tune solely to improve one mock benchmark.
5. Pin/distribute a validated Mac toolchain and CI artifacts if reproducible clean-machine setup becomes a release requirement.

The project remains in the shared workspace. No commit, remote publication or registry push is performed as part of the documentation handoff.

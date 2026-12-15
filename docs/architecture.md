# Architecture

For Helm deployment of the platform and mock Llama AIWorkloads, see [Helm deployment](helm.md). Keep Helm and legacy kubectl ownership separate; remove persistent Helm workloads before isolated demos.


Status: the copied operator, fake plugin and mock server are implemented. This extension adds a bounded simulated backend, `/stats`, and a separate [gateway](inference-gateway.md) with all three policies, an image archive/Dockerfile target and a standalone Helm chart. Shared reservations, selection, tie breaks and RNG access are synchronized within one gateway instance. The chart uses one replica/Recreate and namespace-scoped EndpointSlice listing. A local Helm/API-server test verified policy desired-state upgrades; no live gateway pod or container runtime has been validated yet. Integration/recovery results in the old Day 10 handoff belong to the original project. Current checks are in [inference progress](inference-scheduler/progress.md).

Go module: `github.com/Dhiraj1729/GpuNodeSelector`. This is the chosen local module identity; no remote repository has been created or published.

```mermaid
flowchart TD
  CR[AIWorkload CR] --> OP[Go operator]
  OP --> DS[Deployment and ClusterIP Service]
  DS --> POD[Pods with GPU requests, selector and toleration]
  POD --> SCH[Default Kubernetes scheduler]
  SCH --> K[Kubelet on selected node]
  PL[Fake GPU device plugin] --> K
  K --> APP[Mock inference container]
  REQUEST[POST inference] --> GW[Separate gateway: one replica]
  EP[Ready EndpointSlices] --> GW
  GW -->|direct Pod IP: inference and stats| APP
```

The operator expresses desired state. It creates and owns one Deployment and Service, repairs fields it owns, preserves unrelated metadata and allocated Service fields, and reports generation-aware status. It never sets `nodeName`, binds Pods, reserves/counts GPUs for placement, caps replicas to capacity, or labels/taints nodes.

The default scheduler accounts for integer `ai.dhiraj.io/gpu` requests alongside product selectors and taints. The kubelet obtains fake device IDs from the plugin and injects `FAKE_GPU_DEVICES` into the mock container. Bootstrap labels/taints the GPU worker and deploys the plugin. Labels alone cannot account for consumption; taints keep ordinary workloads without a toleration off the dedicated worker.

AIWorkload API is namespaced `ai.dhiraj.io/v1alpha1`. It specifies image, replicas, port, GPU product/count, optional CPU/memory requests and optional CPU-only simulation settings. Native quantities and metav1.Condition are used. See [the API](api.md) for current validation and [inference design](inference-scheduler/design.md) for the routing extension. The gateway sends requests directly to ready pod endpoints; the operator and default scheduler retain placement responsibilities.

Reconciliation is event-driven and idempotent: fetch, validate, build desired children, reject ownership collisions, merge managed fields, inspect observed children/Pods, and patch semantic status changes only. OwnerReferences provide garbage collection in a real cluster; no external cleanup obligation means no finalizer. A zero-surge rollout with maxUnavailable=1 frees a GPU before starting a replacement; single-replica updates can interrupt service.

The fake plugin implements registration, ListAndWatch and Allocate, with two healthy IDs. It validates duplicate IDs within a request but permits later RPC retries; kubelet owns allocation lifetime. It simulates resource allocation only, not GPU compute or CUDA. The mock provides health/readiness/device/inference endpoints without external dependencies.

The MVP excludes real GPU drivers, CUDA, real models, telemetry, autoscaling, custom scheduling, DRA, fractional GPUs and multi-cluster management. These can be discussed as future extensions, not dependencies of this project.

## Toolchain

See [the toolchain record](toolchain.md). Dependencies are pinned in go.mod/go.sum; generator and envtest versions are pinned in Makefile. Native ARM64 runtime and AMD64 cross-builds were tested. The README contains architecture/topology diagrams and the reasons behind each design choice.

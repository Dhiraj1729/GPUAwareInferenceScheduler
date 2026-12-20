# GPU-Aware Inference Scheduler

A Go/Kubernetes project that **places GPU-requesting workloads on an eligible node and routes inference requests to individual ready backend pods**. It includes an operator, fake GPU device plugin, bounded mock inference server, gateway, load client and benchmark runner.

Kubernetes scheduling, device allocation, discovery and pod lifecycle are real. GPU devices and inference work are simulated: no NVIDIA hardware, CUDA, model download or paid API is needed. Native **Apple Silicon macOS** and Linux ARM64 containers have been exercised; Intel/AMD64 runtime deployment has not been validated.

Follow the numbered Mac walkthrough in order. Commands assume a source checkout/copy already exists. On another Mac, replace the example `cd` path with your project directory.

- [Project flow](#project-flow)
- [1. Prepare your Mac](#1-prepare-your-mac)
- [2. Install project tools](#2-install-project-tools)
- [3. Build the Go programs](#3-build-the-go-programs)
- [4. Start Kubernetes](#4-start-kubernetes)
- [5. Build and load images](#5-build-and-load-images)
- [6. Deploy the applications](#6-deploy-the-applications)
- [7. Send inference requests](#7-send-inference-requests)
- [8. Change routing policy](#8-change-routing-policy)
- [9. Generate load and compare policies](#9-generate-load-and-compare-policies)
- [10. Stop and resume](#10-stop-and-resume)
- [Rebuild changes](#rebuild-changes), [tests](#verification), [uninstall](#uninstall-or-permanently-delete), [troubleshooting](#troubleshooting)
- [Results, limits and handoff](#results-limits-and-handoff)

## Project flow

### Inference path

```mermaid
flowchart LR
  Client["Mac terminal<br/>curl / inference-load"]
  Forward["kubectl port-forward<br/>localhost:18081"]
  API["Kubernetes API<br/>ready EndpointSlices"]
  subgraph CPU["CPU worker"]
    Gateway["Gateway pod · one replica<br/>round_robin / least_queue / weighted"]
  end
  subgraph GPU["GPU worker · simulated devices"]
    A["Backend pod A<br/>POST /inference · GET /stats"]
    B["Backend pod B<br/>POST /inference · GET /stats"]
  end
  Client ==>|"POST /inference"| Forward
  Forward ==> Gateway
  API -.->|"discover pod IPs every 1s"| Gateway
  Gateway ==>|"direct pod-IP request"| A
  Gateway ==>|"direct pod-IP request"| B
  A -.->|"load snapshot every 250ms"| Gateway
  B -.->|"load snapshot every 250ms"| Gateway
  classDef client fill:#eff6ff,stroke:#2563eb,color:#172554;
  classDef gateway fill:#ecfdf5,stroke:#059669,color:#064e3b;
  classDef backend fill:#fff7ed,stroke:#ea580c,color:#7c2d12;
  class Client,Forward,API client;
  class Gateway gateway;
  class A,B backend;
```

Thick arrows show inference traffic; dotted arrows supply discovery/load data. Forwarding the gateway Service resolves its pod. The gateway then contacts backend **pod IPs directly**, rather than sending inference through the backend Service's ClusterIP. It polls backend `/stats` and requires fresh, ready membership before selection.

### Deployment and placement path

```mermaid
flowchart LR
  Helm["Helm charts"] --> CR["AIWorkload resource<br/>image, replicas, GPU request, simulation"]
  CR --> Operator["Go operator"]
  Operator --> Owned["Owned Deployment<br/>and backend Service"]
  Owned --> Scheduler["Default Kubernetes scheduler<br/>requests + labels + taint toleration"]
  Scheduler --> Kubelet["GPU worker kubelet"]
  Plugin["Fake GPU device plugin<br/>2 devices by default"] -->|"advertise / allocate IDs"| Kubelet
  Kubelet --> Pods["Mock backend pods<br/>FAKE_GPU_DEVICES injected"]
  Owned -.-> Slices["Kubernetes EndpointSlice controller"]
  Pods -.->|"readiness"| Slices
  Helm --> GW["Separate gateway Deployment<br/>Service + namespace-scoped RBAC"]
```

The operator manages workload desired state; Kubernetes places pods and kubelet allocates devices. The gateway selects among already-running backends. The operator does not route HTTP requests.

If your Markdown viewer does not render Mermaid:

```text
Mac client → local port-forward → gateway pod → chosen backend pod
                                      ↑               │
                        ready EndpointSlices       GET /stats
                                      └───────────────┘
```

## 1. Prepare your Mac

Use Apple Silicon with **at least 6 logical CPUs, 16 GiB RAM and approximately 40 GiB available disk**. The validated host runs macOS 26.6 with 10 logical CPUs and 16 GiB RAM. The VM uses 6 vCPUs, 8 GiB RAM and a 40 GiB disk allocation. Colima provides the engine; Docker Desktop is unnecessary.

```sh
uname -m
sw_vers -productVersion
sysctl -n hw.ncpu
sysctl -n hw.memsize
df -h .
```

Expected architecture: `arm64`; minimum RAM in bytes: `17179869184`. Install Apple's Command Line Tools if missing:

```sh
if ! xcode-select -p >/dev/null 2>&1; then
  xcode-select --install
fi
```

Complete the macOS installer before continuing. Then check:

```sh
xcode-select -p
git --version
make --version
```

If Homebrew is missing, use its [official installation instructions](https://docs.brew.sh/Installation):

```sh
if ! command -v brew >/dev/null 2>&1; then
  /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"
fi
eval "$(/opt/homebrew/bin/brew shellenv)"
brew --version
```

The shellenv path above is the default Apple Silicon prefix. For macOS's default zsh, persist it without duplicating the same line:

```sh
grep -Fq 'eval "$(/opt/homebrew/bin/brew shellenv)"' "$HOME/.zprofile" 2>/dev/null || \
  printf '\n%s\n' 'eval "$(/opt/homebrew/bin/brew shellenv)"' >> "$HOME/.zprofile"
```

Open a new Terminal and confirm `brew --version` works. If you use a different shell, follow the installer's instructions for that shell's startup file.

## 2. Install project tools

**Terminal 1**, from this workspace's project directory:

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
make tools
make doctor
```

`make tools` installs missing commands and configures Buildx when needed; it preserves existing tools rather than running a bulk upgrade. `make doctor` prints versions and ends with `PASS`; this checks clients, not a running engine/cluster. Initial downloads require network access.

| Tool | Purpose / recorded working version |
| --- | --- |
| Go | Compile six programs; module minimum 1.26, tested 1.27.1 |
| Colima + Docker CLI/Buildx | VM/image builds; tested Colima 0.10.3 / Docker CLI 29.8.0 |
| Minikube + kubectl | Three-node cluster; tested Minikube 1.39.0 / client/server Kubernetes 1.37.0 |
| Helm | Three charts; tested 4.3.0 |
| Git, Make, jq, ripgrep, Python 3, Kubebuilder | Build, generation, scripts and diagnostics |

Homebrew versions can differ: see [toolchain](docs/toolchain.md) for pins versus observed tools. The retained Go module name `github.com/Dhiraj1729/GpuNodeSelector` is not a deployment/clone URL for this copy. Bring source files to another Mac without another machine's ignored `work/`, VM profiles or ownership records.

## 3. Build the Go programs

```sh
make build
ls -lh bin/manager bin/fake-device-plugin bin/mock-inference \
  bin/inference-gateway bin/inference-load bin/inference-bench
```

| Host binary | Role |
| --- | --- |
| `bin/manager` | AIWorkload controller/operator |
| `bin/fake-device-plugin` | Advertises fake GPU devices to kubelet |
| `bin/mock-inference` | Bounded CPU-only inference and `/stats` |
| `bin/inference-gateway` | Discovery, load polling and per-pod routing |
| `bin/inference-load` | Traffic, request CSV and summary JSON |
| `bin/inference-bench` | Repeated local policy comparisons |

`make build` uses `go build` with `CGO_ENABLED=0` by default. These are **Mac binaries**. Step 5 compiles separate **Linux binaries** inside Docker. In this walkthrough only load/benchmark clients run directly on the Mac; operator/plugin/backend/gateway run in Kubernetes. Do not also start a local operator alongside the deployed one.

## 4. Start Kubernetes

```sh
export KUBE_CONTEXT=gpu-aware-inference-scheduler
export DOCKER_CONTEXT=colima-gpu-aware-inference-scheduler

make cluster-up
make cluster-configure

kubectl --context gpu-aware-inference-scheduler get nodes -o wide
kubectl --context gpu-aware-inference-scheduler get nodes \
  -L ai.dhiraj.io/cpu-node,ai.dhiraj.io/gpu-node,ai.dhiraj.io/gpu-product
docker --context colima-gpu-aware-inference-scheduler info --format '{{.ServerVersion}}'
```

Expected: **three Ready nodes**, one CPU worker label, and one GPU worker labeled `A100` with a GPU taint. The guarded scripts target only the named project profiles and record ownership under `work/inference-scheduler/environment/`.

```text
Mac host: at least 16 GiB RAM
└── Colima VM: 6 vCPUs / 8 GiB RAM / 40 GiB disk
    └── Minikube: Kubernetes v1.37.0, containerd
        ├── Control-plane: 2 vCPUs / 2 GiB
        ├── CPU worker:    2 vCPUs / 2 GiB — gateway; operator may run here
        └── GPU worker:    2 vCPUs / 2 GiB — fake plugin and backends
```

Node budgets are nested inside the VM budget. The operator is not pinned to a particular node; gateway/backend placement rules are explicit. A same-named profile without a matching creation record is refused, not adopted.

## 5. Build and load images

With the project engine/cluster running:

```sh
make docker-build
make minikube-load

docker --context colima-gpu-aware-inference-scheduler image ls \
  --filter reference='gpu-aware-inference-scheduler/*:dev'
```

`deploy/docker/Dockerfile` uses `golang:1.27.1`, cross-compiles CGO-disabled Linux executables for the node architecture, and copies each into a scratch runtime image. On the validated Mac the target is `linux/arm64`.

| Image | Dockerfile target |
| --- | --- |
| `gpu-aware-inference-scheduler/operator:dev` | `operator` |
| `gpu-aware-inference-scheduler/fake-device-plugin:dev` | `fake-device-plugin` |
| `gpu-aware-inference-scheduler/mock-inference:dev` | `mock-inference` |
| `gpu-aware-inference-scheduler/inference-gateway:dev` | `inference-gateway` |

Operator/mock/gateway run as UID 65532. The restricted device plugin uses UID 0 to access kubelet's socket directory. **Build and load are separate:** Colima Docker and every Minikube node's containerd have separate image stores. `minikube-load` imports all four images into every node and verifies configuration digests. An image in Docker alone is insufficient. No registry push is needed.

## 6. Deploy the applications

```sh
make helm-test
make helm-install
make helm-aiworkloads
make helm-verify
make helm-gateway
make helm-gateway-status
make helm-status

kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  get aiworkloads,deployments,pods,services -o wide
```

Expected: two ready `mock-llama` backends on the GPU worker and one ready `gateway-inference` pod on the CPU worker. Old terminal pod history may remain after restarts; the verifier checks current replicas.

| Chart | Release | Namespace | Ownership |
| --- | --- | --- | --- |
| `charts/gpu-node-selector` | `gpu-aware-inference-scheduler` | `ai-system` | CRD, operator, plugin and their RBAC |
| `charts/aiworkloads` | `mock-llama` | `ai-workloads` | AIWorkload; operator owns its backend Deployment/Service |
| `charts/inference-gateway` | `inference` | `ai-workloads` | Gateway Deployment, Service, ServiceAccount, Role, RoleBinding |

The workload chart creates desired state; **`make helm-verify`** checks operator convergence, placement and HTTP inference. Gateway installation waits for ready endpoints/fresh stats. It must share the backend Service's namespace. Defaults are `round_robin`, backend Service `mock-llama`, one gateway replica, and two one-device backends.

## 7. Send inference requests

In **Terminal 1**, run this and leave it running:

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  port-forward service/gateway-inference 18081:8080
```

Expected: `Forwarding from 127.0.0.1:18081 -> 8080`.

Open **Terminal 2**:

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
curl -i http://127.0.0.1:18081/healthz
curl -i http://127.0.0.1:18081/readyz
curl -i http://127.0.0.1:18081/inference \
  -H 'Content-Type: application/json' \
  -d '{"prompt":"hello from my Mac"}'
```

Expected: HTTP 200, `X-Routing-Policy: round_robin`, `X-Inference-Backend` with the actual pod identity, and JSON shaped like:

```json
{"devices":"fake-gpu-0","response":"mock: hello from my Mac"}
```

Device ID, pod and JSON field order may differ. Inspect repeated routing:

```sh
for i in {1..8}; do
  curl -sS --max-time 15 -D - -o /dev/null \
    http://127.0.0.1:18081/inference \
    -H 'Content-Type: application/json' -d '{"prompt":"routing check"}'
done
```

With both backends eligible, round robin alternates identities. Every policy first excludes unready, stale, full or undersized backends.

**Optional backend stats:** in **Terminal 3**, leave this running:

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  port-forward service/mock-llama 18080:8080
```

Then in Terminal 2:

```sh
curl -sS http://127.0.0.1:18080/device
curl -sS http://127.0.0.1:18080/stats | jq .
```

This inspects the **one backend chosen by that forward**, not the entire pool. `/stats` belongs to backends, not the gateway; it reports active/queued work, capacity and simulated service settings, not physical GPU utilization. Stop Terminal 3's forward with Ctrl+C afterward.

## 8. Change routing policy

In **Terminal 2**:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade inference \
  charts/inference-gateway -n ai-workloads --reuse-values \
  --set routing.policy=least_queue --wait --timeout 180s
```

The single-replica **Recreate** rollout briefly interrupts service. In **Terminal 1**, stop the old forward with Ctrl+C if necessary, then restart:

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  port-forward service/gateway-inference 18081:8080
```

Repeat the inference curl in Terminal 2; verify `X-Routing-Policy: least_queue`. Then switch to weighted:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade inference \
  charts/inference-gateway -n ai-workloads --reuse-values \
  --set routing.policy=weighted --wait --timeout 180s
```

Restart Terminal 1's forwarding again and verify `X-Routing-Policy: weighted`.

| Policy | Selection among eligible backends |
| --- | --- |
| `round_robin` | Rotate through a stable ordered set |
| `least_queue` | Lowest active + queued + locally reserved request count |
| `weighted` | Probabilistic capacity/service-time/outstanding-work weighting |

Restore the default with the same Helm upgrade and `--set routing.policy=round_robin`, then restart forwarding. `--reuse-values` preserves overrides. Make-driven upgrades instead need the same `HELM_VALUES` file supplied each time. Only one gateway instance/release per backend pool is supported.

## 9. Generate load and compare policies

### Against the deployed gateway

With Terminal 1 forwarding the **weighted** gateway, in Terminal 2:

```sh
make load-build
mkdir -p work/readme-demo
helm --kube-context gpu-aware-inference-scheduler get values mock-llama \
  -n ai-workloads --all -o yaml > work/readme-demo/backend-settings.yaml

bin/inference-load \
  -url http://127.0.0.1:18081/inference \
  -policy weighted -environment kubernetes -scenario readme-demo \
  -requests 60 -concurrency 2 -rate 6 \
  -warmup 4 -warmup-pause 1s -timeout 15s \
  -seed 42 -prompt-bytes 256,1024,4096 \
  -backend-config work/readme-demo/backend-settings.yaml
```

The JSON output contains an absolute `output_dir`, newly timestamped each run. That directory contains `requests.csv`, `warmup.csv` and `summary.json`. Expected normal result: 60 measured attempts, 60 successes, `valid_for_comparison=true`. Read successful requests/sec, error fraction, all-attempt/success-only p50/p95 and backend counts. `-policy` verifies headers; it does not configure the gateway.

This modest rate is a smoke test. Larger loads can produce 429/503s because queues/admission are bounded. Failed/time-out/canceled attempts remain in CSV. [Load-client details](docs/inference-load.md).

### Repeated local comparison

No project cluster or forwarding is needed:

```sh
make benchmark-local
```

It creates temporary loopback gateway/backends and runs **36 experiments**: four scenarios × three policies × three repetitions. Allow a few minutes. It prints a `comparison.md` path under `work/inference-scheduler/bench/`, alongside raw CSV/configuration/events/JSON. These CPU-only local measurements are separate from Kubernetes acceptance. [Benchmark details](docs/inference-bench.md).

## 10. Stop and resume

Stop all port-forwards with Ctrl+C, then:

```sh
make cluster-down
colima list
```

This releases the owned VM's runtime CPU/RAM while preserving workloads, images, profiles and disk. Resume later:

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
make cluster-up
make cluster-configure
make helm-verify
make helm-gateway-status
```

Wait for ready resources, restart step 7's forwarding, and send requests. Dependencies/images need not be rebuilt just because the VM stopped. Match the load client's policy flag to the currently deployed policy.

## Rebuild changes

For host development:

```sh
make fmt-check vet test build
make load-test
make gateway-failure-test
```

After container-code changes, use a new tag so the pod template changes. With the cluster running:

```sh
IMAGE_TAG=demo-v2 make docker-build minikube-load

helm --kube-context gpu-aware-inference-scheduler upgrade gpu-aware-inference-scheduler \
  charts/gpu-node-selector -n ai-system --reuse-values \
  --set operator.image=gpu-aware-inference-scheduler/operator:demo-v2 \
  --set plugin.image=gpu-aware-inference-scheduler/fake-device-plugin:demo-v2 \
  --wait --timeout 180s

helm --kube-context gpu-aware-inference-scheduler upgrade mock-llama \
  charts/aiworkloads -n ai-workloads --reuse-values \
  --set image=gpu-aware-inference-scheduler/mock-inference:demo-v2 \
  --wait --timeout 180s
make helm-verify

helm --kube-context gpu-aware-inference-scheduler upgrade inference \
  charts/inference-gateway -n ai-workloads --reuse-values \
  --set image=gpu-aware-inference-scheduler/inference-gateway:demo-v2 \
  --wait --timeout 180s
```

Restart forwarding afterward. Make installation wrappers follow `:dev`; keep explicit Helm commands when using custom tags. Rebuilding/reloading `:dev` alone does not guarantee an existing pod restarts. The gateway also supports an `imageID` rollout annotation; see [packaging](docs/inference-gateway.md#image-and-helm-packaging).

For API/schema changes:

```sh
make generate manifests helm-sync helm-test
```

Review/apply CRD changes through the [upgrade guidance](docs/helm.md#upgrade-and-ownership); Helm does not automatically upgrade an existing CRD. Keep workload names stable across ordinary upgrades.

Optional gateway packaging without a daemon/cluster:

```sh
make gateway-image gateway-chart
```

This rebuilds archive/metadata paths under `work/inference-scheduler/day-09/images/` and the chart package under `work/inference-scheduler/day-09/charts/`. Archive creation and import/runtime execution are separate. Step 5 is the main image deployment path. [Archive details](docs/inference-gateway.md#image-and-helm-packaging).

## Verification

| Command | Scope |
| --- | --- |
| `make verify-local` | Format/vet, Go tests, six builds, generated files, three-chart Helm checks, shell/image/local integration guards, temporary API-server tests and race checks; no project cluster |
| `make helm-test` | Three-chart lint/render/schema checks |
| `make gateway-failure-test` | Local all-policy failure acceptance |
| `make load-test` / `make bench-test` | Client/benchmark and loopback checks |
| `make gateway-integration` | Real Kubernetes routing/failure acceptance with temporary fixtures/restoration |

On this Mac the full race suite needs an installed SDK workaround:

```sh
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

That path is host-specific. Elsewhere start with `make verify-local`; if linking fails inspect `xcrun --show-sdk-path` and available SDKs. Use the 15.4 command only if that directory exists. Ordinary CGO-disabled builds/tests do not need this workaround. [Toolchain notes](docs/toolchain.md).

For live acceptance, first deploy the main platform and stop forwarding, then:

```sh
IMAGE_TAG=day13 make docker-build minikube-load
make gateway-integration
```

The harness uses a separate namespace, temporarily adds fake capacity, tests real rollouts/discovery/churn/overload/timeouts/SIGTERM, then removes fixtures and restores platform settings. It leaves VM power state to you; use `make cluster-down` afterward. [Live workflow/limits](docs/gateway-integration.md).

Inherited `make demo`, `make verify`, `make e2e-recovery` and `make lifecycle-check` are placement/lifecycle suites needing a free default two-device platform and removal of persistent AIWorkloads first. Follow [placement exercises](docs/placement-examples.md) and [E2E instructions](tests/e2e/README.md); do not run them blindly alongside occupied sample GPUs.

## Uninstall or permanently delete

Keep the cluster running during Helm cleanup. Stop forwarding and remove applications before the platform:

```sh
make helm-gateway-remove
make helm-aiworkloads-remove
kubectl --context gpu-aware-inference-scheduler get aiworkloads -A
make helm-uninstall
make cluster-down
```

Explicitly uninstall any extra AIWorkload releases and wait for their pods to disappear before `helm-uninstall`. The platform wrapper refuses while consumers remain. Helm removal retains the CRD/namespaces; stopping retains data.

**Optional permanent destruction** of this project's cluster/VM disk/contexts:

```sh
make cluster-destroy CONFIRM=gpu-aware-inference-scheduler
```

This is a separate destructive choice, not routine shutdown. Source, tools, shared caches and `work/` evidence remain. Recreate with the deployment steps. No global Docker prune is used.

## Troubleshooting

Start with read-only diagnostics:

```sh
make doctor
colima list
kubectl --context gpu-aware-inference-scheduler get nodes -o wide
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get aiworkloads,pods,services -o wide
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get endpointslices
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get events --sort-by=.metadata.creationTimestamp
kubectl --context gpu-aware-inference-scheduler -n ai-workloads logs deployment/gateway-inference --tail=100
kubectl --context gpu-aware-inference-scheduler -n ai-system logs deployment/aiworkload-operator --tail=100
```

| Symptom | First action |
| --- | --- |
| Missing tool / `brew` unavailable | Finish steps 1–2; verify shell PATH and `make doctor`. |
| Docker socket/context absent | `make cluster-up`; use the project context, not another engine. |
| Ownership/context refused | Check path, marker and profile identity; do not fabricate ownership. [Lifecycle guide](docs/local-cluster.md). |
| `ImagePullBackOff` / stale code | Check names/tags; build **and** load; use changed tags for updates. |
| Backend Pending | Describe its actual pod. Two devices permit two one-device replicas; selectors, taints and CPU/memory also constrain placement. |
| Gateway not Ready / 503 | Inspect backend `/stats`, ready EndpointSlices, Service name/namespace and gateway logs. Full/stale backends also produce 503. |
| 429 | Gateway admission or backend queue full; lower offered load and inspect stats. |
| 504 / client timeout | Inspect processing/queue delay and deadlines. Dispatched POSTs are not automatically retried. |
| Forward disconnects after upgrade | Restart forwarding; it remains tied to the old pod. |
| Load client rejects policy | Match `-policy` to the current gateway response header/configuration. |
| Historical Unknown/Failed pods | Check phase/conditions; current verification excludes terminal history. |
| Port 18081 occupied | Stop the previous forward or choose another local port and change request URLs. |
| SDK/race linker error | Use a working installed SDK; do not assume the example SDK path exists. |

[Detailed troubleshooting](docs/troubleshooting.md) includes step-by-step diagnostics and cleanup recovery.

## Results, limits and handoff

- [Local comparisons](docs/inference-scheduler/day-12.md): 36 runs / 8,640 measured requests. Weighted reached 72.55 successful requests/s versus round robin's 59.39 in the unequal fixture; balanced/overload results were nearly equal. This is scenario-specific CPU-only evidence.
- [Live acceptance](docs/inference-scheduler/day-13.md): 108/108 normal measured requests succeeded. Real rollouts, RBAC expiry/recovery, replacement identity, bounded rejection/deadlines and active-request SIGTERM drain passed. A disappearing-pod request returned a bounded 504; zero-error failover is not claimed.
- [Final handoff](docs/inference-scheduler/final-handoff.md): completed acceptance matrix, evidence, limitations and follow-up work.

One gateway per backend Service/model pool is supported. Independent replicas/releases for the same pool are unsupported. There is no real GPU telemetry/VRAM model, model serving, autoscaling, custom scheduler, production HA or validated node/network-partition behavior. The live heterogeneous-pool fixture labels test pods explicitly; automatic arbitrary multi-AIWorkload pool management is not implemented.

| More detail | Document |
| --- | --- |
| Architecture | [Responsibilities and flow](docs/architecture.md) |
| API/backend/status | [API](docs/api.md), [mock](docs/mock-inference.md), [routing contract](docs/inference-scheduler/design.md) |
| Helm/CRD/capacity | [Helm](docs/helm.md), [placement exercises](docs/placement-examples.md) |
| Traffic/results | [Gateway](docs/inference-gateway.md), [load](docs/inference-load.md), [benchmark](docs/inference-bench.md), [live](docs/gateway-integration.md) |
| Implementation history | [Plan](docs/inference-scheduler/implementation-plan.md), [progress](docs/inference-scheduler/progress.md), [changed files](docs/inference-scheduler/changed-files.md) |

Current raw evidence is under ignored `work/inference-scheduler/`. Copied `docs/planning/` and `work/day-*` describe the original placement project and do not replace current validation. Fresh source checkouts may omit ignored logs/CSV; milestone documents retain the measured summaries.

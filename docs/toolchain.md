# Current toolchain and Mac requirements

The [README](../README.md) contains complete install/build/deploy commands. This page records compatibility and validation scope, not a guarantee that Homebrew will install identical versions on every date. Older scaffold/placement notes are preserved in [toolchain history](toolchain-history.md).

## Validated environment

| Component | Current record |
| --- | --- |
| Host | macOS 26.6, Apple Silicon ARM64, 10 logical CPUs, 16 GiB RAM |
| Required host budget | At least 6 logical CPUs / 16 GiB RAM; approximately 40 GiB available disk for the VM |
| Colima VM | 6 vCPUs, 8 GiB RAM, 40 GiB disk, VZ virtualization, Docker runtime |
| Minikube nodes | Three containerd nodes, 2 vCPUs / 2 GiB each, nested in that VM |
| Go host / Docker builder | Tested 1.27.1 / `golang:1.27.1`; `go.mod` declares minimum 1.26.0 |
| Kubernetes | Server/envtest 1.37.0; client 1.37.0; libraries 0.37.0; controller-runtime 0.25.0 |
| Runtime | Linux ARM64, containerd 2.3.4 in live acceptance |
| Client tools | Colima 0.10.3, Docker CLI 29.8.0, Minikube 1.39.0, Helm 4.3.0 recorded working |
| Generators | controller-gen 0.22.0, setup-envtest 0.25.0 pinned in Makefile |

`go.mod/go.sum` lock Go dependencies; Makefile pins generator/envtest versions and `scripts/lib/environment.sh` selects Kubernetes v1.37.0 by default. Dockerfile selects a Go builder tag, not an immutable remote digest. Host Homebrew formulae/bottles are not locked. Check `make doctor` output against the working record after a new install.

`make tools` requires Apple's developer tools and Homebrew, installs only missing commands, preserves existing working tools and configures Buildx if needed. It does not run unrelated upgrades. Git/Make/Python/jq may come from system or existing installations. Kubebuilder is currently checked by the installer/doctor; no additional scaffolding is needed to run the finished project. Use kubectl's embedded Kustomize for inherited overlays.

## Build modes

- `make build` creates six native host executables under ignored `bin/`, defaulting to `CGO_ENABLED=0`.
- `make docker-build` needs the owned running engine/cluster, detects the GPU node's architecture and builds four Linux scratch runtime images.
- `make minikube-load` imports images into each node and compares actual config digests. Docker 29 can expose an OCI index as `.Id`; image verification hashes exported configuration rather than comparing unlike digest types.
- `make gateway-image` cross-compiles a Linux gateway and constructs/verifies an OCI/Docker-compatible archive without an engine. Creation/import/execution have separate evidence; it does not replace the main Docker build/load workflow.
- `make generate` / `make envtest` automatically install/download pinned local tools/assets when missing. Initial dependency/tool/image downloads need network access.

Intel Mac and AMD64 runtime execution are not validated. Cross-build flags exist but do not prove non-native execution. Startup scripts assume this local Colima/VZ/three-node topology and default Apple Silicon tool paths; other platforms need a separate validation effort.

## SDK/race checks

Ordinary pure-Go compilation, vet/tests and images avoid a C toolchain dependency. `make race` explicitly enables CGO with `netgo,osusergo` tags. The validated host's default SDK/linker combination failed earlier; this installed SDK worked:

```sh
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

This is an observed host workaround, not a requirement to install an old SDK everywhere. Inspect `xcrun --show-sdk-path` and your installed SDKs on another Mac. The known workaround emits newer-macOS-object warnings but returned successful exits in retained full checks.

## Evidence

[Day 12](inference-scheduler/day-12.md) contains repeated local measurements, [Day 13](inference-scheduler/day-13.md) live ARM64 Kubernetes/runtime acceptance, and [Day 14](inference-scheduler/day-14.md) documentation/demo replay. Their logs are retained under `work/inference-scheduler/`, while source-controlled handoffs retain summaries when ignored raw evidence is absent from a fresh checkout. Historical original-project results are not used to claim current validation.

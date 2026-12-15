# Day 9 handoff — 13 December 2026

Created the gateway image archive, Dockerfile build target and separate Helm chart. Local packaging, policy guards, actual Helm desired-state upgrades and existing regression checks passed. No Docker daemon or project cluster was running; no VM, cluster, registry push or live gateway pod was created. Container importer/runtime validation remains pending.

## Built artifacts

All current artifacts are under `work/inference-scheduler/day-09/`:

| Artifact | Result |
| --- | --- |
| `images/inference-gateway-linux-arm64.tar` | 25,446,400-byte local image archive; linux/arm64; tag `gpu-aware-inference-scheduler/inference-gateway:dev` |
| `images/inference-gateway-linux-arm64.json` | Image/config, manifest, binary and archive SHA-256 metadata; runtime_validated=false |
| `charts/inference-gateway-0.1.0.tgz` | Packaged standalone chart, including values schema and chart README |
| `gateway-values.yaml` | Concrete current image/config-ID values, default round_robin policy |
| `gateway-round_robin.yaml`, `gateway-least_queue.yaml`, `gateway-weighted.yaml` | Reviewable renderings using that image ID |

Image config ID: `sha256:5209b89a2981bd8be6d1f28dc695d104c577ef737d8b6f432375ef8d0360b6eb`.

OCI manifest digest: `sha256:ade64a6de3ff27a2a81f2190bdf4194e483df8702e7035c5774d53682094d2bf`.

Archive SHA-256: `sha256:3204b91a52ffed4466d9b78924b493ae5db228295e20109813da96e08a343559`.

The archive is an actual single-layer image layout/config/filesystem, not just an executable tar. It includes the Docker-save compatibility manifest permitted by the [OCI layout specification](https://github.com/opencontainers/image-spec/blob/v1.1.1/image-layout.md). Native Go cross-compilation to Linux produced the static ARM64 executable; runtime execution has not been tested. Only ARM64 was built; AMD64 is supported by the build helper but remains unbuilt/unrun in this checkpoint.

## What changed and why

- Added the `inference-gateway` scratch target to `deploy/docker/Dockerfile` and allowed its command/package in `.dockerignore`. It copies required mock/simulation packages, builds CGO-disabled Linux code and runs as 65532:65532. The service-account CA/token is supplied by Kubernetes at runtime rather than embedded in the image.
- Added `scripts/gateway-image.py` and `make gateway-image`: deterministic standard-library OCI/Docker-compatible archive assembly from the static Linux build, with digest/size/DiffID/platform/ELF/user/entrypoint/filesystem verification. It uses no daemon, registry or cluster. Python prerequisites and cache ignores were updated; no host tool or dependency installation was performed.
- Added `charts/inference-gateway`: exactly five Helm-owned objects (Deployment, Service, ServiceAccount, Role, RoleBinding), installed in the backend Service's namespace. The backend namespace is derived from the release namespace. The Role permits only list on EndpointSlices there; Service-label filtering is in the application. There are no CRDs, AIWorkloads, backend children, GPU requests, ClusterRoles or HPA.
- Chart safeguards: one replica/Recreate; policy validation through schema and template guards even with schema checks skipped; rejects self-routing to its own Service. Runtime bounds: non-root, read-only filesystem, all capabilities dropped, RuntimeDefault seccomp, CPU-worker placement, requests 100m/128Mi, memory limit 256Mi, HTTP probes and 20-second termination grace. Image ID annotations force mutable-tag rebuild rollouts. Numeric/dotted/long valid release-name cases are handled safely.
- Added `make gateway-chart`, `gateway-image-load`, `helm-gateway`, `helm-gateway-status` and `helm-gateway-remove`. Import/load checks the named project's marker/context/topology, archive checksum and tag/platform before any Docker mutation, then uses existing per-node image verification. The normal image component list includes gateway; platform-only Helm preflight still verifies only its original three images. Helm wrappers never start a runtime and require the isolated project's creation record.
- Added image-format tests, typed Helm contracts/invalid-input tests, shell argument/context guard coverage and a real Helm install/upgrade/uninstall test against a temporary local envtest API server. Updated deployment/architecture/configuration guides.

The exact Day 9 source paths are listed in the section below and in `work/inference-scheduler/day-09/changed-files.json`. Build/evidence outputs remain ignored. Application routing, operator, backend and API code were unchanged.

## Exact files changed

| Path | Change |
| --- | --- |
| `.dockerignore` | Changed |
| `.gitignore` | Changed |
| `Brewfile` | Changed |
| `Makefile` | Changed |
| `README.md` | Changed |
| `charts/inference-gateway/Chart.yaml` | Added |
| `charts/inference-gateway/README.md` | Added |
| `charts/inference-gateway/templates/_helpers.tpl` | Added |
| `charts/inference-gateway/templates/gateway.yaml` | Added |
| `charts/inference-gateway/values.schema.json` | Added |
| `charts/inference-gateway/values.yaml` | Added |
| `deploy/docker/Dockerfile` | Changed |
| `docs/architecture.md` | Changed |
| `docs/helm.md` | Changed |
| `docs/inference-gateway.md` | Changed |
| `docs/inference-scheduler/changed-files.md` | Changed |
| `docs/inference-scheduler/day-09.md` | Added |
| `docs/inference-scheduler/design.md` | Changed |
| `docs/inference-scheduler/implementation-plan.md` | Changed |
| `docs/inference-scheduler/progress.md` | Changed |
| `scripts/doctor.sh` | Changed |
| `scripts/gateway-image-load.sh` | Added |
| `scripts/gateway-image.py` | Added |
| `scripts/helm.sh` | Changed |
| `scripts/images.sh` | Changed |
| `scripts/install-tools.sh` | Changed |
| `scripts/test-gateway-image-guards.sh` | Added |
| `scripts/test-helm-guards.sh` | Changed |
| `scripts/test-helm-values.sh` | Changed |
| `scripts/verify.sh` | Changed |
| `tests/envtest/gateway_helm_test.go` | Added |
| `tests/helm/gateway_test.go` | Added |
| `tests/images/test_gateway_image.py` | Added |

## Commands and outcomes

- Read-only inventory: `docker context ls`, `colima list --json`, `kubectl config get-contexts`, and `docker --context default info --format '{{.ServerVersion}}'`. Only unrelated stopped hsm state existed; the default Docker socket was absent and no project marker existed. No start/provision/mutation command was run.
- `make gateway-image` — passed with approved Go-cache access. Compiled the actual static Linux ARM64 binary and wrote/reverified the archive/config metadata. Log: `image-build.log`. The chosen daemonless path avoided starting the unrelated stopped VM or creating a new project VM merely for packaging.
- `make image-test` — three test groups passed: archive digests/config/exact layer contents/reproducibility for both architecture fixtures, malformed/wrong-architecture/dynamic-interpreter rejection, and corrupted blob rejection. Fixtures test the format and are not runtime images. Actual ARM64 archive verification is additionally recorded in `image-verification.txt`.
- `make helm-lint image-test shell-test` — passed. Log: `packaging-checks.log`. All three charts linted; gateway/legacy Helm and image entry points rejected foreign contexts before mutation; values-file arrays handled unset/empty/spaced-path overrides.
- `CGO_ENABLED=0 go test -count=1 ./tests/helm` — passed. Log: `helm-tests.log`. Typed contracts verify exact ownership, selectors, security, probes, resources, Role permissions, schema/template rejection and policy-only argument changes.
- Added a release-name quoting/sanitization regression and packaged README, then reran `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` — **passed, exit 0**. Final log: `checks.log`; exit record: `checks-exit-code`. Includes all Go tests/builds, generation, three-chart strict lint/render/schema checks, shell guards, Python image tests, envtest and all internal-package race checks. Existing newer-macOS linker warnings remain under the SDK workaround without failures.
- `TestGatewayHelmPolicyUpgrade` — passed against its own temporary loopback API server and kubeconfig: installed a real Helm release, upgraded round_robin → least_queue → weighted, verified Deployment generation/args and single-replica/Recreate, then uninstalled it while leaving the preexisting backend Service's UID/spec unchanged. It deliberately uses no --wait because envtest has no Deployment controller or pods. This proves Helm desired-state upgrades, not actual pod rollout or inference through a live cluster.
- `make gateway-chart` — strict chart lint/package passed after the final chart source changes. Log: `chart-package.log`. Saved concrete values and all-policy renderings using the built image ID; direct archive verification passed again after the final image-validator checks.
- Original project SHA-256 preservation: all 127 original source/config/document files remained unchanged. Evidence: `preservation.txt`. No command used the original project's working directory.

## Remaining risks and next day

Dockerfile/BuildKit execution, Docker/containerd import, actual container lifecycle/TLS/token mounts, live policy pod replacement and inference through the deployed gateway are not validated yet. A local OCI/Docker-compatible archive was produced and structurally checked; it is not present in a running Docker daemon or registry. The import helper exists for the future isolated project runtime but was not executed.

Install the gateway chart only after the backend Service has ready pods exposing /stats. It requires the same namespace as the backend and defaults to the project's CPU node label; other layouts can set nodeSelector to an empty map. Exactly one release/replica per backend pool is supported; independent releases do not coordinate. Recreate upgrades cause a brief gateway interruption. Always preserve supplied values on upgrades and refresh imageID when rebuilding a mutable tag. See [the gateway guide](../inference-gateway.md#image-and-helm-packaging).

No real GPU telemetry or performance result is added. Next is Day 10's failure/overload/timeout/endpoint-change acceptance matrix, followed by the load tool and comparative measurements. Live integrated scheduling/routing acceptance remains Day 13; no historical source-project runtime result is being reused as evidence for this copy.

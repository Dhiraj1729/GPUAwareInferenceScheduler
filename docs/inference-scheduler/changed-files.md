# Exact changed-file inventory

Updated 15 December 2026, including Days 1–10. Relative to the inspected initial copy. All paths are relative to `/Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler`. `bin/` build outputs, Python caches and ignored `work/inference-scheduler/` evidence are omitted. Ignore files were restored then extended. The original project is unchanged. Per-day changes are listed in the [Day 5](day-05.md), [Day 6](day-06.md), [Day 7](day-07.md), [Day 8](day-08.md), [Day 9](day-09.md) and [Day 10](day-10.md) handoffs.

## Day 10 failure acceptance

| Path | Change |
| --- | --- |
| `internal/gateway/failure_test.go` | Added |
| `internal/gateway/failure_lifecycle_test.go` | Added |
| `Makefile` | Added focused failure test target/help |
| `README.md` | Updated current validation status and test command |
| `docs/inference-gateway.md` | Added failure acceptance instructions |
| `docs/inference-scheduler/day-10.md` | Added failure matrix, limits and handoff |
| `docs/inference-scheduler/design.md` | Updated milestone status |
| `docs/inference-scheduler/implementation-plan.md` | Updated milestone status/next day |
| `docs/inference-scheduler/progress.md` | Added results and next checkpoint |
| `docs/inference-scheduler/changed-files.md` | Updated this inventory |

## Backend/API implementation

| Path | Change |
| --- | --- |
| `api/v1alpha1/aiworkload_types.go` | Changed |
| `api/v1alpha1/zz_generated.deepcopy.go` | Changed |
| `charts/aiworkloads/templates/workload.yaml` | Changed |
| `charts/aiworkloads/values.schema.json` | Changed |
| `charts/aiworkloads/values.yaml` | Changed |
| `charts/gpu-node-selector/crds/ai.dhiraj.io_aiworkloads.yaml` | Changed |
| `cmd/mock-inference/main.go` | Changed |
| `config/crd/bases/ai.dhiraj.io_aiworkloads.yaml` | Changed |
| `internal/mockinference/config.go` | Added |
| `internal/mockinference/request.go` | Added |
| `internal/mockinference/server.go` | Changed |
| `internal/mockinference/state.go` | Added |
| `internal/simulation/config.go` | Added |
| `internal/workload/builders.go` | Changed |

## Gateway implementation

| Path | Change |
| --- | --- |
| `cmd/inference-gateway/main.go` | Added |
| `internal/gateway/discovery.go` | Added |
| `internal/gateway/routing.go` | Added |
| `internal/gateway/run.go` | Added |
| `internal/gateway/server.go` | Added |
| `internal/gateway/stats.go` | Added |
| `internal/gateway/weighted.go` | Added |

## Gateway image and Helm packaging

| Path | Change |
| --- | --- |
| `charts/inference-gateway/Chart.yaml` | Added |
| `charts/inference-gateway/templates/_helpers.tpl` | Added |
| `charts/inference-gateway/templates/gateway.yaml` | Added |
| `charts/inference-gateway/values.schema.json` | Added |
| `charts/inference-gateway/values.yaml` | Added |
| `deploy/docker/Dockerfile` | Changed |
| `scripts/gateway-image-load.sh` | Added |
| `scripts/gateway-image.py` | Added |

## Tests

| Path | Change |
| --- | --- |
| `api/v1alpha1/aiworkload_types_test.go` | Changed |
| `internal/gateway/discovery_test.go` | Added |
| `internal/gateway/least_queue_test.go` | Added |
| `internal/gateway/round_robin_test.go` | Added |
| `internal/gateway/routing_test.go` | Added |
| `internal/gateway/run_test.go` | Added |
| `internal/gateway/server_test.go` | Added |
| `internal/gateway/stats_test.go` | Added |
| `internal/gateway/weighted_test.go` | Added |
| `internal/mockinference/simulation_test.go` | Added |
| `internal/workload/simulation_test.go` | Added |
| `tests/envtest/admission_test.go` | Changed |
| `tests/envtest/gateway_helm_test.go` | Added |
| `tests/envtest/reconciliation_test.go` | Changed |
| `tests/helm/charts_test.go` | Changed |
| `tests/helm/gateway_test.go` | Added |
| `tests/images/test_gateway_image.py` | Added |

## Environment and packaging isolation

| Path | Change |
| --- | --- |
| `.dockerignore` | Restored and extended |
| `.gitignore` | Restored and extended |
| `Brewfile` | Changed |
| `Makefile` | Changed |
| `PROJECT` | Changed |
| `charts/gpu-node-selector/templates/manager.yaml` | Changed |
| `charts/gpu-node-selector/templates/plugin.yaml` | Changed |
| `charts/gpu-node-selector/templates/role.yaml` | Changed |
| `charts/gpu-node-selector/values.yaml` | Changed |
| `config/fake-device-plugin/daemonset.yaml` | Changed |
| `config/fake-device-plugin/proof-pod.yaml` | Changed |
| `config/manager/manager.yaml` | Changed |
| `config/platform/kustomization.yaml` | Changed |
| `config/samples/ai_v1alpha1_aiworkload.yaml` | Changed |
| `scripts/api-smoke.sh` | Changed |
| `scripts/audit-platform.sh` | Changed |
| `scripts/cluster-destroy.sh` | Changed |
| `scripts/demo.sh` | Changed |
| `scripts/deploy.sh` | Changed |
| `scripts/doctor.sh` | Changed |
| `scripts/e2e.sh` | Changed |
| `scripts/helm.sh` | Changed |
| `scripts/images.sh` | Changed |
| `scripts/install-crd.sh` | Changed |
| `scripts/install-tools.sh` | Changed |
| `scripts/lib/crd-owned.jq` | Changed |
| `scripts/lib/environment.sh` | Changed |
| `scripts/lib/project-owned.jq` | Changed |
| `scripts/lifecycle-proof.sh` | Changed |
| `scripts/mock-image.sh` | Changed |
| `scripts/mock-smoke.sh` | Changed |
| `scripts/plugin.sh` | Changed |
| `scripts/test-context-identity.sh` | Changed |
| `scripts/test-gateway-image-guards.sh` | Added |
| `scripts/test-helm-guards.sh` | Changed |
| `scripts/test-helm-values.sh` | Changed |
| `scripts/test-platform-ownership.sh` | Changed |
| `scripts/verify.sh` | Changed |
| `tests/e2e/README.md` | Changed |
| `tests/e2e/baseline.sh` | Changed |
| `tests/e2e/helpers.sh` | Changed |

## Documentation

| Path | Change |
| --- | --- |
| `README.md` | Changed |
| `charts/inference-gateway/README.md` | Added |
| `docs/api.md` | Changed |
| `docs/architecture.md` | Changed |
| `docs/demo.md` | Changed |
| `docs/fake-device-plugin.md` | Changed |
| `docs/helm.md` | Changed |
| `docs/inference-gateway.md` | Added |
| `docs/inference-scheduler/audit.md` | Added |
| `docs/inference-scheduler/changed-files.md` | Added |
| `docs/inference-scheduler/day-05.md` | Added |
| `docs/inference-scheduler/day-06.md` | Added |
| `docs/inference-scheduler/day-07.md` | Added |
| `docs/inference-scheduler/day-08.md` | Added |
| `docs/inference-scheduler/day-09.md` | Added |
| `docs/inference-scheduler/design.md` | Added |
| `docs/inference-scheduler/implementation-plan.md` | Added |
| `docs/inference-scheduler/progress.md` | Added |
| `docs/local-cluster.md` | Changed |
| `docs/mock-inference.md` | Changed |
| `docs/planning/implementation-plan.md` | Changed |
| `docs/planning/progress.md` | Changed |
| `docs/reconciliation.md` | Changed |
| `docs/status-and-failures.md` | Changed |
| `docs/toolchain.md` | Changed |
| `docs/troubleshooting.md` | Changed |

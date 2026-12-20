# Exact changed-file inventory

Updated 21 December 2026, including all fourteen checkpoints. Relative to the inspected initial copy. All paths are relative to `/Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler`. `bin/` build outputs, Python caches and ignored `work/inference-scheduler/` evidence are omitted. Ignore files were restored then extended. The original project is unchanged. Per-day changes are listed in the [Day 5](day-05.md), [Day 6](day-06.md), [Day 7](day-07.md), [Day 8](day-08.md), [Day 9](day-09.md), [Day 10](day-10.md), [Day 11](day-11.md), [Day 12](day-12.md), [Day 13](day-13.md) and [Day 14](day-14.md) handoffs.

## Day 14 documentation and final handoff

| Path | Change |
| --- | --- |
| `README.md` | Rewritten complete Mac build/deployment/demo guide with block diagrams |
| `docs/architecture.md`, `docs/troubleshooting.md`, `docs/toolchain.md` | Rewritten current architecture, operational diagnostics and toolchain |
| `docs/placement-examples.md`, `docs/toolchain-history.md` | Preserved prior optional commands and historical notes |
| `docs/demo.md`, `docs/local-cluster.md`, `docs/helm.md` | Clarified primary walkthrough versus optional/inherited paths |
| `docs/inference-scheduler/final-handoff.md`, `docs/inference-scheduler/day-14.md` | Added acceptance/evidence/limits and final checkpoint |
| `docs/inference-scheduler/implementation-plan.md`, `docs/inference-scheduler/progress.md`, `docs/inference-scheduler/changed-files.md` | Updated completion and inventory |

## Day 13 live integration and verification fixes

| Path | Change |
| --- | --- |
| `tests/integration/gateway_live.py`, `tests/integration/test_gateway_live.py` | Added live suite and local cleanup/membership guard tests |
| `scripts/gateway-integration.sh`, `scripts/test-gateway-integration-guards.sh` | Added guarded live entry point and foreign-context checks |
| `scripts/helm.sh`, `scripts/lib/workload-placement.jq`, `scripts/test-helm-placement.sh` | Fixed terminal-history placement verification with regression coverage |
| `internal/gateway/server.go` | Added admission-stop/drain-complete logs |
| `internal/inferenceload/config.go`, `internal/inferenceload/summary_test.go` | Added prefixed inference endpoint support/test |
| `Makefile` | Added live target and local guard checks |
| `docs/gateway-integration.md`, `docs/inference-scheduler/day-13.md` | Added live workflow, evidence and limits |
| `README.md`, `docs/inference-gateway.md`, `docs/inference-load.md` | Updated current deployment/client guidance |
| `docs/inference-scheduler/design.md`, `docs/inference-scheduler/implementation-plan.md`, `docs/inference-scheduler/progress.md`, `docs/inference-scheduler/changed-files.md` | Updated contract/status/inventory |

## Day 12 local benchmark and results

| Path | Change |
| --- | --- |
| `cmd/inference-bench/main.go`, `cmd/inference-bench/main_test.go` | Added benchmark CLI and validation/cancellation checks |
| `internal/inferencebench/config.go`, `internal/inferencebench/fixture.go`, `internal/inferencebench/run.go` | Added scenarios, fresh local fixtures, event schedule and experiment runner |
| `internal/inferencebench/analyze.go`, `internal/inferencebench/report.go`, `internal/inferencebench/bench_test.go` | Added artifact validation, recovery/aggregate reports and checks |
| `internal/inferenceload/config.go`, `internal/inferenceload/client.go`, `internal/inferenceload/run.go`, `internal/inferenceload/summary.go`, `internal/inferenceload/run_test.go`, `internal/inferenceload/summary_test.go`, `cmd/inference-load/main.go` | Added pacing, measurement hook, timestamps, comparisons and checks |
| `Makefile` | Added benchmark targets and sixth native executable |
| `README.md`, `docs/inference-load.md` | Updated entry points and client semantics |
| `docs/inference-bench.md`, `docs/inference-scheduler/day-12.md` | Added usage/scenarios and measured results/handoff |
| `docs/inference-scheduler/design.md`, `docs/inference-scheduler/implementation-plan.md`, `docs/inference-scheduler/progress.md`, `docs/inference-scheduler/changed-files.md` | Updated contract/status/inventory |

## Day 11 load client and summaries

| Path | Change |
| --- | --- |
| `cmd/inference-load/main.go`, `cmd/inference-load/main_test.go` | Added CLI and input/result/cancellation tests |
| `internal/inferenceload/config.go`, `internal/inferenceload/client.go` | Added config/snapshot and bounded HTTP observations |
| `internal/inferenceload/run.go`, `internal/inferenceload/summary.go` | Added phases, artifacts, CSV, metrics and comparison guard |
| `internal/inferenceload/summary_test.go`, `internal/inferenceload/run_test.go`, `internal/inferenceload/gateway_test.go` | Added metric/HTTP/concurrency/cancellation/real gateway checks |
| `Makefile` | Added load targets and native executable build |
| `README.md`, `docs/inference-gateway.md` | Linked the load-client workflow |
| `docs/inference-load.md` | Added usage, measurement semantics and limits |
| `docs/inference-scheduler/day-11.md` | Added handoff and evidence |
| `docs/inference-scheduler/design.md`, `docs/inference-scheduler/implementation-plan.md`, `docs/inference-scheduler/progress.md`, `docs/inference-scheduler/changed-files.md` | Updated contract/status/inventory |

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

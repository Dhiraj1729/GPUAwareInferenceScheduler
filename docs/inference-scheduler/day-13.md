# Day 13 handoff — 18 December 2026

Implemented and ran live Kubernetes gateway acceptance in the owned `gpu-aware-inference-scheduler` cluster. The successful run passed all nine recorded groups and restored the original platform settings. [Repeatable workflow and test boundaries](../gateway-integration.md).

## Observed results

| Check | Actual result |
| --- | --- |
| Cluster/runtime | Three Ready Kubernetes v1.37.0 ARM64 nodes, containerd 2.3.4. Built and loaded all four `day13` Dockerfile targets; verified config digests on every node. |
| Placement/devices | Gateway on CPU worker `m02`; two operator-owned backends on GPU worker `m03`, capacities 4 and 1. Test pods received distinct `fake-gpu-2` and `fake-gpu-3`; original sample retained its devices. |
| Round robin | 36/36 measured requests succeeded; assignments 18 fast / 18 slow. |
| Least queue | 36/36 succeeded; assignments 21 fast / 15 slow. New gateway pod UID confirmed after Helm policy change. |
| Weighted | 36/36 succeeded; assignments 31 fast / 5 slow. Another new gateway UID confirmed. These short routing checks are not comparative benchmarks. |
| Discovery/RBAC | Actual authorization outage caused expiry after 4.68 seconds from revocation, within the five-second cache window measured from last successful refresh. Inference returned 503 while backend stats remained ready. Restoring the RoleBinding recovered routing; cross-namespace listing was denied. |
| Pod replacement | Old UID `cf2a0191-5121-4a0e-8a42-c6c7028eeb1e` became ineligible; replacement UID `0ea8d3e1-a388-45ce-b6cd-0709a8beae7b` appeared in real EndpointSlices and successful response identity. Concurrent traffic included one healthy-backend 200 and one bounded 504 targeting the disappearing pod; replacement requests succeeded. This does not claim zero-error failover. |
| Overload/deadlines | All 24 burst requests received bounded 503s while readiness stayed 200. Four long requests produced 200, 200, 504, 504; backend work cleared afterward. |
| Client cancellation | The 300 ms client timeout propagated; backend active/queued counts returned to zero and subsequent inference succeeded. |
| Graceful shutdown | CRI stop sent SIGTERM during active inference. Admission-stop log timestamp `2026-12-17T18:58:01.643293612Z` preceded client success at `18:58:07.417062Z`. The request returned 200, drain-complete was logged, kubelet restarted the container and routing recovered. |
| Restoration | Temporary namespace removed; full original Helm values and two-device capacity restored. Original sample's inherited live verification passed. Project VM/nodes were then stopped to match their pre-test power state; profiles/data retained. |

Timestamps are UTC; this checkpoint completed on 18 December in the user's Asia/Kolkata timezone.

Successful evidence: `work/inference-scheduler/day-13/live-002/` with [result](../../work/inference-scheduler/day-13/live-002/result.json), [cleanup](../../work/inference-scheduler/day-13/live-002/cleanup.json), per-policy request CSV/summary files, controller EndpointSlice watch/snapshots, custom failure CSV, command logs, pod identities and actual previous-container shutdown logs. Host logs: `cluster-up.log`, `images.log`, `live-002.log`, `inherited-live-final.log`, `cluster-down.log`.

## Changes and issues found

- Added a guarded live harness and `make gateway-integration`. It creates a fresh owned namespace, groups varied backends with test labels, expands fake capacity without displacing original consumers, and restores the platform only after test consumers disappear. Added local cleanup/membership tests and a foreign-context guard test.
- Allowed the load client's explicit URL to have a path prefix ending in `/inference`, supporting Kubernetes API proxy endpoints. Existing credential/query/fragment restrictions and response checks remain. Added regression coverage for the proxy URL.
- Added gateway admission-stop/drain-complete lifecycle logs, providing observable evidence that SIGTERM arrived before the active request completed. Routing algorithms and limits are unchanged.
- The first live attempt (`live-001/`) passed deployment/device checks but failed a harness assertion expecting pod replacement on an unchanged Helm reapplication. Corrected it to require replacement when policy changes. Its cleanup passed; the failed evidence remains retained.
- The inherited `make helm-verify` initially failed because it counted old Failed pods from a previous cluster restart as current replicas. Extracted the placement predicate, excluded Failed/Succeeded history and explicitly required current pods Ready. A local regression checks terminal history, extra Pending replicas and unready current pods. The restored original sample then passed live verification without deleting its historical pods.

## Verification

The successful live target exited 0, with 108 measured policy requests plus 12 separate warmup requests, and dedicated discovery/churn/overload/timeout/cancellation/drain checks. Namespace cleanup, original Helm value equality, device-count restoration and verified VM shutdown passed.

`SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local` passed, exit 0: formatting/vet, Go checks, all six native builds, generated-file checks, Helm/shell/image checks, local integration/cleanup guards, temporary API-server tests and all internal-package race checks. Existing SDK workaround linker warnings remain without test/race failures. Log: `work/inference-scheduler/day-13/checks.log`.

## Changed paths

- `Makefile`: live target and local integration checks in `verify-local`.
- `tests/integration/gateway_live.py`, `tests/integration/test_gateway_live.py`: live orchestration and local guard tests.
- `scripts/gateway-integration.sh`, `scripts/test-gateway-integration-guards.sh`: context/ownership guarded entry point and tests.
- `scripts/helm.sh`, `scripts/lib/workload-placement.jq`, `scripts/test-helm-placement.sh`: corrected terminal-history placement verification.
- `internal/gateway/server.go`: shutdown observability.
- `internal/inferenceload/config.go`, `internal/inferenceload/summary_test.go`: proxy endpoint support/test.
- `README.md`, `docs/inference-gateway.md`, `docs/inference-load.md`, `docs/gateway-integration.md`, `docs/inference-scheduler/{design,implementation-plan,progress,changed-files,day-13}.md`: updated workflow, results and status.

## Limits and next checkpoint

These are real Kubernetes scheduling, device allocation, EndpointSlice updates, Helm rollouts, RBAC and container lifecycle checks with CPU-only inference/GPU identities. API proxy traffic, harness-managed pool labels and authorization-induced discovery failure are explicit fixture choices. Node loss, network partitions, ingress performance and real GPU/model execution are not established. Native ARM64 Dockerfile/containerd execution is validated; Day 9's separate daemonless archive import was not repeated here.

No registry publication, unrelated cluster operation or original source-project edit occurred. Temporary test images and ignored evidence remain available; original Helm history necessarily includes test/restore revisions.

Day 14 completes architecture/demo/troubleshooting, measured-results documentation and the final handoff with remaining limits.

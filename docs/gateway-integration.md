# Live Kubernetes gateway acceptance

`make gateway-integration` exercises the deployed operator, fake GPU plugin, mock workloads and gateway in the owned `gpu-aware-inference-scheduler` cluster. It creates a new test namespace, preserves the original platform Helm values, temporarily adds two spare fake devices, and cleans up/restores settings on completion or failure. No physical GPU is required.

## Prepare and run

```sh
cd /Users/dhirajsriharsha/Preparation/GPUAwareInferenceScheduler
make cluster-up cluster-configure
```

The existing platform must be Helm-managed by `gpu-aware-inference-scheduler` in `ai-system`. On a new cluster, install it first using the [standard deployment sequence](../README.md). Build/load the separate test tags:

```sh
IMAGE_TAG=day13 make docker-build minikube-load
make gateway-integration
```

The target builds the host load client and invokes `scripts/gateway-integration.sh` / `tests/integration/gateway_live.py`. Both entry points verify the project marker, profile, context and ready topology before mutation. Foreign contexts are rejected. Output goes to a new timestamp/PID directory under `work/inference-scheduler/day-13/`; `GATEWAY_EVIDENCE_ROOT` can name another new directory.

The target requires an already running cluster and loaded `day13` images. It leaves the VM's power state to the caller. Use `make cluster-down` when finished to preserve profiles/data while stopping the owned VM. The Day 13 implementation run resumed a stopped cluster and stopped it again after verification.

## Tests and evidence

| Test | Assertions |
| --- | --- |
| Placement/device allocation | Two operator-owned AIWorkloads have different concurrency/delay settings, run on the GPU worker, request/limit one fake GPU each and receive distinct device IDs. Gateway runs on the CPU worker. |
| Routing/Helm upgrades | 36 measured successful requests per policy; response policy and actual pod namespace/name/UID/socket validated. Policy changes replace the gateway pod under Recreate; an unchanged reapplication may be a no-op. |
| Discovery outage | Temporarily remove the test RoleBinding subjects, causing actual EndpointSlice-list authorization failures. Healthy backend stats cannot keep expired discovery eligible; `/readyz` and inference fail closed. Restore subjects and verify recovery. |
| RBAC scope | Gateway service account may list EndpointSlices in the test namespace and is denied in `ai-workloads`. |
| Pod churn | Delete one backend under traffic, observe its UID disappear/become ineligible in controller-managed EndpointSlices, label its replacement into the pool, and verify successful responses select the new UID. |
| Overload/deadline | With two slow one-slot backends and queued work, extra traffic gets bounded 503/429 rejection while readiness stays healthy. Active requests complete, queued requests reach the gateway's 10-second deadline with 504, and backend work returns to zero. |
| Client cancellation | A short client timeout cancels a long inference; backend active/queued work clears and a subsequent request succeeds. |
| Gateway SIGTERM | While a 6.12-second mock request is active, stop the test gateway container through the owned CPU node's CRI. Actual application drain logs precede a complete 200 response; kubelet restarts the container and subsequent inference succeeds. |
| Restoration | Remove only the captured namespace UID with its test ownership label. Restore the original complete platform Helm values/device count after test consumers disappear. Refuse destructive cleanup if ownership changes. |

The pool Service groups separate operator-owned workloads using test-only pod labels. The harness labels the replacement pod before pool inclusion. Removal/readiness changes, EndpointSlice production, scheduling, device allocation, gateway discovery and HTTP routing are real Kubernetes behavior. Automatic multi-AIWorkload pool management is not added by this fixture.

Traffic uses a loopback `kubectl proxy` bound to the explicit project context, then the Kubernetes Service/Pod proxy into the deployed gateway. The gateway forwards directly to discovered backend pod IPs. Pod proxy is used for expiry/shutdown checks so readiness changes cannot hide the application response or interrupt an already established request through a pod-bound port-forward. This validates the API-proxied path; it is not a direct ingress/Service performance benchmark.

The outage test exercises authorization failure, not a complete control-plane network partition. SIGTERM tests container restart and active drain, not node loss or a long-running model. Overload tests common eligibility/backend bounds; it does not establish the 128-request global limit by saturating 128 live upstreams. Local unit/race tests cover that admission implementation.

Artifacts include `result.json`, `cleanup.json`, `commands.log`, pod/EndpointSlice snapshots and watch output, per-policy load CSV/JSON, custom failure-request CSV, actual shutdown logs and the original/test platform settings. Failures retain traceback and diagnostics. Test cleanup restores configuration, not Helm revision numbers or pod UIDs created by necessary controller rollouts. Existing terminal pod history is preserved.

## Local regression

```sh
make integration-test shell-test
SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify-local
```

`integration-test` performs local membership and cleanup-ownership guard checks only. `verify-local` never runs the live target. The shell tests reject foreign integration contexts and verify inherited Helm placement checks ignore terminal history while rejecting extra/unready current pods.

See the [Day 13 handoff](inference-scheduler/day-13.md) for observed results and retained failed-attempt history.

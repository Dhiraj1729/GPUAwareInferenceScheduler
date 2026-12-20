# Troubleshooting the Mac deployment

Use the [README deployment sequence](../README.md) and explicit project context. Stop at the failed step and collect its output; avoid mixing Helm and legacy kubectl ownership.

## Tools, VM and contexts

```sh
make doctor
colima list
docker context ls
kubectl config get-contexts
docker --context colima-gpu-aware-inference-scheduler info
kubectl --context gpu-aware-inference-scheduler get nodes -o wide
```

Missing tools: complete Apple's Command Line Tools/Homebrew setup, reopen Terminal if PATH changed, then `make tools doctor`. Doctor does not require a running daemon. An absent project Docker socket after shutdown is expected: use `make cluster-up`, then `make cluster-configure`.

Ownership refusal: inspect `work/inference-scheduler/environment/managed-environment`, project directory and named profiles. A copied marker from another path does not authorize adoption. Use the intended checkout/profile; do not fabricate ownership or redirect commands to another cluster. The startup script fixes Colima CPUs at 6, Minikube at 2/node, and requires a host with at least 6 CPUs/16 GiB RAM.

## Images or old code

```sh
docker --context colima-gpu-aware-inference-scheduler image ls \
  --filter reference='gpu-aware-inference-scheduler/*'
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get pods -o wide
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get events --sort-by=.metadata.creationTimestamp
```

For `ImagePullBackOff`, describe the actual pod and compare its image/tag to the built image. Docker and node containerd stores are separate: run both `make docker-build` and `make minikube-load`. The loader checks architecture/config digests across every node. Rebuilding `:dev` without a pod-template change does not restart an existing pod; follow the README's unique-tag update commands or the gateway `imageID` annotation workflow.

The scratch runtime images have no shell/curl. Use logs, port-forward, Kubernetes proxy and node runtime inspection as documented; `kubectl exec ... -- sh` is not a debugging interface for these images.

## Backend Pending or not Ready

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get aiworkloads,pods -o wide
kubectl --context gpu-aware-inference-scheduler -n ai-workloads describe aiworkload mock-llama
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get events --sort-by=.metadata.creationTimestamp
kubectl --context gpu-aware-inference-scheduler -n ai-system logs deployment/aiworkload-operator --tail=100
```

Use the displayed pod name with `kubectl --context gpu-aware-inference-scheduler -n ai-workloads describe pod <actual-name>`. The default pool has two fake devices, shared across namespaces. A third one-device replica remains Pending. GPU shortage together with selector failures on other nodes correctly reports mixed scheduling constraints. Check GPU selector/product, taint toleration, integer request/limit, CPU/memory and plugin health.

Helm may install an AIWorkload CR before its pods converge; `make helm-verify` checks observed generation and current Ready replicas. Failed/Succeeded pod history can remain after restart and is excluded. Changing an operator-owned Deployment directly is repaired by reconciliation; change the AIWorkload/chart settings instead. [Capacity examples](placement-examples.md).

## Gateway readiness, discovery and 503

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get service mock-llama gateway-inference
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get endpointslices \
  -l kubernetes.io/service-name=mock-llama -o yaml
kubectl --context gpu-aware-inference-scheduler -n ai-workloads logs deployment/gateway-inference --tail=100
```

Ensure gateway backend Service name and namespace match. Endpoints must be ready/nonterminating Pods with named TCP `http` ports. Backend `/stats` must return valid ready counters. A failed stats request cannot renew a sample: stats expire after one second; unsuccessful discovery cannot renew membership beyond five seconds. Check RBAC list errors and projected service-account authentication in logs.

Inspect a backend by leaving `kubectl --context gpu-aware-inference-scheduler -n ai-workloads port-forward service/mock-llama 18080:8080` running in another terminal, then:

```sh
curl -sS http://127.0.0.1:18080/readyz
curl -sS http://127.0.0.1:18080/stats | jq .
```

This sees one selected backend, not the whole pool. A fully occupied pool also gives 503 even while `/readyz` is 200. Conservative local reservations can briefly reject after observed work completes. A larger prompt may exceed a backend's work limit. Gateway readiness reflects usable observations rather than temporary spare capacity.

## 429, 502, 504 or failed load run

| Result | Meaning / check |
| --- | --- |
| 429 | Gateway's global active limit or backend queue full; inspect Retry-After and lower offered load. |
| 502 | Connection/read failure, rejected redirect or oversized response. Inspect selected identity and pod lifecycle/logs. |
| 504 | Gateway/backend deadline or propagated cancellation. Compare simulated service + queue delay against gateway's 10s and client timeout. |
| Client status 0 | No HTTP headers received; CSV error explains transport/cancellation/timeout. |
| Status 200 with CSV error | Headers arrived but body read/validation failed; this is not a successful attempt. |
| Policy mismatch / no confirmation | Match `-policy` to current deployment. Missing/duplicate invalid successful-response headers fail validation; an entirely unconfirmed run is not accepted as a policy comparison. |

Requests already assigned to a disappearing pod can fail during the detection window. Dispatched POSTs are not automatically retried. The Day 13 deletion test recorded one bounded 504 and subsequent replacement success, not zero-error failover. Fast failures can improve attempted throughput/all-attempt latency while useful throughput worsens; compare success-only metrics and errors.

## Port-forward and policy upgrades

```sh
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get deployment gateway-inference
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get pods \
  -l app.kubernetes.io/name=inference-gateway -o wide
```

Recreate upgrades replace the single gateway pod and briefly interrupt service. Stop the old forwarding process with Ctrl+C and start it again against `service/gateway-inference`. Reapplying unchanged configuration may be a no-op. If local port 18081 is occupied, stop your prior forward or choose another local port and update all client URLs. Do not run multiple gateway releases/replicas for the same pool.

## Local tests and SDK linking

```sh
xcrun --show-sdk-path
ls /Library/Developer/CommandLineTools/SDKs
make fmt-check vet test build
```

Ordinary builds/tests default to CGO disabled. Full race checks use CGO and this validated host needs the installed `MacOSX15.4.sdk` workaround shown in README. A fresh Mac may have different SDKs; do not point SDKROOT to a nonexistent directory. Retained newer-object linker warnings are distinguished from command exit status in milestone evidence.

## Live/E2E cleanup and evidence

Current gateway live evidence is under `work/inference-scheduler/day-13/live-*/`: inspect `result.json`, `failure-traceback.txt`, `commands.log`, `cleanup.json`, pod/events snapshots and request CSV. A cleanup ownership mismatch deliberately refuses deletion/capacity reduction; inspect the exact generated namespace and captured original platform values before a targeted recovery. Never delete another namespace as blanket test cleanup.

Inherited placement E2E evidence is under `work/inference-scheduler/placement/`. Those suites require free default GPU capacity; persistent workloads must be removed first. Read an active-lock owner/process record before removing an exact stale lock, and do not overlap placement/recovery runs. [E2E guide](../tests/e2e/README.md).

Use `make cluster-down` for routine shutdown. Permanent destruction is a separate confirmed target; it validates profile/context identity and removes this VM's data disk. An absent Docker context while stopped is handled by the guarded scripts. Source, tools, shared caches and evidence remain after destruction. [Lifecycle details](local-cluster.md).

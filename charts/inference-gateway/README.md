# Inference gateway

Deploy one gateway per backend Service/model pool, in that Service's namespace.
This chart creates only a gateway Deployment, ClusterIP Service, ServiceAccount,
Role and RoleBinding. The operator keeps ownership of backend Deployments/Services.

Prerequisites: ready backends exposing POST /inference and GET /stats, their named
`http` EndpointSlice port, an accessible gateway image, and a CPU worker with
`ai.dhiraj.io/cpu-node=true`. Set `nodeSelector: {}` for other cluster layouts.

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade --install inference \
  ./charts/inference-gateway --namespace ai-workloads \
  --set backend.service=mock-llama --set routing.policy=round_robin --wait

helm --kube-context gpu-aware-inference-scheduler upgrade inference \
  ./charts/inference-gateway --namespace ai-workloads --reuse-values \
  --set routing.policy=weighted --wait
```

Policies: `round_robin` (default), `least_queue`, `weighted`. Schema and template
guards reject unsupported policies and replicas other than one. Recreate strategy
stops the old gateway during upgrades; expect a short interruption. Independent
gateway instances do not coordinate reservations. Do not install several gateways
for the same pool or attach an HPA in v1.

The Role grants only `list` on EndpointSlices within the release namespace; Service
label filtering is performed by the gateway. No node/GPU placement permissions,
GPU resources, CRDs, backends or external telemetry stack are created. The gateway
uses a projected service-account token/CA for the Kubernetes API. It runs as
65532:65532 with a read-only filesystem, dropped capabilities and RuntimeDefault
seccomp. Readiness requires ready backend endpoints and fresh backend stats.

The default image is `gpu-aware-inference-scheduler/inference-gateway:dev`.
Import locally built images into every node before installation. When rebuilding
a mutable tag, change `imageID` to its config digest to force a pod-template
rollout. Policy changes alter the gateway's startup arguments and also trigger a
rollout. Reuse prior values or keep supplying the same override file on upgrades.

This version is a CPU-only simulation. See the repository's gateway guide and
Day 9 handoff for image archive builds, tests and pending runtime/live checks.

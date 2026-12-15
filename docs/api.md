# AIWorkload v1alpha1 API

The namespaced `ai.dhiraj.io/v1alpha1` resource has plural `aiworkloads`. Kubernetes accepts, defaults and validates it. The existing manager reconciles each CR into an owned Deployment and Service.

The original project adapted a Kubebuilder 4.16.0 go/v4 scaffold. `PROJECT` records the API and module identity. The viewer role is an optional, unbound RBAC template; installing the CRD grants no additional workload permissions. The platform chart includes the manager and its controller RBAC.

## Spec

| Field | Contract |
| --- | --- |
| image | Required nonempty string; admission does not contact a registry |
| replicas | Optional int32, default 1, minimum 0; explicit zero remains zero |
| port | Optional int32, default 8080, inclusive range 1–65535 |
| gpu | Required object |
| gpu.product | Required nonempty Kubernetes label value, maximum 63 characters |
| gpu.count | Required positive int32; values above local GPU capacity are valid |
| resources | Optional object; empty object is valid |
| resources.cpu | Optional nonnegative request in decimal cores with at most three fractional digits or integer millicores; e.g. `1`, `"0.001"`, `100m` |
| resources.memory | Optional nonnegative Kubernetes quantity; e.g. `128Mi`, `1G`, or `0` |
| simulation | Optional CPU-only mock settings object; omit for other images; empty object uses backend defaults |
| simulation.concurrency | Optional integer 1–256, default 2 at runtime |
| simulation.queueCapacity | Optional integer 0–4096, default 16; zero disables waiting |
| simulation.baseDelayMs | Optional integer 0–1000 milliseconds, default 10 |
| simulation.workUnitDelayMs | Optional integer 0–20 milliseconds per work unit, default 1 |
| simulation.maxWorkUnits | Optional integer 1–256, default 256; one work unit is 256 UTF-8 prompt bytes rounded up |

Simulation defaults are resolved by the operator/backend, while the CRD validates any supplied values. Explicit zero queue/delay values are retained. Changes update the owned pod environment and trigger a Deployment rollout; the reconciler repairs direct environment drift. The generated schema and Helm's embedded CRD must be upgraded together. Stats and delay semantics are in the [inference design](inference-scheduler/design.md).

CPU and memory are native `resource.Quantity` pointers. Their wire schema accepts integer or string quantities, not JSON floating-point numbers: quote fractional values. Defaulting belongs to Kubernetes admission, not Go constructors or a webhook.

CPU syntax is deliberately narrower than all `resource.Quantity` encodings to express exact millicore precision without floating-point CEL arithmetic. Exponent notation (`1e-3`), binary CPU suffixes, fractional millicores (`0.1m`), and more than three decimal places are rejected. Use `1m` or `"0.001"` for a millicore. This restriction is applied to raw API input and documented rather than relying on Go deserialization. Memory uses the native quantity pattern plus CEL parsing and comparison against zero. Both allow zero; neither introduces a limit or a capacity-based maximum.

The sample at `config/samples/ai_v1alpha1_aiworkload.yaml` uses namespace `ai-workloads`; create that namespace separately if applying it manually. Build/load its local mock image and deploy the platform first, following README.md.

CR names retain Kubernetes object-name validation. Builders use bounded UID-hash identity labels and derive valid child names; long CR names are stored in annotations, not copied into label values.

## Status

Status is a separate subresource. Creation and ordinary spec updates cannot set status; status updates cannot change spec and do not increment metadata.generation.

Fields: `observedGeneration`, `phase`, `desiredReplicas`, `updatedReplicas`, `readyReplicas`, `availableReplicas`, `pendingReplicas`, `endpoint`, and `conditions`. Generation and replica counters are nonnegative. Allowed phases: Pending, Provisioning, Running, Degraded, CapacityBlocked, Failed.

Conditions are `metav1.Condition` objects with list-map semantics keyed by `type`: Ready, Progressing, Scheduled and CapacityAvailable. The reconciler derives them from current-generation Deployment and owned Pod observations; see status-and-failures.md. Conditions include observedGeneration, reason, message and lastTransitionTime. Status can initially be empty before the first reconciliation. Printer columns show phase, requested replicas, ready and pending counts; requested replicas comes from spec, so it is visible before reconciliation.

## Reproduce the verification

```sh
make generate manifests
make fmt vet test build
make envtest
make check-generated
make cluster-up
make install
make api-smoke
kubectl --context gpu-aware-inference-scheduler explain aiworkload.spec
```

`make test` runs ordinary Go tests. `make envtest` uses pinned Kubernetes 1.37.0 assets (downloading only if missing) and starts a local API server and etcd with no external cluster dependency. It exercises raw/unstructured admission and typed reads, including invalid quantities, integer boundaries, simulation settings, defaults, above-capacity requests, spec/status isolation, and controller reconciliation. Missing assets cause a failure rather than a skipped success. Envtest does not prove scheduling, Deployment-controller behavior or garbage collection.

`make install` validates the existing project's ownership/profile/context before applying the CRD. `make api-smoke` creates a uniquely named temporary namespace, verifies defaults and a real validation rejection, records `kubectl explain`, and deletes only that namespace on exit. The CRD remains installed. Failure to clean up is reported through the command exit status.

Builds default to `CGO_ENABLED=0`, appropriate for this pure-Go manager. The host's macOS SDK linker failed on a C-enabled build; no system SDK files were changed. Native race testing requires a functioning C toolchain and was not claimed as verified.

Evidence is under ignored `work/inference-scheduler/placement/day-03/`. Generated CRD YAML and deepcopy code are source artifacts; `make check-generated` fails if running the pinned generators changes them, including before the files have been committed.

## Validation implementation

Schema markers define required fields, bounds, enums and product syntax. CEL handles resource semantics directly in the API server; no webhook is needed. The initial memory expression used a quantity method unavailable to this server and was rejected by both envtest and the live cluster. The final expression uses `compareTo(quantity('0'))` and passed both. See the [Kubernetes CEL quantity library](https://kubernetes.io/docs/reference/using-api/cel/#kubernetes-quantity-library) for the library concepts; the actual server tests establish availability for this pinned version.

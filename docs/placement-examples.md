# Optional placement and capacity exercises

Follow the [main macOS deployment walkthrough](../README.md) first. These exercises extend the default two-device sample and include a historical user capture; actual pod names will differ. Remove extra releases and restore the default two-device setup before resuming the main demo.

## Add an additional AIWorkload

After installing the platform and default workload above, run:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade --install mock-llama-extra \
  charts/aiworkloads \
  --namespace ai-workloads \
  --set name=mock-llama-extra \
  --set replicas=1

helm --kube-context gpu-aware-inference-scheduler list --namespace ai-workloads
kubectl --context gpu-aware-inference-scheduler -n ai-workloads get aiworkloads,pods -o wide
kubectl --context gpu-aware-inference-scheduler -n ai-workloads describe aiworkload mock-llama-extra
```

Use a unique release name and `name` value for each additional workload. With the default two GPUs already occupied by `mock-llama`, the extra replica should remain Pending. Inspect its actual Pod name from the output above:

```sh
EXTRA_POD=$(kubectl --context gpu-aware-inference-scheduler -n ai-workloads get pods -o json | \
  jq -r '.items[] | select(.metadata.annotations["ai.dhiraj.io/workload-name"]=="mock-llama-extra") | .metadata.name')
kubectl --context gpu-aware-inference-scheduler -n ai-workloads describe pod "$EXTRA_POD"
```

Look for `PodScheduled: False`, no assigned node, and a `FailedScheduling` event mentioning insufficient GPU capacity. The [recorded test result](#test-result-gpu-capacity-exhaustion-across-helm-workloads) below shows this outcome.

To demonstrate scheduling after a device is freed, reduce the default workload to one replica:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade mock-llama \
  charts/aiworkloads --namespace ai-workloads --set replicas=1
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  wait --for=condition=Ready pod/"$EXTRA_POD" --timeout=180s
```

After removing the extra release using the cleanup steps below, run `make helm-aiworkloads` and `make helm-verify` to restore the default two-replica sample (assuming unchanged chart defaults).

## Change the fake GPU count

Remove GPU workloads first, using the workload cleanup steps below; keep the platform installed. Create an override file:

```sh
mkdir -p work
cat > work/platform-values.yaml <<'EOF'
plugin:
  devices: 4
EOF
make helm-install HELM_VALUES=work/platform-values.yaml
kubectl --context gpu-aware-inference-scheduler get nodes \
  -l ai.dhiraj.io/gpu-node=true \
  -o custom-columns='NAME:.metadata.name,CAPACITY:.status.capacity.ai\.dhiraj\.io/gpu,ALLOCATABLE:.status.allocatable.ai\.dhiraj\.io/gpu'
```

Wait for capacity and allocatable to show `4`, then reinstall your workloads. Capacity is shared across namespaces. Keep passing the platform override on later platform upgrades; do not pass this file to the workload chart. Before automated capacity/recovery tests, remove workloads again, restore the chart default to `2` if you edited it, and run `make helm-install` without the override. Confirm capacity is two before proceeding.

## Uninstall Helm workloads and platform

Keep the cluster running during Helm cleanup. Stop any port-forward with Ctrl-C. Remove application releases before removing the operator or plugin.

1. Remove the extra release (if installed):

   ```sh
   helm --kube-context gpu-aware-inference-scheduler uninstall mock-llama-extra \
     --namespace ai-workloads --ignore-not-found --wait --timeout 180s
   kubectl --context gpu-aware-inference-scheduler -n ai-workloads get aiworkloads,deployments,services,pods
   ```

   Wait for the extra workload's children, including its Pod, to disappear. Helm's release removal alone does not prove child garbage collection is complete. Repeat for any other additional releases, using their names and namespaces.

2. Remove the default workload and check for remaining consumers:

   ```sh
   make helm-aiworkloads-remove
   kubectl --context gpu-aware-inference-scheduler get aiworkloads -A
   kubectl --context gpu-aware-inference-scheduler -n ai-workloads get deployments,services,pods
   ```

   The Make target waits for the default workload's children. Check other namespaces too if you deployed workloads there. Stop here if you intend to run automated tests or deploy new workloads on the existing platform.

3. Remove the platform when no workloads remain:

   ```sh
   make helm-uninstall
   helm --kube-context gpu-aware-inference-scheduler list --namespace ai-system
   kubectl --context gpu-aware-inference-scheduler -n ai-system get deployments,daemonsets,pods
   ```

   The platform uninstall preserves the CRD and namespaces. It does not stop Colima or release its runtime CPU/RAM. Do not delete the CRD to remove an individual workload: deleting it removes every AIWorkload.

4. Choose `make cluster-down` to preserve the cluster on disk, or `make cluster-destroy CONFIRM=gpu-aware-inference-scheduler` to permanently delete it. See [cluster cleanup](#stop-or-completely-remove-the-cluster) below. Full cluster destruction also removes Helm releases; individual Helm uninstalls are not required if you are intentionally deleting the entire cluster.

## Verify and recover

First follow steps 1–2 of [Helm cleanup](#uninstall-helm-workloads-and-platform), including every additional release. Keep the platform installed and its GPU count at two. Then run:

```sh
make helm-aiworkloads-remove  # Safe to repeat; default release only
make verify
make e2e-recovery
make lifecycle-check
```

`verify` runs Helm lint/render tests, format checks, vet, unit tests, builds, generated-file reproducibility, envtest, race checks, shell guard tests, image/security/RBAC audit and real-cluster E2E. Missing prerequisites fail explicitly. `e2e-recovery` additionally restarts the operator, plugin and only the validated GPU-worker kubelet; it verifies fresh allocation and reuse. `lifecycle-check` stops/restarts the project VM and checks object identities and stored data survive; it requires no existing AIWorkloads. Run these commands sequentially. On the tested Mac, the existing linker mismatch requires `SDKROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk make verify`. Use a working SDK appropriate to your host, rather than assuming that path exists everywhere.

### Test result: GPU capacity exhaustion across Helm workloads

In a user-run cluster test, the Helm-managed `mock-llama` workload occupied both fake GPUs with two one-GPU replicas. A second Helm release, `mock-llama-extra`, requested one additional GPU:

```sh
helm --kube-context gpu-aware-inference-scheduler upgrade --install mock-llama-extra \
  charts/aiworkloads --namespace ai-workloads \
  --set name=mock-llama-extra --set replicas=1

kubectl --context gpu-aware-inference-scheduler -n ai-workloads get pods,deployments
kubectl --context gpu-aware-inference-scheduler -n ai-workloads \
  describe pod mock-llama-extra-84c858f57c-j82qz
```

Recorded output, excerpted from the test (Pod names will differ on another run):

```text
NAME                                   READY   STATUS
pod/mock-llama-7fc796857f-89f4k          1/1     Running
pod/mock-llama-7fc796857f-mxgps          1/1     Running
pod/mock-llama-extra-84c858f57c-j82qz    0/1     Pending

NAME                               READY   UP-TO-DATE   AVAILABLE
deployment.apps/mock-llama          2/2     2            2
deployment.apps/mock-llama-extra    0/1     1            0
```

The extra Pod had no assigned node and requested exactly one GPU:

```text
Node:          <none>
Status:        Pending
Limits:        ai.dhiraj.io/gpu: 1
Requests:      ai.dhiraj.io/gpu: 1
               cpu: 100m
               memory: 128Mi
PodScheduled:  False
Node-Selectors: ai.dhiraj.io/gpu-node=true
                ai.dhiraj.io/gpu-product=A100
Tolerations:    ai.dhiraj.io/gpu=true:NoSchedule
```

The scheduler reported:

```text
Warning  FailedScheduling  default-scheduler
0/3 nodes are available: 1 Insufficient ai.dhiraj.io/gpu,
2 node(s) didn't match Pod's node affinity/selector.
preemption: 0/3 nodes are available:
1 No preemption victims found for incoming pod,
2 Preemption is not helpful for scheduling.
```

**Result: the capacity-exhaustion test passed.** The existing two replicas stayed Running, while the extra replica remained Pending. The GPU worker had no free requested device, and the other two nodes did not match the GPU selectors. The operator created the requested Deployment and Service without reducing replicas; the default Kubernetes scheduler enforced capacity and placement constraints. This demonstrates scheduling with simulated devices, not real GPU computation. Scheduling and device reuse after freeing capacity are separate checks, not shown in this capture.

Follow the [ordered Helm cleanup steps](#uninstall-helm-workloads-and-platform) to remove the extra and default workload releases before running isolated acceptance tests.

## Stop or completely remove the cluster

| Command | CPU and RAM | Disk and cluster data |
| --- | --- | --- |
| `make cluster-down` | Stops project nodes and the VM; releases runtime CPU/RAM use | Preserves profiles, images and Kubernetes data for restart |
| `make cluster-up` | Starts the existing VM/nodes | Reuses preserved state; follow with `make helm-install` and `make helm-verify` if a Helm workload is installed |
| `make cluster-destroy CONFIRM=gpu-aware-inference-scheduler` | Removes the VM; no project VM CPU/RAM use remains | Deletes this Minikube cluster, Colima VM **and runtime data disk**, images/volumes inside it and project contexts |

CPU cores are not permanently reserved after shutdown. Destroy is irreversible for cluster data, is safe to repeat, and checks ownership before deletion. It retains source, planning documents, `work/` evidence, `bin/`, installed host tools and shared download caches. These retained files do not keep a VM running. It never runs global prune, deletes all profiles, or edits ProjectMsgQueue. Recreate after destruction using the full build/run sequence above.


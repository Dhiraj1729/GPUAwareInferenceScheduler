# Terminal history is not part of a Deployment's current replica set.
[.items[] | select(
  .metadata.annotations["ai.dhiraj.io/workload-name"] == $name and
  .metadata.deletionTimestamp == null and
  .status.phase != "Failed" and .status.phase != "Succeeded"
)] |
length == $n and all(.[];
  any(.status.conditions[]?; .type == "Ready" and .status == "True") and
  .spec.nodeName == $gpu and
  .spec.nodeSelector["ai.dhiraj.io/gpu-node"] == "true" and
  .spec.nodeSelector["ai.dhiraj.io/gpu-product"] == $product and
  .spec.containers[0].resources.requests["ai.dhiraj.io/gpu"] == $count and
  .spec.containers[0].resources.limits["ai.dhiraj.io/gpu"] == $count and
  any(.spec.tolerations[];
    .key == "ai.dhiraj.io/gpu" and .operator == "Equal" and
    .value == "true" and .effect == "NoSchedule")
)

.metadata.labels["app.kubernetes.io/part-of"]=="gpu-aware-inference-scheduler" or
(.metadata.labels["app.kubernetes.io/part-of"]==null and
 ((.metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"] // "{}" | fromjson).spec==$desired.spec))

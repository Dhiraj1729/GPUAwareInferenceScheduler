{{- define "inference-gateway.name" -}}
{{- $name := printf "gateway-%s" .Release.Name -}}
{{- if regexMatch "^[a-z]([-a-z0-9]*[a-z0-9])?$" $name -}}
{{- $name -}}
{{- else -}}
{{- printf "%s-%s" ($name | replace "." "-" | trunc 54 | trimSuffix "-") (.Release.Name | sha256sum | trunc 8) -}}
{{- end -}}
{{- end -}}

{{- define "inference-gateway.labels" -}}
app.kubernetes.io/name: inference-gateway
app.kubernetes.io/instance: {{ .Release.Name | quote }}
app.kubernetes.io/part-of: gpu-aware-inference-scheduler
app.kubernetes.io/managed-by: {{ .Release.Service | quote }}
{{- end -}}

{{- define "inference-gateway.validate" -}}
{{- if not (kindIs "map" .Values.routing) -}}
{{- fail "routing must be an object with a supported policy" -}}
{{- end -}}
{{- if not (kindIs "string" .Values.routing.policy) -}}
{{- fail "routing.policy must be round_robin, least_queue or weighted" -}}
{{- end -}}
{{- if not (has .Values.routing.policy (list "round_robin" "least_queue" "weighted")) -}}
{{- fail "routing.policy must be round_robin, least_queue or weighted" -}}
{{- end -}}
{{- if or (kindIs "string" .Values.replicaCount) (kindIs "bool" .Values.replicaCount) (ne (toString .Values.replicaCount) "1") -}}
{{- fail "replicaCount must be the integer 1: gateway ledgers are not shared" -}}
{{- end -}}
{{- $backend := required "backend.service is required" .Values.backend.service -}}
{{- if or (not (kindIs "string" $backend)) (gt (len $backend) 63) (not (regexMatch "^[a-z]([-a-z0-9]*[a-z0-9])?$" $backend)) -}}
{{- fail "backend.service must be a DNS-1035 Service name" -}}
{{- end -}}
{{- if eq $backend (include "inference-gateway.name" .) -}}
{{- fail "backend.service cannot be the gateway's own Service" -}}
{{- end -}}
{{- end -}}

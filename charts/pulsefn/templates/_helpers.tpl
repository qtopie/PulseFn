{{/*
Common labels for PulseFn resources.
*/}}
{{- define "pulsefn.labels" -}}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: pulsefn
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Render Dapr annotations for a function when dapr.enabled is true.
Expects dict: "name", "fn", "mode"
*/}}
{{- define "pulsefn.daprAnnotations" -}}
{{- $dapr := .fn.dapr | default dict -}}
{{- if $dapr.enabled -}}
{{- $appId := $dapr.appId | default .name -}}
{{- $appProto := $dapr.appProtocol | default "http" -}}
{{- $logLevel := $dapr.logLevel | default "info" -}}
{{- $apiLog := $dapr.enableApiLogging | default false -}}
{{- $defaultPort := ternary (.fn.port | default 8080) 0 (eq .mode "sync") -}}
{{- $appPort := $dapr.appPort | default $defaultPort -}}
dapr.io/enabled: "true"
dapr.io/app-id: {{ $appId | quote }}
dapr.io/app-protocol: {{ $appProto | quote }}
dapr.io/log-level: {{ $logLevel | quote }}
dapr.io/enable-api-logging: {{ $apiLog | toString | quote }}
{{- if gt (int $appPort) 0 }}
dapr.io/app-port: {{ $appPort | toString | quote }}
{{- end }}
{{- if eq .mode "sync" }}
dapr.io/metrics-port: "9190"
{{- end }}
{{- end -}}
{{- end -}}

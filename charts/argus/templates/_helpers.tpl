{{- define "argus.name" -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* The names of the two components. 56 characters leave room for the suffix. */}}
{{- define "argus.serverName" -}}
{{- .Release.Name | trunc 56 | trimSuffix "-" }}-server
{{- end -}}

{{- define "argus.webName" -}}
{{- .Release.Name | trunc 56 | trimSuffix "-" }}-web
{{- end -}}

{{- define "argus.labels" -}}
app.kubernetes.io/name: argus
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}

{{- define "argus.selectorLabels" -}}
app.kubernetes.io/name: argus
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
The image and its pull policy. Call with (dict "root" $ "image" .Values.<component>.image).
The tag is the one of the component, then imageTag, then the appVersion of the chart.
Without a tag the image is the moving tag of the chart, which must be pulled every time.
*/}}
{{- define "argus.image" -}}
{{- $tag := .image.tag | default .root.Values.imageTag -}}
image: "{{ .image.repository }}:{{ $tag | default .root.Chart.AppVersion }}"
imagePullPolicy: {{ if $tag }}{{ .image.pullPolicy }}{{ else }}Always{{ end }}
{{- end -}}

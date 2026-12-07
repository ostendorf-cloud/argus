{{- define "argus.name" -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* The names of the two components. 54 characters leave room for the longer suffix. */}}
{{- define "argus.apiName" -}}
{{- .Release.Name | trunc 54 | trimSuffix "-" }}-api
{{- end -}}

{{- define "argus.frontendName" -}}
{{- .Release.Name | trunc 54 | trimSuffix "-" }}-frontend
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
The appVersion is the version of the release the chart came with. That tag never moves,
so it needs no other pull policy than a set tag.
*/}}
{{- define "argus.image" -}}
{{- $tag := .image.tag | default .root.Values.imageTag | default .root.Chart.AppVersion -}}
image: "{{ .image.repository }}:{{ $tag }}"
imagePullPolicy: {{ .image.pullPolicy }}
{{- end -}}

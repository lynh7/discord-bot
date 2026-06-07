{{/*
Expand the name of the chart.
*/}}
{{- define "homelab-discord-bot.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "homelab-discord-bot.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{- define "homelab-discord-bot.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "homelab-discord-bot.labels" -}}
helm.sh/chart: {{ include "homelab-discord-bot.chart" . }}
{{ include "homelab-discord-bot.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "homelab-discord-bot.selectorLabels" -}}
app.kubernetes.io/name: {{ include "homelab-discord-bot.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "homelab-discord-bot.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "homelab-discord-bot.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* Name of the secret holding Discord credentials */}}
{{- define "homelab-discord-bot.secretName" -}}
{{- include "homelab-discord-bot.fullname" . }}
{{- end }}

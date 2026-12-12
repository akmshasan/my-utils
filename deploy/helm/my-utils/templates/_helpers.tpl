{{- define "my-utils.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "my-utils.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "my-utils.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "my-utils.selectorLabels" -}}
app.kubernetes.io/name: {{ include "my-utils.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "my-utils.labels" -}}
helm.sh/chart: {{ include "my-utils.chart" . }}
{{ include "my-utils.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "my-utils.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "my-utils.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* Name of the Secret holding the bearer token. */}}
{{- define "my-utils.secretName" -}}
{{- default (printf "%s-auth" (include "my-utils.fullname" .)) .Values.auth.existingSecret }}
{{- end }}

{{- define "my-utils.secretKey" -}}
{{- if .Values.auth.existingSecret }}{{ .Values.auth.existingSecretKey }}{{ else }}token{{ end }}
{{- end }}

{{/* {jwt_decode: [mcp:jwt], hash: [a, b]} -> "hash=a b;jwt_decode=mcp:jwt" (sorted keys: stable output) */}}
{{- define "my-utils.toolScopes" -}}
{{- $parts := list }}
{{- range $tool, $scopes := . }}
{{- $parts = append $parts (printf "%s=%s" $tool (join " " $scopes)) }}
{{- end }}
{{- join ";" $parts }}
{{- end }}

{{- define "my-utils.tokenAuth" -}}
{{- if eq .Values.auth.mode "token" }}true{{ end }}
{{- end }}

{{- define "my-utils.validateAuth" -}}
{{- $mode := .Values.auth.mode }}
{{- if not (has $mode (list "token" "oauth" "none")) }}
{{- fail (printf "auth.mode must be token, oauth or none (got %q)" $mode) }}
{{- end }}
{{- if eq $mode "oauth" }}
{{- if not .Values.auth.oauth.issuer }}{{ fail "auth.oauth.issuer is required when auth.mode=oauth" }}{{ end }}
{{- if not .Values.auth.oauth.resourceURL }}{{ fail "auth.oauth.resourceURL is required when auth.mode=oauth (public URL including /mcp)" }}{{ end }}
{{- if not (hasSuffix "/mcp" (trimSuffix "/" .Values.auth.oauth.resourceURL)) }}{{ fail "auth.oauth.resourceURL must end with /mcp" }}{{ end }}
{{- end }}
{{- end }}

{{/*
Guard: in-memory MCP sessions + multiple pods = "session not found" errors.
*/}}
{{- define "my-utils.validate" -}}
{{- $multi := or (gt (int .Values.replicaCount) 1) .Values.autoscaling.enabled }}
{{- if and $multi (not .Values.mcp.stateless) }}
{{- fail "mcp.stateless must be true when replicaCount > 1 or autoscaling.enabled: stateful MCP sessions live in one pod's memory" }}
{{- end }}
{{- end }}

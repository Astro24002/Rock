{{- define "rock.postgresql.fullname" -}}
{{- $prefix := ternary "rock-" "" (regexMatch "^[0-9]" .Release.Name) -}}
{{- printf "%s%s-postgresql" $prefix .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "rock.postgresql.selectorLabels" -}}
app.kubernetes.io/name: postgresql
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "rock.postgresql.labels" -}}
{{ include "rock.postgresql.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .Release.Service | quote }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- end -}}

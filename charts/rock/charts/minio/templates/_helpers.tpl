{{- define "rock.minio.fullname" -}}
{{- $prefix := ternary "rock-" "" (regexMatch "^[0-9]" .Release.Name) -}}
{{- printf "%s%s-minio" $prefix .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "rock.minio.selectorLabels" -}}
app.kubernetes.io/name: minio
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "rock.minio.labels" -}}
{{ include "rock.minio.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .Release.Service | quote }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- end -}}

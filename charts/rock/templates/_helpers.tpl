{{- define "rock.apiName" -}}
{{- if regexMatch "^[0-9]" .Release.Name }}rock-{{ end }}{{ .Release.Name }}-api
{{- end -}}

{{- define "rock.labels" -}}
app.kubernetes.io/name: rock
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "rock.versionLabels" -}}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- end -}}

{{- define "rock.apiLabels" -}}
{{ include "rock.labels" . }}
app.kubernetes.io/component: api
{{- end -}}

{{- define "rock.pod" -}}
{{- with .Values.imagePullSecrets }}
imagePullSecrets: {{ toYaml . | nindent 2 }}
{{- end }}
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532
  seccompProfile:
    type: RuntimeDefault
{{- end -}}

{{- define "rock.container" -}}
{{- if .Values.image.digest }}
image: {{ printf "%s@%s" .Values.image.repository .Values.image.digest | quote }}
{{- else }}
image: {{ printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) | quote }}
{{- end }}
imagePullPolicy: {{ .Values.image.pullPolicy }}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
resources: {{ toYaml .Values.resources | nindent 2 }}
{{- end -}}

{{- define "rock.database" -}}
name: ROCK_CONTROL_PLANE_DATABASE_DSN
valueFrom:
  secretKeyRef:
    name: {{ required "existingSecret is required" .Values.existingSecret | quote }}
    key: database-dsn
{{- end -}}

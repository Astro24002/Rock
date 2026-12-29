{{- define "rock.component" -}}
{{- ternary "api" "server" .Values.compatibility.legacyApi -}}
{{- end -}}

{{- define "rock.serviceName" -}}
{{- $release := index . 0 -}}
{{- $prefix := ternary "rock-" "" (regexMatch "^[0-9]" $release) -}}
{{- $name := printf "%s%s-%s" $prefix $release (index . 1) -}}
{{- if gt (len $name) 63 }}{{ fail "release name too long for Rock Service" }}{{ end -}}
{{- $name -}}
{{- end -}}

{{- define "rock.serverName" -}}
{{- include "rock.serviceName" (list .Release.Name (include "rock.component" .)) -}}
{{- end -}}

{{- define "rock.sourceClaim" -}}
{{- default (printf "%s-source-snapshots" .Release.Name) .Values.sourceSnapshots.existingClaim -}}
{{- end -}}

{{- define "rock.s3Endpoint" -}}
{{- if .Values.minio.enabled -}}
{{- printf "http://%s:%d" (include "rock.minio.fullname" .Subcharts.minio) (int .Values.minio.service.ports.api) -}}
{{- else -}}
{{- required "set objectStorage.endpoint for external S3" .Values.objectStorage.endpoint -}}
{{- end -}}
{{- end -}}

{{- define "rock.accountName" -}}
{{- if and (not .Values.serviceAccount.create) (not .Values.serviceAccount.name) }}
{{- fail "serviceAccount.name is required for an external service account" }}
{{- end }}
{{- default (include "rock.serverName" .) .Values.serviceAccount.name -}}
{{- end -}}

{{- define "rock.labels" -}}
app.kubernetes.io/name: rock
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "rock.versionLabels" -}}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- end -}}

{{- define "rock.serverLabels" -}}
{{ include "rock.labels" . }}
app.kubernetes.io/component: {{ include "rock.component" . }}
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
{{ include "rock.containerSecurity" . }}
resources: {{ toYaml .Values.resources | nindent 2 }}
{{- end -}}

{{- define "rock.containerSecurity" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end -}}

{{- define "rock.databaseMode" -}}
{{- if .Values.postgresql.enabled -}}postgresql
{{- else if .Values.mariadb.enabled -}}bundled
{{- else if eq .Values.externalDatabase.engine "postgresql" -}}external-postgresql
{{- else -}}external
{{- end -}}
{{- end -}}

{{- define "rock.migrationPath" -}}
{{- ternary "/postgresql" "/migrations" (hasSuffix "postgresql" (include "rock.databaseMode" .)) -}}
{{- end -}}

{{- define "rock.databaseEnv" -}}
{{- $root := index . 0 -}}
{{- $migrate := index . 1 -}}
{{- $variable := ternary "MIGRATION_URL" "ROCK_CONTROL_PLANE_DATABASE_DSN" $migrate -}}
{{- $db := $root.Values.mariadb -}}
{{- if $root.Values.postgresql.enabled -}}
{{- $pg := $root.Values.postgresql -}}
{{- $host := include "rock.postgresql.fullname" $root.Subcharts.postgresql -}}
- name: PGPASSWORD
  valueFrom:
    secretKeyRef: {name: {{ $pg.auth.existingSecret | quote }}, key: password}
- name: {{ $variable }}
  value: {{ printf "postgres://%s@%s:%d/%s?sslmode=disable" $pg.auth.username $host (int $pg.service.ports.postgresql) $pg.auth.database | quote }}
{{- else if $db.enabled -}}
{{- $host := include "mariadb.primary.fullname" $root.Subcharts.mariadb -}}
{{- $dsn := printf "%s:$(ROCK_DB_PASSWORD)@tcp(%s:%d)/%s" $db.auth.username $host (int $db.primary.service.ports.mysql) $db.auth.database -}}
- name: ROCK_DB_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ $db.auth.existingSecret | quote }}
      key: mariadb-password
- name: {{ $variable }}
  value: {{ ternary (printf "mysql://%s?multiStatements=true" $dsn) (printf "%s?parseTime=true&loc=UTC" $dsn) $migrate | quote }}
{{- else -}}
- name: {{ $variable }}
  valueFrom:
    secretKeyRef:
      name: {{ required "existingSecret is required" $root.Values.existingSecret | quote }}
      key: {{ ternary "migration-url" "database-dsn" $migrate }}
{{- end -}}
{{- end -}}

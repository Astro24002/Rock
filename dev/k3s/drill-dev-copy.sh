#!/usr/bin/env bash
# Read-only source: local development database and immutable PVC snapshots.
# No application controllers, Git clients or CI jobs run against the replica.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
[[ ${1:-} == --read-rock-dev && $# == 1 ]] || exit 2
context=$(kubectl config current-context)
k() { kubectl --context "$context" -n rock-dev "$@"; }
[[ $(k config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://127.0.0.1:6443 ]]
[[ $(k get nodes -o json | jq -r '.items | length==1 and (.[0].status.nodeInfo.kubeletVersion|contains("k3s"))') == true ]]
mc=${MC:-mc}
"$mc" --version >/dev/null
[[ ${DRILL_MINIO_DIGEST:?} =~ ^sha256:[0-9a-f]{64}$ ]]
[[ ${DRILL_PG_DIGEST:?} =~ ^sha256:[0-9a-f]{64}$ ]]
tmp=$(mktemp -d /dev/shm/rock-copy.XXXXXXXX)
bin=$(mktemp -d)
name=drill$(openssl rand -hex 6)
reader=source-reader-$name
uid= pg= minio= pf=
cleanup() {
  if [[ -n $pf ]]; then kill "$pf" 2>/dev/null || true; wait "$pf" || true; fi
  if [[ -n $uid && $(k get pod "$reader" -o jsonpath='{.metadata.uid}') == "$uid" ]]; then
    k delete pod "$reader" --timeout=45s || echo "check reader $reader" >&2
  fi
  for id in "$pg" "$minio"; do
    if [[ -n $id ]]; then docker rm -fv "$id" >/dev/null || echo 'check disposable container' >&2; fi
  done
  rm -rf "$tmp" "$bin"
}
trap cleanup EXIT
unset PGHOST PGPORT PGUSER PGDATABASE PGOPTIONS PGSERVICE PGSERVICEFILE PGSSLMODE
go -C backend build -o "$bin/import" ./cmd/rock-pg-import
go -C backend test -c -o "$bin/check" ./internal/controlplane/persistence
export PGPASSWORD=$(openssl rand -hex 24)
pg=$(docker run -d --tmpfs /var/lib/postgresql -p 127.0.0.1::5432 -e POSTGRES_DB="$name" -e POSTGRES_PASSWORD="$PGPASSWORD" postgres@sha256:6ffe8a1f493d046f17c6ba72238347d9b9c63bf90d1dd385ecee394942eaf8bc)
export DRILL_DB_PORT=$(docker port "$pg" 5432/tcp | cut -d: -f2)
kubectl --context "$context" -n rock-dev port-forward --address=127.0.0.1 pod/rock-mariadb-0 :3306 >"$tmp/port" 2>&1 &
pf=$!
for _ in {1..100}; do
  if grep -q 'Forwarding from' "$tmp/port" && docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -d "$name" >/dev/null; then break; fi
  sleep .2
done
port=$(awk -F'[: ]' '/Forwarding from/ {print $4;exit}' "$tmp/port")
[[ $port =~ ^[0-9]+$ ]]
dbpw=$(k get secret rock-mariadb-auth -o jsonpath='{.data.mariadb-password}' | base64 -d)
[[ -n $dbpw ]]
ROCK_IMPORT_MARIADB_DSN="rock:$dbpw@tcp(127.0.0.1:$port)/rock" \
  ROCK_IMPORT_POSTGRES_URL="postgres://postgres@127.0.0.1:$DRILL_DB_PORT/$name?sslmode=disable" "$bin/import" -apply
unset dbpw
kill "$pf"
wait "$pf" || true
pf=
sql() { docker exec "$pg" psql -U postgres -d "$name" -v ON_ERROR_STOP=1 -Atc "$1"; }
size=$(sql 'SELECT COALESCE(sum(size+file_count*8192+4096),0) FROM git_snapshots')
[[ $size =~ ^[0-9]+$ && $size -gt 0 && $size -lt 67108864 ]]
export ROCK_SOURCE_ROOT="$tmp/sources"
mkdir "$ROCK_SOURCE_ROOT"
uid=$(k create -o jsonpath='{.metadata.uid}' -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: $reader}
spec:
  restartPolicy: Never
  activeDeadlineSeconds: 180
  terminationGracePeriodSeconds: 1
  automountServiceAccountToken: false
  enableServiceLinks: false
  securityContext: {runAsUser: 65532, runAsGroup: 65532, runAsNonRoot: true, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: reader
      image: localhost:15002/rock-dev/r8-storage@$DRILL_PG_DIGEST
      command: [sleep, '175']
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
      volumeMounts: [{name: snapshots, mountPath: /sources, readOnly: true}]
  volumes:
    - name: snapshots
      persistentVolumeClaim: {claimName: rock-source-snapshots, readOnly: true}
YAML
)
k wait --for=condition=Ready "pod/$reader" --timeout=60s
ids=$(sql 'SELECT id FROM git_snapshots')
while read -r id; do
  [[ $id =~ ^[a-f0-9-]{36}$ ]]
  mkdir "$ROCK_SOURCE_ROOT/$id"
  for file in manifest.json source.tar; do
    k exec "$reader" -- sh -ec 'test ! -L "/sources/$1" && test ! -L "/sources/$1/$2" && test -f "/sources/$1/$2" && cat "/sources/$1/$2"' sh "$id" "$file" >"$ROCK_SOURCE_ROOT/$id/$file"
  done
done <<<"$ids"
k delete pod "$reader" --timeout=45s
uid=
export MC_CONFIG_DIR="$tmp/mc" ROCK_S3_REGION=us-east-1 ROCK_S3_BUCKET=$name
export ROCK_S3_ACCESS_KEY="client$(openssl rand -hex 6)" ROCK_S3_SECRET_KEY=$(openssl rand -hex 24)
admin=$(openssl rand -hex 24)
minio=$(docker run -d --read-only --cap-drop ALL --tmpfs /tmp --tmpfs /data:uid=65532,gid=65532 -p 127.0.0.1::9000 -e HOME=/tmp -e MINIO_BROWSER=off -e MINIO_ROOT_USER=drilladmin -e MINIO_ROOT_PASSWORD="$admin" "localhost:15002/rock-dev/r8-storage@$DRILL_MINIO_DIGEST" server /data)
s3port=$(docker port "$minio" 9000/tcp | cut -d: -f2)
export ROCK_S3_ENDPOINT="http://127.0.0.1:$s3port" MC_HOST_drill="http://drilladmin:$admin@127.0.0.1:$s3port"
for _ in {1..60}; do
  if curl --max-time 2 -fs "$ROCK_S3_ENDPOINT/minio/health/ready" >/dev/null; then break; fi
  sleep .25
done
curl --max-time 2 -fsS "$ROCK_S3_ENDPOINT/minio/health/ready" >/dev/null
"$mc" mb "drill/$name"
"$mc" admin user add drill "$ROCK_S3_ACCESS_KEY" "$ROCK_S3_SECRET_KEY" >/dev/null
jq -n '{Version:"2012-10-17",Statement:[{Effect:"Allow",Action:["s3:GetObject","s3:PutObject"],Resource:["arn:aws:s3:::\(env.ROCK_S3_BUCKET)/sources/v1/*"]}]}' >"$tmp/policy.json"
"$mc" admin policy create drill source-only "$tmp/policy.json"
"$mc" admin policy attach drill source-only --user "$ROCK_S3_ACCESS_KEY" >/dev/null
unset admin MC_HOST_drill
k get secret rock-secret -o jsonpath='{.data.credential-keyring\.json}' | base64 -d >"$tmp/keyring"
ROCK_CREDENTIAL_KEYRING_FILE="$tmp/keyring" ROCK_DEV_COPY=$name "$bin/check" -test.v -test.run '^TestDevStorageCopy$'

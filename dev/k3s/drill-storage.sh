#!/usr/bin/env bash
# One disposable namespace on local K3s, with no cluster roles or business credentials.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
helm=${HELM:-helm}
mc=${MC:-mc}
registry=localhost:15002
repo=rock-dev/r8-storage
for digest in "${DRILL_SERVER_DIGEST:?}" "${DRILL_PG_DIGEST:?}" "${DRILL_MINIO_DIGEST:?}"; do
  [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || exit 2
done
context=$(kubectl config current-context)
kc() { kubectl --context "$context" "$@"; }
[[ $(kc config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://127.0.0.1:6443 ]]
[[ $(kc get nodes -o json | jq -r '.items | length==1 and (.[0].status.nodeInfo.kubeletVersion|contains("k3s"))') == true ]]
"$mc" --version >/dev/null
export ROCK_STORAGE_DRILL=drill$(openssl rand -hex 6)
ns=rock-storage-$ROCK_STORAGE_DRILL
k() { kc -n "$ns" "$@"; }
tmp=$(mktemp -d)
ns_uid=
pids=()
stop_forwards() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; wait "$pid" || true; done
  pids=()
}
cleanup() {
  local result=$?
  stop_forwards
  if [[ -n $ns_uid && $(kc get ns "$ns" -o jsonpath='{.metadata.uid}') == "$ns_uid" ]]; then
    if (( result != 0 )); then
      k get pods,pvc >&2 || true
      k get events --field-selector type=Warning -o custom-columns='OBJECT:.involvedObject.name,REASON:.reason,MESSAGE:.message' | tail -10 >&2 || true
    fi
    kc delete namespace "$ns" --timeout=120s
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
export MC_CONFIG_DIR="$tmp/mc" MC_NO_COLOR=1
export DRILL_TEAM_ID=$(cat /proc/sys/kernel/random/uuid) DRILL_PROJECT_ID=$(cat /proc/sys/kernel/random/uuid)
export DRILL_PASSWORD="R8$(openssl rand -hex 18)" PGPASSWORD=$(openssl rand -hex 24)
export ROCK_S3_BUCKET=$ROCK_STORAGE_DRILL ROCK_S3_REGION=us-east-1
export ROCK_S3_ACCESS_KEY="client$(openssl rand -hex 6)" ROCK_S3_SECRET_KEY=$(openssl rand -hex 24)
admin_password=$(openssl rand -hex 24)
export DRILL_PG_ROOT=$(openssl rand -hex 24)
export DRILL_KEY=$(openssl rand -base64 32) DRILL_IDEM=$(openssl rand -base64 32)
unset PGHOST PGPORT PGUSER PGDATABASE PGOPTIONS PGSERVICE PGSERVICEFILE PGSSLMODE
"$helm" package charts/rock -d "$tmp"
chart=("$tmp"/rock-*.tgz)
ns_uid=$(kc create namespace "$ns" -o jsonpath='{.metadata.uid}')
echo "Isolated K3s drill: $ns"
k create -f - <<'YAML'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: private-server}
spec:
  podSelector:
    matchLabels: {app.kubernetes.io/component: server}
  policyTypes: [Ingress, Egress]
  ingress: []
  egress:
    - to: [{podSelector: {}}]
    - to: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: kube-system}}}]
      ports: [{port: 53, protocol: UDP}, {port: 53, protocol: TCP}]
YAML
MINIO_DRILL_PASSWORD=$admin_password jq -n 'def secret($name;$data): {apiVersion:"v1",kind:"Secret",metadata:{name:$name},stringData:$data};
  {apiVersion:"v1",kind:"List",items:[
    secret("rock-secret";{"credential-keyring.json":({active_key_id:"v1",keys:{v1:env.DRILL_KEY},idempotency_key:env.DRILL_IDEM}|tojson)}),
    secret("rock-postgresql-auth";{"postgres-password":env.DRILL_PG_ROOT,password:env.PGPASSWORD}),
    secret("rock-minio-admin";{"root-user":"drilladmin","root-password":env.MINIO_DRILL_PASSWORD}),
    secret("rock-s3-client";{"access-key":env.ROCK_S3_ACCESS_KEY,"secret-key":env.ROCK_S3_SECRET_KEY})]}' | k create -f -
unset DRILL_KEY DRILL_IDEM DRILL_PG_ROOT
values=(--kube-context "$context" -n "$ns" --wait --timeout 150s
  --set rbac.create=false,mariadb.enabled=false,postgresql.enabled=true,minio.enabled=true
  --set-string "image.repository=$registry/$repo,image.digest=$DRILL_SERVER_DIGEST"
  --set-string "postgresql.image.registry=$registry,postgresql.image.repository=$repo,postgresql.image.digest=$DRILL_PG_DIGEST"
  --set-string postgresql.persistence.size=1Gi
  --set-string "minio.image.registry=$registry,minio.image.repository=$repo,minio.image.digest=$DRILL_MINIO_DIGEST"
  --set-string minio.auth.existingSecret=rock-minio-admin,minio.persistence.size=1Gi)
forward() {
  local name=$1 port=$2 target=$3
  kubectl --context "$context" -n "$ns" port-forward --address=127.0.0.1 "svc/$release-$name" ":$port" >"$tmp/$name.log" 2>&1 &
  pids+=("$!")
  for _ in {1..100}; do
    if grep -q 'Forwarding from' "$tmp/$name.log"; then
      printf -v "$target" '%s' "$(awk -F'[: ]' '/Forwarding from/ {print $4;exit}' "$tmp/$name.log")"
      return
    fi
    sleep .1
  done
  cat "$tmp/$name.log" >&2
  return 1
}
install_storage() {
  release=$1
  shift
  "$helm" install "$release" "${chart[0]}" "${values[@]}" --set-string "postgresql.auth.database=$ROCK_STORAGE_DRILL" "$@"
  forward minio 9000 s3port
  export ROCK_S3_ENDPOINT="http://127.0.0.1:$s3port"
  export MC_HOST_drill="http://drilladmin:$admin_password@127.0.0.1:$s3port"
  "$mc" mb "drill/$ROCK_S3_BUCKET"
  "$mc" admin user add drill "$ROCK_S3_ACCESS_KEY" "$ROCK_S3_SECRET_KEY" >/dev/null
  jq -n '{Version:"2012-10-17",Statement:[{Effect:"Allow",Action:["s3:GetObject","s3:PutObject"],Resource:["arn:aws:s3:::\(env.ROCK_S3_BUCKET)/sources/v1/*"]}]}' >"$tmp/policy.json"
  "$mc" admin policy create drill source-only "$tmp/policy.json"
  "$mc" admin policy attach drill source-only --user "$ROCK_S3_ACCESS_KEY" >/dev/null
  unset MC_HOST_drill
}
start_server() {
  # The pilot gates candidate reads. No builder or Workflow is actually run.
  "$helm" upgrade "$release" "${chart[0]}" "${values[@]}" --reset-values \
    --set bootstrap.enabled=false,sourceSnapshots.enabled=true,objectStorage.enabled=true \
    --set-string "postgresql.auth.database=$ROCK_STORAGE_DRILL" \
    --set-string "objectStorage.bucket=$ROCK_S3_BUCKET,objectStorage.existingSecret=rock-s3-client" \
    --set-string "dockerfilePilot.project=$DRILL_PROJECT_ID,dockerfilePilot.builder=example.invalid/disabled@$DRILL_SERVER_DIGEST"
}
snapshot_path="v1/teams/$DRILL_TEAM_ID/projects/$DRILL_PROJECT_ID/source-snapshots"
check() {
  local phase=$1 base id
  forward postgresql 5432 DRILL_DB_PORT
  forward server 80 httpport
  export DRILL_DB_PORT
  DRILL_PHASE=$phase go -C backend test -count=1 -run '^TestK3sStorageDrill$' ./internal/controlplane/persistence
  base="http://127.0.0.1:$httpport"
  curl -fsS "$base/readyz" >/dev/null
  jq -n '{email:"drill@example.org",password:env.DRILL_PASSWORD}' | curl -fsS -c "$tmp/cookie" -H 'Content-Type: application/json' -H "Origin: $base" -H 'X-Rock-CSRF: 1' --data-binary @- "$base/v1/auth/login" >/dev/null
  local auth=(-b "$tmp/cookie" -H "X-Active-Team-Id: $DRILL_TEAM_ID")
  id=$(curl -fsS "${auth[@]}" "$base/$snapshot_path" | jq -er '.data.items | select(length==1) | .[0].id')
  curl -fsS "${auth[@]}" "$base/$snapshot_path/$id/candidates" | jq -e '.data.items==[{context:"app",dockerfile:"Dockerfile"}]' >/dev/null
  if [[ $phase == create ]]; then initial_id=$id; else [[ $initial_id == "$id" ]]; fi
  echo "$phase: candidate API and snapshot $id verified"
  stop_forwards
}
install_storage rock
start_server
check create
claims() { k get pvc -l "app.kubernetes.io/instance=$release" -o json | jq -cer '[.items[]|select(.status.phase=="Bound")|.metadata.uid] | sort | select(length==2)'; }
before=$(claims)
k rollout restart statefulset/rock-postgresql statefulset/rock-minio
for target in statefulset/rock-postgresql statefulset/rock-minio deployment/rock-server; do
  if [[ $target == deployment/* ]]; then k rollout restart "$target"; fi
  k rollout status "$target" --timeout=120s
done
[[ $before == "$(claims)" ]]
forward minio 9000 s3port
export ROCK_S3_ENDPOINT="http://127.0.0.1:$s3port"
check read
if [[ ${DRILL_ARGO:-0} == 1 ]]; then
  forward minio 9000 s3port
  export MC_HOST_drill="http://drilladmin:$admin_password@127.0.0.1:$s3port"
  ci_bucket=ci-$ROCK_S3_BUCKET
  ci_user=wf$(openssl rand -hex 6)
  ci_password=$(openssl rand -hex 24)
  "$mc" mb "drill/$ci_bucket"
  "$mc" admin user add drill "$ci_user" "$ci_password" >/dev/null
  jq -n --arg b "$ci_bucket" '{Version:"2012-10-17",Statement:[
    {Effect:"Allow",Action:["s3:GetBucketLocation"],Resource:["arn:aws:s3:::\($b)"]},
    {Effect:"Allow",Action:["s3:GetObject","s3:PutObject"],Resource:["arn:aws:s3:::\($b)/runs/transfer/payload"]}]}' >"$tmp/transfer.json"
  "$mc" admin policy create drill transfer "$tmp/transfer.json"
  "$mc" admin policy attach drill transfer --user "$ci_user" >/dev/null
  CI_USER=$ci_user CI_PASSWORD=$ci_password jq -n '{apiVersion:"v1",kind:"Secret",metadata:{name:"transfer-s3"},stringData:{access:env.CI_USER,secret:env.CI_PASSWORD}}' | k create -f -
  unset ci_password
  # Only provision the namespaced controller/executor, not the CI submitter.
  k create --dry-run=client -f dev/k3s/r8-ci.yaml -o json | jq -s '{apiVersion:"v1",kind:"List",items:map(select(.metadata.name=="rock-workflow-controller" or (.metadata.name|startswith("rock-workflow-executor"))))}' | k create -f -
  k rollout status deployment/rock-workflow-controller --timeout=60s
  k create -f - <<'YAML'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: allow-transfer}
spec:
  podSelector: {matchLabels: {app.kubernetes.io/name: minio}}
  policyTypes: [Ingress]
  ingress:
    - from: [{podSelector: {matchLabels: {workflows.argoproj.io/workflow: transfer}}}]
      ports: [{port: 9000, protocol: TCP}]
YAML
  k create --dry-run=client -f dev/k3s/r8-storage-workflow.yaml -o json | jq --arg bucket "$ci_bucket" --arg image "$registry/$repo@$DRILL_PG_DIGEST" '
    .spec.templates[1].outputs.artifacts[0].s3.bucket=$bucket | (.spec.templates[] | select(has("container")) | .container.image)=$image' | k create -f -
  for _ in {1..60}; do
    state=$(k get workflow transfer -o jsonpath='{.status.phase}')
    case $state in Succeeded|Failed|Error) break ;; esac
    sleep 2
  done
  if [[ $state != Succeeded ]]; then
    k get workflow transfer -o json | jq '.status|{phase,message,nodes:[.nodes[]?|{displayName,phase,message}]}' >&2
    exit 1
  fi
  [[ $("$mc" cat "drill/$ci_bucket/runs/transfer/payload") == rock-transfer ]]
  echo 'Argo output -> MinIO -> Argo input verified'
  unset MC_HOST_drill
  stop_forwards
fi
# Stop the only writer before taking the database and object copies together.
k scale deployment/rock-server --replicas=0
k wait --for=delete pods -l app.kubernetes.io/component=server --timeout=60s
k exec rock-postgresql-0 -- pg_dump -U rock -Fc "$ROCK_STORAGE_DRILL" >"$tmp/rock.dump"
forward minio 9000 s3port
MC_HOST_drill="http://drilladmin:$admin_password@127.0.0.1:$s3port" "$mc" mirror "drill/$ROCK_S3_BUCKET" "$tmp/objects" >/dev/null
[[ $(find "$tmp/objects" -type f | wc -l) == 2 ]]
stop_forwards
"$helm" uninstall rock --kube-context "$context" -n "$ns" --wait
ROCK_STORAGE_DRILL=drill$(openssl rand -hex 6)
ROCK_S3_BUCKET=$ROCK_STORAGE_DRILL
install_storage restored --set databaseRestore=true,bootstrap.enabled=false
[[ $(k get deployment restored-server -o jsonpath='{.spec.replicas}') == 0 ]]
jq -en --argjson old "$before" --argjson new "$(claims)" '($old+$new | unique | length)==4' >/dev/null
k exec -i restored-postgresql-0 -- pg_restore --exit-on-error --single-transaction -U rock -d "$ROCK_STORAGE_DRILL" <"$tmp/rock.dump"
MC_HOST_drill="http://drilladmin:$admin_password@127.0.0.1:$s3port" "$mc" mirror "$tmp/objects" "drill/$ROCK_S3_BUCKET" >/dev/null
start_server
check read
echo 'K3s PostgreSQL + MinIO storage drill passed'

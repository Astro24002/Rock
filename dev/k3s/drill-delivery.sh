#!/usr/bin/env bash
# Disposable local K3s drill. Never reuse the application database or its tokens.
set -euo pipefail
umask 077
root=$(cd "$(dirname "$0")/../.." && pwd)
state="$root/.local/k3s"
web=0
if [[ ${1:-} == --web ]]; then
  web=1
  shift
  node -e 'require(process.env.ROCK_PLAYWRIGHT_MODULE || "playwright")'
fi
export ROCK_K3S_WEB_SMOKE=$web
config=$(realpath "${1:-$HOME/.kube/config}")
kube() { kubectl --kubeconfig="$config" --request-timeout=20s "$@"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }

source "$state/connection.env"
source "$state/argo/connection.env"
source "$state/registry/connection.env"
source "$state/ci-fixture.env"
[[ $ROCK_K8S_API_URL == https://127.0.0.1:6443 && $(kube config view --minify -o 'jsonpath={.clusters[0].cluster.server}') == "$ROCK_K8S_API_URL" ]] || fail 'Expected local K3s'
kube config view --minify --flatten --raw -o 'jsonpath={.clusters[0].cluster.certificate-authority-data}' | base64 -d | cmp -s - "$ROCK_K8S_CA_FILE" || fail 'Local CA mismatch'
for ns in rock-dev-system rock-dev-delivery rock-dev-ci; do
  [[ $(kube get ns "$ns" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-k3s-development ]] || fail "Unexpected namespace: $ns"
done
kube wait --timeout=0s --for=condition=DiskPressure=false nodes --all
kube wait --timeout=0s --for=condition=Ready nodes --all
kube -n rock-dev-ci wait --timeout=0s --for=condition=Available deployment/argo-server deployment/workflow-controller deployment/rock-dev-registry
service_ip() { kube -n rock-dev-ci get svc "$1" -o 'jsonpath={.spec.clusterIP}'; }
[[ $ROCK_LOCAL_ARGO_NAMESPACE == rock-dev-ci && $ROCK_LOCAL_ARGO_URL == "https://$(service_ip argo-server):2746" ]] || fail 'Local Argo endpoint mismatch'
[[ $ROCK_LOCAL_REGISTRY_HOST == "$(service_ip rock-dev-registry):5000" ]] || fail 'Local Registry endpoint mismatch'

# Derive the same restricted permissions as the test target, but with separate
# service accounts and a namespace-owned pair of namespace lookup RBAC objects.
access=$(kube create --dry-run=client -f "$root/dev/k3s/delivery-access.yaml" -o json | jq -s '.')
tmp=$(mktemp -d "$state/.drill.XXXXXXXX")
stage=''
uid=''
database=''
cleanup() {
  local result=0
  rm -f -- "$tmp"/*.token
  rmdir -- "$tmp"
  if [[ -n $database ]]; then
    docker stop -t 5 "$database" >/dev/null || result=1
  fi
  if [[ -n $stage ]]; then
    [[ $stage =~ ^rock-drill-stage-[a-z0-9]{5}$ && -n $uid && $(kube get ns "$stage" -o 'jsonpath={.metadata.uid}') == "$uid" ]] || fail "Cannot verify ownership of $stage"
    kube delete namespace "$stage" --wait=true --timeout=60s
  fi
  return "$result"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
if (( web )); then
  MARIADB_PASSWORD=$(openssl rand -hex 20)
  ROCK_D5_KEY=$(openssl rand -hex 32)
  export MARIADB_PASSWORD ROCK_D5_KEY
  database=$(docker run --rm -d --tmpfs /var/lib/mysql -p 127.0.0.1::3306 \
    --label rock.drill=d5-web -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=rock_d5 \
    -e MARIADB_USER=rock -e MARIADB_PASSWORD mariadb:11.4)
  for attempt in {1..45}; do
    if docker exec "$database" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; then break; fi
    sleep 1
  done
  docker exec "$database" healthcheck.sh --connect --innodb_initialized
  port=$(docker port "$database" 3306/tcp)
  [[ $port =~ ^127\.0\.0\.1:[0-9]+$ ]] || fail 'Expected a disposable loopback database'
  docker run --rm --network "container:$database" -v "$root/backend/controlplane/migrations:/migrations:ro" \
    migrate/migrate:v4.18.3 -path /migrations -database "mysql://rock:${MARIADB_PASSWORD}@tcp(127.0.0.1:3306)/rock_d5?multiStatements=true" up
  export ROCK_D5_DSN="rock:${MARIADB_PASSWORD}@tcp($port)/rock_d5?parseTime=true&loc=UTC"
  unset MARIADB_PASSWORD
fi
created=$(jq -e '.[] | select(.kind=="Namespace") | del(.metadata.name) | .metadata.generateName="rock-drill-stage-"' <<<"$access" | kube create -f - -o json)
stage=$(jq -er '.metadata.name' <<<"$created")
uid=$(jq -er '.metadata.uid' <<<"$created")
jq --arg stage "$stage" --arg uid "$uid" '
  {apiVersion:"v1",kind:"List",items:[.[] | select(.kind!="Namespace") |
    walk(if .=="rock-dev-system" or .=="rock-dev-delivery" or .=="rock-local-k3s-delivery-namespace-read" then $stage else . end) |
    if .kind=="ClusterRole" or .kind=="ClusterRoleBinding" then
      .metadata.ownerReferences=[{apiVersion:"v1",kind:"Namespace",name:$stage,uid:$uid}]
    elif .metadata.namespace!=$stage then error("unexpected resource scope") else . end]}
' <<<"$access" | kube create -f -

token() { kube -n "$1" create token "$2" --duration=30m > "$tmp/$3.token"; }
token rock-dev-ci rock-ci-client argo
for role in writer reader; do
  token rock-dev-system "delivery-$role" "test-$role"
  token "$stage" "delivery-$role" "stage-$role"
done
export ROCK_LOCAL_ARGO_TOKEN_FILE="$tmp/argo.token" SSL_CERT_FILE="$ROCK_LOCAL_REGISTRY_CA_FILE"
export ROCK_K3S_ARTIFACT_SMOKE=1 ROCK_K3S_DIRECT_SMOKE=1 ROCK_K3S_JOINT_KUBECONFIG="$config"
export ROCK_K3S_DELIVERY_WRITER_TOKEN_FILE="$tmp/test-writer.token" ROCK_K3S_DELIVERY_READER_TOKEN_FILE="$tmp/test-reader.token"
export ROCK_K3S_STAGING_NAMESPACE="$stage" ROCK_K3S_STAGING_UID="$uid"
export ROCK_K3S_STAGING_WRITER_TOKEN_FILE="$tmp/stage-writer.token" ROCK_K3S_STAGING_READER_TOKEN_FILE="$tmp/stage-reader.token"
go -C "$root/backend" test -v -count=1 -timeout 15m -run '^TestK3sArtifactDelivery$' ./internal/controlplane/persistence

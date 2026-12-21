#!/usr/bin/env bash
# Install a packaged Rock release on the local development K3s only.
set -Eeuo pipefail
chart=${1:?usage: drill-helm.sh path/to/rock-version.tgz}
helm=${HELM:-helm}
config=${KUBECONFIG:-$HOME/.kube/config}
registry=localhost:15002/rock-dev
api=${ROCK_HELM_DIGEST:?set ROCK_HELM_DIGEST to the local helm-rock manifest digest}
nginx=${ROCK_NGINX_DIGEST:?set ROCK_NGINX_DIGEST to the local helm-nginx manifest digest}
for digest in "$api" "$nginx"; do [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]; done
kube() { kubectl --kubeconfig="$config" --request-timeout=30s "$@"; }
[[ $(kube config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://127.0.0.1:6443 ]]
[[ $(kube get ns rock-dev-ci -o jsonpath='{.metadata.labels.rock\.dev/purpose}') == local-k3s-development ]]
"$helm" show chart "$chart" | grep -q '^name: rock$'
created=$(kube create -f - -o json <<'YAML'
apiVersion: v1
kind: Namespace
metadata:
  generateName: rock-helm-drill-
  labels: {rock.dev/purpose: local-helm-drill}
YAML
)
ns=$(jq -r .metadata.name <<<"$created")
uid=$(jq -r .metadata.uid <<<"$created")
k() { kube -n "$ns" "$@"; }
cleanup() {
  if [[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]; then
    kube delete namespace "$ns" --wait=true --timeout=60s
  fi
}
trap cleanup EXIT
diagnose() {
  trap - ERR
  k get pods,jobs || true
  k logs -l 'job-name in (rock-migrate,rock-bootstrap)' --tail=8 --prefix 2>&1 |
    sed -E 's/[0-9a-f]{40}/[redacted]/g' || true
}
trap diagnose ERR
echo "Isolated Helm drill: $ns"
k create -f - <<'YAML'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: same-namespace-only}
spec:
  podSelector: {}
  policyTypes: [Ingress]
  ingress:
    - from: [{podSelector: {}}]
YAML

# Pass all secrets via stdin, never as Helm values or command arguments.
password=$(openssl rand -hex 20)
printf '%s\n' "$(openssl rand -hex 20)" "$(openssl rand -hex 20)" "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" "$password" |
  jq -Rn 'input as $db | input as $root | input as $key | input as $idem | input as $admin |
    def secret($name;$fields): {apiVersion:"v1",kind:"Secret",metadata:{name:$name},stringData:$fields};
    {apiVersion:"v1",kind:"List",items:[
      secret("db";{MARIADB_PASSWORD:$db,MARIADB_ROOT_PASSWORD:$root}),
      secret("rock-config";{"database-dsn":"rock:\($db)@tcp(db:3306)/rock?parseTime=true&loc=UTC",
        "migration-url":"mysql://rock:\($db)@tcp(db:3306)/rock?multiStatements=true",
        "credential-keyring.json":({active_key_id:"v1",keys:{v1:$key},idempotency_key:$idem}|tojson)}),
      secret("rock-bootstrap";{"admin-password.txt":$admin,"bootstrap.json":({
        user:{id:"11111111-1111-4111-8111-111111111111",email:"admin@example.com",display_name:"Admin"},
        team:{id:"22222222-2222-4222-8222-222222222222",slug:"platform-team",name:"Platform"},
        platform_admin:true,grant_reference:"helm-drill"}|tojson)})]}' | k create -f -
k create deployment db --image="$registry/helm-mariadb:11.4" --dry-run=client -o json |
  jq '.spec.template.spec.automountServiceAccountToken=false |
      .spec.template.spec.containers[0] += {envFrom:[{secretRef:{name:"db"}}],
        env:[{name:"MARIADB_DATABASE",value:"rock"},{name:"MARIADB_USER",value:"rock"}],
        readinessProbe:{exec:{command:["sh","-c","MYSQL_PWD=\"$MARIADB_PASSWORD\" mariadb --protocol=tcp -h 127.0.0.1 -u rock rock -e \"SELECT 1\""]},periodSeconds:3}}' | k create -f -
k expose deployment db --port 3306
k rollout status deployment/db --timeout=120s
k wait --for=jsonpath='{.endpoints[0].conditions.ready}'=true endpointslices -l kubernetes.io/service-name=db --timeout=30s
h() { "$helm" --kubeconfig="$config" -n "$ns" "$@"; }
values=(--set-string "image.repository=$registry/helm-rock,image.digest=$api"
  --set-string "nginx.image.registry=localhost:15002,nginx.image.repository=rock-dev/helm-nginx,nginx.image.digest=$nginx"
  --set global.security.allowInsecureImages=true --wait --timeout 3m)
check() {
  local endpoint
  endpoint="http://$(k get svc rock-nginx -o jsonpath='{.spec.clusterIP}')"
  curl -fsS --noproxy '*' --max-time 10 "$endpoint/readyz" | jq -e '.data.status == "ready"'
  printf '%s' "$password" | jq -Rs '{email:"admin@example.com",password:.}' |
    curl -fsS --noproxy '*' --max-time 10 -H 'Origin: http://127.0.0.1:8090' -H 'X-Rock-CSRF: 1' \
      -H 'Content-Type: application/json' --data-binary @- "$endpoint/v1/auth/login" |
    jq -e '.data.session_id | length > 0'
  [[ $(k exec deployment/db -- sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -u rock rock -e "SELECT version FROM schema_migrations WHERE dirty=0"') == 52 ]]
}
h install rock "$chart" "${values[@]}" --set bootstrap.enabled=true
k delete secret rock-bootstrap
check
h upgrade rock "$chart" "${values[@]}" --set runtimeObserver=true
check
h rollback rock 1 --wait --timeout 3m
check
h history rock
h uninstall rock --wait
echo 'PASS: clean install, schema 52, NGINX login, upgrade without bootstrap, rollback and uninstall'

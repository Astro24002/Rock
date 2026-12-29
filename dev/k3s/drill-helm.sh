#!/usr/bin/env bash
# Install a packaged Rock release on the local development K3s only.
set -Eeuo pipefail
chart=${1:?usage: drill-helm.sh path/to/rock-version.tgz [upgrade-chart.tgz]}
upgrade=${2:-}
helm=${HELM:-helm}
config=${KUBECONFIG:-$HOME/.kube/config}
registry=localhost:15002/rock-dev
tls=${ROCK_DRILL_TLS:-0}
fault=${ROCK_DRILL_FAULT:-0}
headlamp=${ROCK_DRILL_HEADLAMP:-0}
resources=${ROCK_DRILL_RESOURCES:-0}
manual=${ROCK_DRILL_FIRST_LOGIN:-0}
platformOnly=${ROCK_DRILL_PLATFORM_ONLY:-0}
if [[ $platformOnly == 1 ]]; then
  [[ $manual == 0 && -z $upgrade && $headlamp == 0 && $tls == 0 && ${ROCK_DRILL_PRIVATE_HTTP:-0} == 0 ]]
fi
[[ $manual == 0 || $manual == 1 ]]
bootstrap=true
export ROCK_DRILL_FIXTURE=0
bundled=${ROCK_DRILL_MARIADB_DIGEST:-}
oldDb=${ROCK_DRILL_MARIADB_13_DIGEST:-}
oldServer=${ROCK_DRILL_030_DIGEST:-}
r5Base=${ROCK_DRILL_040_DIGEST:-}
schemaBase=
chart_schema() {
  local metadata version number
  metadata=$("$helm" show chart "$1") || return 1
  grep -Fxq 'name: rock' <<<"$metadata" || return 1
  version=$(awk '/^version:/ {print $2}' <<<"$metadata")
  number=$(awk '$1=="rock.dev/database-schema:" {gsub(/"/, "", $2); print $2}' <<<"$metadata")
  if [[ $version == 0.6.0-dev.3 || $version == 0.6.0-rc.1 ]]; then
    [[ $number == 72 ]] && grep -Fxq "appVersion: $version" <<<"$metadata" || return 1
  elif [[ $version == 0.6.0-dev.2 ]]; then
    [[ $number == 71 ]] && grep -Fxq "appVersion: $version" <<<"$metadata" || return 1
  elif [[ $version == 0.6.0-dev.1 ]]; then
    [[ $number == 69 ]] && grep -Fxq "appVersion: $version" <<<"$metadata" || return 1
  elif [[ $version == 0.5.* ]]; then
    [[ $version =~ ^0\.5\.[0-9]+(-(dev|rc)\.[1-9][0-9]*)?$ ]] || return 1
    grep -Fxq "appVersion: $version" <<<"$metadata" || return 1
    if [[ $version =~ ^0\.5\.0-(dev|rc)\.[12]$ ]]; then
      [[ $number == 64 ]] || return 1
    elif [[ $version == 0.5.0-dev.4 ]]; then
      [[ $number == 66 ]] || return 1
    elif [[ $version == 0.5.0-dev.5 ]]; then
      [[ $number == 67 ]] || return 1
    elif [[ $version == 0.5.0-dev.6 ]]; then
      [[ $number == 68 ]] || return 1
    elif [[ $version == 0.5.0-dev.7 || $version == 0.5.0-rc.3 || $version == 0.5.0-rc.4 || $version == 0.5.0 ]]; then
      [[ $number == 69 ]] || return 1
    else
      [[ $number == 65 ]] || return 1
    fi
  else
    [[ $version =~ ^0\.[1-4]\. && ${number:-52} =~ ^5[2-8]$ ]] || return 1
  fi
  printf '%s\n' "${number:-52}"
}
# Validate both packages before touching the cluster. Never enter the generic
# upgrade/rollback path with a different R5 image on the same database.
schema=$(chart_schema "$chart")
for baseline in 64 65 66 67 68 69; do
  digestVar=ROCK_DRILL_${baseline}_DIGEST
  if [[ -n ${!digestVar:-} ]]; then
    [[ $schema == "$baseline" ]] || { echo "$digestVar does not match baseline schema $schema" >&2; exit 1; }
    schemaBase=${!digestVar}
  fi
done
targetSchema=$schema
if [[ -n $upgrade ]]; then
  targetSchema=$(chart_schema "$upgrade")
  ((targetSchema >= schema)) || { echo 'Refusing schema downgrade' >&2; exit 1; }
  if ((targetSchema >= 64)); then
    [[ -n $r5Base || -n $schemaBase ]] || { echo 'R5 upgrade requires a dedicated baseline digest' >&2; exit 1; }
  fi
fi
if [[ -n $schemaBase ]]; then
  [[ $schemaBase =~ ^sha256:[0-9a-f]{64}$ && $schemaBase != "${ROCK_SERVER_DIGEST:-}" ]]
  ((targetSchema > schema))
  [[ -z $r5Base && -z $oldServer && -z $oldDb ]]
  [[ $manual == 0 && $headlamp == 0 && $resources == 0 && $fault == 0 ]]
fi
if [[ -n $r5Base ]]; then
  [[ $r5Base =~ ^sha256:[0-9a-f]{64}$ && -n $upgrade && -z $oldServer && -z $oldDb && $manual == 0 && $headlamp == 0 && $resources == 0 ]]
  "$helm" show chart "$chart" | grep -Fxq 'version: 0.4.0'
  [[ $schema == 58 && $targetSchema =~ ^6[4-9]$ && $r5Base != "${ROCK_SERVER_DIGEST:-}" ]]
fi
if [[ -n $oldDb ]]; then
  [[ -z $oldServer && ${ROCK_DRILL_031_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
  oldServer=$ROCK_DRILL_031_DIGEST
  "$helm" show chart "$chart" | grep -q '^version: 0.3.1$'
elif [[ -n $oldServer ]]; then
  [[ $oldServer =~ ^sha256:[0-9a-f]{64}$ && -n $upgrade && $headlamp == 0 && $fault == 0 ]]
  "$helm" show chart "$chart" | grep -Fxq 'version: 0.3.0'
fi
if [[ -n $bundled || -n $oldDb ]]; then
  [[ $bundled =~ ^sha256:[0-9a-f]{64}$ && $headlamp == 0 && $fault == 0 && -z ${ROCK_DRILL_030_DIGEST:-} ]]
  if [[ -n $oldDb ]]; then
    [[ $oldDb =~ ^sha256:[0-9a-f]{64}$ && -n $upgrade ]]
  else
    [[ -z $upgrade || -n $r5Base || -n $schemaBase ]]
  fi
fi
# Resources: candidate alone, v0.3.0 with a real trial reader, or v0.3.2-rc.2.
if [[ $resources == 1 ]]; then
  [[ -z $bundled && $headlamp == 0 && $fault == 0 && $tls == 0 && ${ROCK_DRILL_PRIVATE_HTTP:-0} == 0 ]]
  [[ -n ${ROCK_PLAYWRIGHT_MODULE:-} && $# -le 2 ]]
  target=$("$helm" show chart "${upgrade:-$chart}")
  grep -Fxq 'name: rock' <<<"$target"
  grep -Eq '^version: 0\.4\.[0-9]+(-rc\.[1-9][0-9]*)?$' <<<"$target"
  grep -Eq '^  rock\.dev/database-schema: "?5[345678]"?$' <<<"$target"
  if [[ -n $oldServer ]]; then
    [[ ${ROCK_HEADLAMP_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
  elif [[ -n $upgrade ]]; then
    [[ ${ROCK_RC2_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
    "$helm" show chart "$chart" | grep -Fxq 'version: 0.3.2-rc.2'
  fi
fi
if [[ $headlamp == 1 ]]; then
  [[ $tls == 0 && $fault == 0 && -n ${ROCK_PLAYWRIGHT_MODULE:-} ]]
  [[ ${ROCK_HEADLAMP_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
  "$helm" show chart "${upgrade:-$chart}" | grep -Eq '^version: 0\.[34]\.[0-9]+(-rc\.[1-9][0-9]*)?$'
  if [[ -n $upgrade ]]; then
    "$helm" show chart "$chart" | grep -q '^version: 0.2.0$'
    [[ ${ROCK_R2_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
  fi
fi
certDir=
unset ROCK_DRILL_OPERATION ROCK_DRILL_SPKI ROCK_DRILL_NAMESPACE ROCK_DRILL_REVOKED ROCK_DRILL_OLD_UID
export ROCK_DRILL_ORIGIN=http://127.0.0.1:${ROCK_DRILL_PORT:-18097}
if [[ ${ROCK_DRILL_PRIVATE_HTTP:-0} == 1 ]]; then
  [[ $tls == 0 && $headlamp == 0 && -z $upgrade ]]
  # Synthetic browser address; check-web routes all traffic to the local port-forward.
  export ROCK_DRILL_ORIGIN=http://10.0.0.1:31887
fi
legacy=false
secret=rock-secret
if "$helm" show chart "$chart" | grep -q '^version: 0.1.0$'; then
  legacy=true
  secret=rock-config
  [[ ${ROCK_HELM_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ && ${ROCK_NGINX_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
fi
if ! $legacy || [[ -n $upgrade ]]; then
  [[ ${ROCK_SERVER_DIGEST:-} =~ ^sha256:[0-9a-f]{64}$ ]]
fi
initialDigest=${schemaBase:-${r5Base:-${oldServer:-${ROCK_SERVER_DIGEST:-}}}}
if [[ $tls == 1 ]]; then [[ $legacy == false && -n ${ROCK_PLAYWRIGHT_MODULE:-} ]]; fi
if [[ $fault == 1 ]]; then [[ $legacy == false || -n $upgrade ]]; fi
kube() { kubectl --kubeconfig="$config" --request-timeout=30s "$@"; }
[[ $(kube config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://127.0.0.1:6443 ]]
[[ $(kube get ns rock-dev -o jsonpath='{.metadata.labels.rock\.dev/purpose}') == local-rock-development ]]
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
h() { "$helm" --kubeconfig="$config" -n "$ns" "$@"; }
cleanup() {
  if [[ -n ${pf:-} ]]; then kill "$pf" || true; fi
  if [[ -n ${backup:-} ]]; then rm -f -- "$backup"; fi
  if [[ -n ${certDir:-} ]]; then rm -f "$certDir/tls.key" "$certDir/tls.crt"; rmdir "$certDir"; fi
  if [[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]; then
    if ((targetSchema >= 64)); then h uninstall rock --ignore-not-found --wait || true; fi
    kube delete namespace "$ns" --wait=true --timeout=60s
  fi
}
trap cleanup EXIT
diagnose() {
  trap - ERR
  echo "Drill failed at ${BASH_SOURCE[1]}:${BASH_LINENO[0]}" >&2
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
  podSelector:
    matchExpressions:
      - {key: app.kubernetes.io/component, operator: NotIn, values: [headlamp]}
      - {key: app.kubernetes.io/name, operator: NotIn, values: [mariadb]}
  policyTypes: [Ingress]
  ingress:
    - from: [{podSelector: {}}]
YAML

# Pass all secrets via stdin, never as Helm values or command arguments.
password=$(openssl rand -hex 20)
export ROCK_DRILL_LOGIN=admin@example.com ROCK_DRILL_TEAM=22222222-2222-4222-8222-222222222222
if "$helm" show values "$chart" | grep -A3 '^bootstrap:' | grep -q 'enabled: true'; then
  if [[ $manual == 0 ]]; then
    bootstrap=false
    export ROCK_DRILL_FIXTURE=1
  else
    [[ -t 0 ]] || { echo 'ROCK_DRILL_FIRST_LOGIN=1 requires a terminal' >&2; exit 1; }
    export ROCK_DRILL_LOGIN=admin
    read -rs -p 'Initial Rock password for the disposable installation: ' initial
    [[ -n $initial ]]
  fi
elif [[ $manual == 1 ]]; then
  echo 'First login requires a chart with a built-in administrator' >&2
  exit 1
fi
printf '%s\n' "$(openssl rand -hex 20)" "$(openssl rand -hex 20)" "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" "$password" |
  jq -Rn --arg config "$secret" --arg bundled "$bundled" --arg login "$ROCK_DRILL_LOGIN" 'input as $db | input as $root | input as $key | input as $idem | input as $admin |
    def secret($name;$fields): {apiVersion:"v1",kind:"Secret",metadata:{name:$name},stringData:$fields};
    {apiVersion:"v1",kind:"List",items:[
      (if $bundled!="" then secret("rock-mariadb-auth";{"mariadb-password":$db,"mariadb-root-password":$root})
       else secret("db";{MARIADB_PASSWORD:$db,MARIADB_ROOT_PASSWORD:$root}) end),
      secret($config;{"credential-keyring.json":({active_key_id:"v1",keys:{v1:$key},idempotency_key:$idem}|tojson)} +
        (if $bundled!="" then {} else {"database-dsn":"rock:\($db)@tcp(db:3306)/rock?parseTime=true&loc=UTC",
        "migration-url":"mysql://rock:\($db)@tcp(db:3306)/rock?multiStatements=true"} end)),
      (if $login=="admin" then empty else secret("rock-bootstrap";{"admin-password.txt":$admin,"bootstrap.json":({
        user:{id:"11111111-1111-4111-8111-111111111111",email:"admin@example.com",display_name:"Admin"},
        team:{id:"22222222-2222-4222-8222-222222222222",slug:"platform-team",name:"Platform"},
        platform_admin:true,grant_reference:"helm-drill"}|if env.ROCK_DRILL_PLATFORM_ONLY=="1" then del(.team) else . end|tojson)}) end)]}' | k create -f -
if [[ -z $bundled ]]; then
  k create deployment db --image="$registry/helm-mariadb:11.4" --dry-run=client -o json |
    jq '.spec.template.spec.automountServiceAccountToken=false |
        .spec.template.spec.containers[0] += {envFrom:[{secretRef:{name:"db"}}],
          env:[{name:"MARIADB_DATABASE",value:"rock"},{name:"MARIADB_USER",value:"rock"}],
          readinessProbe:{exec:{command:["sh","-c","MYSQL_PWD=\"$MARIADB_PASSWORD\" mariadb --protocol=tcp -h 127.0.0.1 -u rock rock -e \"SELECT 1\""]},periodSeconds:3}}' | k create -f -
  k expose deployment db --port 3306
  k rollout status deployment/db --timeout=120s
  k wait --for=jsonpath='{.endpoints[0].conditions.ready}'=true endpointslices -l kubernetes.io/service-name=db --timeout=30s
  sql() { k exec deployment/db -- sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -u rock rock -e "$1"' sh "$1"; }
else
  dbPod=rock-mariadb-0
  sql() { k exec "$dbPod" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -N -h 127.0.0.1 -u rock rock -e "$1"' sh "$1"; }
fi
secretVersion=$(k get secret "$secret" -o jsonpath='{.metadata.uid}:{.metadata.resourceVersion}')
values=(--set-string "publicOrigin=$ROCK_DRILL_ORIGIN" --wait --timeout 3m)
if [[ $resources == 1 ]]; then
  # The single-core test node also hosts Argo and two permanent releases.
  values+=(--set-string resources.requests.cpu=10m)
fi
if [[ $tls == 1 ]]; then
  host=$ns.test
  export ROCK_DRILL_ORIGIN=https://$host
  certDir=$(mktemp -d)
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$host" -addext "subjectAltName=DNS:$host" \
    -keyout "$certDir/tls.key" -out "$certDir/tls.crt" 2>/dev/null
  ROCK_DRILL_SPKI=$(openssl x509 -in "$certDir/tls.crt" -pubkey -noout | openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | openssl base64 -A)
  export ROCK_DRILL_SPKI
  k create secret tls drill-tls --cert="$certDir/tls.crt" --key="$certDir/tls.key"
  # Only a port-forward into Traefik originates on its loopback interface.
  k create -f - <<'YAML'
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata: {name: local-only}
spec:
  ipAllowList:
    sourceRange: ["127.0.0.1/32", "::1/128"]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: from-traefik}
spec:
  podSelector: {matchLabels: {app.kubernetes.io/component: server}}
  policyTypes: [Ingress]
  ingress:
    - ports: [{port: 8090}]
      from:
        - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: kube-system}}
          podSelector: {matchLabels: {app.kubernetes.io/name: traefik}}
YAML
  values=(--wait --timeout 3m --set-string "publicOrigin=$ROCK_DRILL_ORIGIN"
    --set "ingress.enabled=true,ingress.className=traefik,ingress.host=$host,ingress.tlsSecretName=drill-tls"
    --set-string "ingress.annotations.traefik\\.ingress\\.kubernetes\\.io/router\\.middlewares=${ns}-local-only@kubernetescrd"
    --set-string 'ingress.annotations.traefik\.ingress\.kubernetes\.io/router\.entrypoints=websecure')
fi
candidate=(--set-string "image.repository=$registry/rock-server,image.digest=${ROCK_SERVER_DIGEST:-}")
# The native resource drill grants and revokes its own restricted reader.
if [[ $resources == 1 ]]; then candidate+=(--set rbac.create=false); fi
if [[ ${ROCK_DRILL_NO_RBAC:-0} == 1 ]]; then
  [[ -z $upgrade && ${ROCK_DRILL_LIFECYCLE:-0} == 0 ]]
  candidate+=(--set rbac.create=false)
fi
if [[ -n $bundled ]]; then
  # The drill mirrors the pinned upstream image into the local, single-platform registry.
  candidate+=(--set-string "mariadb.image.registry=localhost:15002,mariadb.image.digest=$bundled" --set global.security.allowInsecureImages=true)
else
  candidate+=(--set mariadb.enabled=false)
fi
if [[ -n $schemaBase ]]; then
  install=("${candidate[@]}" --set-string "image.digest=$schemaBase")
elif [[ -n $oldDb ]]; then
  install=("${candidate[@]}" --set-string "mariadb.image.digest=$oldDb,image.digest=$oldServer")
elif [[ -n $oldServer ]]; then
  install=(--set-string "image.repository=$registry/rock-server,image.digest=$oldServer")
elif $legacy; then
  install=(--set-string "image.repository=$registry/helm-rock,image.digest=$ROCK_HELM_DIGEST"
    --set-string "nginx.image.registry=localhost:15002,nginx.image.repository=rock-dev/helm-nginx,nginx.image.digest=$ROCK_NGINX_DIGEST"
    --set global.security.allowInsecureImages=true)
else
  install=("${candidate[@]}")
fi
if [[ -n $r5Base ]]; then
  # The compatibility proxy only ever sees a nonfunctional test token.
  k create secret generic trial-headlamp --from-literal=token=fixture-not-a-real-token
  lampUID=$(k get secret trial-headlamp -o jsonpath='{.metadata.uid}')
  lampDigest=$(.local/k3s/tools/crane digest "$registry/headlamp:r3-047")
  install+=(--set-string "image.digest=$r5Base,headlamp.image.repository=$registry/headlamp,headlamp.image.digest=$lampDigest,headlamp.existingSecret=trial-headlamp" --set headlamp.trustedUsersOnly=true)
fi
seed_fixture() {
  # File bootstrap only accepts an empty identity store. Never target an existing release.
  [[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && $bootstrap == false ]]
  kube get ns "$ns" -o json | jq -e --arg uid "$uid" '.metadata | .uid==$uid and .labels["rock.dev/purpose"]=="local-helm-drill"' >/dev/null
  [[ $(sql 'SELECT COUNT(*) FROM login_accounts') == 0 ]]
  k get deployment rock-server -o json | jq -e --arg image "$registry/rock-server@$initialDigest" '
    .spec.template.spec as $pod | $pod.containers[] | select(.name=="server" and .image==$image) |
    [.env[] | select(.name=="ROCK_DB_PASSWORD" or .name=="ROCK_CONTROL_PLANE_DATABASE_DSN")] as $env |
    select($env[-1].valueFrom.secretKeyRef.name=="rock-secret" or
      ($env[0].valueFrom.secretKeyRef.name=="rock-mariadb-auth" and ($env[-1].value | contains("@tcp(rock-mariadb:3306)/rock?")))) |
    {image:$image,securityContext:.securityContext,env:$env} as $base |
    {apiVersion:"v1",kind:"Pod",metadata:{name:"drill-login",labels:{"app.kubernetes.io/name":"rock","app.kubernetes.io/instance":"rock"}},
     spec:{restartPolicy:"Never",activeDeadlineSeconds:60,automountServiceAccountToken:false,securityContext:$pod.securityContext,
       volumes:[{name:"fixture",secret:{secretName:"rock-bootstrap"}}],
       initContainers:[$base + {name:"wait-database",command:["/controlplane-bootstrap","-wait-database"]}],
       containers:[$base + {name:"seed",
         command:["/controlplane-bootstrap","-manifest","/fixture/bootstrap.json","-password-file","/fixture/admin-password.txt"],
         volumeMounts:[{name:"fixture",mountPath:"/fixture",readOnly:true}]}]}}' | k create -f -
  k wait --for=jsonpath='{.status.phase}'=Succeeded pod/drill-login --timeout=75s
  k delete pod drill-login --wait=true
  k delete secret rock-bootstrap
  if [[ $platformOnly == 1 ]]; then
    [[ $(sql 'SELECT COUNT(*) FROM teams') == 0 && $(sql 'SELECT COUNT(*) FROM team_memberships') == 0 ]]
    printf '%s' "$password" | node dev/k3s/check-platform-login.mjs "http://$(k get svc rock-server -o jsonpath='{.spec.clusterIP}'):80"
    ROCK_DRILL_TEAM=$(sql "SELECT id FROM teams WHERE slug='drill-business'")
    [[ $ROCK_DRILL_TEAM =~ ^[0-9a-f-]{36}$ ]]
  fi
  echo 'Login: disposable fixture ready, no interactive challenge required'
}
manual_login() {
  local ip
  ip=$(k get svc rock-server -o jsonpath='{.spec.clusterIP}')
  if [[ -n ${ROCK_PLAYWRIGHT_MODULE:-} && $tls == 0 ]]; then
    kubectl --kubeconfig="$config" -n "$ns" port-forward --address 127.0.0.1 svc/rock-server "${ROCK_DRILL_PORT:-18097}:80" >/dev/null &
    pf=$!
    sleep 2
    kill -0 "$pf"
  fi
  printf '%s\n%s' "$initial" "$password" | node dev/k3s/check-first-login.mjs "http://$ip:80"
  unset initial
  if [[ -n ${pf:-} ]]; then kill "$pf"; wait "$pf" || true; unset pf; fi
  ROCK_DRILL_TEAM=$(sql "SELECT id FROM teams WHERE slug IN ('default','drill-business','platform-management') ORDER BY slug LIMIT 1")
  [[ $ROCK_DRILL_TEAM =~ ^[0-9a-f-]{36}$ ]]
}
first_login() {
  if [[ $ROCK_DRILL_FIXTURE == 1 ]]; then seed_fixture
  elif [[ $ROCK_DRILL_LOGIN == admin ]]; then manual_login
  else k delete secret rock-bootstrap; return; fi
  [[ -z $(k get secret rock-bootstrap --ignore-not-found -o name) ]]
  k get pods -l app.kubernetes.io/component=server -o json | jq -e '
    .items[0].spec | .serviceAccountName=="rock-server" and
    any(.volumes[]; .name=="kubernetes-api" and .projected.sources[0].serviceAccountToken.path=="token") and
    any(.containers[0].volumeMounts[]; .mountPath=="/var/run/secrets/kubernetes.io/serviceaccount" and .readOnly)' >/dev/null
}
use_chart_schema() {
  if [[ -n $upgrade && $1 == "$upgrade" ]]; then schema=$targetSchema; fi
}
check_replay() {
  [[ $(sql 'SELECT version FROM schema_migrations WHERE dirty=0') == "$schema" ]]
  if ((schema >= 65)); then
    # Match column order, not generated index names. A residual unique UID or
    # namespace alone would still prevent independent grants to two teams.
    [[ $(sql "SELECT IF(index_name='PRIMARY','PK','UNIQUE'), GROUP_CONCAT(column_name ORDER BY seq_in_index)
      FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='namespace_grants'
      AND non_unique=0 GROUP BY index_name ORDER BY 1,2") == $'PK\tnamespace,team_id\nUNIQUE\tenvironment_id\nUNIQUE\trevision\nUNIQUE\tuid,team_id' ]]
  fi
  if ((schema >= 66)); then
    [[ $(sql "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE()
      AND table_type='BASE TABLE' AND table_name IN ('platform_registries','platform_registry_grants','platform_image_copies')") == 3 ]]
  fi
  local operation app
  operation=$(sql "SELECT id FROM operations WHERE type='team.create' AND status='succeeded' AND idempotency_key='helm-drill-replay'")
  [[ $operation =~ ^[0-9a-f-]{36}$ && $operation == "${ROCK_DRILL_OPERATION:-$operation}" ]]
  export ROCK_DRILL_OPERATION=$operation
  [[ $(sql "SELECT COUNT(*) FROM teams WHERE slug='drill-replay'") == 1 ]]
  [[ $(sql "SELECT COUNT(*) FROM outbox_messages WHERE operation_id='$operation'") == 1 ]]
  if [[ $headlamp == 1 || $resources == 1 ]]; then
    app=$(sql "SELECT id FROM applications WHERE slug='drill' AND version=1")
    [[ $app =~ ^[0-9a-f-]{36}$ && $app == "${previousApp:-$app}" ]]
    previousApp=$app
  fi
  echo "Replay: schema $schema, operation $operation, one team and one outbox event"
}
check() {
  local service=$1 port=$2 mode=$3 expected=${4:-${ROCK_SERVER_DIGEST:-}}
  local release=${service%-*}
  [[ $(k get secret "$secret" -o jsonpath='{.metadata.uid}:{.metadata.resourceVersion}') == "$secretVersion" ]]
  if [[ $mode == server ]]; then
    if [[ -n $r5Base && $schema == 58 ]]; then
      k rollout status deployment/rock-headlamp --timeout=60s
    else
      [[ $(k get deploy -l "app.kubernetes.io/instance=$release" -o name) == deployment.apps/"$service" ]]
    fi
    [[ -z $(k get svc rock-nginx --ignore-not-found -o name) ]]
    k rollout status "deployment/$service" --timeout=60s
    k get pods -l "app.kubernetes.io/instance=$release,app.kubernetes.io/name=rock,app.kubernetes.io/component!=headlamp" -o json | jq -e --arg image "$registry/rock-server@$expected" '
      (.items | length) == 1 and (.items[0] | [.spec.containers[].image] == [$image] and
      (.status.containerStatuses[0] | .ready and .restartCount == 0))' >/dev/null
  fi
  if [[ $mode == server && -n ${ROCK_PLAYWRIGHT_MODULE:-} ]]; then
    local forwardNS=$ns forwardService=$service forwardPort=$port localPort=${ROCK_DRILL_PORT:-18097}
    if [[ $tls == 1 ]]; then
      forwardNS=kube-system forwardService=traefik forwardPort=443
    fi
    kubectl --kubeconfig="$config" -n "$forwardNS" port-forward --address 127.0.0.1 "svc/$forwardService" "$localPort:$forwardPort" >/dev/null &
    pf=$!
    sleep 2
    kill -0 "$pf"
    if [[ $tls == 1 ]]; then
      local edgeIP
      edgeIP=$(kube -n kube-system get svc traefik -o jsonpath='{.spec.clusterIP}')
      local probe=(curl --noproxy '*' --max-time 5 --cacert "$certDir/tls.crt" -sS -o /dev/null -w '%{http_code}' "$ROCK_DRILL_ORIGIN/readyz")
      [[ $("${probe[@]}" --connect-to "$host:443:127.0.0.1:$localPort" --retry 4 --retry-all-errors --fail) == 200 ]]
      [[ $("${probe[@]}" --resolve "$host:443:$edgeIP") == 403 ]]
      echo 'TLS: hostname and certificate verified, loopback 200, direct ingress 403'
    fi
  fi
  local -x ROCK_DRILL_SCHEMA=$schema
  if [[ $schema != "$targetSchema" ]]; then local -x ROCK_DRILL_COMPARE_WEB=0; fi
  if [[ $schema =~ ^(6[4-9]|7[12])$ && $schema == "$targetSchema" && ${ROCK_DRILL_LIFECYCLE:-0} == 1 && -z ${lifecycleDone:-} ]]; then
    [[ $ROCK_DRILL_FIXTURE == 1 && $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ ]]
    printf '%s' "$password" | KUBECONFIG="$config" node dev/k3s/check-lifecycle.mjs "$ns" "$uid"
    lifecycleDone=1
  fi
  printf '%s' "$password" | node dev/k3s/check-web.mjs "http://$(k get svc "$service" -o jsonpath='{.spec.clusterIP}'):$port" "$mode"
  if [[ -n ${pf:-} ]]; then kill "$pf"; wait "$pf" || true; unset pf; fi
  check_replay
}
if [[ $headlamp == 1 || $resources == 1 ]]; then
  source dev/k3s/drill-fixture.sh
fi
if [[ $headlamp == 1 ]]; then
  source dev/k3s/drill-headlamp.sh
  exit 0
fi
if [[ $resources == 1 ]]; then
  source dev/k3s/drill-resources.sh
  exit 0
fi
h install rock "$chart" "${values[@]}" "${install[@]}" --set bootstrap.enabled="$bootstrap"
first_login
if $legacy; then
  original=(rock-nginx 80 legacy-proxy)
  check rock-api 8090 legacy-direct
else
  original=(rock-server 80 server "$initialDigest")
fi
check "${original[@]}"
if [[ -n $r5Base ]]; then
  source dev/k3s/drill-r5-upgrade.sh
  exit 0
fi
if [[ -n $schemaBase ]]; then
  # External migrations run in a pre-upgrade hook, before Recreate stops the old Pod.
  k scale deployment/rock-server --replicas=0
  k wait --for=delete pod -l app.kubernetes.io/component=server --timeout=90s
  check_replay
  baselineSchema=$schema
  use_chart_schema "$upgrade"
  h upgrade rock "$upgrade" --reset-values "${values[@]}" "${candidate[@]}" --set bootstrap.enabled=false
  [[ $(k get deployment rock-server -o jsonpath='{.spec.template.spec.containers[0].image}') == "$registry/rock-server@$ROCK_SERVER_DIGEST" ]]
  k scale deployment/rock-server --replicas=1
  check rock-server 80 server
  echo "PASS: schema $baselineSchema -> $schema, grant indexes and replay; no rollback to the old binary"
  exit 0
fi
if [[ -n $bundled ]]; then
  actual=$(sql 'SELECT VERSION()')
  expected=$(k get sts rock-mariadb -o jsonpath='{.metadata.labels.app\.kubernetes\.io/version}')
  echo "MariaDB: $actual, chart appVersion: $expected"
  [[ $actual == "$expected"-* ]]
  pvc=$(k get pvc data-rock-mariadb-0 -o jsonpath='{.metadata.uid}')
  [[ -n $pvc ]]
  if [[ -n $oldDb ]]; then
    use_chart_schema "$upgrade"
    source dev/k3s/drill-mariadb-restore.sh
    exit 0
  fi
  if out=$(h upgrade rock "$chart" --reset-values --dry-run=server --set mariadb.enabled=false 2>&1); then exit 1; fi
  [[ $out == *'database mode change blocked'* ]]
  k delete pod rock-mariadb-0 --wait=true
  k rollout status statefulset/rock-mariadb --timeout=150s
  k rollout restart deployment/rock-server
  k rollout status deployment/rock-server --timeout=150s
  check "${original[@]}"
fi
if [[ -n $oldServer ]]; then
  args=(upgrade rock "$upgrade" --reset-values "${values[@]}")
  if out=$(h "${args[@]}" --dry-run=server 2>&1); then exit 1; fi
  if [[ $out != *'keep mariadb.enabled=false'* ]]; then
    printf 'Unexpected preflight failure: %.500s\n' "$out" >&2
    exit 1
  fi
  args+=("${candidate[@]}")
  h "${args[@]}"
  [[ -z $(k get statefulset -o name) ]]
  current=(rock-server 80 server)
elif [[ -n $upgrade ]]; then
  $legacy
  args=(upgrade rock "$upgrade" --reset-values "${values[@]}" "${candidate[@]}")
  if out=$(h "${args[@]}" --dry-run=server 2>&1); then exit 1; fi
  [[ $out == *'verify compatibility.legacyApi'* ]]
  args+=(--set compatibility.legacyApi=true,service.port=8090)
  if out=$(h "${args[@]}" --dry-run=server 2>&1); then exit 1; fi
  [[ $out == *'existingSecret to match'* ]]
  uidBefore=$(k get deployment rock-api -o jsonpath='{.metadata.uid}')
  args+=(--set-string existingSecret=rock-config)
  h "${args[@]}"
  [[ $(k get deployment rock-api -o jsonpath='{.metadata.uid}') == "$uidBefore" ]]
  current=(rock-api 8090 server)
else
  args=(upgrade rock "$chart" "${values[@]}" "${install[@]}" --set runtimeObserver=true)
  h "${args[@]}"
  current=("${original[@]}")
fi
if [[ -n $upgrade ]]; then use_chart_schema "$upgrade"; fi
check "${current[@]}"
if [[ $fault == 1 ]]; then
  # Force a real mount failure after removing the previous Recreate pod.
  echo 'Injecting missing ConfigMap; expecting Helm timeout and automatic rollback'
  if h "${args[@]}" --set migrations.enabled=false,verificationPolicyConfigMap=rock-drill-missing --atomic --timeout 40s; then
    echo 'Unexpectedly accepted a missing verification ConfigMap' >&2
    exit 1
  fi
  h history rock
  k get events --field-selector reason=FailedMount -o json | jq -e 'any(.items[]; .message | contains("rock-drill-missing"))' >/dev/null
  h history rock -o json | jq -e '.[-2].status == "failed" and .[-1].status == "deployed" and .[-1].description == "Rollback to 2"' >/dev/null
  check "${current[@]}"
  echo 'PASS: failed mount, automatic rollback to revision 2 and recovery'
fi
h rollback rock 1 --wait --timeout 3m
check "${original[@]}"
h history rock
h uninstall rock --wait
if [[ -n $bundled ]]; then
  [[ $(k get pvc data-rock-mariadb-0 -o jsonpath='{.metadata.uid}') == "$pvc" ]]
  echo 'PASS: MariaDB persisted across Pod replacement, upgrade, rollback and Helm uninstall'
fi
echo "PASS: clean install, schema $schema, login, upgrade without bootstrap, rollback and uninstall"

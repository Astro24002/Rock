#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
tools=.local/k3s/tools
dir=dev/k3s/environments
registry=localhost:15002/rock-dev
k() { kubectl -n rock-local-cd "$@"; }
runner_hash=$(sha256sum "$dir/deploy.py" | cut -d' ' -f1)
usage() {
  echo 'usage: run.sh test | rc | staging' >&2
  exit 2
}
reject() { echo "R5 preflight: $*" >&2; exit 1; }
case ${1:-} in
  setup) [[ $# == 1 || ( $# == 2 && $2 == staging-r5 ) ]] || usage ;;
  rc) [[ $# == 1 ]] || usage ;;
  test|staging)
    if [[ $# == 1 && $1 == staging ]]; then
      set -- rc
    elif [[ $# == 1 ]]; then
      set -- dev-check
    else
      [[ $# == 4 && $2 == --approve-r5 && -n $3 && -n $4 ]] || usage
    fi ;;
  *) usage ;;
esac

# Only the local operator can inspect cluster bindings and the bundled DB.
# Do not grant either capability to the Argo runner or put the backup in a Pod.
preflight() {
  local ns=$1 approval=$2 backup=$3 rows rev counts pvcs candidate
  [[ $(kubectl get ns "$ns" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-release-checks ]] ||
    reject "unexpected namespace $ns"
  rows=$("$tools/helm" -n "$ns" list --all --filter '^rock$' -o json)
  rev=$(jq -er 'if .==[] then "fresh" elif length==1 then .[0].revision|tostring else error("ambiguous release") end' <<<"$rows")
  [[ $rev == fresh || $rev =~ ^[1-9][0-9]*$ ]] || reject 'invalid Helm revision'
  if [[ $ns == rock-test ]]; then
    candidate=$("$tools/helm" show chart charts/rock | awk '/^version:/ {print $2}')
    [[ -n $candidate ]] || reject 'missing local chart version'
    if [[ -n $approval ]]; then
      [[ $approval == "$ns:$rev:$candidate:"* ]] || reject "expected approval for $ns:$rev:$candidate"
    elif [[ $rev != fresh && ( $candidate == 0.5.* || $candidate == 0.6.0-dev.[12] ) ]]; then
      jq -e '.[0] | .status=="deployed" and (.app_version|startswith("0.5.") or .=="0.6.0-dev.1" or .=="0.6.0-dev.2" or .=="0.6.0-dev.3")' <<<"$rows" >/dev/null ||
        reject "review existing release first; R5 approval required for $ns:$rev:$candidate"
    fi
  fi
  if [[ $rev == fresh ]]; then
    [[ -z $approval ]] || reject 'approval cannot be used for a fresh install'
    pvcs=$(kubectl -n "$ns" get pvc -o name)
    [[ -z $pvcs ]] || reject 'retained PVC without release; inspect manually'
    preflight_value="$ns:fresh"
  elif [[ -n $approval ]]; then
    [[ $approval =~ ^$ns:$rev:0\.5\.[0-9]+(-(dev|rc)\.[1-9][0-9]*)?:[a-f0-9]{64}$ ]] ||
      reject "expected approval for $ns revision $rev and the exact R5 version"
    jq -e '.[0] | .status=="deployed" and (.app_version|startswith("0.4."))' <<<"$rows" >/dev/null ||
      reject 'not a deployed 0.4.x release'
    [[ -f $backup && -s $backup && $(sha256sum < "$backup" | cut -d' ' -f1) == "${approval##*:}" ]] ||
      reject 'missing, empty or mismatched backup'
    counts=$(kubectl -n "$ns" exec rock-mariadb-0 -c mariadb -- sh -c '
      MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -NB -h 127.0.0.1 -u rock rock -e "$1"' sh "
      SELECT version, dirty, (SELECT COUNT(*) FROM namespace_grants),
             (SELECT COUNT(*) FROM team_delivery_environments),
             (SELECT COUNT(*) FROM team_deployment_targets),
             (SELECT COUNT(*) FROM teams WHERE platform_marker=1 AND status<>'disabled'),
             (SELECT COUNT(*) FROM namespace_policy_imports WHERE id=1 AND completed=1)
      FROM schema_migrations")
    [[ $counts == $'58\t0\t0\t0\t0\t0\t1' ]] ||
      reject 'need clean schema 58, completed import/team review and no legacy grants, environments or targets'
    preflight_value=$approval
  elif ! jq -e '.[0].app_version|startswith("0.5.") or .=="0.6.0-dev.1" or .=="0.6.0-dev.2" or .=="0.6.0-dev.3"' <<<"$rows" >/dev/null; then
    # Older staging RCs still use the historical deployment path. The runner
    # checks the selected public chart before allowing a schema transition.
    return 0
  fi
  kubectl get clusterrolebindings,rolebindings -A -o json | jq -e --arg ns "$ns" '
    all(.items[]; (.metadata.namespace // "") as $binding_ns |
      (.metadata.name != ($ns+"-server-cluster-admin")) and
      ((.roleRef.kind != "ClusterRole" or .roleRef.name != "cluster-admin") or
       all(.subjects[]?;
         if .kind=="ServiceAccount" then (.namespace // $binding_ns)!=$ns or .name!="rock-server"
         elif .kind=="User" then .name!=("system:serviceaccount:"+$ns+":rock-server")
         elif .kind=="Group" then .name!="system:authenticated" and .name!="system:serviceaccounts"
                                   and .name!=("system:serviceaccounts:"+$ns)
         else false end)))' >/dev/null || reject "cannot rule out legacy cluster-admin bindings for $ns"
}

[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') =~ ^https://(localhost|127\.0\.0\.1):6443$ ]]
if [[ $1 == dev-check || $1 == rc ]]; then
  # Only probe existing installations. Neither path installs or upgrades a release.
  service=rock-server ns=rock-dev image="$registry/rock-server" channel=dev
  if [[ $1 == rc ]]; then
    ns=rock-rc image=ghcr.io/astro24002/rock-server channel=rc
  fi
  kubectl -n "$ns" rollout status "deployment/$service" --timeout=90s
  version=$(kubectl -n "$ns" get deployment "$service" -o json | jq -er --arg image "$image" --arg channel "$channel" '
    select(.spec.replicas>0 and .status.readyReplicas==.spec.replicas) |
    select(any(.spec.template.spec.containers[];
      .name=="server" and (.image|startswith($image+"@sha256:")))) |
    .metadata.labels["app.kubernetes.io/version"] | select(contains("-"+$channel+"."))')
  ip=$(kubectl -n "$ns" get svc "$service" -o jsonpath='{.spec.clusterIP}')
  python3 -B -c '
from dev.k3s.environments.deploy import smoke
from ipaddress import IPv4Address
import sys
smoke(sys.argv[1], sys.argv[2], "http://" + str(IPv4Address(sys.argv[3])))
' "$ns" "$version" "$ip"
  if [[ $1 == rc ]]; then exit 0; fi
  "$tools/helm" lint charts/rock --strict
  HELM="$tools/helm" python3 -B dev/k3s/check-chart.py charts/rock
  make frontend-build
  go -C backend test -p 2 ./... -count=1
  node --test --test-concurrency=1 frontend/r5.test.cjs frontend/resources.test.cjs
  exit 0
fi
[[ ${ROCK_ENABLE_LOCAL_ARGO:-0} == 1 ]] || reject 'Local Argo acceptance is retired; use run.sh rc'
[[ $(kubectl get ns rock-local-cd -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-release-checks ]]
case ${1:-} in
  setup)
    scheduled=rock-staging-r5
    k get serviceaccount "$scheduled" -o name
    printf '%s  %s\n' c153fd9c1173f39aefe8e9aa9f00fd3daf6b40c8ea01e94a0d2f2c1787fc60e0 "$tools/helm" | sha256sum -c -
    tar -cf - -C "$dir" Dockerfile deploy.py -C "$PWD/$tools" helm crane |
      docker build --platform linux/amd64 --provenance=false -t "$registry/acceptance:local" -
    docker push "$registry/acceptance:local"
    runner="$registry/acceptance@$($tools/crane digest "$registry/acceptance:local")"
    k create --dry-run=client -f "$dir/workflow.yaml" -o json |
      jq --arg image "$runner" --arg hash "$runner_hash" --arg ns "$scheduled" '
        .spec.serviceAccountName=$ns | .spec.synchronization.mutexes[0].name=$ns |
        .spec.templates[0].container.env[0].value=$ns |
        .metadata.annotations["rock.dev/runner-sha256"]=$hash |
        .spec.templates[0].container.image=$image' | k apply -f -
    k apply -f "$dir/schedule.yaml"
    exit 0 ;;
esac

target=rock-$1
preflight_value=
template=$(k get workflowtemplate rock-staging -o json)
[[ $(jq -r '.metadata.annotations["rock.dev/runner-sha256"]' <<<"$template") == "$runner_hash" ]] ||
  reject 'runner outdated; review and run setup before submitting'
preflight "$target" "${3:-}" "${4:-}"
workflow=$(jq --arg ns "$target" --arg approval "$preflight_value" --arg now "$(date +%s)" '
  .kind="Workflow" | .metadata={generateName:($ns+"-")} |
  .spec.serviceAccountName=$ns | .spec.synchronization.mutexes[0].name=$ns |
  .spec.templates[0].container.env=[{name:"TARGET",value:$ns}] |
  if $approval!="" then .spec.templates[0].container.env+=[
    {name:"ROCK_R5_PREFLIGHT",value:$approval},{name:"ROCK_R5_CHECKED_AT",value:$now}] else . end
' <<<"$template")
case $1 in
  staging) name=$(k create -f - -o name <<<"$workflow") ;;
  test)
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    "$tools/helm" lint charts/rock --strict
    "$tools/helm" package charts/rock --destination "$tmp"
    image="$registry/rock-server:test-$(git rev-parse --short HEAD)"
    version=$("$tools/helm" show chart charts/rock | awk '$1=="appVersion:" {print $2}')
    [[ -n $version ]]
    docker build --platform linux/amd64 --provenance=false --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
      --build-arg "ROCK_VERSION=$version" --build-arg "ROCK_COMMIT=$(git rev-parse HEAD)" \
      --build-arg "ROCK_BUILT_AT=$(date -u +%FT%TZ)" \
      -f backend/Dockerfile.controlplane -t "$image" .
    docker push "$image"
    digest=$("$tools/crane" digest "$image")
    # The snapshot belongs to this Workflow only and is garbage-collected with it.
    chart=$(k create configmap rock-dev-chart --from-file=rock.tgz="$(find "$tmp" -name 'rock-*.tgz')" --dry-run=client -o json |
      jq 'del(.metadata.name) | .metadata.generateName="rock-dev-chart-" | .immutable=true' | k create -f - -o jsonpath='{.metadata.name}')
    name=$(jq --arg digest "$digest" --arg chart "$chart" '
        .spec.volumes=[{name:"chart",configMap:{name:$chart}}] |
        .spec.templates[0].container |= (.env+=[{name:"DEV_DIGEST",value:$digest}] |
          .volumeMounts=[{name:"chart",mountPath:"/candidate",readOnly:true}])' <<<"$workflow" | k create -f - -o name)
    ref=$(k get "$name" -o json | jq -c '{metadata:{ownerReferences:[{apiVersion,kind,name:.metadata.name,uid:.metadata.uid}]}}')
    k patch configmap "$chart" --type merge -p "$ref" ;;
esac
echo "$name"
for _ in {1..320}; do
  phase=$(k get "$name" -o jsonpath='{.status.phase}')
  case $phase in
    Succeeded|Failed|Error)
      k get "$name"
      k logs -l "workflows.argoproj.io/workflow=${name#*/}" -c main --tail=-1 || true
      [[ $phase == Succeeded ]]; exit ;;
  esac
  sleep 3
done
exit 1

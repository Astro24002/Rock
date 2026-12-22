#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
tools=.local/k3s/tools
dir=dev/k3s/environments
registry=localhost:15002/rock-dev
k() { kubectl -n rock-local-cd "$@"; }
[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') =~ ^https://(localhost|127\.0\.0\.1):6443$ ]]
[[ $(kubectl get ns rock-local-cd -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-release-checks ]]
case ${1:-} in
  setup)
    printf '%s  %s\n' c153fd9c1173f39aefe8e9aa9f00fd3daf6b40c8ea01e94a0d2f2c1787fc60e0 "$tools/helm" | sha256sum -c -
    tar -cf - -C "$dir" Dockerfile deploy.py -C "$PWD/$tools" helm crane |
      docker build --platform linux/amd64 --provenance=false -t "$registry/acceptance:local" -
    docker push "$registry/acceptance:local"
    runner="$registry/acceptance@$($tools/crane digest "$registry/acceptance:local")"
    k create --dry-run=client -f "$dir/workflow.yaml" -o json |
      jq --arg image "$runner" '.spec.templates[0].container.image=$image' | k apply -f -
    k apply -f "$dir/schedule.yaml"
    exit 0 ;;
  staging)
    name=$(k create -f - -o name <<'YAML'
apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata: {generateName: rock-staging-}
spec:
  workflowTemplateRef: {name: rock-staging}
YAML
    ) ;;
  test)
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    "$tools/helm" lint charts/rock --strict
    "$tools/helm" package charts/rock --destination "$tmp"
    image="$registry/rock-server:test-$(git rev-parse --short HEAD)"
    docker build --platform linux/amd64 --provenance=false --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
      -f backend/Dockerfile.controlplane -t "$image" .
    docker push "$image"
    digest=$("$tools/crane" digest "$image")
    # The snapshot belongs to this Workflow only and is garbage-collected with it.
    chart=$(k create configmap rock-dev-chart --from-file=rock.tgz="$(find "$tmp" -name 'rock-*.tgz')" --dry-run=client -o json |
      jq 'del(.metadata.name) | .metadata.generateName="rock-dev-chart-" | .immutable=true' | k create -f - -o jsonpath='{.metadata.name}')
    name=$(k get workflowtemplate rock-staging -o json |
      jq --arg digest "$digest" --arg chart "$chart" '
        .kind="Workflow" | .metadata={generateName:"rock-test-"} |
        .spec.serviceAccountName="rock-test" | .spec.synchronization.mutexes[0].name="rock-test" |
        .spec.volumes=[{name:"chart",configMap:{name:$chart}}] |
        .spec.templates[0].container |= (.env=[{name:"TARGET",value:"rock-test"},{name:"DEV_DIGEST",value:$digest}] |
          .volumeMounts=[{name:"chart",mountPath:"/candidate",readOnly:true}])' | k create -f - -o name)
    ref=$(k get "$name" -o json | jq -c '{metadata:{ownerReferences:[{apiVersion,kind,name:.metadata.name,uid:.metadata.uid}]}}')
    k patch configmap "$chart" --type merge -p "$ref" ;;
  *) echo 'usage: run.sh setup|test|staging' >&2; exit 2 ;;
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

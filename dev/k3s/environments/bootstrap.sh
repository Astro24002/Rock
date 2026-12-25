#!/usr/bin/env bash
# Provision only the named, local test installations. Never rotate existing keys.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../../.."
dir=dev/k3s/environments
[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') =~ ^https://(localhost|127\.0\.0\.1):6443$ ]]
[[ $(kubectl get crd workflows.argoproj.io -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-k3s-development ]]
manifest=.local/k3s/argo/namespace-install.yaml
printf '%s  %s\n' e8bec874f49963a5e22ab6d0613eab0493f06f0e76bac63d52938d4a7102fcb8 "$manifest" | sha256sum -c -
targets=(rock-test rock-staging)
if [[ $# != 0 ]]; then
  [[ $# == 1 && $1 == staging-r5 ]]
  targets=(rock-staging-r5)
fi
for ns in rock-local-cd "${targets[@]}"; do
  if [[ -z $(kubectl get ns "$ns" --ignore-not-found -o name) ]]; then
    kubectl create ns "$ns" --dry-run=client -o json |
      jq '.metadata.labels={"rock.dev/purpose":"local-release-checks","pod-security.kubernetes.io/enforce":"baseline"}' | kubectl create -f -
  fi
  [[ $(kubectl get ns "$ns" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-release-checks ]]
done

# Reuse the pinned namespaced Argo manifest without granting ordinary CI submitters
# the ability to select a Helm identity. Do not touch cluster resources or argo-server.
if [[ $# == 0 ]]; then
  kubectl create --dry-run=client -n rock-local-cd --validate=false -f "$manifest" -o json |
  jq -s '{apiVersion:"v1",kind:"List",items:map(select((.kind+"/"+.metadata.name) as $k |
    ["ServiceAccount/argo","Role/argo-role","RoleBinding/argo-binding","ConfigMap/workflow-controller-configmap","Deployment/workflow-controller"] | index($k)))} | select(.items|length==5)' |
  kubectl -n rock-local-cd apply -f -
fi
for ns in "${targets[@]}"; do
  k() { kubectl -n "$ns" "$@"; }
  if [[ -z $(k get secret rock-mariadb-auth rock-secret --ignore-not-found -o name) ]]; then
    [[ -z $(k get pvc,deploy,sts -o name) ]]
    printf '%s\n' "$(openssl rand -hex 24)" "$(openssl rand -hex 24)" "$(openssl rand -base64 32)" "$(openssl rand -base64 32)" |
      jq -Rn 'input as $db | input as $root | input as $key | input as $idem |
        def secret($name;$data): {apiVersion:"v1",kind:"Secret",metadata:{name:$name},stringData:$data};
        {apiVersion:"v1",kind:"List",items:[
          secret("rock-mariadb-auth";{"mariadb-password":$db,"mariadb-root-password":$root}),
          secret("rock-secret";{"credential-keyring.json":({active_key_id:"v1",keys:{v1:$key},idempotency_key:$idem}|tojson)})]}' | k create -f -
  fi
  k get secret rock-mariadb-auth rock-secret -o name
  if [[ $ns != rock-staging-r5 && -z $(k get cm rock-resources --ignore-not-found -o name) ]]; then
    k create configmap rock-resources --from-literal='namespaces.json=[]'
  fi
  k apply -f "$dir/target.yaml"
  k create rolebinding rock-local-helm --role=rock-local-helm --serviceaccount="rock-local-cd:$ns" --dry-run=client -o yaml | k apply -f -
  cdctl() { kubectl -n rock-local-cd "$@"; }
  cdctl create sa "$ns" --dry-run=client -o yaml | cdctl apply -f -
  cdctl create rolebinding "$ns" --role=workflow-executor --serviceaccount="rock-local-cd:$ns" --dry-run=client -o yaml | cdctl apply -f -
done
if [[ $# == 0 ]]; then
  cdctl create role workflow-executor --resource=workflowtaskresults.argoproj.io --verb=create,patch --dry-run=client -o yaml | cdctl apply -f -
fi
cdctl rollout status deploy/workflow-controller --timeout=100s

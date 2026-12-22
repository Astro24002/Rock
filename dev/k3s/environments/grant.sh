#!/usr/bin/env bash
# Only for the two local bundled installations. Never overwrite hand-edited grants.
set -euo pipefail
ns=${1:?expected rock-test or rock-staging}
[[ $ns == rock-test || $ns == rock-staging ]]
[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') =~ ^https://(localhost|127\.0\.0\.1):6443$ ]]
[[ $(kubectl get ns "$ns" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') == local-release-checks ]]
k() { kubectl -n "$ns" "$@"; }
uid=$(kubectl get ns "$ns" -o jsonpath='{.metadata.uid}')
team=$(k exec rock-mariadb-0 -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -N -h 127.0.0.1 -u rock rock -e "$1"' sh "SELECT id FROM teams WHERE slug='default' AND status='active'")
[[ $team =~ ^[a-f0-9-]{36}$ && -n $uid ]]
policy=$(jq -cn --arg team "$team" --arg ns "$ns" --arg uid "$uid" '[{team_id:$team,namespace:$ns,uid:$uid}]')
existing=$(k get cm rock-resources -o 'jsonpath={.data.namespaces\.json}')
[[ $existing == '[]' || $existing == "$policy" ]]
owned() {
  jq --arg ns "$ns" --arg uid "$uid" '.metadata.ownerReferences=[{apiVersion:"v1",kind:"Namespace",name:$ns,uid:$uid}]' | kubectl create -f -
}
for kind in clusterrole clusterrolebinding; do
  if [[ -n $(kubectl get "$kind" "$ns-uid" --ignore-not-found -o name) ]]; then
    [[ $(kubectl get "$kind" "$ns-uid" -o jsonpath='{.metadata.ownerReferences[0].uid}') == "$uid" ]]
  elif [[ $kind == clusterrole ]]; then
    kubectl create clusterrole "$ns-uid" --verb=get --resource=namespaces --resource-name="$ns" --dry-run=client -o json | owned
  else
    kubectl create clusterrolebinding "$ns-uid" --clusterrole="$ns-uid" --serviceaccount="$ns:rock-server" --dry-run=client -o json | owned
  fi
done
k apply -f "$(dirname "$0")/reader.yaml"
k create rolebinding rock-local-reader --role=rock-local-reader --serviceaccount="$ns:rock-server" --dry-run=client -o yaml | k apply -f -
k patch configmap rock-resources --type=json -p "$(jq -cn --arg prev "$existing" --arg policy "$policy" '[{op:"test",path:"/data/namespaces.json",value:$prev},{op:"replace",path:"/data/namespaces.json",value:$policy}]')"

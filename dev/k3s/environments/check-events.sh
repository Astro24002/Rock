#!/usr/bin/env bash
# Probe the persistent test reader without logging in, changing grants or touching its DB.
set -euo pipefail
cd "$(dirname "$0")/../../.."
[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://127.0.0.1:6443 ]]
uid=$(kubectl get ns rock-test -o json | jq -er 'select(.metadata.labels["rock.dev/purpose"]=="local-release-checks") | .metadata.uid')
k() { kubectl --request-timeout=15s -n rock-test "$@"; }
reader() { k --as=system:serviceaccount:rock-test:rock-server get "$@" -o json; }
[[ $(k get deployment rock-server -o jsonpath='{.spec.template.spec.serviceAccountName}') == rock-server ]]
[[ $(reader ns rock-test | jq -er '.metadata.uid') == "$uid" ]]
k get cm rock-resources -o json | jq -e --arg uid "$uid" '.data["namespaces.json"] | fromjson | any(.namespace=="rock-test" and .uid==$uid)' >/dev/null

name=rock-event-$(openssl rand -hex 5)
deployment=$(k create --dry-run=client -f dev/k3s/headlamp-fixture.yaml -o json |
  jq -es --arg name "$name" '.[] | (if .kind=="List" then .items[] else . end) | select(.kind=="Deployment" and .metadata.name=="rock-fault") |
    .metadata.name=$name | .spec.selector.matchLabels.app=$name | .spec.template.metadata.labels.app=$name' |
  k create -f - -o jsonpath='{.metadata.uid}')
ours() { [[ -n $deployment && $(k get deploy "$name" -o jsonpath='{.metadata.uid}') == "$deployment" ]]; }
cleanup() { if ours; then k delete deploy "$name" --cascade=foreground --timeout=60s; fi; }
trap cleanup EXIT
check_event() {
  local reason=$1 ready=$2 result
  for _ in {1..45}; do
    result=$(reader events | jq -c --arg reason "$reason" --arg prefix "$name-" '
      [.items[] | select(.reason==$reason and .involvedObject.kind=="Pod" and (.involvedObject.name | startswith($prefix))) | .involvedObject] | first')
    if [[ $result != null ]] && reader pods -l "app=$name" | jq -e --argjson ref "$result" --argjson ready "$ready" '
      any(.items[]; .metadata.uid==$ref.uid and .metadata.name==$ref.name and .status.containerStatuses[0].ready==$ready)' >/dev/null; then
      jq -er '.uid' <<<"$result"
      return
    fi
    sleep 2
  done
  echo "Missing $reason with matching Pod UID and readiness" >&2
  return 1
}
old=$(check_event BackOff false)
ours
k set env "deployment/$name" STATE=recovered
k rollout status "deployment/$name" --timeout=90s
new=$(check_event Started true)
[[ $old != "$new" ]]
echo "PASS: rock-test rock-server ServiceAccount, $name, BackOff $old -> Started $new"

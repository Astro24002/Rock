# Shared only by the Headlamp and native drills, after the local cluster guard.
[[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]
k create -f dev/k3s/headlamp-fixture.yaml

wait_fault() {
  local name
  name=$(k get pods -l app=rock-fault -o jsonpath='{.items[0].metadata.name}')
  k wait --for=jsonpath='{.reason}'=BackOff events --field-selector "reason=BackOff,involvedObject.name=$name" --timeout=80s
  oldUID=$(k get pod "$name" -o json | jq -er 'select(.status.containerStatuses[0] | .ready == false and .restartCount > 0) | .metadata.uid')
  oldName=$name
  echo "Fault: $name $oldUID"
}

recover_fault() {
  k set env deployment/rock-fault STATE=recovered
  k rollout status deployment/rock-fault --timeout=90s
  newName=$(k get pod -l app=rock-fault -o json | jq -er '.items[] | select(.status.containerStatuses[0].ready) | .metadata.name')
  newUID=$(k get pod "$newName" -o jsonpath='{.metadata.uid}')
  [[ $newUID =~ ^[0-9a-f-]{36}$ && $oldUID != "$newUID" ]]
  echo "Recovered: $newUID"
}

remove_reader() {
  k delete rolebinding,role,serviceaccount drill-reader
  # Deleting the TokenRequest subject invalidates the trial token, not just its copy.
  if [[ $headlamp == 1 || -n $oldServer ]]; then k delete secret reader-token; fi
  [[ -z $(k get rolebinding,role,serviceaccount drill-reader --ignore-not-found -o name) ]]
  [[ -z $(k get secret reader-token --ignore-not-found -o name) ]]
}

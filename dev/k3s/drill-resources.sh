# Sourced only by the isolated loopback K3s Helm drill.
[[ $resources == 1 && $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && -z $bundled ]]
native=("${values[@]}" "${candidate[@]}")
use_chart_schema "${upgrade:-$chart}"
if ((schema < 55)) || [[ -n $upgrade ]]; then
  native+=(--set resourcePolicyConfigMap=rock-resource-policy)
fi
if [[ -n $upgrade ]]; then native+=(--set headlamp.enabled=false); fi
if [[ -z $upgrade ]]; then
  [[ $ROCK_DRILL_LOGIN == admin || $ROCK_DRILL_FIXTURE == 1 ]]
  # Bootstrap generates a random team ID. Install native from revision one with no grants.
  if ((schema < 55)); then k create configmap rock-resource-policy --from-literal='namespaces.json=[]' --save-config; fi
  h install rock "$chart" "${native[@]}" --set bootstrap.enabled="$bootstrap"
  first_login
elif [[ -n $oldServer ]]; then
  [[ $ROCK_DRILL_LOGIN != admin ]]
  source dev/k3s/drill-headlamp.sh
else
  [[ $ROCK_DRILL_LOGIN != admin ]]
  h install rock "$chart" "${values[@]}" "${candidate[@]}" --set-string "image.digest=$ROCK_RC2_DIGEST" --set bootstrap.enabled=true
  first_login
  ROCK_DRILL_COMPARE_WEB=0 check rock-server 80 server "$ROCK_RC2_DIGEST"
fi

if ((schema < 55)) || [[ -n $upgrade ]]; then
  policy=$(jq -cn --arg team "$ROCK_DRILL_TEAM" --arg ns "$ns" --arg uid "$uid" '[{team_id:$team,namespace:$ns,uid:$uid,secret_metadata:true,logs:true}]')
  k create configmap rock-resource-policy --from-literal="namespaces.json=$policy" --dry-run=client -o json | k apply -f -
fi
if [[ -n $upgrade ]]; then
  h upgrade rock "$upgrade" --reset-values "${native[@]}" --set bootstrap.enabled=false
elif ((schema < 55)); then
  # Pick up the new projection without waiting for the kubelet sync interval.
  k rollout restart deployment/rock-server
  k rollout status deployment/rock-server --timeout=90s
fi
if ((schema >= 55)); then
  export ROCK_DRILL_GRANTS=1
  if ((schema >= 56)); then export ROCK_DRILL_ROLE_ACCESS=1; fi
  if [[ -z $upgrade ]]; then export ROCK_DRILL_ASSIGN=1; fi
fi
remove_reader
[[ -z $(k get deployment,service,networkpolicy rock-headlamp --ignore-not-found -o name) ]]
if [[ -n $(k get pod -l app.kubernetes.io/component=headlamp -o name) ]]; then
  k wait --for=delete pod -l app.kubernetes.io/component=headlamp --timeout=60s
fi
k get deployment rock-server -o json | jq -e '
  .spec.template.spec | .serviceAccountName=="rock-server" and
  all(.volumes[]; .name!="headlamp" and .secret.secretName!="reader-token") and
  all(.containers[].env[]; .name!="ROCK_HEADLAMP_URL" and .name!="ROCK_HEADLAMP_TOKEN_FILE")' >/dev/null
echo 'Native: no Headlamp workload, proxy credentials or trial reader'
# The namespace owns both cluster-scoped objects, including on failed upgrades.
owned_by_drill() {
  jq --arg ns "$ns" --arg uid "$uid" '.metadata.ownerReferences=[{apiVersion:"v1",kind:"Namespace",name:$ns,uid:$uid}]' | kube create -f -
}
kube create clusterrole "$ns-uid" --verb=get --resource=namespaces --resource-name="$ns" --dry-run=client -o json | owned_by_drill
kube create clusterrolebinding "$ns-uid" --clusterrole="$ns-uid" --serviceaccount="$ns:rock-server" --dry-run=client -o json | owned_by_drill
k create -f - <<'YAML'
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: workload-reader}
rules:
  - {apiGroups: [''], resources: [configmaps, secrets, events], verbs: [list]}
  - {apiGroups: [''], resources: [services, persistentvolumeclaims], verbs: [get, list]}
  - {apiGroups: [''], resources: [configmaps, secrets], resourceNames: [drill-config, drill-secret], verbs: [get]}
  - {apiGroups: [networking.k8s.io], resources: [ingresses], verbs: [get, list]}
  - {apiGroups: [''], resources: [pods], verbs: [get, list]}
  - {apiGroups: [apps], resources: [deployments, replicasets, daemonsets, statefulsets], verbs: [get, list]}
  - {apiGroups: [batch], resources: [jobs, cronjobs], verbs: [get, list]}
  - {apiGroups: [''], resources: [pods/log], verbs: [get]}
  - {apiGroups: [metrics.k8s.io], resources: [pods], verbs: [get]}
YAML
k create rolebinding workload-reader --role=workload-reader --serviceaccount="$ns:rock-server"
if ((schema >= 58)) && [[ -z $upgrade ]]; then
  k patch role workload-reader --type=json -p='[
    {"op":"add","path":"/rules/-","value":{"apiGroups":["apps"],"resources":["deployments"],"resourceNames":["external-demo"],"verbs":["patch"]}},
    {"op":"add","path":"/rules/-","value":{"apiGroups":[""],"resources":["services"],"resourceNames":["drill-service"],"verbs":["patch"]}},
    {"op":"add","path":"/rules/-","value":{"apiGroups":["networking.k8s.io"],"resources":["ingresses"],"resourceNames":["drill-ingress"],"verbs":["patch"]}},
    {"op":"add","path":"/rules/-","value":{"apiGroups":["autoscaling"],"resources":["horizontalpodautoscalers"],"verbs":["list"]}}]'
  export ROCK_DRILL_EDITS=1
fi
if ((schema >= 57)); then
  k patch role workload-reader --type=json -p='[{"op":"add","path":"/rules/-","value":{"apiGroups":["","apps","batch","networking.k8s.io"],"resources":["pods","secrets","configmaps","services","persistentvolumeclaims","deployments","daemonsets","statefulsets","cronjobs","jobs","ingresses"],"verbs":["watch"]}}]'
fi
# A crash loop may already have lost its previous log to container GC. Keep a
# separate once-restarted Pod running, with different output on each start.
k get deployment rock-fault -o json | jq '{apiVersion:"v1",kind:"Pod",metadata:{name:"drill-previous"},spec:.spec.template.spec} |
  .spec.volumes=[{name:"state",emptyDir:{}}] | .spec.securityContext.fsGroup=65532 |
  .spec.containers[0] |= (.volumeMounts=[{name:"state",mountPath:"/state"}] |
    .args=["if [ ! -f /state/started ]; then touch /state/started; echo drill-first-start; exit 1; fi; echo drill-second-start; while sleep 2; do echo drill-live; done"])' | k create -f -
k wait --for=jsonpath='{.status.containerStatuses[0].restartCount}'=1 pod/drill-previous --timeout=60s
k wait --for=condition=Ready pod/drill-previous --timeout=60s
if ((schema >= 56)) && [[ -z $upgrade ]]; then
  k create role drill-create --verb=create --resource=configmaps,services,secrets,persistentvolumeclaims,ingresses.networking.k8s.io,deployments.apps,statefulsets.apps,daemonsets.apps,jobs.batch,cronjobs.batch
  k create rolebinding drill-create --role=drill-create --serviceaccount="$ns:rock-server"
  export ROCK_DRILL_CREATE=1 ROCK_DRILL_ROLE_CREATE=1
fi
k create deployment external-demo --image=example.invalid/demo:v1 --replicas=0 --dry-run=client -o json |
  jq '.spec.template.spec.automountServiceAccountToken=false | .spec.template.spec.containers[0].env=[{name:"DEMO",value:"private-drill-marker"}]' | k create -f -
# Exercise YAML for otherwise empty kinds without launching any additional Pods.
k get deployment external-demo -o json | jq --arg ns "$ns" '
  .spec.template.spec as $pod |
  def controller($kind;$name;$extra): {apiVersion:"apps/v1",kind:$kind,metadata:{name:$name},spec:({
    selector:{matchLabels:{app:$name}},template:{metadata:{labels:{app:$name}},spec:$pod}} + $extra)};
  {suspend:true,template:{spec:($pod + {restartPolicy:"Never"})}} as $job |
  {apiVersion:"v1",kind:"List",items:[
    controller("StatefulSet";"drill-stateful";{replicas:0,serviceName:"drill-service"}),
    (controller("DaemonSet";"drill-daemon";{}) | .spec.template.spec.nodeSelector={"rock.dev/drill":$ns}),
    {apiVersion:"batch/v1",kind:"Job",metadata:{name:"drill-job"},spec:$job},
    {apiVersion:"batch/v1",kind:"CronJob",metadata:{name:"drill-cron"},spec:{suspend:true,schedule:"0 0 * * *",jobTemplate:{spec:$job}}}
  ]}' | k create -f -
# No selector or endpoints. Both class names belong only to this drill and are never created.
k create -f - <<YAML
apiVersion: v1
kind: Service
metadata: {name: drill-service}
spec:
  type: ClusterIP
  ports: [{name: http, protocol: TCP, port: 8080, targetPort: 9080}]
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: drill-ingress}
spec:
  ingressClassName: missing-$ns
  rules:
    - host: $ns.invalid
      http:
        paths:
          - path: /drill
            pathType: Prefix
            backend:
              service: {name: drill-service, port: {number: 8080}}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: drill-config
  annotations: {drill.invalid/private-drill-config-note: private-drill-config-annotation}
data: {private-drill-config-key: private-drill-config-value}
---
apiVersion: v1
kind: Secret
metadata:
  name: drill-secret
  annotations: {drill.invalid/private-drill-secret-note: private-drill-secret-annotation}
type: Opaque
stringData: {private-drill-secret-key: private-drill-secret-value}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: drill-pvc}
spec:
  storageClassName: missing-$ns
  accessModes: [ReadWriteOnce]
  resources:
    requests: {storage: 1Mi}
YAML
if [[ -z $oldServer ]]; then wait_fault; fi
[[ $oldUID =~ ^[0-9a-f-]{36}$ ]]
export ROCK_DRILL_NAMESPACE=$ns ROCK_DRILL_POD_UID=$oldUID ROCK_DRILL_POD_NAME=$oldName
check rock-server 80 server
if [[ ${ROCK_DRILL_CREATE:-0} == 1 ]]; then
  [[ $(k get configmap rock-create-demo -o jsonpath='{.data.message}') == original ]]
  [[ $(k get configmap rock-form-demo -o jsonpath='{.data.message}') == form ]]
  [[ $(k get configmap rock-json-demo -o jsonpath='{.data.message}') == json ]]
  [[ $(sql "SELECT COUNT(*) FROM resource_submissions WHERE status='created' AND namespace='$ns' AND items NOT LIKE '%original%'") == 3 ]]
  unset ROCK_DRILL_CREATE
fi
if [[ ${ROCK_DRILL_OVERWRITE:-0} == 1 && ${ROCK_DRILL_EDITS:-0} == 1 ]]; then
  k label service drill-service app.kubernetes.io/managed-by=Helm
fi
unset ROCK_DRILL_ASSIGN
if ((schema >= 57)); then
  history_count() {
    sql "SELECT COUNT(*) FROM resource_snapshots s JOIN resource_heads h ON h.scope=s.scope WHERE h.uid='$1' AND s.origin='$2'"
  }
  cm_uid=$(k get configmap drill-config -o jsonpath='{.metadata.uid}')
  secret_uid=$(k get secret drill-secret -o jsonpath='{.metadata.uid}')
  for _ in {1..30}; do
    if [[ $(history_count "$cm_uid" LIST) == 1 && $(history_count "$secret_uid" LIST) == 1 ]]; then break; fi
    sleep 1
  done
  [[ $(history_count "$cm_uid" LIST) == 1 && $(history_count "$secret_uid" LIST) == 1 ]]
  for n in {1..11}; do k annotate --overwrite configmap drill-config "history-check=change-$n"; done
  k annotate secret drill-secret history-check=metadata-only
  for _ in {1..15}; do
    if [[ $(history_count "$cm_uid" MODIFIED) == 10 && $(history_count "$secret_uid" MODIFIED) == 1 ]]; then break; fi
    sleep 1
  done
  [[ $(history_count "$cm_uid" MODIFIED) == 10 && $(history_count "$cm_uid" LIST) == 0 ]]
  [[ $(history_count "$secret_uid" MODIFIED) == 1 ]]
  [[ $(sql "SELECT COUNT(*) FROM resource_snapshots s JOIN resource_heads h ON h.scope=s.scope WHERE h.kind IN ('pods','secrets') AND s.ciphertext IS NOT NULL") == 0 ]]
  export ROCK_DRILL_HISTORY=1
fi
adminID=$(sql "SELECT user_id FROM team_memberships WHERE team_id='$ROCK_DRILL_TEAM' AND role='admin' AND status='active'")
[[ $adminID =~ ^[0-9a-f-]{36}$ ]]
audit_count() {
  sql "SELECT COUNT(*) FROM resource_log_access WHERE team_id='$ROCK_DRILL_TEAM' AND actor_id='$1'
    AND namespace='$ns' AND pod_uid='$2' AND container='demo' AND outcome='$3'"
}
[[ $(audit_count "$adminID" "$oldUID" read) -gt 0 ]]
recover_fault
export ROCK_DRILL_OLD_UID=$oldUID ROCK_DRILL_OLD_NAME=$oldName ROCK_DRILL_POD_UID=$newUID ROCK_DRILL_POD_NAME=$newName
check rock-server 80 server
if [[ ${ROCK_DRILL_EDITS:-0} == 1 && ${ROCK_DRILL_HISTORY:-0} == 1 ]]; then
  k get deploy external-demo -o json | jq -e '.spec.replicas==0 and (.spec.template.spec.containers[0] | .image=="example.invalid/demo:v2" and .resources.requests.cpu=="100m" and .resources.requests.memory=="1Gi" and .env[0].value=="private-drill-marker")' >/dev/null
  k get service drill-service -o json | jq -e '.spec.ports[0].targetPort==9081 and .spec.ports[0].port==8080' >/dev/null
  k get ingress drill-ingress -o json | jq -e '.spec.rules[0].http.paths[0] | .path=="/edited" and .backend.service.name=="drill-service"' >/dev/null
  [[ $(sql "SELECT COUNT(*) FROM resource_submissions WHERE status='updated' AND namespace='$ns' AND items NOT LIKE '%private-drill-%' AND items NOT LIKE '%example.invalid%' AND digest=''") == 3 ]]
  if [[ ${ROCK_DRILL_OVERWRITE:-0} == 1 ]]; then
    k patch service drill-service --type=json --field-manager=drill-controller -p='[{"op":"replace","path":"/spec/ports/0/targetPort","value":9080}]'
  fi
fi
[[ $(audit_count "$adminID" "$newUID" read) -gt 0 ]]
[[ $(audit_count "$adminID" "$oldUID" denied) -ge 2 ]]

# Use the non-platform test account created by check-web in this disposable DB only.
actor=$(sql "SELECT id FROM users WHERE email='$ns@example.com'")
other=$(sql "SELECT id FROM teams WHERE slug='drill-replay'")
[[ $actor =~ ^[0-9a-f-]{36}$ && $other =~ ^[0-9a-f-]{36}$ && $actor != "$adminID" && $other != "$ROCK_DRILL_TEAM" ]]
[[ $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]
sql "INSERT INTO team_memberships (id,team_id,user_id,role,status,effective_at,source,created_at,updated_at)
  SELECT UUID(),id,'$actor','viewer','active',UTC_TIMESTAMP(6),'resource-drill',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6)
  FROM teams t WHERE id IN ('$ROCK_DRILL_TEAM','$other') AND NOT EXISTS
  (SELECT 1 FROM team_memberships m WHERE m.user_id='$actor' AND m.team_id=t.id AND m.status='active')"
member="user_id='$actor' AND team_id='$ROCK_DRILL_TEAM' AND source='resource-drill' AND status='active'"
ip=$(k get svc rock-server -o jsonpath='{.spec.clusterIP}')
role_probe() {
  printf '%s' "$password" | node dev/k3s/check-resource-role.mjs "http://$ip:80" "$actor" "$other" "$1"
}
for role in admin developer release_manager viewer; do
  sql "UPDATE team_memberships SET role='$role',version=version+1 WHERE $member"
  outcome=read
  if [[ $role == viewer && ${ROCK_DRILL_ROLE_ACCESS:-0} != 1 ]]; then outcome=denied; fi
  before=$(audit_count "$actor" "$newUID" "$outcome")
  role_probe "$role"
  [[ $(audit_count "$actor" "$newUID" "$outcome") -eq $((before+1)) ]]
  echo "Audit: $role $outcome on $newUID"
done
if [[ ${ROCK_DRILL_OVERWRITE:-0} == 1 && ${ROCK_DRILL_EDITS:-0} == 1 ]]; then
  [[ $(k get service drill-service -o jsonpath='{.spec.ports[0].targetPort}') == 9080 ]]
fi
if [[ ${ROCK_DRILL_ROLE_CREATE:-0} == 1 ]]; then
  for role in admin developer; do k get configmap "role-$role" -o name; done
  [[ -z $(k get configmap role-release-manager role-viewer --ignore-not-found -o name) ]]
  k delete rolebinding drill-create
  k delete role drill-create
fi
sql "UPDATE team_memberships SET status='revoked',version=version+1 WHERE $member"
role_probe revoked
before=$(audit_count "$adminID" "$newUID" denied)
k delete rolebinding workload-reader
export ROCK_DRILL_REVOKED=1
check rock-server 80 server
[[ $(audit_count "$adminID" "$newUID" denied) -eq $((before+1)) ]]
[[ $(sql "SELECT COUNT(*) FROM resource_log_access WHERE outcome='requested'") == 0 ]]
h history rock
h uninstall rock --wait --timeout 2m
echo 'PASS: native diagnostics, recovery, four roles, audit, revocation and delivery replay'

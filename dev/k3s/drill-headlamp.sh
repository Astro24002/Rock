# Sourced only by drill-helm.sh inside its temporary namespace, DB and cleanup trap.
[[ ${headlamp:-} == 1 && $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ ]]
trial=(--set headlamp.enabled=true,headlamp.trustedUsersOnly=true,headlamp.existingSecret=reader-token
  --set-string "headlamp.image.repository=$registry/headlamp,headlamp.image.digest=$ROCK_HEADLAMP_DIGEST")
start_forward() {
  local ip
  ip=$(k get svc rock-server -o jsonpath='{.spec.clusterIP}')
  # Keep browser sockets independent: an aborted watch must not reset other connections.
  node -e '
    const net = require("node:net")
    net.createServer(client => {
      const upstream = net.connect(80, process.argv[1])
      for (const [a,b] of [[client,upstream],[upstream,client]]) {
        a.on("error", () => b.destroy()).on("close", () => b.destroy()).pipe(b)
      }
    }).listen(Number(process.argv[2]), "127.0.0.1")
  ' "$ip" "${ROCK_DRILL_PORT:-18097}" &
  pf=$!
  sleep 1
  kill -0 "$pf"
}
stop_forward() {
  kill "$pf"
  wait "$pf" || true
  unset pf
}
browser() { printf '%s' "$password" | node dev/k3s/check-headlamp.cjs "$ns" "$1"; }
replay() {
  [[ $(k get secret "$secret" -o jsonpath='{.metadata.uid}:{.metadata.resourceVersion}') == "$secretVersion" ]]
  local serviceIP
  serviceIP=$(k get svc rock-server -o jsonpath='{.spec.clusterIP}')
  printf '%s' "$password" | ROCK_PLAYWRIGHT_MODULE='' node dev/k3s/check-web.mjs "http://$serviceIP:80" server
  local op app
  app=$(sql "SELECT id FROM applications WHERE slug='drill' AND version=1")
  [[ $app =~ ^[0-9a-f-]{36}$ && $app == "${previousApp:-$app}" ]]
  previousApp=$app
  op=$(sql "SELECT id FROM operations WHERE type='team.create' AND status='succeeded' AND idempotency_key='helm-drill-replay'")
  [[ $op =~ ^[0-9a-f-]{36}$ && $op == "${ROCK_DRILL_OPERATION:-$op}" ]]
  export ROCK_DRILL_OPERATION=$op
  [[ $(sql "SELECT COUNT(*) FROM outbox_messages WHERE operation_id='$op'") == 1 ]]
  [[ $(sql 'SELECT version FROM schema_migrations WHERE dirty=0') == 52 ]]
  echo "Replay: $op, schema 52, one outbox event"
}
k create -f dev/k3s/headlamp-fixture.yaml
if [[ -n $upgrade ]]; then
  h install rock "$chart" "${values[@]}" --set-string "image.repository=$registry/rock-server,image.digest=$ROCK_R2_DIGEST" --set bootstrap.enabled=true
  first_login
  replay
  k create token drill-reader --duration=15m | tr -d '\n' | k create secret generic reader-token --from-file=token=/dev/stdin
  h upgrade rock "$upgrade" --reset-values "${values[@]}" "${candidate[@]}" "${trial[@]}"
else
  h install rock "$chart" "${values[@]}" "${candidate[@]}" "${trial[@]}" --set bootstrap.enabled=true
  first_login
  start_forward
  browser offline
  stop_forward
  k create token drill-reader --duration=15m | tr -d '\n' | k create secret generic reader-token --from-file=token=/dev/stdin
  k delete pod -l app.kubernetes.io/component=server --wait=true
  k rollout status deployment/rock-server --timeout=90s
  k wait --for=condition=Ready pod -l app.kubernetes.io/component=server --timeout=90s
fi
start_forward
replay
fault=$(k get pods -l app=rock-fault -o jsonpath='{.items[0].metadata.name}')
k wait --for=jsonpath='{.reason}'=BackOff events --field-selector "reason=BackOff,involvedObject.name=$fault" --timeout=80s
oldUID=$(k get pod "$fault" -o json | jq -er 'select(.status.containerStatuses[0] | .ready == false and .restartCount > 0) | .metadata.uid')
echo "Fault: $fault $oldUID"
browser failed
k set env deployment/rock-fault STATE=recovered
k rollout status deployment/rock-fault --timeout=80s
newUID=$(k get pod -l app=rock-fault -o json | jq -er '.items[] | select(.status.containerStatuses[0].ready) | .metadata.uid')
[[ $oldUID != "$newUID" ]]
echo "Recovered: $newUID"
browser recovered
if [[ ${ROCK_DRILL_NAV:-0} == 1 ]]; then
  (
    umask 077
    ROCK_NAV_FIXTURE=$(mktemp -d)
    export ROCK_NAV_FIXTURE
    trap 'rm -f "$ROCK_NAV_FIXTURE"/{login-password.txt,bootstrap.json,*.png}; rmdir "$ROCK_NAV_FIXTURE"' EXIT
    printf '%s' "$password" > "$ROCK_NAV_FIXTURE/login-password.txt"
    jq -n '{user:(if env.ROCK_DRILL_LOGIN=="admin" then {email:"admin@rock.invalid",display_name:"admin"} else {email:"admin@example.com",display_name:"Admin"} end),team:{id:env.ROCK_DRILL_TEAM}}' > "$ROCK_NAV_FIXTURE/bootstrap.json"
    ROCK_CONSOLE_URL="$ROCK_DRILL_ORIGIN" node dev/controlplane/check-navigation.cjs
  )
fi
k exec deployment/rock-fault -- sh -c 'wget -T 3 -q -O /dev/null http://rock-server/readyz || exit 1; if wget -T 3 -q -O /dev/null http://rock-headlamp:4466/headlamp/; then exit 1; fi'
k scale deployment/rock-headlamp --replicas=0
k wait --for=delete pod -l app.kubernetes.io/component=headlamp --timeout=60s
browser offline
stop_forward
h upgrade rock "${upgrade:-$chart}" --reset-values "${values[@]}" "${candidate[@]}" --set headlamp.enabled=false
[[ -z $(k get deployment,service,networkpolicy rock-headlamp --ignore-not-found -o name) ]]
k get secret reader-token -o name
k delete sa drill-reader
k delete secret reader-token
start_forward
replay
[[ $(curl -s -o /dev/null -w '%{http_code}' "$ROCK_DRILL_ORIGIN/headlamp/") == 404 ]]
stop_forward
h history rock
h uninstall rock --wait
echo 'PASS: Headlamp drill, scoped fault diagnosis, recovery, logout, outage and removal'

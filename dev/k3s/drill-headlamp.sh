# Sourced only by drill-helm.sh inside its temporary namespace, DB and cleanup trap.
[[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && -n $uid && ( $headlamp == 1 || ( $resources == 1 && -n $oldServer ) ) ]]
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
  printf '%s' "$password" | ROCK_PLAYWRIGHT_MODULE='' ROCK_DRILL_COMPARE_WEB=0 node dev/k3s/check-web.mjs "http://$serviceIP:80" server
  check_replay
}
issue_token() {
  k create token drill-reader --duration=15m | tr -d '\n' | k create secret generic reader-token --from-file=token=/dev/stdin
}
if [[ $resources == 1 ]]; then
  # Only the dedicated v0.3.0 baseline uses this token. Keep it live until the upgrade.
  issue_token
  h install rock "$chart" "${values[@]}" "${install[@]}" "${trial[@]}" --set bootstrap.enabled=true
  first_login
elif [[ -n $upgrade ]]; then
  h install rock "$chart" "${values[@]}" --set-string "image.repository=$registry/rock-server,image.digest=$ROCK_R2_DIGEST" --set bootstrap.enabled=true
  first_login
  replay
  issue_token
  h upgrade rock "$upgrade" --reset-values "${values[@]}" "${candidate[@]}" "${trial[@]}"
  use_chart_schema "$upgrade"
else
  h install rock "$chart" "${values[@]}" "${candidate[@]}" "${trial[@]}" --set bootstrap.enabled="$bootstrap"
  first_login
  start_forward
  browser offline
  stop_forward
  issue_token
  k delete pod -l app.kubernetes.io/component=server --wait=true
  k rollout status deployment/rock-server --timeout=90s
  k wait --for=condition=Ready pod -l app.kubernetes.io/component=server --timeout=90s
fi
start_forward
replay
wait_fault
browser failed
if [[ $resources == 1 ]]; then
  stop_forward
  return 0
fi
recover_fault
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
remove_reader
start_forward
replay
[[ $(curl -s -o /dev/null -w '%{http_code}' "$ROCK_DRILL_ORIGIN/headlamp/") == 404 ]]
stop_forward
h history rock
h uninstall rock --wait
echo 'PASS: Headlamp drill, scoped fault diagnosis, recovery, logout, outage and removal'

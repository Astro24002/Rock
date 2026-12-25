# Sourced only by the disposable local drill, never by the Argo release runner.
[[ $ns =~ ^rock-helm-drill-[a-z0-9]{5}$ && $ROCK_DRILL_FIXTURE == 1 && $schema == 58 ]]
[[ $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]
stop_writes() {
  k scale deploy rock-server --replicas=0
  k wait --for=delete pod -l app.kubernetes.io/component=server --timeout=90s
}
db_client() {
  if [[ -n $bundled ]]; then
    k exec -i rock-mariadb-0 -c mariadb -- sh -c 'export MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE"); exec "$@"' sh "$@"
  else
    k exec -i deployment/db -- sh -c 'export MYSQL_PWD=$MARIADB_PASSWORD; exec "$@"' sh "$@"
  fi
}
stop_writes
backup=$(mktemp)
db_client mariadb-dump -h 127.0.0.1 -u rock --single-transaction --hex-blob --skip-comments rock </dev/null >"$backup"
[[ -s $backup ]]
use_chart_schema "$upgrade"
h upgrade rock "$upgrade" --reset-values "${values[@]}" "${candidate[@]}" --set bootstrap.enabled=false
k scale deploy rock-server --replicas=1
[[ $(k get secret trial-headlamp -o jsonpath='{.metadata.uid}') == "$lampUID" ]]
[[ -z $(k get deploy,service,networkpolicy -l app.kubernetes.io/component=headlamp -o name) ]]
check rock-server 80 server
[[ $(sql 'SELECT COUNT(*) FROM environment_types WHERE builtin=1') == 4 ]]
stop_writes
[[ $(kube get ns "$ns" -o jsonpath='{.metadata.uid}') == "$uid" ]]
sql 'DROP DATABASE rock; CREATE DATABASE rock'
db_client mariadb -h 127.0.0.1 -u rock rock <"$backup"
schema=58
check_replay
h rollback rock 1 --wait --timeout 3m
k scale deploy rock-server --replicas=1
check "${original[@]}"
echo 'PASS: 0.4.0 -> R5, Headlamp removed, external Secret UID preserved, database and release restored'

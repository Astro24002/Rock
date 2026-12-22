# Sourced only by drill-helm.sh inside its disposable namespace.
[[ $actual == 13.1.2-* ]]
if out=$(h upgrade rock "$upgrade" --reset-values --dry-run=server "${candidate[@]}" 2>&1); then exit 1; fi
[[ $out == *'MariaDB downgrade blocked'* ]]

# Keep the source intact and stop writers before taking the snapshot.
k scale deployment/rock-server --replicas=0
k wait --for=delete pod -l 'app.kubernetes.io/name=rock,app.kubernetes.io/instance=rock' --timeout=90s
h install restored "$upgrade" "${values[@]}" "${candidate[@]}" --set databaseRestore=true,bootstrap.enabled=false
[[ $(k get deployment restored-server -o jsonpath='{.spec.replicas}') == 0 ]]
[[ $(k get pvc data-restored-mariadb-0 -o jsonpath='{.metadata.uid}') != "$pvc" ]]
dbPod=restored-mariadb-0
targetVersion=$(sql 'SELECT VERSION()')
echo "Restore target: $targetVersion"
[[ $targetVersion == 12.3.2-* ]]
tables=$(sql 'SHOW TABLES')
[[ -z $tables ]]

dump() {
  k exec "$1" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb-dump -h 127.0.0.1 -u rock --single-transaction --hex-blob --skip-comments --order-by-primary "$@" rock' sh "${@:2}"
}
dump rock-mariadb-0 --skip-add-drop-table | k exec -i "$dbPod" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -h 127.0.0.1 -u rock rock'
# Compare the schema's tables and all rows, independent of dump client syntax.
tables=$(dbPod=rock-mariadb-0 sql 'SHOW TABLES' | LC_ALL=C sort)
targetTables=$(sql 'SHOW TABLES' | LC_ALL=C sort)
[[ -n $tables && $tables == "$targetTables" ]]
queries=$(awk '!/^[a-zA-Z0-9_]+$/ {exit 1} {printf "SELECT \047%s\047, t.* FROM `%s` t;\n", $0, $0}' <<< "$tables")
rows() {
  k exec -i "$1" -c mariadb -- sh -c 'MYSQL_PWD=$(cat "$MARIADB_PASSWORD_FILE") mariadb -B --quick -h 127.0.0.1 -u rock rock' <<< "$queries" | LC_ALL=C sort | sha256sum
}
before=$(rows rock-mariadb-0)
after=$(rows "$dbPod")
[[ $before == "$after" ]]
echo "Matching rows across $(wc -l <<< "$tables") tables"
h upgrade restored "$upgrade" "${values[@]}" "${candidate[@]}" --set databaseRestore=false
check restored-server 80 server
echo 'PASS: blocked in-place downgrade, logical migration 13.1.2 to 12.3.2, matching rows and replay'

h uninstall restored --wait
h uninstall rock --wait
[[ $(k get pvc data-rock-mariadb-0 -o jsonpath='{.metadata.uid}') == "$pvc" ]]
if out=$(h install rock "$upgrade" --dry-run=server "${candidate[@]}" 2>&1); then exit 1; fi
[[ $out == *'MariaDB downgrade blocked'* ]]
echo 'PASS: reinstall cannot adopt the retained 13.x PVC'

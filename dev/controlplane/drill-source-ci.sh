#!/usr/bin/env bash
# Synthetic R5 source and restored copy only. No external DSN or cluster access.
set -euo pipefail
cd "$(dirname "$0")/../../backend"
MARIADB_PASSWORD=$(openssl rand -hex 20)
ROCK_D5_KEY=$(openssl rand -hex 32)
export MARIADB_PASSWORD ROCK_D5_KEY
containers=()
cleanup() {
  for id in "${containers[@]}"; do docker stop -t 5 "$id" >/dev/null; done
}
trap cleanup EXIT
trap 'exit 130' INT TERM
db() {
  local container=$1
  shift
  docker exec -i "$container" sh -c 'export MYSQL_PWD="$MARIADB_PASSWORD"; exec "$@"' sh "$@"
}
for phase in Seed Restore; do
  id=$(docker run --rm -d --tmpfs /var/lib/mysql -p 127.0.0.1::3306 --label rock.drill=source-ci \
    -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=rock_d5 -e MARIADB_USER=rock -e MARIADB_PASSWORD mariadb:11.4)
  containers+=("$id")
  for attempt in {1..45}; do
    if docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; then break; fi
    sleep 1
  done
  docker exec "$id" healthcheck.sh --connect --innodb_initialized
  port=$(docker port "$id" 3306/tcp)
  [[ $port =~ ^127\.0\.0\.1:[0-9]+$ ]]
  export ROCK_D5_DSN="rock:${MARIADB_PASSWORD}@tcp($port)/rock_d5?parseTime=true&loc=UTC"
  if [[ $phase == Seed ]]; then
    docker run --rm --network "container:$id" -v "$PWD/controlplane/migrations:/migrations:ro" \
      migrate/migrate:v4.18.3 -path /migrations -database "mysql://rock:${MARIADB_PASSWORD}@tcp(127.0.0.1:3306)/rock_d5?multiStatements=true" goto 69
  else
    db "${containers[0]}" mariadb-dump -urock --single-transaction --hex-blob rock_d5 |
      db "$id" mariadb -urock rock_d5
  fi
  test_name="TestSourceLegacy${phase}MariaDB"
  output=$(go test -count=1 -v ./internal/controlplane/persistence -run "^${test_name}$") || { echo "$output"; exit 1; }
  grep -F -- "--- PASS: $test_name " <<<"$output"
  inventory=$(db "$id" mariadb -urock -BN rock_d5 <../dev/controlplane/source-ci-inventory.sql)
  [[ $inventory == $'69\t0\n1\t0\t0\t0\t0\t0\t2\t1\n1\t0\t0\t0' ]] || { echo "$inventory"; exit 1; }
done
echo 'R8-01: R5 project, in-flight CI and artifact provenance restored; inventory flags one active run.'

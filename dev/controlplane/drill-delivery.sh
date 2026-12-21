#!/usr/bin/env bash
# This drill never accepts a caller's database URL, kubeconfig or keyring.
set -euo pipefail
cd "$(dirname "$0")/../../backend"
MARIADB_PASSWORD=$(openssl rand -hex 20)
ROCK_D5_KEY=$(openssl rand -hex 32)
export MARIADB_PASSWORD ROCK_D5_KEY
run_case() {
  local output
  if ! output=$(go test -race -count=1 -v ./internal/controlplane/persistence -run "^$1$"); then
    printf '%s\n' "$output" >&2
    return 1
  fi
  printf '%s\n' "$output"
  grep -q "^--- PASS: $1 " <<<"$output" || { echo "Missing or skipped drill: $1" >&2; exit 1; }
}
containers=()
cleanup() {
  local failed=0
  for id in "${containers[@]}"; do
    if ! docker stop -t 5 "$id" >/dev/null; then
      echo "Check disposable database $id" >&2
      failed=1
    fi
  done
  return "$failed"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
fingerprint() {
  docker exec "$1" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb-dump -urock --single-transaction --order-by-primary --skip-comments --no-create-info --hex-blob rock_d5' | sha256sum
}
for phase in source staging staging-restore restore; do
  id=$(docker run --rm -d --tmpfs /var/lib/mysql -p 127.0.0.1::3306 \
    --label rock.drill=d5 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=rock_d5 \
    -e MARIADB_USER=rock -e MARIADB_PASSWORD mariadb:11.4)
  containers+=("$id")
  for attempt in {1..45}; do
    if docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; then break; fi
    sleep 1
  done
  docker exec "$id" healthcheck.sh --connect --innodb_initialized
  port=$(docker port "$id" 3306/tcp)
  [[ $port =~ ^127\.0\.0\.1:[0-9]+$ ]]
  export ROCK_D5_DSN="rock:${MARIADB_PASSWORD}@tcp($port)/rock_d5?parseTime=true&loc=UTC"
  if [[ $phase == source || $phase == staging ]]; then
    migrate() {
      docker run --rm --network "container:$id" -v "$PWD/controlplane/migrations:/migrations:ro" \
        migrate/migrate:v4.18.3 -path /migrations -database "mysql://rock:${MARIADB_PASSWORD}@tcp(127.0.0.1:3306)/rock_d5?multiStatements=true" "$@"
    }
    migrate up
    if [[ $phase == staging ]]; then
      run_case TestStagingDrillMariaDB
      continue
    fi
    migrate goto 48
    migrate up
    run_case TestDeliveryDrillMariaDB
    # Exercise the nullable writer migration with populated Direct claims.
    migrate goto 50
    migrate up
  else
    # No worker runs during backup or restore; stream data without a dump file.
    source_id=${containers[0]}
    restore_test=TestDeliveryRestoreMariaDB
    if [[ $phase == staging-restore ]]; then
      source_id=${containers[1]}
      restore_test=TestStagingRestoreMariaDB
    fi
    docker exec "$source_id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb-dump -urock --single-transaction --hex-blob rock_d5' |
      docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -urock rock_d5'
    run_case "$restore_test"
    source_hash=$(fingerprint "$source_id")
    restore_hash=$(fingerprint "$id")
    [[ $source_hash == "$restore_hash" ]] || { echo "$phase: restored rows differ" >&2; exit 1; }
    if [[ $phase == staging-restore ]]; then
      if output=$(migrate goto 51 2>&1) || [[ $output != *approval_consumption_guard* ]]; then
        echo 'Expected an approval consumption downgrade refusal' >&2
        exit 1
      fi
    fi
  fi
done
run_case TestDiscoveryMariaDB
# Only exercise refusal on the disposable restore, after comparing the backup.
if output=$(migrate goto 49 2>&1) || [[ $output != *telemetry_log_guard* ]]; then
  echo 'Expected a telemetry audit downgrade refusal' >&2
  exit 1
fi
# The source still has a clean schema. Test a failed transaction, concurrent
# approval and the independent downgrade guard there, after backup comparison.
id=${containers[0]}
port=$(docker port "$id" 3306/tcp)
export ROCK_D5_DSN="rock:${MARIADB_PASSWORD}@tcp($port)/rock_d5?parseTime=true&loc=UTC"
run_case TestHandoverMariaDB
if output=$(migrate goto 50 2>&1) || [[ $output != *handover_guard* ]]; then
  echo 'Expected a handover downgrade refusal' >&2
  exit 1
fi
trap - EXIT
cleanup
echo 'D5 local drill: restored rows match. Cluster acceptance and human approval still required.'

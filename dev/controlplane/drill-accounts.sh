#!/usr/bin/env bash
# Only a new loopback-only database; no caller-supplied connection or credentials.
set -euo pipefail
cd "$(dirname "$0")/../../backend"
MARIADB_PASSWORD=$(openssl rand -hex 20)
export MARIADB_PASSWORD
id=$(docker run --rm -d --tmpfs /var/lib/mysql -p 127.0.0.1::3306 \
  -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=rock_d5 \
  -e MARIADB_USER=rock -e MARIADB_PASSWORD mariadb:11.4)
trap 'docker stop -t 5 "$id" >/dev/null' EXIT
for attempt in {1..45}; do
  if docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$id" healthcheck.sh --connect --innodb_initialized
port=$(docker port "$id" 3306/tcp)
[[ $port =~ ^127\.0\.0\.1:[0-9]+$ ]]
migrate() {
  docker run --rm --network "container:$id" -v "$PWD/controlplane/migrations:/migrations:ro" \
    migrate/migrate:v4.18.3 -path /migrations -database "mysql://rock:${MARIADB_PASSWORD}@tcp(127.0.0.1:3306)/rock_d5" "$@"
}
migrate goto 58
docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -urock rock_d5' <<'SQL'
SET @user=UUID(), @created=UTC_TIMESTAMP(6);
INSERT INTO users(id,email,display_name,status,profile_version,created_at,updated_at)
VALUES (@user,'legacy@example.invalid','Legacy','active',1,@created,@created);
INSERT INTO browser_sessions(id,user_id,token_hash,credential_version,created_at,expires_at)
VALUES (UUID(),@user,UNHEX(SHA2(UUID(),256)),1,@created,@created+INTERVAL 1 HOUR);
SQL
migrate up
export ROCK_D5_DSN="rock:${MARIADB_PASSWORD}@tcp($port)/rock_d5?parseTime=true&loc=UTC"
ROCK_D5_KEY=$(openssl rand -hex 32)
export ROCK_D5_KEY
go test -race -count=1 -v ./internal/controlplane/persistence -run '^TestAccountUpgradeMariaDB$'

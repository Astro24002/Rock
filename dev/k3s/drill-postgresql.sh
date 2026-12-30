#!/usr/bin/env bash
# Disposable Docker fixtures only. No cluster access and no existing database DSNs.
set -euo pipefail
cd "$(dirname "$0")/../.."
helm=${HELM:-helm}
tmp=$(mktemp -d)
src= dst= server=
cleanup() {
  if [[ -n $server ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi
  for id in "$src" "$dst"; do
    if [[ -n $id ]]; then docker rm -fv "$id" >/dev/null; fi
  done
  rm -rf "$tmp"
}
trap cleanup EXIT
password=$(openssl rand -hex 16)
unset PGHOST PGPORT PGUSER PGDATABASE PGOPTIONS PGSERVICE PGSERVICEFILE PGSSLMODE KUBERNETES_SERVICE_HOST KUBERNETES_SERVICE_PORT
unset ROCK_CONTROL_PLANE_PUBLIC_ORIGIN ROCK_VERIFICATION_POLICIES_FILE
export PGPASSWORD="$password"
unset ROCK_CREDENTIAL_KEYRING_FILE ROCK_S3_ENDPOINT ROCK_S3_ACCESS_KEY ROCK_S3_SECRET_KEY ROCK_S3_BUCKET ROCK_S3_REGION
pg_chart=charts/rock/charts/postgresql
"$helm" template drill "$pg_chart" --output-dir "$tmp" >/dev/null
image=$(python3 -c 'import sys,yaml;print(yaml.safe_load(open(sys.argv[1]))["spec"]["template"]["spec"]["containers"][0]["image"])' "$tmp/postgresql/templates/statefulset.yaml")
mkdir "$tmp/init"
python3 -c 'import sys,yaml;print(yaml.safe_load(open(sys.argv[1]))["data"]["01-rock.sql"])' "$tmp/postgresql/templates/init.yaml" > "$tmp/init/01-rock.sql"
src=$(docker run -d --tmpfs /var/lib/mysql -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=rock -e MARIADB_USER=rock -e MARIADB_PASSWORD="$password" mariadb:11.4)
dst=$(docker run -d --read-only --user 999:999 --cap-drop ALL --tmpfs /tmp --tmpfs /var/lib/postgresql:uid=999,gid=999 --tmpfs /var/run/postgresql:uid=999,gid=999 -p 127.0.0.1::5432 -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" -e POSTGRES_DB=rock -e ROCK_DB_USER=rock -e ROCK_DB_PASSWORD="$password" -v "$tmp/init:/docker-entrypoint-initdb.d:ro" "$image")
source_port=$(docker port "$src" 3306/tcp | cut -d: -f2)
target_port=$(docker port "$dst" 5432/tcp | cut -d: -f2)
export ROCK_IMPORT_MARIADB_DSN="rock:$password@tcp(127.0.0.1:$source_port)/rock?parseTime=true&loc=UTC"
export ROCK_IMPORT_POSTGRES_URL="postgres://rock@127.0.0.1:$target_port/rock?sslmode=disable"
legacy=ghcr.io/astro24002/rock-server@sha256:9b8bdd2f86497a50f92a41a9072ccd97a55c22b48703d057d1dc23a95ef2f6ef
if [[ $(docker image inspect rock-server:0.6.0-rc.1 --format '{{.Id}}' 2>/dev/null || true) == sha256:038704da1bbb7b268548af4f2060b42de615fcb21c83be543858c3ec131f9977 ]]; then
  legacy=rock-server:0.6.0-rc.1
fi
export ROCK_CONTROL_PLANE_DATABASE_DSN="rock:$password@tcp(127.0.0.1:3306)/rock?parseTime=true&loc=UTC"
go -C backend build -o "$tmp/" ./cmd/controlplane ./cmd/controlplane-bootstrap ./cmd/rock-pg-import
old() { docker run --rm --network "container:$src" -e ROCK_CONTROL_PLANE_DATABASE_DSN --entrypoint "$1" "$legacy" "${@:2}"; }
old /controlplane-bootstrap -wait-database
old /migrate -path=/migrations -database "mysql://rock:$password@tcp(127.0.0.1:3306)/rock?multiStatements=true" up
old /controlplane-bootstrap -default-admin
docker exec -i -e MYSQL_PWD="$password" "$src" mariadb --default-character-set=utf8mb4 -urock rock <<'SQL'
SET @team=UUID(), @project=UUID(), @repo='https://example.org/sample.git';
INSERT INTO teams (id,slug,name,status,created_at,updated_at) VALUES (@team,'sample','测试团队','active',NOW(6),NOW(6));
INSERT INTO team_memberships (id,team_id,user_id,role,status,effective_at,source,created_at,updated_at)
SELECT UUID(),@team,id,'developer','active',NOW(6),'test',NOW(6),NOW(6) FROM users;
INSERT INTO projects (id,team_id,slug,name,repository_url,repository_hash,default_branch,status,created_at,updated_at,project_number)
VALUES (@project,@team,'sample','sample',@repo,UNHEX(SHA2(@repo,256)),'main','active',NOW(6),NOW(6),'R26001');
INSERT INTO git_snapshots (id,team_id,project_id,repository_hash,branch,commit_sha,tree_digest,file_count,size,archive_hash,manifest_hash,created_by,created_at)
SELECT UUID(),@team,@project,UNHEX(SHA2(@repo,256)),'Dev',REPEAT('a',40),CONCAT('sha256:',REPEAT('b',64)),1,12,UNHEX(REPEAT('00',32)),UNHEX(REPEAT('ff',32)),id,NOW(6) FROM users;
INSERT INTO resource_snapshots (id,scope,digest,resource_version,observed_at,manager,origin,key_id,ciphertext)
VALUES (43,'scope','digest','12',NOW(6),'fixture','test','key',UNHEX('00ff10'));
SQL
export ROCK_CONTROL_PLANE_DATABASE_DSN="$ROCK_IMPORT_POSTGRES_URL"
"$tmp/controlplane-bootstrap" -wait-database
pg() { docker exec -e PGPASSWORD "$dst" psql -h 127.0.0.1 -U rock -d rock -v ON_ERROR_STOP=1 -Atc "$1"; }
[[ $(pg 'SHOW is_superuser') == off ]]
docker exec "$dst" createdb -U postgres -O rock fresh
migrate_pg() {
  docker run --rm --network "container:$dst" -e PGPASSWORD -v "$PWD/backend/controlplane/postgresql:/migrations:ro" migrate/migrate:v4.18.3 -path=/migrations -database "postgres://rock@127.0.0.1:5432/$1?sslmode=disable" up
}
check_namespace_access() {
  ROCK_TEST_POSTGRES_URL="postgres://rock@127.0.0.1:$target_port/$1?sslmode=disable" \
    go -C backend test -count=1 -run '^TestPostgresNamespaceAccess$' ./internal/controlplane/persistence
}
migrate_pg fresh
check_namespace_access fresh
ROCK_CONTROL_PLANE_DATABASE_DSN="postgres://rock@127.0.0.1:$target_port/fresh?sslmode=disable" "$tmp/controlplane-bootstrap" -default-admin
[[ $(docker exec -e PGPASSWORD "$dst" psql -h 127.0.0.1 -U rock -d fresh -Atc 'SELECT count(*) FROM users') == 1 ]]
docker exec -e MYSQL_PWD="$password" "$src" mariadb -urock rock -e 'ALTER TABLE teams ADD extra_note text'
if "$tmp/rock-pg-import" -apply 2>"$tmp/import-error"; then exit 1; fi
grep -q 'unexpected column' "$tmp/import-error"
docker exec -e MYSQL_PWD="$password" "$src" mariadb -urock rock -e 'ALTER TABLE teams DROP COLUMN extra_note'
# A non-boolean tinyint must abort the entire import, including the DDL.
docker exec -e MYSQL_PWD="$password" "$src" mariadb -urock rock -e "UPDATE environment_types SET builtin=2 WHERE slug='dev'"
if "$tmp/rock-pg-import" -apply 2>"$tmp/import-error"; then exit 1; fi
grep -q 'environment_types: copy failed' "$tmp/import-error"
[[ $(pg "SELECT count(*) FROM pg_tables WHERE schemaname='public'") == 0 ]]
docker exec -e MYSQL_PWD="$password" "$src" mariadb -urock rock -e "UPDATE environment_types SET builtin=1 WHERE slug='dev'"
"$tmp/rock-pg-import"
[[ $(pg "SELECT count(*) FROM pg_tables WHERE schemaname='public'") == 0 ]]
"$tmp/rock-pg-import" -apply
if "$tmp/rock-pg-import" -apply; then exit 1; fi
[[ $(pg "SELECT name FROM teams WHERE slug='sample'") == 测试团队 ]]
if pg "INSERT INTO teams(id,slug,name,status,created_at,updated_at) VALUES(gen_random_uuid(),'sample','duplicate','active',now(),now())" 2>"$tmp/duplicate-error"; then exit 1; fi
grep -q 'uk_teams_slug' "$tmp/duplicate-error"
[[ $(pg 'SELECT active_membership_marker FROM team_memberships') == 1 ]]
[[ $(pg "SELECT branch FROM git_snapshots WHERE encode(manifest_hash,'hex')=repeat('ff',32)") == Dev ]]
[[ $(pg "SELECT nextval('resource_snapshots_id_seq') FROM resource_snapshots WHERE encode(ciphertext,'hex')='00ff10'") == 44 ]]
check_namespace_access rock
migrate_pg rock
[[ $(pg "SELECT count(*) FROM login_accounts WHERE protected_until IS NULL") == 1 ]]
if "$tmp/controlplane" admin unlock; then exit 1; fi
export ROCK_CONTROL_PLANE_HTTP_ADDRESS=127.0.0.1:0
"$tmp/controlplane" >"$tmp/server.log" 2>&1 &
server=$!
for _ in {1..100}; do
  addr=$(jq -r 'select(.msg=="HTTP server listening") | .address' "$tmp/server.log")
  [[ -n $addr ]] && break
  sleep .1
done
[[ $addr == 127.0.0.1:* ]]
curl -fsS "http://$addr/readyz" >/dev/null
curl -sS -H 'Content-Type: application/json' -H "Origin: http://$addr" -H 'X-Rock-CSRF: 1' --data '{"email":"admin","password":"Rock@1234"}' "http://$addr/v1/auth/login" | jq -e '.error.code=="PASSWORD_CHANGE_REQUIRED"' >/dev/null
# Simulate an already completed challenge in this disposable database only.
pg "UPDATE login_accounts SET password_hash=substr(password_hash,9), protected_until=now()+interval '24 hours' WHERE password_hash LIKE 'initial:%'" >/dev/null
curl -fsS -c "$tmp/cookies" -H 'Content-Type: application/json' -H "Origin: http://$addr" -H 'X-Rock-CSRF: 1' --data '{"email":"admin","password":"Rock@1234"}' "http://$addr/v1/auth/login" >/dev/null
curl -fsS -b "$tmp/cookies" "http://$addr/v1/me" | jq -e '.data.platform_admin and .data.protected_until' >/dev/null
"$tmp/controlplane" admin unlock
curl -fsS -b "$tmp/cookies" "http://$addr/v1/me" | jq -e '.data.platform_admin and (.data.protected_until == null)' >/dev/null
[[ $(pg "SELECT count(*) FROM account_events WHERE action='user.admin_unlock'") == 1 ]]
if grep -q 'database query failed' "$tmp/server.log"; then echo 'PostgreSQL query failure' >&2; exit 1; fi
echo 'PostgreSQL fresh install, rollback, import, namespace access, identity, login and admin protection OK'

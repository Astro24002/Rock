#!/usr/bin/env bash
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
state="$root/.local/k3s"
source "$state/registry/connection.env"
mkdir -p "$state/tools"
curl -fsS --max-time 10 --cacert "$ROCK_LOCAL_REGISTRY_CA_FILE" "https://$ROCK_LOCAL_REGISTRY_HOST/v2/" >/dev/null
CGO_ENABLED=0 GOBIN="$state/tools" go install github.com/google/go-containerregistry/cmd/crane@v0.22.0
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$state/tools/fixture-app" "$root/dev/k3s/ci-fixture/app/main.go"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$state/tools/verify" "$root/dev/k3s/ci-fixture/verify/"*.go
cp "$ROCK_LOCAL_REGISTRY_CA_FILE" "$state/tools/ca.crt"
image=localhost:15002/rock-dev/ci-fixture
DOCKER_BUILDKIT=1 docker build --build-context "fixture_inputs=$state/tools" --build-arg "FIXTURE_REGISTRY=$ROCK_LOCAL_REGISTRY_HOST" -t "$image:local" "$root/dev/k3s/ci-fixture"
docker push "$image:local"
pinned=$(docker image inspect "$image:local" --format '{{range .RepoDigests}}{{println .}}{{end}}' | grep -E "^$image@sha256:[a-f0-9]{64}$")
printf 'export ROCK_LOCAL_CI_FIXTURE_IMAGE=%q\nexport ROCK_K3S_SMOKE_COMMIT=%q\n' "$pinned" 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d > "$state/ci-fixture.env"
printf '%s\n' "$pinned"

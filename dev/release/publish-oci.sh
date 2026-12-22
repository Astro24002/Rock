#!/usr/bin/env bash
set -euo pipefail

version=${1:?expected release version}
[[ $version =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$ ]]
registry=ghcr.io/astro24002
image=$registry/rock-server:$version
chart=oci://$registry/charts/rock
archive=rock-$version.tgz
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cd dist
sha256sum -c SHA256SUMS
docker load -i "rock-server-$version-linux-amd64.tar.gz"
# The config digest covers the image configuration and uncompressed layer hashes.
image_id() { docker image inspect --format '{{.Id}}' "$1"; }
expected=$(image_id "rock-server:$version")

# On a retry, accept identical content but never replace a different versioned asset.
missing() {
  cat "$tmp/error" >&2
  grep -Eiq 'manifest unknown|MANIFEST_UNKNOWN|: not found|404 Not Found' "$tmp/error"
}
if docker pull "$image" 2>"$tmp/error"; then
  [[ $(image_id "$image") == "$expected" ]] || { echo 'Image tag already differs' >&2; exit 1; }
else
  missing
  docker tag "rock-server:$version" "$image"
  if ! docker push "$image"; then
    # A new GHCR repository can briefly report an unknown blob during upload.
    sleep 5
    docker push "$image"
  fi
  docker pull "$image"
  [[ $(image_id "$image") == "$expected" ]]
fi
if ! helm pull "$chart" --version "$version" --destination "$tmp" 2>"$tmp/error"; then
  missing
  # Publish directly to the tag. Helm 3.18's digest-then-tag operation returned
  # a 404 on GHCR. Keep Helm's config and chart media types and the original tgz.
  helm show chart "$archive" | /usr/bin/python3 -c 'import json,sys,yaml; json.dump(yaml.safe_load(sys.stdin),sys.stdout)' > "$tmp/chart.json"
  oras push "$registry/charts/rock:$version" \
    --config "$tmp/chart.json:application/vnd.cncf.helm.config.v1+json" \
    --annotation "org.opencontainers.image.source=https://github.com/Astro24002/Rock" \
    --annotation "org.opencontainers.image.version=$version" \
    "$archive:application/vnd.cncf.helm.chart.content.v1.tar+gzip"
  helm pull "$chart" --version "$version" --destination "$tmp"
fi
cmp "$archive" "$tmp/$archive"
echo "Verified $image and $chart:$version"

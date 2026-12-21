#!/bin/sh
set -eu
test "$#" -eq 7
repository=$1
branch=$2
commit=$3
run=$4
registry=$5
namespace=$6
user=$7
test "$repository" = https://github.com/octocat/Hello-World.git
test "$branch" = master
test "$registry" = "$ROCK_FIXTURE_REGISTRY"
test "$namespace" = rock-ci
printf '%s' "$commit" | grep -Eq '^[a-f0-9]{40}$'
printf '%s' "$run" | grep -Eq '^[a-f0-9-]{36}$'
case "$user" in 1000:1000|0:0) ;; *) exit 2 ;; esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/repo" "$tmp/root/source"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
git -C "$tmp/repo" init -q
git -C "$tmp/repo" -c http.followRedirects=false -c http.sslVerify=true -c protocol.allow=never -c protocol.https.allow=always fetch --no-tags "$repository" "refs/heads/$branch"
git -C "$tmp/repo" merge-base --is-ancestor "$commit" FETCH_HEAD
git -C "$tmp/repo" show "$commit:README" > "$tmp/root/source/README"
printf '%s' "$commit" > "$tmp/root/source/commit"
printf '%s' "$run" > "$tmp/root/source/run"
cp /fixture-app "$tmp/root/app"
chmod 0555 "$tmp/root/app"
chmod 0444 "$tmp/root/source/README" "$tmp/root/source/commit" "$tmp/root/source/run"
readme_digest=$(sha256sum "$tmp/root/source/README" | cut -d ' ' -f 1)
tar -C "$tmp/root" -cf "$tmp/layer.tar" app source

# The test build packages a checked-out source file with a real static HTTP app.
# Crane performs OCI layer creation, registry publication and image configuration.
ref="$registry/$namespace/fixture:$run"
crane append --oci-empty-base --new_layer "$tmp/layer.tar" --new_tag "$ref-staging" --platform linux/amd64
crane mutate "$ref-staging" --tag "$ref" --user "$user" --entrypoint /app --set-platform linux/amd64 \
  --label "org.opencontainers.image.revision=$commit" --label "rock.dev.source-sha256=$readme_digest" --label "rock.dev.ci-run=$run"
digest=$(crane digest "$ref")
printf '%s' "$digest" | grep -Eq '^sha256:[a-f0-9]{64}$'
printf '%s' "$ref" > /tmp/artifact-reference
printf '%s' "$digest" > /tmp/artifact-digest

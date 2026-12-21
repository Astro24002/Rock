#!/usr/bin/env bash
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
state="$root/.local/k3s/registry"
config=${1:-$HOME/.kube/config}
kube() { kubectl --kubeconfig="$config" --request-timeout=60s -n rock-dev-ci "$@"; }
case "$(kube config view --minify -o 'jsonpath={.clusters[0].cluster.server}')" in
  https://127.0.0.1:6443|https://localhost:6443) ;;
  *) printf 'Refusing non-local K3s endpoint.\n' >&2; exit 1 ;;
esac
test "$(kube get ns rock-dev-ci -o 'jsonpath={.metadata.labels.rock\.dev/purpose}')" = local-k3s-development
mkdir -p -- "$state"
chmod 700 -- "$state"
kube apply --server-side --field-manager=rock-local-registry -f "$root/dev/k3s/registry.yaml"
ip=$(kube get svc rock-dev-registry -o 'jsonpath={.spec.clusterIP}')
if [[ ! $ip =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  printf 'Expected an IPv4 ClusterIP.\n' >&2
  exit 1
fi
if [[ ! -s $state/ca.key && ! -s $state/ca.crt ]]; then
  openssl req -x509 -newkey rsa:3072 -nodes -days 365 -subj '/CN=Rock Local Registry Development CA' \
    -keyout "$state/ca.key" -out "$state/ca.crt" 2>/dev/null
fi
test -s "$state/ca.key" && test -s "$state/ca.crt"
openssl req -newkey rsa:2048 -nodes -subj '/CN=rock-dev-registry.rock-dev-ci.svc' -keyout "$state/tls.key" -out "$state/tls.csr" 2>/dev/null
printf 'subjectAltName=IP:%s,DNS:rock-dev-registry.rock-dev-ci.svc,DNS:rock-dev-registry.rock-dev-ci.svc.cluster.local\nextendedKeyUsage=serverAuth\n' "$ip" > "$state/tls.ext"
openssl x509 -req -in "$state/tls.csr" -CA "$state/ca.crt" -CAkey "$state/ca.key" -CAcreateserial -days 30 -extfile "$state/tls.ext" -out "$state/tls.crt" 2>/dev/null
kube create secret tls rock-dev-registry-tls --cert="$state/tls.crt" --key="$state/tls.key" --dry-run=client -o yaml | kube apply --server-side --field-manager=rock-local-registry -f -
kube rollout restart deployment/rock-dev-registry
kube rollout status deployment/rock-dev-registry --timeout=120s
curl -fsS --max-time 10 --retry 10 --retry-connrefused --retry-delay 1 --cacert "$state/ca.crt" "https://$ip:5000/v2/"
printf '\n'
printf 'export ROCK_LOCAL_REGISTRY_HOST=%q\nexport ROCK_LOCAL_REGISTRY_CA_FILE=%q\n' "$ip:5000" "$state/ca.crt" > "$state/connection.env"
printf 'Local HTTPS Registry: %s:5000\n' "$ip"

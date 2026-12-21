#!/usr/bin/env bash
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
state="$root/.local/k3s/registry"
if [[ ${1:-} != --restart ]]; then
  printf 'Usage: bash dev/k3s/trust-registry.sh --restart [kubeconfig]\nInstalls a development Registry CA and restarts local K3s.\n' >&2
  exit 1
fi
config=${2:-$HOME/.kube/config}
kube() { kubectl --kubeconfig="$config" --request-timeout=20s -n rock-dev-ci "$@"; }
case "$(kube config view --minify -o 'jsonpath={.clusters[0].cluster.server}')" in
  https://127.0.0.1:6443|https://localhost:6443) ;;
  *) printf 'Refusing non-local K3s endpoint.\n' >&2; exit 1 ;;
esac
test "$(kube get ns rock-dev-ci -o 'jsonpath={.metadata.labels.rock\.dev/purpose}')" = local-k3s-development
ip=$(kube get svc rock-dev-registry -o 'jsonpath={.spec.clusterIP}')
[[ $ip =~ ^10\.43\.[0-9]+\.[0-9]+$ ]]
curl -fsS --max-time 10 --cacert "$state/ca.crt" "https://$ip:5000/v2/" >/dev/null
dest=/etc/rancher/k3s/registries.yaml
ca=/etc/rancher/k3s/rock-dev-registry-ca.crt
printf 'configs:\n  "%s:5000":\n    tls:\n      ca_file: %s\n' "$ip" "$ca" > "$state/registries.yaml"
printf 'This operation installs %s and %s and restarts the local k3s service.\n' "$dest" "$ca"
sudo -v
if sudo test -e "$dest" && ! sudo cmp -s "$state/registries.yaml" "$dest"; then
  printf 'Existing registry configuration differs; refusing replacement. Merge %s manually.\n' "$state/registries.yaml" >&2
  exit 1
fi
if sudo test -e "$ca" && ! sudo cmp -s "$state/ca.crt" "$ca"; then
  printf 'Existing CA differs; refusing replacement.\n' >&2
  exit 1
fi
sudo install -d -m 0755 /etc/rancher/k3s
sudo install -m 0644 "$state/ca.crt" "$ca"
sudo install -m 0600 "$state/registries.yaml" "$dest"
sudo systemctl restart k3s
kube wait --for=condition=Ready node --all --timeout=180s

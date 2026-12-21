#!/usr/bin/env bash
# Run as the development user. Pass a local administrator kubeconfig or use sudo.
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
state="$root/.local/k3s"
admin_config=/etc/rancher/k3s/k3s.yaml

if [[ $EUID == 0 ]]; then
  printf 'Run this script as the development user, not root.\n' >&2
  exit 1
fi
case $# in
  0)
    if ! sudo -n true 2>/dev/null; then sudo -v; fi
    admin_command=(sudo -n /usr/local/bin/k3s kubectl --kubeconfig="$admin_config")
    ;;
  1)
    admin_command=(/usr/local/bin/k3s kubectl --kubeconfig="$1")
    ;;
  *) printf 'Usage: bash dev/k3s/connect.sh [local-admin-kubeconfig]\n' >&2; exit 1 ;;
esac
admin() {
  "${admin_command[@]}" --request-timeout=15s "$@"
}

endpoint=$(admin config view --minify -o 'jsonpath={.clusters[0].cluster.server}')
case "$endpoint" in
  https://127.0.0.1:6443|https://localhost:6443) ;;
  *) printf 'Refusing non-local or unexpected K3s endpoint.\n' >&2; exit 1 ;;
esac

admin get nodes -o wide
admin get storageclass
admin get nodes -o 'custom-columns=NODE:.metadata.name,POD-CIDRS:.spec.podCIDRs'
admin -n default get service kubernetes
admin -n kube-system get pods -l k8s-app=kube-dns

for namespace in rock-dev-system rock-dev-workspaces rock-dev-delivery; do
  existing=$(admin get namespace "$namespace" --ignore-not-found -o name)
  if [[ -n $existing ]]; then
    purpose=$(admin get namespace "$namespace" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}')
    if [[ $purpose != local-k3s-development ]]; then
      printf 'Refusing existing namespace %s without Rock development ownership.\n' "$namespace" >&2
      exit 1
    fi
  fi
done
for kind in clusterrole clusterrolebinding; do
  name=rock-local-k3s-delivery-namespace-read
  existing=$(admin get "$kind" "$name" --ignore-not-found -o name)
  if [[ -n $existing && $(admin get "$kind" "$name" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') != local-k3s-development ]]; then
    printf 'Refusing existing %s %s without Rock development ownership.\n' "$kind" "$name" >&2
    exit 1
  fi
done

admin apply --server-side --field-manager=rock-local-k3s -f "$root/dev/k3s/workspace-access.yaml"
admin apply --server-side --field-manager=rock-local-k3s -f "$root/dev/k3s/delivery-access.yaml"

mkdir -p -- "$state"
chmod 700 -- "$state"
stage=$(mktemp -d "$state/.credentials.XXXXXX")
trap 'rm -f -- "$stage/ca.crt" "$stage/worker.token" "$stage/reader.token" "$stage/worker.kubeconfig" "$stage/reader.kubeconfig" "$stage/delivery-writer.token" "$stage/delivery-reader.token" "$stage/delivery-writer.kubeconfig" "$stage/delivery-reader.kubeconfig" "$stage/connection.env"; rmdir -- "$stage"' EXIT
admin config view --raw --minify -o 'jsonpath={.clusters[0].cluster.certificate-authority-data}' | base64 -d > "$stage/ca.crt"
openssl x509 -in "$stage/ca.crt" -noout >/dev/null
for role in worker reader delivery-writer delivery-reader; do
  account="workspace-$role"
  namespace=rock-dev-workspaces
  if [[ $role == delivery-* ]]; then
    account=$role
    namespace=rock-dev-delivery
  fi
  admin -n rock-dev-system create token "$account" --duration=8h > "$stage/$role.token"
  test -s "$stage/$role.token"
  printf '%s\n' 'apiVersion: v1' 'kind: Config' 'clusters:' '- name: local-k3s' '  cluster:' \
    "    server: $endpoint" '    certificate-authority: ca.crt' 'users:' "- name: $account" '  user:' \
    "    tokenFile: $role.token" 'contexts:' '- name: rock-local-k3s' '  context:' '    cluster: local-k3s' \
    "    user: $account" "    namespace: $namespace" 'current-context: rock-local-k3s' > "$stage/$role.kubeconfig"
done

worker=(/usr/local/bin/k3s kubectl --kubeconfig="$stage/worker.kubeconfig" --request-timeout=15s)
reader=(/usr/local/bin/k3s kubectl --kubeconfig="$stage/reader.kubeconfig" --request-timeout=15s)
"${worker[@]}" auth can-i create pods
"${worker[@]}" auth can-i create persistentvolumeclaims
"${worker[@]}" auth can-i create secrets
"${worker[@]}" auth can-i update configmaps
"${reader[@]}" get networkpolicy rock-workspace-default-deny -o name
for check in 'create pods' 'get secrets' 'update configmaps'; do
  read -r verb resource <<< "$check"
  if [[ $("${reader[@]}" auth can-i "$verb" "$resource") != no ]]; then
    printf 'Unexpected reader permission: %s\n' "$check" >&2
    exit 1
  fi
done
if [[ $("${worker[@]}" auth can-i create pods --subresource=exec) != no || $("${worker[@]}" auth can-i get pods --subresource=exec) != no ]]; then
  printf 'Unexpected worker Pod exec permission.\n' >&2
  exit 1
fi
if [[ $("${worker[@]}" auth can-i create pods -n default) != no ]]; then
  printf 'Unexpected worker access outside development namespace.\n' >&2
  exit 1
fi
delivery_writer=(/usr/local/bin/k3s kubectl --kubeconfig="$stage/delivery-writer.kubeconfig" --request-timeout=15s)
delivery_reader=(/usr/local/bin/k3s kubectl --kubeconfig="$stage/delivery-reader.kubeconfig" --request-timeout=15s)
"${delivery_writer[@]}" auth can-i create deployments
"${delivery_writer[@]}" auth can-i patch services
"${delivery_reader[@]}" get namespace kube-system rock-dev-delivery -o name
"${delivery_reader[@]}" auth can-i list deployments
if [[ $("${delivery_reader[@]}" auth can-i create deployments) != no || $("${delivery_writer[@]}" auth can-i create deployments -n default) != no ]]; then
  printf 'Unexpected delivery permissions.\n' >&2
  exit 1
fi

printf 'export ROCK_K8S_API_URL=%q\nexport ROCK_K8S_CA_FILE=%q\nexport ROCK_K8S_TOKEN_FILE=%q\n' \
  "$endpoint" "$state/ca.crt" "$state/worker.token" > "$stage/connection.env"
for file in ca.crt worker.token reader.token worker.kubeconfig reader.kubeconfig delivery-writer.token delivery-reader.token delivery-writer.kubeconfig delivery-reader.kubeconfig connection.env; do
  mv -f -- "$stage/$file" "$state/$file"
done
printf 'Rock local K3s credentials: %s\n' "$state"
printf 'Worker and reader have separate short-lived tokens. Re-run this script to renew.\n'

#!/usr/bin/env bash
# Install the pinned, namespace-scoped controller on only the local K3s cluster.
set -euo pipefail
umask 077

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
state="$root/.local/k3s/argo"
config=${1:-$HOME/.kube/config}
version=v4.1.8
checksum=e8bec874f49963a5e22ab6d0613eab0493f06f0e76bac63d52938d4a7102fcb8
namespace=rock-dev-ci
kube() { kubectl --kubeconfig="$config" --request-timeout=60s "$@"; }

endpoint=$(kube config view --minify -o 'jsonpath={.clusters[0].cluster.server}')
case "$endpoint" in
  https://127.0.0.1:6443|https://localhost:6443) ;;
  *) printf 'Refusing non-local K3s endpoint.\n' >&2; exit 1 ;;
esac
existing=$(kube get ns "$namespace" --ignore-not-found -o name)
if [[ -n $existing && $(kube get ns "$namespace" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') != local-k3s-development ]]; then
  printf 'Refusing existing namespace without Rock development ownership.\n' >&2
  exit 1
fi

mkdir -p -- "$state"
chmod 700 -- "$state"
manifest="$state/namespace-install.yaml"
if [[ ! -f $manifest ]]; then
  curl -fsSL --max-time 120 -o "$manifest" "https://github.com/argoproj/argo-workflows/releases/download/$version/namespace-install.yaml"
fi
printf '%s  %s\n' "$checksum" "$manifest" | sha256sum -c -

# CRDs and PriorityClass are cluster-scoped even in the namespace install.
# Refuse to adopt another installation's existing resources.
cluster_resources=(clusterworkflowtemplates.argoproj.io cronworkflows.argoproj.io workflowartifactgctasks.argoproj.io workfloweventbindings.argoproj.io workflows.argoproj.io workflowtaskresults.argoproj.io workflowtasksets.argoproj.io workflowtemplates.argoproj.io)
for name in "${cluster_resources[@]}"; do
  existing=$(kube get crd "$name" --ignore-not-found -o name)
  if [[ -n $existing && $(kube get crd "$name" -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') != local-k3s-development ]]; then
    printf 'Refusing existing CRD %s without Rock development ownership.\n' "$name" >&2
    exit 1
  fi
done
existing=$(kube get priorityclass workflow-controller --ignore-not-found -o name)
if [[ -n $existing && $(kube get priorityclass workflow-controller -o 'jsonpath={.metadata.labels.rock\.dev/purpose}') != local-k3s-development ]]; then
  printf 'Refusing existing workflow-controller PriorityClass.\n' >&2
  exit 1
fi

kube apply --server-side --field-manager=rock-local-argo -f "$root/dev/k3s/argo-access.yaml"
kube -n "$namespace" apply --server-side --field-manager=rock-local-argo -f "$manifest"
for name in "${cluster_resources[@]}"; do
  kube label crd "$name" rock.dev/purpose=local-k3s-development --overwrite
done
kube label priorityclass workflow-controller rock.dev/purpose=local-k3s-development --overwrite
kube wait --for=condition=Established --timeout=90s crd/workflows.argoproj.io crd/workflowtemplates.argoproj.io crd/workflowtaskresults.argoproj.io

ip=$(kube -n "$namespace" get svc argo-server -o 'jsonpath={.spec.clusterIP}')
if [[ ! $ip =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  printf 'Expected an IPv4 ClusterIP for this local test.\n' >&2
  exit 1
fi
if [[ ! -s $state/ca.key && ! -s $state/ca.crt ]]; then
  openssl req -x509 -newkey rsa:3072 -nodes -days 365 -subj '/CN=Rock Local Argo Development CA' \
    -keyout "$state/ca.key" -out "$state/ca.crt" 2>/dev/null
fi
test -s "$state/ca.key" && test -s "$state/ca.crt"
openssl req -newkey rsa:2048 -nodes -subj '/CN=argo-server.rock-dev-ci.svc' -keyout "$state/tls.key" -out "$state/tls.csr" 2>/dev/null
printf 'subjectAltName=IP:%s,DNS:argo-server.rock-dev-ci.svc,DNS:argo-server.rock-dev-ci.svc.cluster.local,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' "$ip" > "$state/tls.ext"
openssl x509 -req -in "$state/tls.csr" -CA "$state/ca.crt" -CAkey "$state/ca.key" -CAcreateserial -days 30 -extfile "$state/tls.ext" -out "$state/tls.crt" 2>/dev/null
kube -n "$namespace" create secret tls rock-dev-argo-tls --cert="$state/tls.crt" --key="$state/tls.key" --dry-run=client -o yaml | kube -n "$namespace" apply --server-side --field-manager=rock-local-argo -f -

kube -n "$namespace" patch deployment argo-server --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/args","value":["server","--namespaced","--auth-mode=client","--tls-certificate-secret-name=rock-dev-argo-tls"]}]'
kube -n "$namespace" rollout restart deployment/argo-server
kube -n "$namespace" rollout status deployment/workflow-controller --timeout=240s
kube -n "$namespace" rollout status deployment/argo-server --timeout=240s

kube -n "$namespace" create token rock-ci-client --duration=8h > "$state/client.token"
test -s "$state/client.token"
kube auth can-i create workflows.argoproj.io --as="system:serviceaccount:$namespace:rock-ci-client" -n "$namespace"
if [[ $(kube auth can-i create workflows.argoproj.io --as="system:serviceaccount:$namespace:rock-ci-client" -n default) != no ]]; then
  printf 'Unexpected cross-namespace workflow permission.\n' >&2
  exit 1
fi
printf 'export ROCK_LOCAL_ARGO_URL=%q\nexport ROCK_LOCAL_ARGO_CA_FILE=%q\nexport ROCK_LOCAL_ARGO_TOKEN_FILE=%q\nexport ROCK_LOCAL_ARGO_NAMESPACE=%q\n' \
  "https://$ip:2746" "$state/ca.crt" "$state/client.token" "$namespace" > "$state/connection.env"
printf 'Local Argo endpoint: https://%s:2746\nConnection files: %s\n' "$ip" "$state"

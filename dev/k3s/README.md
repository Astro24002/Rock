# Local K3s development

Rock uses the developer machine's local K3s for real Kubernetes integration tests. The normal application database and production settings are not changed by this setup. Always specify the kubeconfig; never use an unrelated remote context.

## Persistent test and staging

Use the local K3s context only. The development release `rock` runs in
`rock-dev`. The published RC release `rock` in `rock-rc` stays
stopped between manual checks. The old R5 installations are parked, not test
targets. There is no scheduled local Argo deployment or acceptance job.

```bash
export KUBECONFIG=$HOME/.kube/config
bash dev/k3s/environments/run.sh test
kubectl -n rock-dev port-forward --address 127.0.0.1 svc/rock-server 18096:80
```

Use http://127.0.0.1:18096 for development. Keep the host Docker registry
`rock-k3s-dev-registry` on loopback port 15002 available for development
image pulls. This is **not** the disposable CI registry in `rock-dev-ci`.
See [manual RC startup, checks and shutdown](environments/README.md) for
http://localhost:18098. Different hosts isolate cookies. Never expose these
ports to the LAN. Restart port forwards after Pod replacement.

The candidate Chart is `0.6.0-rc.3` (schema 73). Use the [PostgreSQL cutover guide](../../charts/rock/README.md#原地升级) before upgrading from MariaDB; the old reset runner is not supported. Both `0.6.0-dev.1` and
`0.5.0` use schema 69. Use matching images; never roll back the server on a
migrated database. See [source snapshot storage](../../charts/rock/README.md#开发版源码快照)
for the optional server-only PVC (`--set sourceSnapshots.enabled=true`).
Smoke checks use the running version: dev.4 (schema 66), dev.5 (schema 67)
and dev.6 check `/admin/registries` and anonymous API denial. Only dev.4
serves `/admin/artifacts`; the disposable web drill expects 404 there on
dev.5 and dev.6. To check the working tree offline:

```bash
export HELM=.local/k3s/tools/helm
"$HELM" lint charts/rock --strict
python3 -B dev/k3s/check-chart.py charts/rock
python3 -B -m unittest discover -s dev/k3s/environments -v
# Optional offline comparison: candidate first, retained baseline second.
python3 -B dev/k3s/check-chart.py charts/rock /path/to/rock-0.6.0-dev.1.tgz
```

On fresh schema 56+ disposable resource drills, `ROCK_DRILL_RESOURCES=1 ROCK_DRILL_WORKSPACE=1` also exercises creation. The drill temporarily grants `create` on the ten supported types within the disposable namespace. All ten Form templates must pass Kubernetes dry-run. Only ConfigMaps and a Service are persisted via Form, JSON and YAML. The drill checks missing, changed and replayed receipts, conflict handling and UID navigation. Admin and developer each create a ConfigMap; release manager and viewer must receive 403 on both endpoints. The drill removes its extra binding before revocation checks.

For builds with native Kubernetes wide tables, also set `ROCK_DRILL_WIDE=1`. This checks the server's columns against browser headers, Pod log actions, Deployment column order, configuration counts and Event message/source visibility. Optional `ROCK_DRILL_SCREENSHOTS` files may contain raw event messages and hostnames; keep them local.

### External grants on the development host

The RC installation uses `rbac.create=false`. The old `rock-test` and `rock-staging` server cluster-admin bindings have been removed. Do not recreate them, even when restoring an old release. The development installation uses Chart-managed permissions.

A Helm release can still be listed as deployed after scaling to zero. Verify the running set using `kubectl get deploy,sts -A` and check that all retained PVCs remain bound.

## Development identities

```bash
bash dev/k3s/connect.sh "$HOME/.kube/config"
```

The script accepts only the loopback K3s API, verifies namespace ownership, and creates dedicated development resources:

- `rock-dev-system`: trusted worker and reader identities.
- `rock-dev-workspaces`: Workspace Pods, PVCs, private credential Secrets and network policies. Restricted Pod Security and default-deny networking are enabled.
- `rock-dev-delivery`: isolated non-production delivery and observation target. Separate writer and reader credentials have no access to other workload namespaces.

Credentials and the CA are in `.local/k3s/` (owner-only permissions), excluded from Git. Tokens request an eight-hour lifetime; rerun `connect.sh` to renew them. Use `worker.kubeconfig`, `reader.kubeconfig`, `delivery-writer.kubeconfig`, or `delivery-reader.kubeconfig` for explicit scoped commands. These are service identities, not the administrator kubeconfig. Do not publish or log their contents. The reader cannot retrieve Workspace Secrets.

## Workspace runtime

On this single-node development machine, a loopback-only registry at `localhost:15002` holds the Git helper, runtime fixture and code-server images. The ignored `.local/k3s/workspace.json` selects `local-path`, the actual node Pod CIDR, protected private-network ranges and the observed GitHub HTTPS destination. It is a local test configuration, not a portable production default. See [runtime configuration](../../docs/rock/workspace-plan.md#kubernetes-运行配置). Recheck node/service ranges, Git destinations and image digests when provisioning another cluster.

```bash
source .local/k3s/connection.env
export ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE="$PWD/.local/k3s/workspace.json"
export ROCK_K3S_SMOKE=1
export ROCK_K3S_SMOKE_IMAGE='localhost:15002/rock-dev/runtime-fixture@sha256:50710bc78d87bc0fcfe376dcb2170ca9aface3567f6b99041c79fcd1a6d7cad1'
export ROCK_K3S_SMOKE_COMMIT=7fd1a60b01f91b314f59955a4e4d4e80d8edf11d
(cd backend && go test -v -count=1 -run '^TestK3sWorkspaceLifecycle$' ./internal/controlplane/workspaceruntime)
```

For the real code-server test on this machine set `ROCK_K3S_SMOKE_CODE_SERVER=1` and use `localhost:15002/rock-dev/code-server@sha256:05a72dfb69bd66a9eb36eced938ac678bed5e29e2c064fff9bb82c0c9779f69b`. The opt-in test creates its own Workspace UUID, checks actual HTTPS Git checkout and IDE/SSH readiness, pauses and resumes with the same PVC, and recycles compute/network resources. Set `ROCK_K3S_SMOKE_SSH=1` as well to test real SSH login, revoked-key denial and preserved host identity after resume. Public-key projection can take up to a kubelet synchronization interval; the SSH smoke test may take several minutes. PVC retention is intentional; a local administrator can delete the exact test PVC after inspection. `ROCK_K3S_SMOKE_KEEP=1` leaves the test running for manual inspection.

The complete Gateway integration test uses the actual Worker with an isolated test database, switches to the reader credential for Gateway operations, and tests the Web IDE HTTP proxy, strict SSH host verification, ProxyJump command execution and immediate gateway denial/disconnection after key revocation:

```bash
export ROCK_K3S_GATEWAY_SMOKE=1
export ROCK_K3S_READER_TOKEN_FILE="$PWD/.local/k3s/reader.token"
export ROCK_K3S_SMOKE_IMAGE='localhost:15002/rock-dev/code-server@sha256:05a72dfb69bd66a9eb36eced938ac678bed5e29e2c064fff9bb82c0c9779f69b'
(cd backend && go test -v -count=1 -run '^TestK3sSandboxGateways$' ./internal/controlplane/persistence)
```

For a dedicated Worker process use the same runtime configuration and `--workspace-backend kubernetes`. API/Gateway use the same runtime JSON, but their Kubernetes token file should point to `reader.token`. The current host-based smoke test uses host-to-Pod connectivity; a cluster-hosted Worker/Gateway should run in `rock-dev-system` with `rock.dev/workspace-access: "true"`. Existing application previews are not automatically switched to the new backend. Actual browser editing and optional AI integration remain separate acceptance work.

## Packaged Helm release drill

Use Linux/amd64, Helm 3, Docker, Node 24, OpenSSL, jq and the local K3s registry from the Delivery setup below. Run from the repository root. For the v0.1.0 baseline and upgrade path only, load the published image and chart as described in the [release notes](../../docs/rock/releases/v0.1.0.md). Use **registry manifest digests**, not archive checksums. The following historical commands require the v0.2.0 source checkout. For RC.2 use the [PostgreSQL drill](#postgresql-preview-drill).

```bash
repo=localhost:15002/rock-dev
docker pull mariadb:11.4
docker tag mariadb:11.4 "$repo/helm-mariadb:11.4"
docker push "$repo/helm-mariadb:11.4"
docker build -f backend/Dockerfile.controlplane -t "$repo/rock-server:r2" .
docker push "$repo/rock-server:r2"
export ROCK_SERVER_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/rock-server:r2")
helm package charts/rock --destination charts
bash dev/k3s/drill-helm.sh charts/rock-0.2.0.tgz

# Optional v0.1.0 baseline and cross-version upgrade
docker tag rock-controlplane:0.1.0 "$repo/helm-rock:0.1.0"
docker push "$repo/helm-rock:0.1.0"
nginx=docker.io/bitnami/nginx@sha256:8247b8d624ed40aee8ec78875d2ff6b0f89bcace46aef7b6508f648b25f53d08
docker pull "$nginx"
docker tag "$nginx" "$repo/helm-nginx:0.1.0"
docker push "$repo/helm-nginx:0.1.0"
export ROCK_HELM_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/helm-rock:0.1.0")
export ROCK_NGINX_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/helm-nginx:0.1.0")
bash dev/k3s/drill-helm.sh rock-0.1.0.tgz
bash dev/k3s/drill-helm.sh rock-0.1.0.tgz charts/rock-0.2.0.tgz
python3 dev/k3s/check-chart.py charts/rock-0.2.0.tgz rock-0.1.0.tgz
```

The drill creates a disposable namespace and database. It checks schema 52, Web routes, login, team access and body limits after installation, upgrade and rollback, then uninstalls and deletes the namespace after checking its UID. Two chart arguments check the old resource identity, incompatible values and removal of the proxy. Set `ROCK_PLAYWRIGHT_MODULE` to the installed Playwright module path for Chromium registration/login checks on the candidate via loopback port `ROCK_DRILL_PORT` (default 18097). The offline chart comparison requires PyYAML. Neither check proves a business database restore or reverses schema changes. After hard interruption inspect the printed namespace and its `rock.dev/purpose=local-helm-drill` label before cleanup.

### Disposable login and first-login coverage

`drill-helm.sh` runs without a terminal by default. For charts with a built-in admin it installs with `bootstrap.enabled=false` **only in the newly created local drill namespace**. A short-lived Pod runs the candidate's file-based `controlplane-bootstrap` against the empty drill database with a random password. It has no service account token. The script deletes that Pod and the fixture Secret before testing normal password login and browser sessions. The account disappears with the database. Older charts retain their original bootstrap Secret flow. Never use this procedure on an existing installation.

For R5 standalone candidates, add `ROCK_DRILL_PLATFORM_ONLY=1` to the automated drill. The disposable file fixture omits the business team. The drill checks zero initial teams and memberships, verifies that creating a team does not grant project access, then grants explicit membership before running the usual checks. This mode works with `ROCK_DRILL_RESOURCES=1`; do not combine it with old releases, upgrade pairs, TLS, private HTTP, Headlamp or manual login.

To test real first login separately, run `ROCK_DRILL_FIRST_LOGIN=1 bash dev/k3s/drill-helm.sh "$candidate"` in a terminal with the usual image digest settings. Enter the initial admin password at the hidden prompt. On builds with CAPTCHA, open the temporary PNG and enter its five digits before the challenge expires. The drill checks that no session is granted before the change and that the old password then fails. For automated challenge expiry, refresh, failed attempts and replay protection run `go test -count=1 -run TestInitialPasswordChallenge ./internal/controlplane/httpapi` from `backend`. The drill flag is not a server or Helm setting. Neither persistent environment uses it.

<a id="native-resource-reader-drill-r4-01-to-r4-04"></a>
<a id="native-resource-reader-drill-r4-01-to-r4-07"></a>

### Native resource reader drill (R4-01 to R4-13)

Use the local K3s, Chromium and loopback registry as above. Mirror the v0.3.0 server, Headlamp and fault fixture as in the R3 drill. Package the candidate and build its matching server under a separate tag in `localhost:15002/rock-dev/rock-server`. Use local registry digests. Run each command separately. The upgrade starts with a real Headlamp reader, diagnoses the fault, upgrades without the proxy and revokes the trial identity before repeating the same diagnosis natively.

For builds **after** RC.2 set `ROCK_DRILL_WORKSPACE=1` to require the Events directory entry, UID navigation and four-role event tests. Set `ROCK_DRILL_SCREENSHOTS` to a private directory for failure and recovery screenshots.

```bash
export ROCK_DRILL_RESOURCES=1 ROCK_SERVER_DIGEST=sha256:...
export ROCK_PLAYWRIGHT_MODULE=/absolute/path/to/node_modules/playwright
candidate=rock-0.4.0.tgz
ROCK_DRILL_WORKSPACE=1 ROCK_DRILL_WIDE=1 ROCK_DRILL_OVERWRITE=1 ROCK_DRILL_TAG_FIRST=1 bash dev/k3s/drill-helm.sh "$candidate"
ROCK_DRILL_030_DIGEST=sha256:... ROCK_HEADLAMP_DIGEST=sha256:... bash dev/k3s/drill-helm.sh rock-0.3.0.tgz "$candidate"
ROCK_RC2_DIGEST=sha256:... ROCK_DRILL_REQUIRE_METRICS=1 bash dev/k3s/drill-helm.sh rock-0.3.2-rc.2.tgz "$candidate"
unset ROCK_DRILL_RESOURCES
```

Requires permission to create a temporary ClusterRole and ClusterRoleBinding restricted to `get` on the generated Namespace by name. Both have that Namespace as their owner. A temporary namespaced Role grants list access to 12 resource types, including Secrets **only in this disposable namespace**, events, workload reads, Pod logs and metrics. Schema 56 checks audited Pod logs for all four roles, viewer denial for ConfigMap and Secret lists and YAML, redaction, UID replacement and revocation. Older releases still exercise the legacy switches. Do not reuse this Role on real data. The optional RC2 check above requires metrics-server with live samples. Run `bash dev/k3s/drill-delivery.sh --web "$HOME/.kube/config"` separately for the complete delivery regression.

The drill checks seven workload APIs, a non-Rock Deployment, Pod details, Service ports, Ingress routes, ConfigMap and Secret metadata redaction, a Pending PVC, browser navigation and revoking all 12 list permissions. The synthetic Service has no selector. Ingress and PVC use nonexistent classes to avoid real routing or provisioning. `ROCK_DRILL_SCREENSHOT` and `ROCK_DRILL_NETWORK_SCREENSHOT` optionally save Pod and Ingress detail screenshots. On interruption inspect the printed namespace and both `<namespace>-uid` objects before cleanup; verify the UID and owner references before deleting anything.

### Single-server candidate acceptance

Use the same packaged chart and three registry digest variables from above. Build the host assets from the same checkout. Install Playwright with Chromium and export `ROCK_PLAYWRIGHT_MODULE` as an absolute path. The TLS run requires curl, K3s Traefik with its `traefik.io/v1alpha1` Middleware provider, and port-forward permission on `kube-system/traefik`. Use only the dedicated local development cluster.

```bash
make frontend-build
export ROCK_DRILL_COMPARE_WEB=1
sha256sum charts/rock-0.2.0.tgz rock-0.1.0.tgz
ROCK_DRILL_TLS=1 bash dev/k3s/drill-helm.sh charts/rock-0.2.0.tgz
ROCK_DRILL_FAULT=1 bash dev/k3s/drill-helm.sh rock-0.1.0.tgz charts/rock-0.2.0.tgz
# After provisioning the separate Delivery fixtures below:
bash dev/k3s/drill-delivery.sh --web "$HOME/.kube/config"
```

The fresh install uses a temporary `.test` host, a one-day certificate and a loopback-only Traefik middleware. Curl verifies the certificate, hostname and direct ingress rejection. Chromium pins the temporary public key and reaches the TLS endpoint via a local port-forward. The upgrade run forwards directly to the candidate Service. It deliberately references a missing ConfigMap with migrations off, checks the mount failure and Helm atomic recovery to revision 2, then restores revision 1 explicitly.

Every revision replays one team creation and checks the operation ID, team and outbox row, plus the original Secret identity and version. Candidate checks compare the HTML and linked JS/CSS to the local Go embed inputs. The delivery drill runs separately on a Go test server with those inputs, not against the Helm database. Do not run additional controllers on either database.

### PostgreSQL preview drill

The drill runs the namespace authorization and environment lifecycle tests on both the fresh and imported PostgreSQL schemas. Each case rolls back its fixtures and uses simulated Kubernetes responses. These checks exercise row locking that SQLite omits.

Run `bash dev/k3s/drill-postgresql.sh` with Helm 3 (`HELM` may override the binary), Docker, Go, Python 3 with PyYAML, OpenSSL, jq and curl. It uses temporary Docker databases on random loopback ports, not K3s or configured databases. It tests the chart's PostgreSQL init SQL, fresh bootstrap, failed import rollback, dry run, committed import, repeat refusal and first-login challenge. See the [import guide](../../charts/rock/charts/postgresql/README.md).

### K3s storage drill

`drill-storage.sh` requires the local single-node K3s context at `https://127.0.0.1:6443`, a default dynamic StorageClass, NetworkPolicy support, kubectl, Helm 3, Go, jq, OpenSSL, curl and the MinIO client `mc`. Use a trusted development host. Build the current `backend/Dockerfile.controlplane`, mirror the reviewed PostgreSQL 18 image from the subchart, and supply a compatible MinIO build with `minio` as its entrypoint. Push all three under distinct tags to **`localhost:15002/rock-dev/r8-storage`**. Use the manifest digests returned by the local registry, not local image IDs or upstream multi-platform digests.

```bash
HELM=.local/k3s/tools/helm MC=mc \
DRILL_SERVER_DIGEST=sha256:<rock-server-digest> \
DRILL_PG_DIGEST=sha256:<postgresql-digest> \
DRILL_MINIO_DIGEST=sha256:<minio-digest> \
bash dev/k3s/drill-storage.sh
```

Replace the three placeholders before running. The script packages the local Chart, creates a random `rock-storage-drill...` namespace without cluster grants, and provisions only synthetic credentials and data. It tests a developer login, snapshot candidates, restart, and an offline restore to a second release with new PVCs after uninstalling the first. It cleans up the namespace after checking its UID. On interruption, verify cleanup of that exact namespace, its volumes and temporary files. Never pass production credentials. This is not a deployment to `rock-dev` or `rock-rc`.

Set `DRILL_ARGO=1` on that command to include a real two-step Workflow with a separate bucket, single-key credentials and explicit S3 artifacts. Requires the installed Argo Workflows CRDs and mirrored controller/executor images from `r8-ci.yaml`. No cluster CRDs are installed. The test uses the pinned PostgreSQL image as a shell only. Do not apply `r8-storage-workflow.yaml` separately.

### Read-only development copy

Operator-only, **uses actual local development data**. With `MC`, `DRILL_MINIO_DIGEST`, `DRILL_PG_DIGEST` as above, run `bash dev/k3s/drill-dev-copy.sh --read-rock-dev` on the designated local host only. Requires Docker with both the pinned PostgreSQL image and the mirrored MinIO image available, and enough space in `/dev/shm`. The script port-forwards `rock-dev/rock-mariadb-0` for a read-only consistent import, creates a short-lived non-root reader Pod with the source PVC mounted read-only, and uses the Rock keyring locally to check Git credential decryption. Only run with explicit access to these resources. It does not start Rock controllers or contact Git or Harbor. Test data lives in disposable Docker tmpfs volumes and a private `/dev/shm/rock-copy.*` directory. Check for leftovers after any interrupted run. This is a bounded check of the current small development fixture, not a cutover or an online migration tool.

### MariaDB drill

Historical only. Use the matching older checkout.

Use a disposable development K3s with a default StorageClass, enforced NetworkPolicy and direct host access to ClusterIPs. Mirror the database image pinned in [values.yaml](../../charts/rock/values.yaml) into the local registry. Never point this drill at a team database. Use an isolated tag for the candidate image.

```bash
repo=localhost:15002/rock-dev
docker build --provenance=false -f backend/Dockerfile.controlplane -t "$repo/rock-server:mariadb-check" .
docker push "$repo/rock-server:mariadb-check"
export ROCK_SERVER_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/rock-server:mariadb-check")
db=registry-1.docker.io/bitnami/mariadb@sha256:a1b946eaefe2da489f518daf6b00493b873b4593f3fe650658725a0a799f5e7b
mirror=localhost:15002/bitnami/mariadb:rock-12.3.2
docker pull --platform linux/amd64 "$db"
docker tag "$db" "$mirror"
docker push "$mirror"
helm package charts/rock --destination charts
candidate=charts/rock-0.3.2-rc.4.tgz
python3 dev/k3s/check-chart.py "$candidate" charts/rock-0.3.0.tgz
ROCK_DRILL_MARIADB_DIGEST=$(.local/k3s/tools/crane digest --insecure "$mirror") \
  bash dev/k3s/drill-helm.sh "$candidate"
```

The bundled drill overrides the image location only for the local mirror. It uses the [disposable login](#disposable-login-and-first-login-coverage), checks the absence of a bootstrap Secret and the projected server token, then verifies Pod replacement, upgrade, rollback and PVC retention after uninstall. Cleanup deletes the temporary namespace including the test PVC.

For the migration drill, obtain the original v0.3.1 release chart as `charts/rock-0.3.1.tgz` and verify its checksum. The drill starts the old database in an isolated namespace, stops the writer, verifies downgrade refusal, imports into a separate 12.3.2 volume, compares data and checks login and operation replay. It also tests a reinstall against the retained old volume. Do not use this test script for real data; see the [operator guide](../../charts/rock/README.md).

```bash
old=registry-1.docker.io/bitnami/mariadb@sha256:b2520e465e76d7969c9c8482fa43bfc393fc517f118729dc8d8f73cdec5e4213
oldmirror=localhost:15002/bitnami/mariadb:rock-13.1.2
docker pull --platform linux/amd64 "$old"
docker tag "$old" "$oldmirror"
docker push "$oldmirror"
docker tag rock-server:0.3.1 "$repo/rock-server:baseline-031"
docker push "$repo/rock-server:baseline-031"
ROCK_DRILL_031_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/rock-server:baseline-031") \
  ROCK_DRILL_MARIADB_13_DIGEST=$(.local/k3s/tools/crane digest --insecure "$oldmirror") \
  ROCK_DRILL_MARIADB_DIGEST=$(.local/k3s/tools/crane digest --insecure "$mirror") \
  bash dev/k3s/drill-helm.sh charts/rock-0.3.1.tgz "$candidate"
```

For the external upgrade, first mirror `helm-mariadb:11.4` as above, and load the original v0.3.0 chart and server as described in the [release notes](../../docs/rock/releases/v0.3.0.md). The drill verifies that omitting `mariadb.enabled=false` is rejected, then upgrades and rolls back with the original external database. Both drills check schema 52, login and operation replay.

```bash
docker tag rock-server:0.3.0 "$repo/rock-server:baseline-030"
docker push "$repo/rock-server:baseline-030"
ROCK_DRILL_030_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/rock-server:baseline-030") \
  bash dev/k3s/drill-helm.sh charts/rock-0.3.0.tgz "$candidate"
```

### Headlamp drill

Use a disposable local K3s with working NetworkPolicy, direct host access to ClusterIPs, a registry populated with `helm-mariadb:11.4` as above, and Playwright with Chromium. Retain the original [v0.2.0 package and server manifest](../../docs/rock/evidence/R2-05.md) for the upgrade. Do not substitute a cluster administrator token. The fixture creates its own namespace-scoped reader and short-lived token.

```bash
repo=localhost:15002/rock-dev
export ROCK_PLAYWRIGHT_MODULE=$(node -p 'require.resolve("playwright")')
export ROCK_R2_DIGEST=sha256:0ea99fdfcd8291b4d3f54ac6386eaaeb2e0556d032e63cb643677b198759cfdb
upstream=ghcr.io/headlamp-k8s/headlamp@sha256:184b32c5df4ee137cd250dc9a8a70749bc4849b772f2842a56f44480500c43da
docker pull "$upstream"
docker tag "$upstream" "$repo/headlamp:r3-047"
docker push "$repo/headlamp:r3-047"
docker pull busybox:1.38.0
docker tag busybox:1.38.0 "$repo/hl-fixture:1.38.0"
docker push "$repo/hl-fixture:1.38.0"
docker build --provenance=false -f backend/Dockerfile.controlplane -t "$repo/rock-server:r3" .
docker push "$repo/rock-server:r3"
export ROCK_HEADLAMP_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/headlamp:r3-047")
export ROCK_SERVER_DIGEST=$(.local/k3s/tools/crane digest --insecure "$repo/rock-server:r3")
helm package charts/rock --destination charts
candidate=charts/rock-0.3.2-rc.4.tgz
python3 dev/k3s/check-chart.py "$candidate" charts/rock-0.2.0.tgz charts/rock-0.1.0.tgz
ROCK_DRILL_HEADLAMP=1 ROCK_DRILL_NAV=1 bash dev/k3s/drill-helm.sh "$candidate"
ROCK_DRILL_HEADLAMP=1 bash dev/k3s/drill-helm.sh charts/rock-0.2.0.tgz "$candidate"
bash dev/k3s/drill-delivery.sh --web "$HOME/.kube/config"
```

Check the local BusyBox manifest against `headlamp-fixture.yaml` before running. Optionally set `ROCK_DRILL_SCREENSHOTS` to a private directory. Use distinct `ROCK_DRILL_PORT` values for concurrent drills. The test opens a loopback-only connection to Rock, never to Headlamp. It checks the namespaced Deployment, Pod events, log stream, recovery, logout, direct-access denial, loss of upstream, removal and application version continuity. Only the first install omits the token initially to verify fail-closed behavior. The final delivery command uses its own database and namespace with Headlamp off.

## Delivery

The dedicated delivery target uses the same API endpoint and CA, with independent `delivery-reader` and `delivery-writer` tokens. Namespace identity reads are confined to `kube-system` and `rock-dev-delivery`. Do not reuse the development credentials for other teams or production.

The optional CI drill requires separate setup. The Argo server and controller in `rock-dev-ci` are scaled to zero, and the in-cluster `rock-dev-registry` and its PVC have been removed. Recreate these only for the drill. If the registry IP changes, review the node's previous K3s registry trust configuration before installing a new one.

The CI smoke environment installs namespace-scoped Argo Workflows in `rock-dev-ci`, a separate API client identity, CI/verifier identities and a TLS OCI Registry. The Registry is anonymous and confined to the test namespace and node-local access; it is not a production registry. The registry deployment and fixture use images from the existing loopback development registry. On a fresh machine, provision those base images first.

```bash
bash dev/k3s/connect-argo.sh "$HOME/.kube/config"
bash dev/k3s/connect-registry.sh "$HOME/.kube/config"
bash dev/k3s/build-ci-fixture.sh
source .local/k3s/argo/connection.env
source .local/k3s/registry/connection.env
source .local/k3s/ci-fixture.env
export ROCK_K3S_ARTIFACT_SMOKE=1
(cd backend && go test -v -count=1 -timeout 15m -run '^TestK3sArtifactDelivery$' ./internal/controlplane/persistence)
```

The test uses a disposable database and the frozen team Workflow, fetches an exact public Git commit, builds and pushes real OCI images, checks their digests against the Registry and executes Argo verification with a pinned verifier image. It tests both a permitted image and a prohibited root-user image, freezes two-component R1/R2 releases, and verifies that a failed image cannot be released. It does not change the application database or existing team configuration.

Before deploying these exact images, the local K3s runtime must trust the Registry CA. A local administrator may explicitly run `bash dev/k3s/trust-registry.sh --restart "$HOME/.kube/config"`. This requires sudo, refuses a conflicting registry configuration, and restarts K3s; do not run it during other active cluster work. No insecure TLS bypass is used.

After the CA is installed, run the full local test and staging drill from the repository root (requires `jq`, `kubectl`, Bash and the generated connection files above):

```bash
bash dev/k3s/drill-delivery.sh "$HOME/.kube/config"
```

To exercise the actual embedded Web console and REST API, use the following variant instead. It also requires Docker, OpenSSL, `mariadb:11.4`, `migrate/migrate:v4.18.3`, Node and Playwright with its Chromium browser. Set `ROCK_PLAYWRIGHT_MODULE` to an absolute module path if Node cannot resolve `playwright` from the repository.

```bash
bash dev/k3s/drill-delivery.sh --web "$HOME/.kube/config"
```

This variant creates a new loopback-only MariaDB with a temporary data volume and migrates it from scratch. The Go fixture drives CI, artifact verification, the initial R1 release and deployment, and staging approval. Chromium logs in by email on a random loopback port, creates R2 by replacing one verified component, checks that both historical and current revisions survive environment selection, deploys R2 and requests joint verification. It then verifies staging digests and logs, inspects the injected conflict, previews R1 and submits a real rollback. The parent controllers reconcile the queued commands. A new browser session verifies the recovered test version and logs against the same database. No HTTP responses are mocked. On interruption, also check `docker ps -a --filter label=rock.drill=d5-web`. Do not use the development database for this drill.

The script verifies the cluster CA, namespace labels and service endpoints. It requests fresh 30-minute tokens without replacing the saved credentials. It creates one restricted, default-deny `rock-drill-stage-*` namespace with independent reader and writer accounts. A temporary ClusterRole and binding owned by this namespace only permit looking up `kube-system` and the temporary namespace by name. The test promotes the verified R2 through approval, checks the two digests, logs and source Pod UIDs, and checks that invalidating source evidence stops writes but not observation. Production stays disabled.

On exit the script checks the namespace UID before removal. After a hard interruption, inspect `kubectl get ns,clusterrole,clusterrolebinding -o name | grep rock-drill-stage-`, the exact binding in `rock-dev-delivery` and `.local/k3s/.drill.*` before removing any leftovers. Do not bulk-delete by prefix. The temporary staging namespace is always disposable; `ROCK_K3S_KEEP_DELIVERY` only affects the test binding.

The joint drill checks the loopback API, node readiness, `DiskPressure` and the three CI deployments before submitting any workflows. If the check fails, inspect node events and available disk space. Wait for the node and CI services to recover before retrying. Avoid running large builds or database drills concurrently on a disk-constrained node.

For a test-only run without the temporary staging namespace, use the previous CI environment and still-valid tokens, adding the following variables:

```bash
source .local/k3s/connection.env
export ROCK_K3S_DIRECT_SMOKE=1
export ROCK_K3S_DELIVERY_WRITER_TOKEN_FILE="$PWD/.local/k3s/delivery-writer.token"
export ROCK_K3S_DELIVERY_READER_TOKEN_FILE="$PWD/.local/k3s/delivery-reader.token"
export SSL_CERT_FILE="$ROCK_LOCAL_REGISTRY_CA_FILE"
export ROCK_K3S_JOINT_KUBECONFIG="$HOME/.kube/config"
(cd backend && go test -v -count=1 -timeout 15m -run '^TestK3sArtifactDelivery$' ./internal/controlplane/persistence)
```

The writer creates and patches only the test Deployments and Services. The reader checks Pod and image identities. `ROCK_K3S_JOINT_KUBECONFIG` enables a temporary ingress policy for the current test binding from the isolated CI namespace and cleans up the exact test resources; omit it to skip joint verification and retain the test workloads for manual cleanup. `ROCK_K3S_KEEP_DELIVERY=1` retains deployments and services but always removes the temporary ingress policy. Existing teams, application data, and production settings are not used. Always run against the loopback K3s endpoint and its Rock-owned namespaces.

With joint verification enabled, the test also checks approval decisions against a disconnected preview target and deliberately interrupts a two-component CPU update. The scoped writer adds a label to the second fixture Deployment after checking its UID and binding. Expect generation 3 to fail with `RESOURCE_CHANGED` after one write intent and generation 4 to restore R1. The reader checks both running digests and the unchanged backend Pod UID. The disposable approval data stays in SQLite. Run `make controlplane-delivery-drill` separately for MariaDB locking and backup checks.

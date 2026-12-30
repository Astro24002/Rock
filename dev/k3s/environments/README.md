# Local K3s environments

Both namespaces use Helm release `rock`. Use a private local kubeconfig and
the loopback API. See [Persistent test and staging](../README.md#persistent-test-and-staging).
No CronWorkflow runs locally. These checks do not install, upgrade or fetch
a release.

- `bash dev/k3s/environments/run.sh test` probes `rock-dev`, then runs Chart
  checks, frontend build, Go tests and Chromium tests against the working tree.
  Install Playwright and Chromium and set `ROCK_PLAYWRIGHT_MODULE` if needed.
- `bash dev/k3s/environments/run.sh rc` (alias: `staging`) checks the running
  `rock-rc` deployment, GHCR digest reference, RC version, readiness, pages,
  assets and anonymous API denials. Check the exact image and Chart digests
  against the release separately. Never install a development build here.

## Manual release acceptance

The RC installation stays stopped between checks. Use its own PVCs,
`rock-secret`, `rock-postgresql-auth`, `rock-minio-admin`, `rbac.create=false` and
`publicOrigin=http://localhost:18098`. To start an existing installation:

```bash
kubectl -n rock-rc scale statefulset/rock-postgresql statefulset/rock-minio --replicas=1
kubectl -n rock-rc rollout status statefulset/rock-postgresql --timeout=180s
kubectl -n rock-rc rollout status statefulset/rock-minio --timeout=180s
kubectl -n rock-rc scale deployment/rock-server --replicas=1
bash dev/k3s/environments/run.sh rc
kubectl -n rock-rc port-forward --address 127.0.0.1 svc/rock-server 18098:80
```

After checking the release, stop the port forward, then stop the application
before PostgreSQL and MinIO. Keep the data unless an explicit reset is requested.

```bash
kubectl -n rock-rc scale deployment/rock-server --replicas=0
kubectl -n rock-rc wait --for=delete pod -l app.kubernetes.io/name=rock --timeout=120s
kubectl -n rock-rc scale statefulset/rock-postgresql statefulset/rock-minio --replicas=0
```

## Historical Argo migration notes

The following describes the retired installer only. The old targets are
not the current development and RC releases. Local Argo setup is disabled
by default. Do not start parked databases for a routine acceptance check.

Use a manual submission for each environment. Cron has no approval and cannot
perform the first R5 install or cross from a pre-R5 schema. With no Helm
release, the launcher requires an empty PVC list and checks legacy bindings.
A retained volume is **not** a fresh install. Do not remove it to pass the check.

For an existing release, follow the [R5 upgrade and recovery plan](../../../docs/rock/r5-acceptance.md)
first. This automated path is deliberately limited to a deployed 0.4.x release
with a clean bundled schema 58 and **no legacy business grants or targets**.

1. Stop writes and controllers, drain in-flight work, and keep writers stopped
   through handoff. Protect the effective values, release revision, image digest,
   database dump, keyring, Secret, PVC and SA identities. Confirm a restore on
   an isolated copy. Review platform-team disposition offline, complete any
   necessary cutover and recheck. The launcher does not perform any of this.
2. Review prior namespace policy imports, old Headlamp configuration and all
   external bindings. The launcher rejects the historical
   `<namespace>-server-cluster-admin` binding or a built-in `cluster-admin`
   binding to the server SA, its username or standard groups. It cannot prove
   that custom roles are safe. Only the binding owner may change external RBAC.
3. Obtain approval tied to **namespace, current Helm revision, exact destination
   Chart version, SHA-256 of the reviewed backup**, in that order. Use the
   independently reviewed checksum, not a digest calculated blindly at launch.
   Keep the nonempty backup outside the checkout and Docker build context.
   Example syntax from the repository root, replacing every example value:

```bash
.local/k3s/tools/helm -n rock-test list --all --filter '^rock$' -o json
.local/k3s/tools/helm show chart charts/rock
bash dev/k3s/environments/run.sh test --approve-r5 \
  "rock-test:40:0.5.0-dev.1:${TEST_APPROVED_SHA256:?}" /secure/test-backup.sql

# Separate approval, only after verifying the next published RC and staging revision.
bash dev/k3s/environments/run.sh staging --approve-r5 \
  "rock-staging:9:0.5.0-rc.1:${STAGING_APPROVED_SHA256:?}" /secure/staging-backup.sql
```

The operator's local `kubectl` reads bindings and executes a SELECT in
`rock-mariadb-0`. Missing access, dirty or wrong schema, incomplete policy import,
an active platform marker, or any row in `namespace_grants`,
`team_delivery_environments` or `team_deployment_targets` blocks the handoff.
Migration 62 removes legacy grants from the live projection. Do not delete
grants, edit import markers or remove business records to satisfy this gate;
use the separate offline migration and reconciliation process.

Only the approval string and timestamp go into that Workflow, not the backup,
its path or database credentials. The checksum is visible in Workflow metadata
and is an operator attestation, not proof of contents, freshness or restore.
The runner checks the handoff within 30 minutes and rechecks Helm state before
writing. This is not a lock on the database or external RBAC. Do not resubmit
an old Workflow. If anything changes, stop and review again.

## Subsequent runs

Schemas 64 through 69, 71 and 72 use reviewed reset values without `headlamp`,
`serviceAccountName` or `resourcePolicyConfigMap`. The runner requires a
deployed R5 revision whose numeric `localAcceptanceSchema` Helm value matches
the installed app version. It accepts the same schema or a forward upgrade
and writes the target schema marker. Development versions `0.5.0-dev.3`,
`0.5.0-dev.4`, `0.5.0-dev.5`, `0.5.0-dev.6` and `0.5.0-dev.7` use 65, 66, 67, 68 and 69 respectively.
RC.1 and RC.2 use schema 64. RC.3, RC.4 and v0.5.0 use schema 69. Back up before crossing that boundary.
Development `0.6.0-dev.1` uses 69, `0.6.0-dev.2` uses 71 and both `0.6.0-dev.3` and `0.6.0-rc.1` use 72. The reset runner
rejects enabled source snapshots to avoid detaching a live claim. Review
the [manual upgrade and restore steps](../../../charts/rock/README.md#开发版源码快照).
A missing or inconsistent R5 marker, failed revision,
unknown schema or downgrade blocks deployment. This marker is not a database
inspection. Do not edit it to bypass a check.

Before the first schema 65 upgrade, pause scheduling, drain writers, verify a
clean schema 64 and rehearse restoring the backup with the original keys.
In `namespace_grants`, the primary key becomes `(namespace, team_id)`;
`(uid, team_id)` and `revision` are unique. Check for duplicate revisions
before migration and reconcile grants by team afterwards. Multiple teams can
hold independent grants on one namespace; environment bindings stay exclusive.
Never run a schema 64 binary against a migrated or partially migrated database.
Do not use `--atomic`, rollback or automatic downgrade across this boundary.
Recovery requires an isolated restore of the pre-upgrade database and matching
keys, configuration, chart and image. Helm cannot restore deleted namespaces.

For the disposable [Helm drill](../README.md#packaged-helm-release-drill) only, pass the verified
baseline chart first and a higher-schema chart second. Set exactly one of
`ROCK_DRILL_64_DIGEST`, `ROCK_DRILL_65_DIGEST`, `ROCK_DRILL_66_DIGEST`, `ROCK_DRILL_67_DIGEST`,
`ROCK_DRILL_68_DIGEST` or `ROCK_DRILL_69_DIGEST`
to the matching baseline registry manifest digest and `ROCK_SERVER_DIGEST` to the distinct
candidate digest. This path stops the old server before migration, checks the
schema, grant indexes and operation replay, then cleans up without rollback.
For the development upgrade use `ROCK_DRILL_69_DIGEST` for dev.1 and
`ROCK_SERVER_DIGEST` for dev.2 with
`bash dev/k3s/drill-helm.sh rock-0.6.0-dev.1.tgz rock-0.6.0-dev.2.tgz`.
The separate `ROCK_DRILL_040_DIGEST` drill restores its schema 58 backup before
starting the original server.

Historical charts below schema 55 retain the old ConfigMap path. Schemas
55–58 preserve the first import and retry behavior. Unverified legacy imports
must be resolved on the old release before R5. After cutover verify actual
schema and dirty state, identity and grant counts, external Secret UIDs, retired
routes, and permission degradation. The runner's readiness, asset and anonymous
session checks alone do not prove migration correctness.

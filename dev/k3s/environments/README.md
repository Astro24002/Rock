# Local Argo environments

These commands target only the dedicated local K3s installations described in
[Persistent test and staging](../README.md#persistent-test-and-staging). They are
not production upgrade instructions. Use a private kubeconfig, the loopback API
and trusted operators. The workflow submitter and anyone who can edit the
template are trusted to authorize deployments.

## Runner rollout

An existing CronWorkflow runs the **installed** runner, not this checkout.
Before an R5 RC is visible, arrange a maintenance window, pause old scheduling
and drain old workflows. Review and run `bash dev/k3s/environments/run.sh setup`
to rebuild the runner and apply the template and schedule. Verify the pinned
image and schedule before resuming. Setup changes the cluster; it does not back
up either environment. Manual submissions check the template's
`rock.dev/runner-sha256` against the local `deploy.py` to catch stale runners.

- `bash dev/k3s/environments/run.sh test` checks the **running** local image and
  service in `rock-r5` (readiness, pages, assets and protected API responses).
  It then runs Chart checks, frontend build, Go tests and Chromium tests against
  the **working tree**, not the database in that installation. Install Playwright
  and Chromium first; set `ROCK_PLAYWRIGHT_MODULE` if not installed locally.
  This does not upgrade the development release. Do that separately before
  testing changes on the cluster. No publication credentials are needed.
- `bash dev/k3s/environments/run.sh staging` uses only verified published RCs
  in `rock-staging-r5`. It selects the newest RC on first install and then the next
  numerical RC. No newer RC means smoke checks only. An approval cannot select
  or skip an RC.
- Acceptance uses a bundled database, Helm release `rock`,
  and `rbac.create=false`. The installer cannot grant cluster permissions.
  Do not grant it additional RBAC, database access or a shared admin token.
  Review the [Chart's permission limits](../../../charts/rock/README.md#服务账号和权限).

## First schema 64 run

If the legacy staging database cannot be migrated, preserve it. An existing
local Argo installation can instead use an isolated R5 staging namespace:

```bash
bash dev/k3s/environments/bootstrap.sh staging-r5
bash dev/k3s/environments/run.sh setup staging-r5
# After the release appears in the GitHub feed, submit the first run manually:
bash dev/k3s/environments/run.sh staging-r5
kubectl -n rock-staging-r5 port-forward --address 127.0.0.1 svc/rock-server 18098:80
```

This directs the local schedule to `rock-staging-r5` (http://localhost:18098),
with its own namespaced installer, keys and storage. Pause scheduling until the
first run succeeds. No data, RBAC or secrets are copied from `rock-staging`.
Both `setup` and `setup staging-r5` retain this target. The legacy `--approve-r5` commands below are for separately authorized historical migrations only, not routine deployment. Never start parked databases as part of an acceptance run.

Use a manual submission for each environment. Cron has no approval and cannot
perform the first R5 install or cross from an earlier schema. With no Helm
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

Schema 64 uses reviewed reset values without `headlamp`, `serviceAccountName`
or `resourcePolicyConfigMap`. Only a deployed R5 release with the runner's
`localAcceptanceSchema=64` Helm value can proceed unattended to another
schema 64 build. This marker is not a database inspection. An unmarked R5
installation, failed revision, downgrade or unknown schema requires manual
review. Do not rely on Helm rollback to recover data or deleted namespaces.

Historical charts below schema 55 retain the old ConfigMap path. Schemas
55–58 preserve the first import and retry behavior. Unverified legacy imports
must be resolved on the old release before R5. After cutover verify actual
schema and dirty state, identity and grant counts, external Secret UIDs, retired
routes, and permission degradation. The runner's readiness, asset and anonymous
session checks alone do not prove migration correctness.

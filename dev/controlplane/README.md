# Local Control Plane

This setup runs the embedded Web console and authenticated API against a dedicated MariaDB 11.4 database. The optional Docker Worker prepares Workspaces; a separate gateway provides authenticated Web IDE HTTP/WebSocket access. The same gateway provides public-key SSH jump access for compatible environment versions.

Requirements: Go 1.25+, Docker with Compose, and network access for the container images and Go modules on the first build.

For the isolated [D5 delivery and restore drill](../../docs/rock/evidence/drill-local.md), run `make controlplane-delivery-drill` from the repository root. It requires Bash, OpenSSL, `sha256sum`, Docker and a Go race build toolchain. It uses two pairs of disposable MariaDB instances, not the development database. No Kubernetes credentials are required. A passing drill does not authorize deployment.

For browser-driven release creation, deployment, joint verification and rollback through real API handlers and an isolated local cluster, see the [K3s Web drill](../k3s/README.md#delivery). It does not use the instance on port 8090.

From the repository root:

```bash
make controlplane-dev-up
```

The command generates local configuration, applies the checked-in SQL migrations with `migrate`, initializes the development user/team, builds the API, and waits for readiness. Open <http://127.0.0.1:8090/login>. Log in with the email from `.local/controlplane-dev/bootstrap.json` and the initial password in `.local/controlplane-dev/login-password.txt`. The development identity has Team admin and platform admin roles on first initialization. Repeated starts preserve changed passwords and membership changes. The API uses HttpOnly browser sessions; identity Token login and token renewal are no longer supported.

Login and email registration at `/register` are separate pages with the Rock brand and authentication form. They do not load the workbench sidebar, top bar or team selector. Registration uses email/password without sending an email verification code, and newly registered users have no team or administrator role. Passwords accept 6 to 72 UTF-8 bytes. Successful login enters the workbench, while logout, password changes and session expiry return to login. The console opens one view at a time: `/projects`, `/workspaces`, `/environments`, personal settings under `/settings/`, separate user management at `/admin/users` and team management at `/admin/teams`, and diagnostics under `/system/`. Administrators search and create accounts in user management; team management handles team creation, member search, role assignment and membership revocation. The two pages keep independent search conditions and operation feedback. Users can belong to several teams and see only their effective memberships. The shared team selector sits above the sidebar navigation and applies across workbench views; platform team management is not limited by this selection. Sidebar navigation retains in-memory drafts and request history; direct links, reload and browser back/forward work. Old section-anchor links open the corresponding view. Reload discards unsaved drafts and request history; browser login is restored from its HttpOnly cookie.

Run `node dev/controlplane/check-accounts.cjs` with `ROCK_PLAYWRIGHT_MODULE` set to an existing Playwright installation to verify the login and administration workflow. It uses port 18098, an isolated schema and its own API container; it removes its test users, teams and sessions afterward. It also tests migration 18 rollback/replay and refuses destructive rollback once account data exists. See the [login and team administration design](../../docs/superpowers/specs/2026-11-02-user-login-team-administration-design.md).

Run the read-only navigation regression against the running service using the configured administrator credentials:

```bash
node dev/controlplane/check-navigation.cjs
```

`ROCK_PLAYWRIGHT_MODULE` selects an existing Playwright installation, and `ROCK_CONSOLE_URL` overrides the console origin. This check covers email login, 21 views, shared context, direct links, browser history, legacy links, logout guards and desktop layout. Drafts and request history stay in memory within the legacy document only. Crossing between the legacy document and the Vue console reloads the document and restores only the active team. Screenshots are saved under the ignored `.local/controlplane-dev/` directory.

For the [Vue console write checks](../../docs/rock/evidence/R2-04.md), use the disposable `rock-r204-check` Compose project only. The check creates accounts and teams and exercises real permission denials. Never point it at a persistent instance.

```bash
make controlplane-dev-status  # inspect services, including migration/seed exit codes
make controlplane-dev-logs    # inspect API, migration, and seed logs
make controlplane-dev-down   # stop services; retain the database volume and identity files
make controlplane-dev-worker-up # enable the Docker Worker, Web IDE gateway and local registry
make controlplane-dev-worker-down # stop the Worker/gateway; retain Workspace resources
```

To explicitly change the existing local administrator, update the ignored `bootstrap.json` email and the mode-0600 `login-password.txt`, then run:

```bash
docker compose --env-file .local/controlplane-dev/compose.env -f dev/controlplane/compose.yaml run --rm --no-deps --entrypoint /controlplane-dev seed configure-admin -dir /config
```

This revokes that administrator's browser sessions and preserves the user UUID, projects, Workspaces, memberships and platform role. Normal startup never resets a password.

If 8090 is occupied, choose another port:

```bash
ROCK_DEV_HTTP_PORT=8092 make controlplane-dev-up
```

Then open <http://127.0.0.1:8092/>. The host binding remains `127.0.0.1`; remote access requires forwarding that port. The database is available only inside the Compose network and is not published on a host port.

## State and Repeated Starts

- `.local/controlplane-dev/compose.env` holds randomly generated database passwords.
- `.local/controlplane-dev/private.pem` is the local signing key. It is never mounted into the API or seed containers.
- `.local/controlplane-dev/public.pem` is the API's verification key.
- `.local/controlplane-dev/bootstrap.json` fixes the development User and Team UUIDs.
- `.local/controlplane-dev/credential-keyring.json` holds independent encryption and idempotency keys; it is preserved across initialization and mounted read-only into the API and trusted Worker.
- The Compose project `rock-controlplane-dev` owns a named database volume. Normal shutdown does not remove it.

The state directory is excluded from Git. Private keys, passwords, and token files have owner-only permissions. Keep the state directory together with the database volume; regenerating credentials while keeping the old database will not reset that database's passwords or identities.

Repeated starts apply only pending migrations and preserve existing users, projects, Workspaces, memberships, and roles. The seed step recognizes the original User/Team and does not restore revoked permissions. If only part of that identity exists, it stops instead of overwriting data. The regular production bootstrap retains its empty-schema-only behavior.

The credential keyring uses mode 0640 within the 0700 state directory, with the same explicit host-group access pattern as the SSH gateway key. Initialization records that this keyring was created; a missing file on later starts is an error requiring restoration of the original keys. Losing the keyring makes existing encrypted secrets unrecoverable. Keep a separately protected keyring backup corresponding to the database backup; do not regenerate keys against existing encrypted rows.

The API uses email/password login sessions plus active-user, Team Scope, role and idempotency checks. Development initialization provisions the first local administrator; production bootstrap reads an initial password file. No identity Token issuer or external identity provider is required.

## Data Boundary

The environment starts with the governance identity and Team only. Register projects and request Workspaces through the Web console or API. Without the Worker, records remain `requested`. With it, the Worker pulls the pinned image, creates an isolated network and persistent volume, checks out an HTTPS repository at the fixed Commit, starts the configured image and probes IDE HTTP health and the SSH service. The image must include Git, `/bin/sh`, CA certificates and `chown`, plus its own IDE and SSH services. Private repositories use an explicit project credential grant and a separate trusted Git helper. Private images use explicit environment-version Registry grants consumed by the Worker and Docker Engine.

Only the Worker mounts the host Docker socket, running as root to access it. API and gateway remain unprivileged and do not receive this mount. Workspace containers never receive the socket or published host ports. Worker shutdown and Compose down preserve Workspace resources. Failed requests can be retried by their Owner or an administrator. SSH access requires a registered user key and an environment version with `ssh_user`.

The long-running Worker checks ready Workspaces in a separate background loop, normally every 30 seconds. The API returns lifecycle `status` separately from `health` (`healthy`, `degraded`, `unknown`, `stale`). Observations expire after 90 seconds even when the Worker is offline. Each connection requires fresh observations and its own healthy service. Outages and freshness gaps revoke old credentials; reconnect after recovery. Monitoring does not restart instances, reset code or run project tests. See the [health design](../../docs/superpowers/specs/2026-10-29-workspace-health-design.md).

Workspace Owners and administrators can pause, resume and recycle instances from the console. Pause stops processes while keeping the container and volume; resume starts that same container with the same image and files, without resetting Git. Recycle deletes compute and the isolated network but retains the persistent volume, uncommitted files and note. It does not preserve customization in the container's writable layer. Recycled records cannot yet be restored, and volume deletion is a separate, unimplemented action. Lifecycle commands revoke old IDE sessions; reopen the IDE after resume. Failed actions retry the same action. The Worker requires at least three database connections for its execution lock, queries and lease renewal.

## SSH Access

The console includes personal SSH key registration and revocation. Select a compatible environment version such as **Rock code-server 本地环境 / 4.143.1-ssh** when creating a Workspace. That version adds `ssh_user=coder` and uses the new image; existing Workspaces keep their pinned version.

After registering a key, allow the Worker to synchronize it and refresh the Workspace list. **SSH 连接** provides configuration and host key downloads. Put `rock_config` and `rock_known_hosts` under `~/.ssh/`, adjust both IdentityFile entries when your private key is not `~/.ssh/id_ed25519`, and use the displayed command. Strict host key checking remains enabled. The platform never receives the user's private key.

SSH listens on `127.0.0.1:2223`; `ROCK_DEV_SSH_PORT` changes the local port. The Gateway accepts only a jump channel to the authorized Workspace SSH endpoint. It rechecks keys, memberships and Workspace state, terminating connections after revocation or lifecycle changes. Connections last at most 30 minutes.

The generated `ssh_gateway_key` stays inside the 0700 state directory with mode 0640. Compose gives the unprivileged Gateway the host group recorded by initialization, and mounts this key read-only. API receives only the public key; Worker receives neither gateway key. Preserve the key across restarts to retain its fingerprint. See the [SSH design](../../docs/superpowers/specs/2026-10-28-workspace-ssh-design.md).

## Web IDE Access

Development environments offer **构建新版本**: select a visible pinned base version, enter a new name and public installation script, then **构建并保存版本**. The Worker uses a fresh isolated build container, publishes an image and saves its immutable digest as a new version. It never mounts existing Workspace data or platform credentials. Image checks remain a separate action; new versions can then be selected for Workspace creation. Script output is not yet displayed; failures show stable error codes. See the [image build design](../../docs/superpowers/specs/2026-10-30-environment-image-build-design.md).

The runtime profile starts a local Registry at `127.0.0.1:15000`, persisted in a separate Compose volume. Use `ROCK_DEV_REGISTRY_PORT` to change its port; API and Worker share `ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX`, pointing to the Docker host's localhost address. Only this single-host development setup uses anonymous HTTP. Private base-image pulls use explicit version credential grants; private publication uses a separate explicit credential and binds the result version for later pulls. Unreferenced-image cleanup remains pending.

Environment versions offer **检查镜像** in the console. The Worker starts the fixed image with an empty disposable volume and no network or host ports, verifies its services and declared tools, and deletes its temporary resources. Results and the last ten attempts are available under each version. This does not check project code or export a running Workspace. Images must start without downloading dependencies. See the [image check design](../../docs/superpowers/specs/2026-10-29-environment-image-check-design.md).

The gateway listens on `127.0.0.1:8093`, using `<workspace-uuid>.localhost:8093` as an isolated origin for each Workspace. It is attached by the Worker to each Workspace's network. Once the environment is ready, its Owner or a Team admin can click **打开 Web IDE**. The browser exchanges a single-use POST ticket for an HttpOnly IDE session; the control-plane login cookie never reaches the IDE. IDE sessions expire after at most 30 minutes and never exceed the issuing login session's expiry. Reopen from the console after expiry.

Use `ROCK_DEV_GATEWAY_PORT=8094 make controlplane-dev-worker-up` to change the gateway port. Open the console at the configured `http://127.0.0.1:<port>` origin. Local `.localhost` URLs work for a browser on this machine; remote deployments need a separately configured Workspace domain and HTTPS reverse proxy, including WebSocket support. The old prototype on 8091 is independent.

An optional real code-server image recipe is in [../workspace-code-server](../workspace-code-server/README.md). Register the resulting digest and SSH port 2222 in an environment version. The existing runtime fixture only serves test health endpoints and is not an editor.

This checkout's local environment includes a verified **Rock code-server 本地环境 / 4.143.1-local** platform version. It references the image cached on this Docker host, not a published registry image. You can select it when creating your own Workspace, or pin it as a project's default. Fresh installations must build and register their own digest. The first terminal launch may ask you to trust the repository inside code-server.

The current local database also includes **4.143.1-tools**, built from **4.143.1-ssh** through the live console and published to the local Registry. It adds `jq` and `ripgrep` and has passed the image contract checks. This version is local development state, not seed data for fresh installations.

Opt-in browser integration check (requires Playwright, running local database, and a locally available pinned environment image):

```bash
ROCK_IDE_TEST_IMAGE='your-registry/environment@sha256:...' \
ROCK_IDE_TEST_REAL=1 ROCK_IDE_TEST_SSH=1 ROCK_IDE_TEST_BUILD=1 node dev/controlplane/check-workspace-ide.cjs
```

The check creates and drops an isolated test schema, uses ports 18090/18093 (plus 12223 for SSH and 15001 for the optional isolated Registry), and cleans only its own labelled resources and build images. It covers migrations 1-17, migrations 10/11/12/13/14/15/16/17 rollback/replay, environment image contract success and missing-tool failure with resource cleanup, real IDE editing, gateway recreation, permission revocation, health freshness gaps, real instance stop/recovery, two Workers, pause/resume file retention, stale-session rejection, recycle confirmation, retained volume and released branch reservation. `ROCK_IDE_TEST_BUILD=1` additionally tests UI build submission, registry digest publication, clean build inputs, failed-recipe cleanup, image contract and Workspace reuse; it requires the local `registry:2` image. `ROCK_PLAYWRIGHT_MODULE` selects an existing Playwright module path. Use the real IDE image with Git and SSH services for this complete check. It never inserts demo projects into the normal development database.

## Service Credentials

Open **服务凭据** to register Git HTTPS, Registry or model API credentials. Saving encrypts the secret and returns only an Operation ID. Lists contain metadata; there is no secret read/export API. A saved entry does not indicate a verified connection. Revocation clears the database ciphertext and retains audit metadata, without revoking the remote provider's token. Project Git grants and environment-version Registry pull grants are available; model bindings remain pending. See the [credential storage design](../../docs/superpowers/specs/2026-10-30-credential-storage-design.md).

Opt-in credential integration check (requires the running local database, the built API image and Playwright; it does not require a Workspace image):

```bash
node dev/controlplane/check-credentials.cjs
```

It uses port 18091 and a temporary database, checks real encryption, roles, idempotency, revocation, restart and missing-key behavior, then exercises desktop/mobile UI. `ROCK_PLAYWRIGHT_MODULE` can select an installed module. Its test resources are removed afterwards; screenshots remain in the ignored local state directory.

## Private Git

Register a Git HTTPS credential for the repository's HTTPS origin, then open **工程项目 → 项目配置 → 仓库访问授权**. Team administrators can register a team-owned Git credential and bind it to projects in that team, or explicitly grant their own personal credential. Team credentials remain usable if their creator leaves the team; another team administrator can revoke them. Only the reference is saved. Create a Workspace with the exact source Commit as usual; progress and failures appear in its runtime state. Platform Deployment Keys are not yet available for team grants or Git SSH connections.

The runtime profile builds `rock-git-helper:local` from [../git-helper/Dockerfile](../git-helper/Dockerfile). Worker resolves this operator-controlled image to a content ID and uses a disposable restricted container with a read-only root and tmpfs. Secrets travel over Docker Exec stdin and never enter user images, Docker Env or the persistent checkout. The helper is removed before IDE startup. For an internal Git CA, install that CA in the trusted helper image. TLS verification stays enabled and redirects are rejected.

Project changes do not replace credentials in queued Workspaces. Recreate requests that failed after a binding change. Revocation blocks future preparation but does not delete prepared code; pause/resume preserves files without reauthentication. IDE Git commands do not automatically inherit platform credentials. The temporary clone is limited to 1GiB.

Opt-in private Git check (requires the local database, built API/helper images, OpenSSL, host Git with `git-http-backend`, Playwright and a cached real IDE image):

```bash
ROCK_GIT_TEST_IMAGE='your-registry/environment@sha256:...' node dev/controlplane/check-private-git.cjs
```

It uses API/gateway ports 18092/18094, isolated MariaDB and Docker resources, and a temporary authenticated TLS Git server on the local Docker bridge. It covers actual authentication, project repository branches/commits/tree/file APIs, local-only reads and branch switching, the 30-minute synchronization interval, forced refresh, retained history during synchronization/failure, migration 21 down/up, fixed Commit checkout, grant UI, real code-server, revocation, wrong credentials/CA/Commit, blocked redirects, lifecycle preservation and secret cleanup. The fixture CA is mounted only in the test API and helper image; host trust is unchanged. Generated certificates, private repository, schema and test resources are removed afterwards; screenshots remain in the ignored local state directory.

Repository metadata is stored in MariaDB by migration 21 and survives API restarts. Page loads and branch switches read this local state; only first initialization, the **刷新仓库** button and the API process's 30-minute synchronization schedule contact Git. The background process checks due repositories every minute, without requiring an open browser. A failed synchronization retains previous metadata and records a sanitized failure. Cached reads still check current team membership and the project's credential grant.

Project integration connects to **Argo Workflows** through a platform connection managed in **Administration / System configuration** (`/admin/settings`): HTTPS Server URL, default namespace, encrypted Bearer Token, enabled state and connection check. This requires a platform administrator and no team selection. Project CI configuration contains only WorkflowTemplate and enabled state. Developers can manually submit a locally synchronized branch/Commit, inspect execution steps/logs/artifact outputs, rerun and cancel. Project verification remains separate. See the [CI design and contract](../../docs/superpowers/specs/2026-11-06-project-ci-argo-design.md) and [example WorkflowTemplate](../argo/project-ci.example.yaml). The example needs your CI image, service account, project commands and private Git Secret setup. Existing team Argo credentials are retained for historical executions; new Argo credentials belong in system configuration.

Run `ROCK_PLAYWRIGHT_MODULE=/path/to/playwright node dev/controlplane/check-project-ci.cjs` after building the development image. The check uses port 18099, an isolated MariaDB schema/API container and a temporary TLS Argo REST fixture. It checks migrations 22/23 rollback/replay, platform-only configuration, retained encrypted Token, connection check, simplified project configuration, fixed-Commit dispatch, duplicate requests, steps/artifact/logs, provider outage handling, cancellation and desktop layouts. It cleans its resources and leaves screenshots in the ignored local directory. Live Kubernetes execution requires a separately configured Argo service.

See the [generic Argo examples](../argo/README.md) for input and output conventions. Keep cluster-specific templates, registry addresses and credential references in the deployment's private configuration.

## Private Registry Pulls And Publication

Register a **镜像仓库** credential for the Registry HTTPS origin. In **开发环境 → 镜像版本 → 追加版本**, enter the immutable image reference, select your matching credential and confirm the team pull/build grant. Platform preset versions cannot bind team credentials. Run **检查镜像**, then select this version when creating a Workspace or building a derived environment version.

The Worker sends authentication only to Docker Engine over the local socket. User containers, build scripts and persisted Workspace files receive no Registry credentials. Engine manages TLS and CA trust. Every private pull authenticates even when cached; anonymous repository references must prove public access. Revocation blocks queued and future pulls, while pause/resume preserves existing instances and files. Replace credentials by registering a new immutable version.

In **开发环境 → 构建新版本**, select your matching **发布镜像仓库凭据** and confirm the publication/team-pull grant. The operator controls the output prefix, configured identically on API and Worker; the build snapshots that target and fails if it changes. The selected credential needs push and pull permissions on the output repository. Derived versions use this output binding instead of inheriting the source credential. Anonymous publication remains available. Platform preset builds cannot bind team credentials.

Opt-in private Registry check (requires the running local database, built API image, `registry:2`, OpenSSL, host Git, Playwright and a cached real IDE/SSH image):

```bash
ROCK_REGISTRY_TEST_IMAGE='your-local-ide@sha256:...' node dev/controlplane/check-private-registry.cjs
```

It uses API/gateway ports 18095/18096 and an ephemeral loopback HTTPS Basic Registry with a dedicated labelled volume. It checks migrations 1-17 and 15/16/17 rollback/replay, bound-credential rollback refusal, browser grant/origin selection, real authenticated pulls, wrong-password and anonymous cache denial, image checks, private base builds, authenticated output pushes with separate credentials, output-version binding and real Web IDE, queued pull/publication revocation, preserved lifecycle and redacted logs/audits. The loopback test uses Docker's development endpoint behavior and does not change host CA or daemon configuration. It removes its schema and Docker resources; screenshots stay in the ignored local state directory. See the [private Registry design](../../docs/superpowers/specs/2026-10-30-private-registry-design.md).

### Model provider and CLI check

```bash
ROCK_MODEL_TEST_IMAGE='your-local-ide@sha256:...' \
ROCK_MODEL_TEST_CODEX='/absolute/path/to/native/codex' \
ROCK_MODEL_TEST_CLAUDE='/absolute/path/to/native/claude' \
node dev/controlplane/check-models.cjs
```

This check uses API port 18097, an isolated schema and Registry, dedicated TLS fixtures and locally installed native CLI binaries. It verifies Responses / Messages authentication, SSE, tool result round trips, actual CLI generation, pinned versions, explicit grants, Workspace startup, pause/resume, revocation and desktop/mobile forms. It uses mock model responses without a paid API key and cleans its resources. `ROCK_PLAYWRIGHT_MODULE` selects an existing Playwright module. See the [model runtime design](../../docs/superpowers/specs/2026-10-30-model-provider-runtime-design.md). To use an actual supplier, preinstall the chosen CLI in an environment image, register your model API credential, create a fixed binding and run its compatibility check in the console.

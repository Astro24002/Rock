# Rock

**English** | [简体中文](README.zh-CN.md)

Rock is a web console for teams to build, deliver, and operate applications. Follow a Git commit through CI and verification to the exact image running in Kubernetes, or start with an unhealthy instance and trace it back to the release that changed it.

[Release v0.3.1](https://github.com/Astro24002/Rock/releases/tag/v0.3.1) · [Helm guide](charts/rock/README.md) · [Documentation](docs/README.md) · [Roadmap](docs/rock/implementation.md)

## From commit to running application

Rock uses your existing Git repositories, Argo Workflows installation, and container registry. Each repository is a project. An application can combine components built from several projects.

| Stage | What you can do in Rock |
| --- | --- |
| Build | Select a branch and commit, run a team workflow, inspect logs, and retry failed runs. |
| Verify | Trace an image digest to its source and build. A successful check without an image does not produce a deployable artifact. |
| Release | Compare component versions, review the target environment, and deploy the verified images without rebuilding them. |
| Operate | Compare expected and running images, check readiness and logs, and confirm recovery after a rollback. |

For example, to update only the API in a two-component application, select its new image digest and keep the existing web image. The release records both versions so you can check what changed and what stayed the same.

**Deployment scope:** Rock supports isolated, non-production trials. Direct deployments, verification, runtime observations, and log access require explicit configuration. Production execution is disabled.

## Try it locally

Install Git, Make, Go 1.25+, and Docker with Compose. The local setup builds the web console in Docker, starts MariaDB, runs migrations, and creates the first administrator and team. You do not need Kubernetes or Argo to explore the console.

```bash
git clone https://github.com/Astro24002/Rock.git
cd Rock
make controlplane-dev-up
```

1. Open [Rock on localhost](http://127.0.0.1:8090/login) in a desktop browser. Use the email in `.local/controlplane-dev/bootstrap.json` and the initial password in `.local/controlplane-dev/login-password.txt`.
2. Select the development team, open **工程项目** (Projects), and add a Git repository. Check its branches and recent commits. The console is currently in Chinese.
3. To run CI, configure Argo in platform settings, add a [team workflow](dev/argo/README.md), and select it in the project's CI settings.

Use `make controlplane-dev-status` or `make controlplane-dev-logs` to troubleshoot startup. `make controlplane-dev-down` stops the local stack and preserves the database and credentials. See [local development](dev/controlplane/README.md) for alternate ports and account settings.

## Deploy with Helm

One Go service, `rock-server`, serves the embedded web console and API and runs the controllers. No separate frontend or NGINX deployment is required. See the [v0.3.1 release notes](docs/rock/releases/v0.3.1.md) for the Chart and Linux amd64 image.

Preview the manifests without modifying a cluster:

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.3.1 --namespace rock
```

The v0.3.1 chart bundles MariaDB by default for new installations. Set `mariadb.enabled=false` to use your own database **and when upgrading from v0.3.0 or earlier**. Follow the [stable Helm guide](https://github.com/Astro24002/Rock/blob/v0.3.1/charts/rock/README.md) to prepare Secrets and storage. Bootstrap only an empty database.

[v0.3.2-rc.2](docs/rock/releases/v0.3.2-rc.2.md) supports an explicit private IPv4 HTTP `publicOrigin` for trusted test networks. Upgrade both the Chart and server. Use HTTPS in production. The bundled MariaDB 12.3.2 requires a logical restore into a **new volume** when moving from the v0.3.1 bundled 13.1.2 database. Do not downgrade in place.

[v0.3.2-rc.3](docs/rock/releases/v0.3.2-rc.3.md) initializes `admin` on an empty Helm install without an administrator Secret. Restrict access to the installer until the first password change. Existing accounts are unchanged. The server gets its own projected ServiceAccount token, without new RBAC grants.

[v0.3.2-rc.4](docs/rock/releases/v0.3.2-rc.4.md) sets the default container for `kubectl` and fixes stale ServiceAccount references when rolling back to rc.2.

[v0.4.0-rc.2](docs/rock/releases/v0.4.0-rc.2.md) shows **Runtime → Resource Management** alongside Headlamp. The native workspace uses Rock's ServiceAccount and [namespace grants and RBAC](charts/rock/README.md#原生资源只读访问). Without grants it shows setup information. Pod logs and Secret metadata are opt-in per namespace. Server logs go to stdout as timestamped JSON; set Helm `logLevel` to `debug`, `info` (default), `warn` or `error`.

[v0.4.0-rc.3](docs/rock/releases/v0.4.0-rc.3.md) adds a fixed Kubernetes directory, filtered namespace events with UID-based navigation, and on-demand delivery links. The main navigation remembers each user's preference. `publicOrigin` now defaults to empty; set an explicit HTTPS origin for production.

> [!WARNING]
With schema 54, self-registration is disabled. Platform admins belong to **平台管理** and create users with an initial business team and roles. Team admins can add existing users by email. Set your default team in **个人设置 → 我的团队**. It changes the login destination, not permissions.

[v0.4.0-rc.4](docs/rock/releases/v0.4.0-rc.4.md) (schema 55): assign Kubernetes namespaces in **Platform Administration → Namespaces** and bind them to environments in **Team Management → Environments**. Rock stores grants in its database. Team changes never modify Kubernetes RBAC. Keep the [legacy policy mount](charts/rock/README.md#原生资源只读访问) for the first upgrade only.

**[v0.4.0-rc.5](docs/rock/releases/v0.4.0-rc.5.md):** [Team roles](docs/rock/resource-workspace.md#权限边界) replace per-namespace switches for existing and new grants. All four roles can view Pod logs. Viewers cannot access Secrets or ConfigMaps; other roles see metadata only. Only admins and developers can preflight and create resources. Review namespace assignments and ServiceAccount permissions before upgrading.

**[v0.4.0-rc.6](docs/rock/releases/v0.4.0-rc.6.md):** Explore a namespace overview and resource map, open standalone resource details, and follow a Deployment to its Pods. The Pod log viewer supports current and previous instances, search, filtering and a five-second refresh interval. No database migration from RC.5 is required.

**[v0.4.0-rc.7](docs/rock/releases/v0.4.0-rc.7.md):** Pod logs stream the last 200 lines by default (up to 5,000). Review namespace grants before upgrading: non-viewers can read ConfigMap contents. Only team admins and developers can see Secret keys and reveal a single decoded value after password and CAPTCHA verification. No database migration from RC.6 is required.

**[v0.4.0-rc.8](docs/rock/releases/v0.4.0-rc.8.md):** Resource lists use Kubernetes wide columns. Ingress forms suggest classes, Services and ports. Review grants before upgrading: all four roles can read event messages and sources for authorized resources. Live YAML omits `metadata.managedFields` but exposes annotations and literal environment variables on non-Secret objects. Secret values remain masked. No database migration from RC.7 is required.

**[v0.4.0-rc.9](docs/rock/releases/v0.4.0-rc.9.md):** Compare resource snapshots and edit selected Deployment, ClusterIP Service and Ingress fields with Kubernetes dry-run and explicit confirmation. YAML remains read-only. Back up the database and credential keyring before migrating from schema 56 to 58. Review namespace grants: encrypted snapshots may contain ConfigMap data and literal environment variables.

> Since v0.3.2-rc.3, **Runtime → Headlamp** is visible by default. Without a configured token Secret it only shows a notice. In compatibility mode **all signed-in users share one Kubernetes identity**. Use only in an isolated cluster with trusted users. The server's own ServiceAccount is never a fallback for Headlamp.

## Optional development sandboxes

Keep using your local IDE, or open a branch in a persistent Workspace via Web IDE or SSH. You can pause and resume it without losing files. CI uses committed code, not uncommitted changes in a Workspace.

The [local Workspace setup](dev/controlplane/README.md#data-boundary) uses a separate Docker worker and gateway. The Helm Chart does not install them. The worker needs access to the host Docker socket; enable it only on a trusted development host.

## Develop and verify

Local builds outside Docker also require Node.js 24 and npm. The Make targets build the embedded web assets first. Run `make frontend-build` before invoking Go directly in a fresh checkout.

```bash
make controlplane-test
make controlplane-race
make controlplane-build
git diff --check
```

| Area | Resources |
| --- | --- |
| Web and API | [Vue and TypeScript](frontend/) · [Route manifest](frontend/src/routes.json) · [Go server and API guide](backend/controlplane/README.md) |
| Delivery and operations | [Architecture](docs/rock/architecture.md) · [Artifact verification](docs/rock/artifact-plan.md) · [Operations](docs/rock/operations.md) · [K3s drills](dev/k3s/README.md) |
| Project maintenance | [Implementation plan](docs/rock/implementation.md) · [Backlog validator](docs/rock/plan.py) · [GitHub Actions release workflow](docs/rock/releases/README.md) |

The GitHub Actions workflow publishes Rock itself. Project CI inside Rock uses Argo Workflows.

## License

[MIT](LICENSE)

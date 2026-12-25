# Rock

**English** | [简体中文](README.zh-CN.md)

Rock is a web console for teams to build, deliver, and operate applications. Follow a Git commit through CI and verification to the exact image running in Kubernetes, or start with an unhealthy instance and trace it back to the release that changed it.

[Release v0.4.1](https://github.com/Astro24002/Rock/releases/tag/v0.4.1) · [Helm guide](charts/rock/README.md) · [Documentation](docs/README.md) · [Roadmap](docs/rock/implementation.md)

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

One Go service, `rock-server`, serves the embedded web console and API and runs the controllers. No separate frontend or NGINX deployment is required. See the [v0.4.1 release notes](docs/rock/releases/v0.4.1.md) for the Chart and Linux amd64 image.

Preview the manifests without modifying a cluster:

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.4.1 --namespace rock
```

New installations bundle MariaDB 12.3.2. Set `mariadb.enabled=false` for an external database. Follow the [Helm guide](https://github.com/Astro24002/Rock/blob/v0.4.1/charts/rock/README.md) to prepare Secrets, storage and an HTTPS origin. Bootstrap only an empty database and restrict access until the initial administrator changes the password.

> [!WARNING]
> Back up the database, Helm values and credential keyring before upgrading to schema 58. **Do not downgrade the bundled v0.3.1 MariaDB 13.1.2 volume in place.** [Restore a logical backup into a new volume](charts/rock/README.md#从-v031-内置库迁移) first. RC.9 already uses schema 58.

## Kubernetes resource management

**[v0.5.0-rc.2 pre-release](https://github.com/Astro24002/Rock/releases/tag/v0.5.0-rc.2):** Platform admins grant environment types. Creating an environment creates one dedicated namespace. Removing the environment revokes access; reclaiming the namespace requires a separate platform admin review and confirmation. Headlamp has been removed. The [RC Chart](charts/rock/README.md#服务账号和权限) grants cluster-wide namespace deletion and workload writes by default. Use a controlled cluster and [review legacy grants](docs/rock/r5-acceptance.md) before upgrading.

**New in RC.2:** Platform admins can grant one team access to an existing namespace without creating a delivery environment. Open **平台管理 → 平台服务 → 命名空间管理**. Team roles still apply. Revoking access leaves the namespace and its resources intact.

**The following describes the v0.4.1 release.**

Open **运行环境 → 资源管理** for namespace topology, wide tables, workload details, events and container logs. Compare configuration history, preview changes with Kubernetes dry-run and confirm selected Deployment, ClusterIP Service or Ingress edits. Managed resources may be overwritten by another controller. Rock records observed changes without reapplying the edit.

- Platform admins create users and assign namespaces to teams. Team admins add existing users and bind namespaces to environments. Team roles and grants are stored in Rock, not in per-user Kubernetes bindings.
- Review [ServiceAccount permissions](https://github.com/Astro24002/Rock/blob/v0.4.1/charts/rock/README.md#原生资源只读访问) and [data visibility](docs/rock/resource-workspace.md#权限边界). The chart binds namespace admin in the installation namespace by default. Keep it separate from team workloads.
- The native workspace does not need Headlamp. Its optional compatibility proxy uses **one shared Kubernetes identity** outside Rock's team grants. Leave it unconfigured unless all users are trusted.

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

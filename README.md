# Rock

**English** | [简体中文](README.zh-CN.md)

Rock is a web console for teams to build, deliver, and operate applications. Follow a Git commit through CI and verification to the exact image running in Kubernetes, or start with an unhealthy instance and trace it back to the release that changed it.

[Release v0.3.0](https://github.com/Astro24002/Rock/releases/tag/v0.3.0) · [Helm guide](charts/rock/README.md) · [Documentation](docs/README.md) · [Roadmap](docs/rock/implementation.md)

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
2. Select the initial team, open **工程项目** (Projects), and add a Git repository. Check its branches and recent commits. The console is currently in Chinese.
3. To run CI, configure Argo in platform settings, add a [team workflow](dev/argo/README.md), and select it in the project's CI settings.

Use `make controlplane-dev-status` or `make controlplane-dev-logs` to troubleshoot startup. `make controlplane-dev-down` stops the local stack and preserves the database and credentials. See [local development](dev/controlplane/README.md) for alternate ports and account settings.

## Deploy with Helm

One Go service, `rock-server`, serves the embedded web console and API and runs the controllers. No separate frontend or NGINX deployment is required. The [v0.3.0 Chart and Linux amd64 image](docs/rock/releases/v0.3.0.md) are public on GHCR.

Preview the manifests without modifying a cluster. The original v0.3.0 Chart uses a short image name, so keep the repository override when installing from GHCR.

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.3.0 \
  --namespace rock --set-string image.repository=ghcr.io/astro24002/rock-server
```

Follow the [Helm guide](charts/rock/README.md) to prepare an external MariaDB database and Kubernetes Secrets, then choose a fresh install or an upgrade. Bootstrap only an empty database.

> [!WARNING]
> The optional Headlamp integration is off by default. Enabling it disables self-registration, but **all signed-in users share one Kubernetes identity**, regardless of team or role. An administrator token gives every signed-in user cluster administrator privileges. Use only in a dedicated, isolated cluster with trusted users.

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

The GitHub Actions workflow publishes Rock itself. Project CI inside Rock uses Argo Workflows. The v0.3.1 release workflow has passed a verification run; v0.3.1 has not been released.

## License

[MIT](LICENSE)

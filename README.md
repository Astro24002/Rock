# Rock Control Plane

Rock is an application delivery and operations platform. Its core workflow is CI/CD, application delivery and runtime visibility. Branch-based cloud Workspaces are optional.

Start with the [product and engineering index](docs/README.md) for the target architecture, [implementation plan](docs/rock/implementation.md) and the distinction between shipped foundations and planned capabilities. Run `python3 docs/rock/plan.py` from the repository root to validate the backlog and identify the next task.

**Stable release: [v0.3.0](docs/rock/releases/v0.3.0.md).** The Helm Chart and Linux amd64 server image are public on GHCR. Preview the manifests without contacting a cluster:

```bash
helm template rock oci://ghcr.io/astro24002/charts/rock --version 0.3.0 \
  --namespace rock --set-string image.repository=ghcr.io/astro24002/rock-server
```

Follow the [Helm guide](charts/rock/README.md) to prepare MariaDB and Secrets before installation. The original v0.3.0 Chart requires the repository override above for GHCR. The [v0.3.1 release workflow](docs/rock/releases/README.md) has passed a verification run; v0.3.1 is not published.

`rock-server` serves Web and API without a separate NGINX Deployment. Optional Headlamp integration is disabled by default: it shares a Kubernetes identity across all signed-in users and is only for isolated, trusted trials. Production execution remains disabled.

The current backend provides:

- UUID-based user identity
- Teams and time-bounded memberships
- Independent platform roles
- Email/password registration and login, persistent browser sessions, password changes and user/team administration
- Explicit team request scope
- Read-only identity and team-context APIs
- One-time empty-schema bootstrap
- Team membership commands with transactional Operations and Outbox records
- Team-scoped Project registry for multiple Git repositories, with idempotent creation
- Project CI via Argo Workflows, team workflow definitions, artifact registry browsing, and delivery environment and target configuration
- Project-scoped Workspace authority records with generated names, pinned Commit/image references, and independent notes
- Platform and team development-environment catalogues with immutable image versions and pinned Workspace references
- Versioned project defaults for development environments, with Workspace inheritance and explicit overrides
- An optional Docker Workspace worker with leased events, persistent code volumes, readiness checks and explicit failure retry
- An authenticated Web IDE gateway with isolated Workspace origins, single-use tickets and HTTP/WebSocket proxying
- Personal SSH public keys and a restricted Workspace jump gateway
- Continuous Workspace health observations with expiry and connection revocation
- Isolated environment image contract checks with execution history and disposable resources
- Environment image builds from pinned base versions and explicit scripts, with registry publication and immutable version saving
- Encrypted Git HTTPS, registry and model credentials with metadata-only queries and transactional revocation
- Explicit project Git credential grants and private HTTPS checkout in a trusted disposable helper
- Version-bound Registry pull grants and explicit private publication credentials for reusable environment images
- Verified personal Codex / Claude Code model bindings, third-party providers and explicit Workspace credential delivery
- An embedded web console with separate project, Workspace, environment, personal settings and diagnostics routes for exercising the live control-plane API

The removed legacy application service, frontend, workflow service, artifact service, CI foundation, old migrations, and old database are intentionally not part of this repository state. The control plane does not import, start, or inspect them.

## Repository Layout

```text
frontend/                        Vue + TypeScript entries embedded into the Go server
backend/
  cmd/controlplane/              API runtime
  cmd/controlplane-bootstrap/    one-time governance bootstrap
  cmd/controlplane-worker/       leased Workspace runtime worker
  cmd/controlplane-gateway/      authenticated Web IDE gateway
  controlplane/migrations/       independent schema migrations
  internal/controlplane/         domain, auth, scope, persistence, HTTP
  controlplane/README.md         deployment and API workflow
docs/rock/                       product, architecture, contracts, operations and prioritized backlog
docs/superpowers/                subsystem designs and historical plans
```

## Requirements

- Go 1.25+
- Node 24 and npm for local frontend and Go builds (Docker builds include the toolchain)
- MariaDB 11+ or compatible MySQL
- `migrate` CLI for production schema migration

## Verify

The Make targets build the embedded Web assets. Run `make frontend-build` before invoking Go directly from a fresh checkout. `make frontend-dev` serves the identity pages, `/workbench` and `/team/environments` at `http://127.0.0.1:5173` and proxies remaining routes to a development server on port 8090. Start that server with `ROCK_CONTROL_PLANE_PUBLIC_ORIGIN=http://127.0.0.1:5173` for same-origin writes. The [route manifest](frontend/src/routes.json) assigns each path to exactly one page entry.

```bash
make controlplane-test
make controlplane-race
make controlplane-build
git diff --check
```

## Run

For an isolated local development environment with a database and a development identity:

```bash
make controlplane-dev-up
```

Open `http://127.0.0.1:8090/login`, or register at `/register`. Administrator credentials are stored in the ignored `.local/controlplane-dev/bootstrap.json` and `login-password.txt`. Users register with email/password and administrators assign their teams. See [local development setup](dev/controlplane/README.md) for account configuration, port selection, and persistent state.

For deployment with an external database:

Configure the `ROCK_CONTROL_PLANE_*` variables documented in [backend/controlplane/README.md](backend/controlplane/README.md), migrate the dedicated database, bootstrap the first governance user/team, then run:

```bash
make controlplane-run
```

The web console is served at `/`. Enable the Docker Worker, IDE gateway and local image registry with `make controlplane-dev-worker-up` to prepare a Git repository at the pinned Commit, create a persistent volume, check services and open the Web IDE from the Workspace list. Each Workspace uses an isolated browser origin; the gateway never receives the control-plane login cookie. Owners and administrators can pause, resume and recycle instances while retaining persistent files and notes. Public-key SSH connections use a restricted jump gateway and retain user private keys on the client. Development environments can build and publish new image versions from explicit scripts without exporting Workspace data. Administrators can grant their Git HTTPS credential to a project; a trusted helper prepares private code without exposing the credential to user images. Team environment versions can bind Registry credentials for private image pulls, checks and base-image builds. Builds can explicitly authorize private publication, and the resulting version retains its output credential for later pulls. The Engine receives authentication without exposing it to user containers. See the [private Git design](docs/superpowers/specs/2026-10-30-private-git-workspace-design.md), [private Registry design](docs/superpowers/specs/2026-10-30-private-registry-design.md) and [credential storage design](docs/superpowers/specs/2026-10-30-credential-storage-design.md).

The [Workspace design](docs/superpowers/specs/2026-10-10-ai-workspace-ide-model-provider-design.md) covers the optional development experience. The delivery path connects [tracked artifacts and verification](docs/rock/artifact-plan.md) to application releases, non-production deployments, runtime inspection and rollback.

Implemented governance foundation: [Phase 0 identity and team scope design](docs/superpowers/specs/2026-08-17-control-plane-phase0-identity-team-scope-design.md).

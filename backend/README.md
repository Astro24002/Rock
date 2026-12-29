# Rock Control Plane Backend

The backend directory contains the standalone control plane: Phase 0 identity/team scope, Phase 1 membership commands, Team-scoped Project registry, development-environment catalogue, and Workspace authority records.

## Components

```text
cmd/controlplane/              HTTP API runtime
cmd/controlplane-bootstrap/    one-time empty-schema bootstrap
cmd/controlplane-worker/       optional leased Docker Workspace worker
cmd/controlplane-gateway/      authenticated HTTP/WebSocket IDE gateway
controlplane/migrations/       identity, membership operations, and projects
internal/controlplane/
  account/                      email registration, passwords and browser sessions
  authn/                        shared authenticated principal types
  bootstrap/                    manifest validation and seed construction
  config/                       independent ROCK_CONTROL_PLANE_* config
  credential/                   encrypted service credentials and metadata contracts
  devenvironment/               environment catalogue and immutable image versions
  httpapi/                      routes, middleware, handlers, envelopes
  identity/                     user domain and identity service
  persistence/                  control-plane repository and rows
  operation/                     idempotent command and transaction records
  outbox/                        transactional event records
  project/                       team-owned Git repository registry
  repobrowse/                    read-only HTTPS Git snapshots, trees and text previews
  workspace/                     project workspace authority records
  workspaceruntime/              worker, lifecycle, continuous health and Docker adapter
  scope/                        explicit team request scope resolution
  team/                         team and membership domain
  web/                          embedded control-plane API console
```

The backend has no legacy server entrypoint, legacy business models, legacy migrations, or dependency on the old application service.

See [controlplane/README.md](controlplane/README.md) for database setup, bootstrap, runtime configuration, and curl examples.

For local development, run `make controlplane-dev-up` from the repository root. The [development setup](../dev/controlplane/README.md) provides an isolated PostgreSQL 18 database, SQL migrations and an initial administrator with email/password login.

After the API starts, open `http://127.0.0.1:8090/login` for email/password login or `/register` for registration. Administrators assign users to teams. Environment versions store immutable digests and IDE/SSH settings. Enable the Docker Worker and IDE gateway with `make controlplane-dev-worker-up` to prepare public Git code, persistent volumes and service checks, then open Web IDE from the Workspace list. The console supports pause, resume, recycle, progress and retry of the last failed action. Resume preserves the original instance and files; recycle retains the persistent volume and database note. Public-key SSH access is available for environment versions with an explicit `ssh_user` and the supported image contract. Users manage their keys in the console and download SSH configuration with pinned host keys.

## Commands

The project **代码仓库** tab reads locally persisted HTTPS Git branch metadata and up to 20 first-parent commits per branch. Opening the page, reloading it and switching branches use the local copy. The first read initializes missing data; **刷新仓库** sends `refresh=true` and waits for a remote synchronization using the current project Git credential (or anonymous public access). An API-process background loop checks due repositories every minute and synchronizes initialized repositories every 30 minutes, even without an open browser. Failed syncs preserve the last successful state, record a sanitized error, and retry at the next interval; manual refresh can retry immediately. Ordinary reads never synchronize merely because data is overdue. The page retains visible history during refresh and checks local state once a minute while visible.

Migration 21 adds `repository_caches`: branch names, commit summaries and synchronization timestamps survive API restarts, with an 8 MiB metadata limit per project. No credentials or file contents are persisted in this cache. All reads require effective team membership and a valid current credential binding; changed project configuration invalidates the local copy. It does not inspect a Workspace. Credentials and raw remote errors are never returned. The API never checks out files, executes hooks, follows redirects or fetches submodules. Concurrent remote synchronizations for the same project are combined, and local reads remain available during synchronization.

The repository view places branches on the left and recent commits directly on the right. Clicking a branch updates its commit history; there is no duplicate branch dropdown or latest-commit summary. It omits the project's registration metadata and file browser, and makes no directory/file API requests. The branch list pins the project's configured default branch first (falling back to remote HEAD if absent), then orders other branches by their tip commit's committer timestamp, newest first. Git does not expose branch push/update times. Synchronization fetches all branch histories at depth 20 under the existing timeout and storage limits. The page initially displays six branches, with a button to expand/collapse the remainder. A forced refresh falls back to the main branch if the previously selected branch was deleted.

Read endpoints under `/v1/teams/:team_id/projects/:project_id/repository`:

- `GET ?branch=<optional branch>` reads persisted local branch and commit metadata. The response includes `cached`, `fetched_at`, `next_sync_at` and, after a failed background sync, `last_sync_error`.
- `GET ?branch=<optional branch>&refresh=true` forces remote synchronization before returning metadata. With no local data, the first ordinary read also initializes it.
- `GET /tree?snapshot=<snapshot_id>&path=<directory>` lists a directory.
- `GET /blob?snapshot=<snapshot_id>&path=<file>` returns a UTF-8 text preview.

File snapshots last five minutes, with up to four cached in memory and two concurrent remote reads per API process. Metadata survives restart; file APIs require a nonempty, unexpired `snapshot_id`, obtained by forcing a refresh after restart or eviction. Limits: 22-second remote reads, 2 MiB reference responses, 32 MiB packs, 16 MiB per decoded Git object, 64 MiB total decoded objects, 100,000 objects, 2,000 branches/directory entries, and 256 KiB text previews. Binary files, symlinks and submodules are identified without following them. SSH repositories, write operations, full history pagination and Git LFS downloads are not included.

The console's **服务凭据** section registers Git HTTPS, Registry and model API secrets without returning them. Configure `ROCK_CREDENTIAL_KEYRING_FILE` for the API and trusted Worker. Local initialization generates and preserves this file. Administrators can grant their Git credential through project configuration; the Worker uses an operator-managed helper to prepare private code at the pinned Commit, without passing credentials to user images. Team environment versions can bind their maintainer's Registry credential for private image checks, Workspace pulls and base-image builds. Builds can authorize a separate publication credential; the result version retains that output binding. Configure the same `ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX` for API and Worker. Personal model providers, protocol/CLI checks and explicit Workspace model grants are available; see the [private Git design](../docs/superpowers/specs/2026-10-30-private-git-workspace-design.md) and [private Registry design](../docs/superpowers/specs/2026-10-30-private-registry-design.md). See [model runtime design](../docs/superpowers/specs/2026-10-30-model-provider-runtime-design.md) for Codex and Claude Code.

```bash
go test ./internal/controlplane/... ./cmd/controlplane/... ./cmd/controlplane-bootstrap/... ./cmd/controlplane-worker/...
go test -race ./internal/controlplane/...
go build ./cmd/controlplane ./cmd/controlplane-bootstrap ./cmd/controlplane-worker
```

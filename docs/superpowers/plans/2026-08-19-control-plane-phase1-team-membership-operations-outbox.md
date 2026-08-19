# Control Plane Phase 1 Team Membership Operations And Outbox Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add authoritative Team creation, Membership grant/revoke commands, synchronous Operations, and a local transactional Outbox to the standalone Rock control plane.

**Architecture:** Extend the existing modular monolith with command, authorization, operation, and outbox boundaries. Successful mutations, their Operation record, and their Outbox message commit in one control-plane database transaction. Platform admin authorization remains separate from Team Membership and never synthesizes Team scope.

**Tech Stack:** Go 1.25, Gin, GORM, MariaDB/MySQL, SQLite repository tests, `google/uuid`, `testify`.

**Spec:** `docs/superpowers/specs/2026-08-19-control-plane-phase1-team-membership-operations-outbox-design.md`

## Global Constraints

- Remain independent of every removed legacy service, table, migration, configuration, and dependency.
- Actor identity comes only from the authenticated JWT subject; request bodies cannot override it or the path Team UUID.
- Create Team requires active `platform_admin`.
- Grant and revoke require active `platform_admin` or active `admin` Membership in the target Team.
- Team admins require exactly one matching `X-Active-Team-Id`; platform admins use platform scope and do not receive synthesized Membership.
- Every command requires exactly one non-empty `Idempotency-Key`.
- Successful mutation, successful Operation, and Outbox message commit in one transaction.
- Expected business failures may commit a failed Operation without mutation or Outbox; infrastructure failures roll back.
- Membership history is preserved; revoke changes status and increments version.
- Do not implement approvals, async execution, an Outbox dispatcher, broker publication, audit projections, Service, Environment, TeamAsset, or executors.
- Use TDD for every behavior: failing test, observed failure, minimum implementation, passing focused tests, then refactor.

## File Map

Create: `backend/controlplane/migrations/000002_operation_outbox.up.sql`, `backend/controlplane/migrations/000002_operation_outbox.down.sql`, `backend/internal/controlplane/operation/model.go`, `operation/model_test.go`, `outbox/model.go`, `outbox/model_test.go`, `authorization/service.go`, `authorization/service_test.go`, `command/model.go`, `command/model_test.go`, `command/service.go`, `command/service_test.go`, `httpapi/command_handlers.go`, `httpapi/command_middleware.go`, and `httpapi/command_router_test.go`.

Modify: `backend/internal/controlplane/persistence/models.go`, `persistence/repository.go`, `persistence/repository_test.go`, `team/service.go`, `httpapi/router.go`, `httpapi/middleware.go`, `httpapi/handlers.go`, `cmd/controlplane/main.go`, `backend/controlplane/README.md`, and `Makefile`.

Do not create files under removed legacy package paths.

---

### Task 1: Operation, Outbox, And Command Contracts

**Files:** Create the operation, outbox, and command model files listed above.

**Interfaces:** Produces domain contracts consumed by persistence, authorization, command services, and HTTP handlers.

- [ ] **Step 1: Write failing tests.** Test fixed Operation types `team.create`, `membership.grant`, `membership.revoke`; statuses `pending`, `succeeded`, `failed`; fixed Outbox events `team.created`, `membership.granted`, `membership.revoked`; invalid values; failed Operation error-code requirements; and event aggregate validation.

- [ ] **Step 2: Verify RED.** Run `cd backend && go test ./internal/controlplane/operation ./internal/controlplane/outbox ./internal/controlplane/command -run 'TestOperation|TestOutbox|TestCommand' -v`. Expect failure because packages and types do not exist.

- [ ] **Step 3: Implement minimum contracts.** Define `operation.Type`, `operation.Status`, `operation.Operation`, and `operation.Input`; include UUID, actor, scope, optional Team/target User IDs, request ID, idempotency key, SHA-256 command hash, canonical payload, error code, and UTC timestamps. Define `outbox.EventType`, aggregate constants, status constants, and `outbox.Message` with Operation ID, aggregate ID, payload, attempts, availability, and redacted last error.

Define command DTOs and methods:

`CreateTeam{Slug, Name}` with lowercase slug normalization and Phase 0 slug validation.

`GrantMembership{TeamID, UserID, Role, EffectiveAt, ExpiresAt}` with UUID, role, and time-window validation.

`RevokeMembership{TeamID, MembershipID, ExpectedVersion}` with positive version validation.

Canonicalize validated command JSON and hash it with SHA-256 for idempotency comparisons.

- [ ] **Step 4: Verify GREEN.** Run `cd backend && go test ./internal/controlplane/operation ./internal/controlplane/outbox ./internal/controlplane/command -v`. Expect all tests to pass.

- [ ] **Step 5: Commit.** Run `git add backend/internal/controlplane/operation backend/internal/controlplane/outbox backend/internal/controlplane/command && git commit -m "feat: add control plane command and event contracts"`.

### Task 2: Operation/Outbox Migration And Persistence

**Files:** Create `000002_operation_outbox.up.sql` and `.down.sql`; modify persistence models, repository, and tests.

**Interfaces:** Consumes Task 1 models and produces transaction-aware readers and writers for authorization and command services.

- [ ] **Step 1: Write failing persistence tests.** Cover Operation idempotency uniqueness per actor, Outbox uniqueness per Operation/event, foreign keys, expected-version revoke, successful mutation/Operation/Outbox commit, and forced transaction rollback. Extend the SQLite fixture to migrate only Phase 0 plus the two new tables.

- [ ] **Step 2: Verify RED.** Run `cd backend && go test ./internal/controlplane/persistence -run 'TestOperation|TestOutbox|TestMembershipRevoke|TestTransaction' -v`. Expect missing-row or missing-method failures.

- [ ] **Step 3: Add rows and SQL migration.** Add GORM rows named exactly `operations` and `outbox_messages`. Use `char(36)` UUIDs, `DATETIME(6)` UTC timestamps, JSON payloads, fixed-length command hashes, status/type checks, and foreign keys to Phase 0 tables. Add unique keys `(actor_user_id, idempotency_key)` and `(operation_id, event_type)`, plus status/time indexes. Drop Outbox before Operations in the down migration.

- [ ] **Step 4: Add narrow transaction interfaces.** Define application-owned interfaces with methods equivalent to `FindOperationByIdempotency(ctx, actorID, key)`, `CreateOperation`, `UpdateOperationStatus`, `CreateTeam`, `CreateMembership`, `RevokeMembership(ctx, membershipID, expectedVersion, at)`, `FindUser`, `FindTeam`, `FindActiveMembership`, `FindEffectivePlatformAdmin`, and `CreateOutbox`. Add a transaction runner that commits expected failed Operations without business writes, but rolls back infrastructure errors.

- [ ] **Step 5: Verify GREEN.** Run `cd backend && go test ./internal/controlplane/persistence -v` and expect all repository tests to pass.

- [ ] **Step 6: Check isolation and commit.** Run `rg -n 'applications|pipelines|environments|k8s_clusters|artifact' backend/controlplane/migrations backend/internal/controlplane/persistence` and `git diff --check`; expect no legacy output and clean whitespace. Commit with `feat: add operation and outbox persistence`.

### Task 3: Platform Role And Team Admin Authorization

**Files:** Create `authorization/service.go` and its tests; modify persistence repository/tests and `team/service.go`.

**Interfaces:** Consumes Phase 0 scope and role models; produces authorization methods for command services.

- [ ] **Step 1: Write failing tests.** Cover active platform admin permission, matching Team admin permission, viewer denial, expired/revoked platform-role denial, target Team mismatch, and the invariant that platform scope contains no Membership fields.

- [ ] **Step 2: Verify RED.** Run `cd backend && go test ./internal/controlplane/authorization -v`; expect missing package/method failures.

- [ ] **Step 3: Add effective platform-role query.** Implement `FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) error`. Require active User, active `platform_admin`, platform scope, `effective_at <= now`, and absent or future expiry. Map absence to `ErrPlatformRoleRequired`.

- [ ] **Step 4: Implement authorization service.** Define `Actor{UserID, Scope}` and methods `RequirePlatformAdmin(ctx, actor)`, `RequireTeamAdmin(ctx, actor, teamID)`, and `CanManageTeam(ctx, actor, teamID)`. Team admin requires Team Scope, matching active Team ID, and role `admin`. `CanManageTeam` permits a valid platform admin or Team admin without mutating the scope.

- [ ] **Step 5: Verify and commit.** Run `cd backend && go test ./internal/controlplane/authorization ./internal/controlplane/team ./internal/controlplane/scope ./internal/controlplane/persistence -v`, then commit with `feat: authorize control plane write commands`.

### Task 4: Command Application Services And Transactional Outbox

**Files:** Create `command/service.go` and tests; modify operation model and persistence repository.

**Interfaces:** Consumes command models, transaction runner, and authorization service. Produces:

`CreateTeam(context.Context, Actor, idempotencyKey string, CreateTeam) (operation.Operation, error)`

`GrantMembership(context.Context, Actor, idempotencyKey string, GrantMembership) (operation.Operation, error)`

`RevokeMembership(context.Context, Actor, idempotencyKey string, RevokeMembership) (operation.Operation, error)`

- [ ] **Step 1: Write failing service tests.** Cover successful Team creation, Team admin grant, platform admin grant without Membership, stale revoke, equivalent idempotent retry, different-payload key conflict, failed Operation without Outbox, and infrastructure rollback of Operation/mutation/Outbox.

- [ ] **Step 2: Verify RED.** Run `cd backend && go test ./internal/controlplane/command -v`; expect missing service failures.

- [ ] **Step 3: Implement common command flow.** Require exactly one non-empty idempotency key, normalize/validate the command, calculate its canonical hash, select platform or Team authorization, and execute the operation through one transaction. The runner resolves Membership Team/User references after creating the pending Operation and before the business savepoint; successful Membership Operations require both resolved foreign keys, while expected failures with impossible targets retain null references and the requested UUIDs in canonical payload. An equivalent existing actor-scoped Operation returns unchanged; a different hash returns `ErrIdempotencyConflict`.

- [ ] **Step 4: Implement Team create.** Generate Team UUID, create active Team version 1 with UTC timestamps, write `team.created`, and mark the Operation succeeded. Map slug uniqueness to a failed Operation with `TEAM_SLUG_ALREADY_EXISTS`.

- [ ] **Step 5: Implement Membership grant.** Verify active User and Team, reject an existing active pair, create a new active Membership version 1 with `source = control-plane-command`, write `membership.granted`, and mark the Operation succeeded. Preserve revoked/expired history.

- [ ] **Step 6: Implement Membership revoke.** Verify Team ownership, active status, and exact expected version; set status `revoked`, increment version, update time, write `membership.revoked`, and mark the Operation succeeded. Map stale version to `CONCURRENT_MODIFICATION` and inactive target to `MEMBERSHIP_NOT_ACTIVE`.

- [ ] **Step 7: Verify and commit.** Run focused package tests and `cd backend && go test -count=1 -race ./internal/controlplane/command ./internal/controlplane/authorization ./internal/controlplane/persistence`; commit with `feat: add transactional team membership commands`.

### Task 5: HTTP Command Middleware, Handlers, And Routes

**Files:** Create command handlers, command middleware, and router tests; modify router, shared middleware, and handler dependency structs.

**Interfaces:** Consumes `command.Service`, authenticated session, Team Scope, platform authorization, and existing envelopes. Produces three command routes.

- [ ] **Step 1: Write failing HTTP tests.** Test missing/duplicate/whitespace idempotency keys, platform-only Team creation, Team admin matching scope, platform admin targeting a Team without Membership, viewer denial, stale revoke mapping, operation-only success data, request-ID propagation, redaction, and body actor/team override rejection.

- [ ] **Step 2: Verify RED.** Run `cd backend && go test ./internal/controlplane/httpapi -run 'Test(CreateTeam|TeamAdmin|PlatformAdmin|Revoke|Command)' -v`; expect route/dependency failures.

- [ ] **Step 3: Implement idempotency and command authorization middleware.** Reject zero/multiple/empty/trimmed keys with `IDEMPOTENCY_KEY_REQUIRED`. Use existing Team Scope when the header is supplied and require path equality. Permit platform admin through platform scope when no Team Membership exists. Never synthesize Membership into session or scope.

- [ ] **Step 4: Implement handlers and routes.** Decode JSON with unknown-field rejection and no trailing document. Add `POST /v1/teams`, `POST /v1/teams/:team_id/memberships`, and `POST /v1/teams/:team_id/memberships/:membership_id/revoke`. Return only `{data:{operation_id},request_id}` and map stable command errors without exposing internal errors.

- [ ] **Step 5: Verify and commit.** Run `cd backend && go test -count=1 ./internal/controlplane/httpapi ./internal/controlplane/command ./internal/controlplane/authorization` and then `go test -count=1 ./internal/controlplane/...`; commit with `feat: expose team membership command API`.

### Task 6: Runtime Wiring, Migration Commands, And Documentation

**Files:** Modify `backend/cmd/controlplane/main.go`, `backend/controlplane/README.md`, and `Makefile`.

**Interfaces:** Consumes completed command, authorization, persistence, and HTTP packages; produces a runnable standalone process.

- [ ] **Step 1: Add build-first wiring check.** Update dependency construction in `main.go` through a local router-builder function so the command service is an explicit dependency; run `cd backend && go build ./cmd/controlplane` and observe missing wiring before implementation.

- [ ] **Step 2: Wire services.** Construct effective platform-role reader, authorization service, command service, and HTTP dependencies from the existing repository and system clock. Keep one database connection and only `ROCK_CONTROL_PLANE_*` configuration.

- [ ] **Step 3: Verify migration command.** Keep `controlplane-migrate` restricted to `backend/controlplane/migrations`; never fall back to `DATABASE_URL`.

- [ ] **Step 4: Update documentation.** Document migration `000002_operation_outbox`, Idempotency-Key retry behavior, all three command examples, platform versus Team scope, Operation-only responses, and the fact that Outbox is persisted locally but not dispatched in this phase.

- [ ] **Step 5: Verify and commit.** Run `make controlplane-test`, `make controlplane-build`, `cd backend && go vet ./...`, and `git diff --check`; commit with `feat: wire control plane command runtime`.

### Task 7: Full Acceptance And Isolation Verification

**Files:** Modify only files required by failing verification or documentation corrections.

- [ ] **Step 1: Run complete verification.** Run `cd backend && go test -count=1 -race ./internal/controlplane/...`, `cd backend && go test -count=1 ./...`, `cd backend && go build -a ./cmd/controlplane ./cmd/controlplane-bootstrap`, `cd backend && go vet ./...`, and `git diff --check`. All must exit zero.

- [ ] **Step 2: Verify isolation.** Run `rg -n 'rock/internal/(service|repository|middleware|model)|rock/pkg/response|cmd/server' backend/cmd/controlplane backend/cmd/controlplane-bootstrap backend/internal/controlplane` and `rg -n 'applications|pipelines|environments|k8s_clusters|artifact' backend/controlplane/migrations backend/internal/controlplane/persistence`; both must produce no output.

- [ ] **Step 3: Review acceptance criteria.** Confirm every successful mutation has exactly one Operation and Outbox message; expected failures have neither mutation nor Outbox; infrastructure failures roll back; idempotency is actor- and payload-sensitive; platform admin never receives implicit Membership; Team admin requires matching scope; revoke preserves history and increments version.

- [ ] **Step 4: Inspect final state.** Run `git status --short` and `git log --oneline --decorate -8`. Confirm there are no generated binaries or unrelated legacy files.

- [ ] **Step 5: Commit final adjustments.** Run `git add backend docs Makefile && git commit -m "test: verify control plane command phase"` only when the final verification is clean.

## Completion Criteria

The implementation is complete only after all seven tasks are checked, Task 7 passes, every acceptance criterion in the Phase 1 specification is covered by code and tests, and the repository still contains only the standalone control plane plus its architecture documents.

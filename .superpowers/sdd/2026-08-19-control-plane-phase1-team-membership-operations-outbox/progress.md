# SDD ledger - plan: docs/superpowers/plans/2026-08-19-control-plane-phase1-team-membership-operations-outbox.md

## Setup

- Base branch: `codex/phase1-team-commands`
- Base commit: `ea3230f docs: plan team membership command phase`
- Worktree: `/home/rock/Rock/.worktrees/phase1-team-commands`
- Baseline: `cd backend && go test -count=1 ./...` passed.

## Pre-flight Plan Scan

| Row | Shared files/interfaces or task self-check | Finding | Ruling |
| --- | --- | --- | --- |
| Task 1 self | Operation, Outbox, command model files | Contracts are new and isolated; fixed values and validation are testable. | Proceed as written. |
| Task 2 self | Migration, persistence rows, transaction interfaces | SQLite test schema and MySQL migration must express the same uniqueness and foreign-key invariants. | Use explicit SQLite indexes/checks where GORM cannot express the production generated/index behavior. |
| Task 3 self | Authorization service and persistence reader | Platform role lookup and Team admin lookup have different scope semantics. | Platform admin is checked from effective platform binding; Team admin is checked only from explicit Team Scope. |
| Task 4 self | Command models from Task 1; persistence transaction from Task 2; authorization from Task 3 | The command service needs one transaction boundary and idempotency lookup that is safe under concurrent requests. | Let the persistence runner serialize the actor/key lookup within the transaction and rely on the unique key as the final race guard. |
| Task 5 self | Command service from Task 4; existing HTTP router/middleware | Existing team middleware rejects platform admins without Membership, while the spec permits platform-scoped target commands. | Add command-specific authorization branching: matching Team Scope for Team admins, platform-role check for platform admins; never synthesize Membership. |
| Task 6 self | Router dependencies from Task 5; runtime construction | Main currently constructs only Phase 0 read services. | Add command dependencies in one local builder and keep the existing single DB/config path. |
| Task 7 self | All previous tasks and isolation checks | Final verification must include both new command behavior and unchanged Phase 0 behavior. | Run the complete no-cache race suite, full backend suite, build, vet, diff, and legacy scans. |
| Task 1 -> Task 2 | Domain models consumed by GORM rows and repository mapping | Field names and enum values must remain stable. | Persistence maps explicit fields and does not expose GORM rows. |
| Task 1 -> Task 4 | Command DTOs and hashes consumed by application service | Hash must be calculated after normalization, not from raw HTTP JSON. | Command service hashes canonical validated DTOs. |
| Task 2 -> Task 3 | Repository effective platform-role reader consumed by authorization | Reader must accept an injected `now` value. | All effective-role checks use the shared Clock. |
| Task 2 -> Task 4 | Transaction runner and mutation methods consumed by commands | Expected domain failures need a committed failed Operation; infrastructure failures need rollback. | Use a typed expected-failure path inside the runner; do not commit partial business changes. |
| Task 3 -> Task 4 | Authorization actor/scope consumed by commands | Platform admin must be allowed to target a Team without Team Membership. | `CanManageTeam` checks platform binding first, otherwise requires matching Team admin scope. |
| Task 4 -> Task 5 | Operation result consumed by HTTP handlers | Handlers must return only the Operation UUID. | Keep DTO mapping in HTTP and never return persistence payloads. |
| Task 5 -> Task 6 | Command routes and dependency bundle consumed by runtime | Route registration must not bypass Phase 0 authentication and request IDs. | Add routes under the existing authenticated group and preserve middleware order. |
| Task 6 -> Task 7 | Runtime/docs/Make targets consumed by final verification | Documentation must describe local Outbox persistence, not claim dispatch. | Keep dispatcher and broker explicitly out of scope. |

## Decisions

- Ruling: authentication, idempotency-key syntax, and authorization failures occur before creating an Operation; expected target-state/domain conflicts after a pending Operation is created are persisted as failed Operations. This preserves security boundaries without creating records for unauthenticated requests.
- Ruling: concurrent idempotency requests are resolved by transaction-scoped lookup plus the database unique constraint; the loser reloads the committed Operation and returns it only when its command hash matches.
- Ruling: platform-scoped command requests may omit `X-Active-Team-Id`; when supplied, it must still match the target path Team. This avoids synthesizing Team Membership while preserving explicit target binding.

## Task Status

- Task 1: complete
  - Implementer commits: `f7b43ce`, fix round `fb8b5bb`
  - Review: initial review found important hash/default-time issues; scoped re-review passed with no Critical/Important/Minor findings.
  - Verification: focused tests, `go test ./...`, `go vet ./...`, `git diff --check`
- Task 2: complete
  - Implementer commit: `9087e09`
  - Review: Approved with no Critical/Important/Minor findings.
  - Verification: persistence race/focused tests, `go test ./internal/controlplane/...`, `go vet ./...`, `git diff --check`, migration isolation scan
- Task 3: complete
  - Implementer commit: `2cd6085`
  - Review: Approved with no Critical/Important/Minor findings.
  - Verification: focused authorization/team/scope/persistence tests, `go test ./internal/controlplane/...`, `go vet ./...`, `git diff --check`, isolation scans
- Task 4: complete
  - Implementer commits: `7433dfc`, fixes `7b160f2`, `f988540`, `50035b8`
  - Review: initial and two re-reviews found idempotency, failure-reference, and transaction-resolution gaps; final scoped re-review approved with no findings.
  - Verification: real repository concurrency stress tests, `go test -count=1 -race ./internal/controlplane/...`, `go test -count=1 ./...`, `go vet ./...`, `git diff --check`, isolation scans
- Task 5: complete
  - Implementer commits: `82cdc41`, follow-up `24e6bb9`
  - Review: Spec passed; follow-up closed idempotency key length, stable-code documentation, and router regression-test gaps.
  - Verification: focused HTTP/command/authorization tests, full control-plane/race tests, `go vet`, `git diff --check`, isolation scans
- Task 6: complete
  - Implementer commit: `851edbb`
  - Review: Approved with no Critical/Important/Minor findings.
  - Verification: `make controlplane-test`, `make controlplane-build`, focused runtime smoke test, `go vet ./...`, `git diff --check`, migration fallback and isolation checks
- Task 7: complete
  - Verification commit: `24f4c4e test: verify control plane command phase`
  - Scope: report-only documentation commit. The prescribed final command
    `git add backend docs Makefile` was reconciled against the actual clean
    implementation tree; it staged no backend, docs, or Makefile changes.
  - The report and this ledger live under the ignored SDD workspace, so they
    were explicitly force-added with `git add -f` and are the only files in
    the Task 7 documentation commits. No implementation code changed.
  - Fresh evidence: `go test -count=1 -race ./internal/controlplane/...`,
    `go test -count=1 ./...`, `go build -a ./cmd/controlplane
    ./cmd/controlplane-bootstrap`, `go vet ./...`, and `git diff --check` all
    exited 0. Both required isolation scans produced no output (exit 1), as
    required. Final status was clean after `24f4c4e`; Task 7 evidence is in
    `task-7-report.md`.
  - Fix round: ledger/report reconciliation committed separately after review;
    broad tests were not rerun because implementation code was unchanged.

## Final Review

- Final whole-branch review initially found two Important production issues:
  MariaDB/MySQL duplicate Team slug classification and platform-admin scope
  precedence when a Team Membership is also present.
- Final fix commit: `3419176 fix: close phase1 command review findings`
- Scoped re-review: both findings addressed; no Critical/Important/Minor
  findings remain.
- Final verification at `3419176`: `go test -count=1 -race
  ./internal/controlplane/...`, `go test -count=1 ./...`, `go build -a
  ./cmd/controlplane ./cmd/controlplane-bootstrap`, `go vet ./...`, and
  `git diff --check` all exited 0. Both isolation scans produced no output
  (exit 1). Worktree is clean.

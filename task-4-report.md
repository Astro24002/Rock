# Task 4 Report

## Scope

Implemented transactional application services for Team creation and Membership grant/revoke in `backend/internal/controlplane/command/service.go`.

- Added platform and matching Team-admin authorization gates.
- Added validated canonical-payload idempotency replay, actor scoping, and conflict handling.
- Added successful Operation, authoritative mutation, and Outbox writes through one transaction.
- Added expected-failure Operation handling without business mutation or Outbox output.
- Added rollback behavior for infrastructure failures.
- Added a transaction-facing persistence contract and repository implementation.
- Allowed pending/failed Membership Operations to omit an unknown target user, preserving the foreign-key constraint while recording `USER_NOT_FOUND` failures.

No HTTP, runtime wiring, dispatcher, documentation, or legacy-scope work was added.

## TDD Evidence

Initial service RED command:

```text
cd backend && go test -count=1 ./internal/controlplane/command -v
```

Observed failure: missing `NewService`, stable command errors, and `persistence.CommandStore` before service implementation.

Additional regression RED command:

```text
cd backend && go test -count=1 ./internal/controlplane/command -run TestGrantMembershipUnknownUserCommitsFailedOperationWithoutForeignKeyTarget -v
```

Observed failure: the failed Operation had a non-nil target user ID. The final implementation stores no target user FK when the requested user does not exist.

## Verification

- `cd backend && go test -count=1 -race ./internal/controlplane/command ./internal/controlplane/authorization ./internal/controlplane/persistence ./internal/controlplane/operation`
- `cd backend && go test -count=1 -race ./internal/controlplane/...`
- `cd backend && go test -count=1 ./...`
- `cd backend && go vet ./...`
- `git diff --check`
- Legacy import and table-name isolation searches: no matches.

## Fix Round

Addressed the Task 4 review findings without extending Task 5, Task 6, or legacy scope.

- Idempotency lookup now belongs to `Repository.RunCommand`'s transaction. A losing unique-key insert reloads the committed Operation and returns it for a matching hash; a mismatched hash returns the stable `operation idempotency conflict` sentinel. SQLite lock errors are retried with bounded backoff at the command-transaction boundary.
- Membership Operation foreign keys remain valid whenever the target resolves. Successful membership Operations require both Team and target-user references. For failed commands whose requested Team, user, or Membership cannot resolve, the corresponding reference is null: this is the only referentially valid representation. The requested identifiers remain in the original canonical payload, so `TEAM_NOT_FOUND` can commit without an `operations.team_id` foreign-key violation.
- Grant hashing is performed from the normalized original DTO before an omitted `EffectiveAt` is resolved from the service clock. A future expiry with omitted effective time is valid; expiry must be strictly after the resolved effective time.
- Repository active-membership unique violations map to `persistence.ErrMembershipAlreadyActive`, allowing a distinct-key concurrent grant to commit a failed `MEMBERSHIP_ALREADY_ACTIVE` Operation with no extra Outbox event.
- Expected-failure status updates now use the command Operation timestamp, including the older `RunOperation` compatibility runner.
- Added real SQLite repository-backed coverage for concurrent replay/conflict, unknown-Team failure recording, resolved effective time, active-membership concurrency, revoke history, mutation/outbox counts, and exact canonical event JSON.

Fix-round RED evidence:

```text
cd backend && go test -count=1 ./internal/controlplane/command -run 'TestRepositoryBacked' -v
```

Observed before implementation: a raw `UNIQUE constraint failed: operations.actor_user_id, operations.idempotency_key`, an `operations.team_id` foreign-key failure for an unknown Team, and rejection of omitted `EffectiveAt` with future expiry.

```text
cd backend && go test -count=1 ./internal/controlplane/persistence -run TestExpectedOperationFailureCommitsWithoutBusinessMutation -v
```

Observed before the runner timestamp fix: failed `updated_at` differed from the fixed command timestamp because the runner called `time.Now`.

Fix-round verification commands:

- `cd backend && go test -count=20 ./internal/controlplane/command -run 'TestRepositoryBacked(CreateTeamConcurrentReplayAndConflict|ConcurrentGrantsPersistMembershipAlreadyActiveFailure)'`
- `cd backend && go test -count=1 -race ./internal/controlplane/...`
- `cd backend && go test -count=1 ./...`
- `cd backend && go vet ./...`
- `git diff --check`
- Legacy import and table-name isolation searches.

## Fix Round 2

Addressed the second re-review without adding Task 5, Task 6, runtime, dispatcher, or legacy work.

- Membership commands now create a pending Operation with null target references, then resolve Team, User, and Membership ownership inside `RunCommand`'s transaction. The new preparation phase persists resolved references before the business savepoint and before any successful mutation or status update.
- `UpdateOperationTargets` updates both resolved references and the command timestamp atomically. Expected failures during preparation commit the resolved references that exist; unknown Team, User, or Membership owner remains null while canonical payload retains the requested UUID.
- `UpdateOperationStatus` and `mapOperation` validate the successful-membership reference invariant, so a succeeded grant or revoke cannot be persisted or returned without non-null resolved Team and target-user foreign keys.
- Clarified the approved Operation Model and Task 3 implementation-plan wording in `docs/superpowers`: references are resolved FKs, mandatory on successful membership Operations, optional only for unresolvable expected failures. Migration foreign keys remain unchanged.
- Added repository-backed tests for transaction-only target resolution, missing User failure recording, and concurrent different-payload idempotency conflict.

Fix-round-2 RED evidence:

```text
cd backend && go test -count=1 ./internal/controlplane/command -run 'TestRepositoryBacked(MembershipTargetsResolveInsideTransaction|ConcurrentDifferentPayloadsReturnOneConflict|GrantToUnknownUser)' -v
```

Observed before the transaction-preparation change: `TestRepositoryBackedMembershipTargetsResolveInsideTransaction` failed with `team must not resolve before the command transaction`, proving the service called `FindTeam` before `RunCommand`.

Fix-round-2 verification commands:

- `cd backend && go test -count=20 ./internal/controlplane/command -run 'TestRepositoryBacked(CreateTeamConcurrentReplayAndConflict|ConcurrentDifferentPayloadsReturnOneConflict|MembershipTargetsResolveInsideTransaction|ConcurrentGrantsPersistMembershipAlreadyActiveFailure)'`
- `cd backend && go test -count=1 -race ./internal/controlplane/...`
- `cd backend && go test -count=1 ./...`
- `cd backend && go vet ./...`
- `git diff --check`
- Legacy import and table-name isolation searches.

## Fix Round 3

Corrected Grant Membership preparation for invalid Teams without extending Task 4 scope.

- Grant now resolves Team and User independently inside the command transaction before selecting an expected failure. A missing or inactive Team still produces `TEAM_NOT_FOUND`, preserving its deterministic precedence over User errors.
- An existing resolved User is persisted as `TargetUserID` even when the Team is missing or inactive. `TeamID` remains null in those invalid-Team cases because only an active Team is a valid resolved membership target. No membership mutation or Outbox message is written.

Fix-round-3 RED evidence:

```text
cd backend && go test -count=1 ./internal/controlplane/command -run 'TestRepositoryBackedGrantTo(Unknown|Inactive)Team' -v
```

Observed before the fix: the missing-Team Operation had a nil `TargetUserID`; the inactive-Team Operation retained `TeamID` instead of recording only the resolved User reference.

Fix-round-3 verification commands:

- `cd backend && go test -count=1 -race ./internal/controlplane/command ./internal/controlplane/persistence ./internal/controlplane/operation`
- `cd backend && go vet ./internal/controlplane/command ./internal/controlplane/persistence ./internal/controlplane/operation`
- `git diff --check`

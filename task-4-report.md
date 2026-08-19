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

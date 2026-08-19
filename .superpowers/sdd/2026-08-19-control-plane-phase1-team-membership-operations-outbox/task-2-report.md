# Task 2 Implementation Report

## Changed Files

- `backend/controlplane/migrations/000002_operation_outbox.up.sql`
- `backend/controlplane/migrations/000002_operation_outbox.down.sql`
- `backend/internal/controlplane/persistence/models.go`
- `backend/internal/controlplane/persistence/repository.go`
- `backend/internal/controlplane/persistence/repository_test.go`

Added `operations` and `outbox_messages` SQL schemas with UUID keys, JSON payloads, binary command hashes, UTC timestamp columns, checks, foreign keys, uniqueness constraints, and status/time indexes. Added GORM rows, domain mapping, actor-scoped idempotency lookup, operation/outbox writers, Team and Membership readers/writers, effective platform-admin lookup, optimistic Membership revoke, and transaction-aware operation execution.

Expected failures use a savepoint so the failed Operation commits while callback business mutation and Outbox writes are rolled back. Non-expected errors roll back the whole transaction, including the pending Operation.

## RED Evidence

Ran:

```text
cd backend && go test ./internal/controlplane/persistence -run 'TestOperation|TestOutbox|TestMembershipRevoke|TestTransaction' -v
```

The command failed at compile time with the intended missing-method errors for `CreateOperation`, `FindOperationByIdempotency`, `CreateOutbox`, `RevokeMembership`, and `FindActiveMembership`.

## GREEN Evidence

Passed:

- `go test -count=1 ./internal/controlplane/persistence -v`
- `go test -count=1 ./internal/controlplane/...`
- `go vet ./...`
- `git diff --check`
- Legacy isolation scan for `applications|pipelines|environments|k8s_clusters|artifact`: no matches.

Persistence tests cover actor/key idempotency uniqueness, Operation and Outbox foreign keys, Outbox event uniqueness, schema checks, expected-version revoke, successful mutation/Operation/Outbox commit, expected failed Operation commit without business mutation, and infrastructure rollback.

## Commit

`feat: add operation and outbox persistence` (the final commit hash is available via `git rev-parse HEAD`).

## Concerns

No blocking concerns. Tasks 3-6 remain intentionally untouched. The migration directory is ignored by the repository-wide ignore rule, so the two required migration files were explicitly force-added to the commit.

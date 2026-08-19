# Rock Control Plane Phase 1: Team Membership Commands, Operations And Outbox

## Status

This document defines the first write slice after Phase 0. It extends the standalone Rock control plane with authoritative Team and Membership commands, a minimal synchronous Operation record, and a transactional local Outbox.

The implementation remains a modular monolith with one control-plane database. It does not import, call, migrate, or inspect the removed legacy application, old API, old authentication, old migrations, or old database.

## Scope

This phase implements exactly three command capabilities:

1. Create a Team.
2. Grant a Team Membership.
3. Revoke an active Team Membership.

Every accepted command creates an Operation and, when it changes authoritative state, one or more Outbox messages in the same database transaction.

This phase does not implement approval, asynchronous execution, an Outbox dispatcher, event publication, audit projections, Service, Environment, TeamAsset, or external system integration.

## Authorization Decisions

The authenticated JWT subject remains the only source of the actor identity. Request bodies cannot override `actor_user_id`, `team_id`, or role claims.

Authorization rules are:

| Command | Allowed actor |
| --- | --- |
| Create Team | active `platform_admin` |
| Grant Membership | active `platform_admin` or active `admin` Membership in the target Team |
| Revoke Membership | active `platform_admin` or active `admin` Membership in the target Team |

A Team admin uses the existing explicit Team Scope. The `X-Active-Team-Id` header must match the target path Team UUID.

A platform admin may manage any active target Team through a platform-scoped command. This does not create or synthesize a Team Membership and does not make the Team appear in `/v1/me/teams`.

The authorization service must distinguish these two paths. A platform role is never treated as a Team Membership, and a Team Membership is never treated as a platform role.

## Command API

All command requests require exactly one non-empty `Idempotency-Key` header. Reusing a key with the same actor and equivalent command payload returns the original Operation. Reusing it with a different command type or payload returns `OPERATION_IDEMPOTENCY_CONFLICT`.

### Create Team

```text
POST /v1/teams
```

Request:

```json
{
  "slug": "platform-team",
  "name": "Platform Team"
}
```

The service generates the Team UUID. Slug is normalized to lowercase, must satisfy the Phase 0 slug rules, and must be globally unique. The created Team starts with `active` status and `config_version = 1`.

Success response:

```json
{
  "data": {
    "operation_id": "..."
  },
  "request_id": "..."
}
```

The transaction emits `team.created` with the Team UUID as aggregate ID.

### Grant Membership

```text
POST /v1/teams/:team_id/memberships
```

Request:

```json
{
  "user_id": "11111111-1111-4111-8111-111111111111",
  "role": "developer",
  "effective_at": "2026-08-19T12:00:00Z",
  "expires_at": null
}
```

`effective_at` defaults to the current UTC time. `expires_at` is optional but, when present, must be later than `effective_at`. The target User must exist and be active. Role is restricted to `viewer`, `developer`, and `admin`.

An existing active Membership for the same User and Team returns `MEMBERSHIP_ALREADY_ACTIVE`. Revoked and expired historical Membership rows are retained; a new grant creates a new Membership UUID.

The transaction emits `membership.granted` with the Membership UUID as aggregate ID.

### Revoke Membership

```text
POST /v1/teams/:team_id/memberships/:membership_id/revoke
```

Request:

```json
{
  "expected_version": 1
}
```

`expected_version` is required for optimistic concurrency. The target Membership must belong to the path Team and be active. Revoke changes its status to `revoked`, preserves the row, increments its version, and updates `updated_at`.

The transaction emits `membership.revoked` with the Membership UUID as aggregate ID.

## Operation Model

Add an `operations` table:

| Field | Rule |
| --- | --- |
| `id` | UUID primary key |
| `type` | `team.create`, `membership.grant`, or `membership.revoke` |
| `status` | `pending`, `succeeded`, or `failed` |
| `actor_user_id` | Required User foreign key |
| `scope_type` | `platform` or `team` |
| `team_id` | Resolved Team foreign-key reference; required for successful Membership commands; null for Team creation and an expected failure whose requested Team cannot resolve |
| `target_user_id` | Resolved User foreign-key reference; required for successful Membership commands; null for Team creation and an expected failure whose requested User or Membership owner cannot resolve |
| `request_id` | Correlation identifier |
| `idempotency_key` | Required retry key |
| `command_hash` | Hash of canonical command type and payload |
| `command_payload` | Validated command summary, never a token or secret |
| `error_code` | Stable error code for failed commands |
| `created_at`, `updated_at` | UTC timestamps |

The uniqueness constraint is `(actor_user_id, idempotency_key)`. Membership target references are resolved inside the command transaction after the pending Operation is created and before a successful business mutation or status update. The persisted Operation status is `succeeded` for committed commands and `failed` for expected domain rejection. `pending` exists only during the transaction and must not remain after a successful commit.

Expected business failures may commit a failed Operation with no business mutation and no Outbox message. When a requested Team, User, or Membership owner does not exist, its resolved foreign-key reference remains null while `command_payload` retains the requested UUID. This preserves Phase 0 foreign-key integrity while retaining an auditable failed-command record. Infrastructure or transaction failures roll back the entire transaction, including the Operation.

## Outbox Model

Add an `outbox_messages` table:

| Field | Rule |
| --- | --- |
| `id` | UUID primary key |
| `operation_id` | Operation foreign key |
| `event_type` | `team.created`, `membership.granted`, or `membership.revoked` |
| `aggregate_type` | `team` or `membership` |
| `aggregate_id` | Aggregate UUID |
| `payload` | Canonical event JSON without secrets |
| `status` | `pending`, `processing`, `published`, or `failed` |
| `attempts` | Non-negative retry count |
| `available_at` | UTC retry scheduling time |
| `last_error` | Redacted internal failure summary |
| `created_at`, `updated_at` | UTC timestamps |

Each successful command writes its Outbox message in the same transaction as the authoritative mutation and the successful Operation. A unique constraint on `(operation_id, event_type)` prevents duplicate event rows for one Operation.

This phase does not run a dispatcher or publish to an external broker. It only establishes the durable local event handoff required by later event reliability work.

## Transaction Flow

The command application service follows this sequence:

```text
HTTP command
  -> authenticate actor
  -> resolve platform or explicit Team scope
  -> validate body and idempotency key
  -> begin transaction
       find existing Operation for actor + key
       create pending Operation
       validate current target state
       mutate Team or Membership
       write Outbox message
       mark Operation succeeded
  -> commit
  -> return Operation UUID
```

For an expected domain rejection, the service marks the pending Operation as failed with a stable `error_code`, performs no business mutation, writes no Outbox message, and commits that failure record. Infrastructure errors roll back.

The command service must not expose GORM rows to HTTP handlers. Repositories accept `context.Context`, explicit aggregate IDs, expected versions, and the transaction handle through a narrow application-owned interface.

## Stable Errors

Add these error codes to the Phase 0 envelope contract:

| HTTP | Code | Meaning |
| --- | --- | --- |
| 400 | `IDEMPOTENCY_KEY_REQUIRED` | Missing or invalid idempotency key |
| 400 | `INVALID_COMMAND` | Invalid body, role, slug, or time range |
| 403 | `PLATFORM_ROLE_REQUIRED` | Platform admin role is required |
| 403 | `TEAM_ADMIN_REQUIRED` | Team admin Membership is required |
| 404 | `USER_NOT_FOUND` | Target User is not registered |
| 403 | `USER_INACTIVE` | Target User is not active |
| 404 | `TEAM_NOT_FOUND` | Target Team is not available |
| 409 | `TEAM_SLUG_ALREADY_EXISTS` | Team slug is already in use |
| 409 | `MEMBERSHIP_ALREADY_ACTIVE` | An active User/Team Membership already exists |
| 409 | `MEMBERSHIP_NOT_ACTIVE` | The target Membership cannot be revoked |
| 409 | `OPERATION_IDEMPOTENCY_CONFLICT` | Key reused with a different command |
| 409 | `CONCURRENT_MODIFICATION` | Expected version is stale |

All error responses continue to use the existing control-plane envelope and request ID. Database errors, command payload secrets, bearer tokens, and internal SQL details are redacted.

## Package Boundaries

Add these packages or focused files under the existing control-plane module:

```text
internal/controlplane/operation/       Operation types and status rules
internal/controlplane/command/         command DTOs, validation, and application services
internal/controlplane/authorization/   platform role and Team admin checks
internal/controlplane/outbox/           event types and local message contracts
```

Extend `team` with authoritative mutation interfaces. Extend `persistence` with transaction-aware repositories and the new rows. Extend `scope` or authorization middleware to establish platform scope without synthesizing Team Membership.

`httpapi` adds command handlers and middleware wiring but does not access GORM. The existing Phase 0 read paths remain unchanged except for shared authorization and repository interfaces that are explicitly extended.

## Testing Strategy

### Domain and application tests

- command validation normalizes and rejects invalid input;
- only fixed roles and event types are accepted;
- platform admin and Team admin authorization remain separate;
- platform admin does not gain Team Membership;
- stale Membership versions are rejected;
- revoked Membership history is preserved;
- idempotency returns the same Operation for equivalent retries.

### Persistence tests

- migration creates only the new Operation and Outbox tables in addition to Phase 0 tables;
- foreign keys and uniqueness constraints hold;
- one active Membership invariant remains enforced;
- successful command transaction writes mutation, Operation, and Outbox together;
- expected command rejection writes a failed Operation without mutation or Outbox;
- forced infrastructure failure rolls back all three writes;
- duplicate concurrent idempotency requests produce one Operation and one Outbox message.

### HTTP tests

- command routes require authentication and idempotency keys;
- Team admin requires matching Team Scope;
- platform admin can target an active Team without receiving synthesized Membership;
- non-admin actors are rejected;
- success responses return only Operation UUIDs;
- stable errors include request IDs and redact internal details.

### Verification

```bash
cd backend && go test -race ./internal/controlplane/...
cd backend && go test ./...
cd backend && go build ./cmd/controlplane ./cmd/controlplane-bootstrap
cd backend && go vet ./...
git diff --check
```

Isolation checks must continue to produce no output for legacy imports and legacy table names.

## Acceptance Criteria

This phase is complete only when:

1. Team creation, Membership grant, and Membership revoke are authoritative control-plane commands.
2. Every successful mutation has exactly one committed Operation and its required Outbox message.
3. Operation, mutation, and Outbox state commit or roll back as one transaction.
4. Idempotency prevents duplicate commands and detects key reuse with different payloads.
5. Platform admin authorization never creates implicit Team Membership.
6. Team admin authorization requires the explicit matching Team Scope.
7. Optimistic Membership version checks prevent stale revocation.
8. All new tests, builds, static checks, and legacy isolation checks pass.

## Future Work

After this phase, the next independent specification may add the minimal authoritative RiskAssessment, Approval, and Execution state. Outbox dispatch, event reliability, audit writes, Service, Environment, TeamAsset, and executor adapters remain separate follow-up work.

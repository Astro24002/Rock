# Phase 1 Final Fix Report

## Scope

Addressed the final review findings only:

1. Team slug duplicate errors from SQLite and MySQL/MariaDB now map to `persistence.ErrTeamSlugAlreadyExists` when the error identifies the Team slug column or `uk_teams_slug` constraint.
2. An active `platform_admin` remains platform-scoped for Team membership commands even when the user also has a Team Membership. Header and path validation continues through the existing Team scope resolver before platform scope is selected.

## TDD Evidence

Added focused regressions before production changes and ran:

```text
go test ./internal/controlplane/persistence ./internal/controlplane/command ./internal/controlplane/httpapi -run 'Test(TeamSlugDuplicateClassifier|RepositoryBackedCreateTeamDuplicateSlug|PlatformAdminMembershipCommand)' -v
```

RED evidence:

- `isTeamSlugDuplicateError` was undefined.
- The active platform-admin plus viewer-membership request was recorded as `team` scope instead of `platform` scope.

The repository-backed SQLite duplicate-slug regression already passed, confirming the existing expected-failure transaction behavior that the MySQL/MariaDB classifier now reaches.

## Changes

- Added a constrained duplicate-slug classifier for SQLite column/index messages and MySQL/MariaDB `Duplicate entry ... key 'uk_teams_slug'` messages, with unrelated unique constraints rejected.
- Added an integration regression proving duplicate Team creation persists a failed Operation with `TEAM_SLUG_ALREADY_EXISTS`, leaves one Team, and writes no second Outbox message.
- Added platform-role reader and clock dependencies to `httpapi.Dependencies`, wired from `cmd/controlplane/main.go`.
- Updated command scope resolution to choose a clean platform scope after valid Team header/path resolution when the authenticated user has an active platform-admin binding.
- Added an HTTP regression for an active platform admin with a viewer Membership and a valid active-Team header; it succeeds with platform scope and nil Team Membership fields.

## Verification

```text
go test -count=1 ./...
go vet ./...
git diff --check
```

All commands passed. The Phase 1 isolation searches for legacy imports and legacy migration/domain terms produced no matches.

## Scope Guardrails

No dispatcher, broker, CI, legacy content, migration changes, or unrelated behavior was added or modified. No agents were used.

# Task 3 Implementation Report

## Scope

Implemented platform-role and Team-admin authorization only. No command application services, HTTP handlers, runtime wiring, dispatcher, or legacy content were added.

## Changes

- Added `backend/internal/controlplane/authorization/service.go` and focused tests.
- Added `authorization.Actor`, platform-role and membership reader contracts, and:
  - `RequirePlatformAdmin`
  - `RequireTeamAdmin`
  - `CanManageTeam`
- Added active platform-admin binding validation, including active User filtering already enforced by the persistence query, platform scope, role, status, effective time, and expiry.
- Added effective membership re-checks for Team admin authorization. Team admin access requires the authenticated actor, active Team Scope, exact target Team match, matching Membership ID, and active `admin` membership.
- Preserved the invariant that platform scope has no Team or Membership fields and never synthesizes membership.
- Added `team.PlatformRoleBinding.EffectiveAtTime` and a domain sentinel for missing effective platform role.
- Mapped effective platform-role absence in persistence to the domain denial sentinel.

## RED Evidence

After adding the authorization tests and before production implementation:

```text
cd backend && go test ./internal/controlplane/authorization -v
```

Failed as intended because the authorization package had no non-test Go files.

## GREEN And Verification

Passed:

- `go test ./internal/controlplane/authorization -v`
- `go test -count=1 ./internal/controlplane/authorization ./internal/controlplane/team ./internal/controlplane/scope ./internal/controlplane/persistence -v`
- `go test -count=1 ./internal/controlplane/...`
- `go vet ./...`
- `git diff --check`
- Legacy package isolation scan: no matches.
- Legacy persistence/content isolation scan: no matches.

Authorization tests cover active platform admin, expired/revoked platform roles, matching Team admin scope, viewer denial, expired/revoked membership denial, target mismatch, platform/team management branching, and the platform-scope no-membership invariant.

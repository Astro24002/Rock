# Task 7 Evidence Report

## Scope

Task 7 performed the complete Phase 1 acceptance and isolation verification in
`/home/rock/Rock/.worktrees/phase1-team-commands` on branch
`codex/phase1-team-commands`, starting at `615914f`.

No implementation defect was exposed. The only file added by this task is this
report.

## Commands And Exit Status

All commands below were run fresh on 2026-08-20 UTC.

| Command | Exit status | Result |
| --- | ---: | --- |
| `cd backend && go test -count=1 -race ./internal/controlplane/...` | 0 | All control-plane packages passed; `testkit` reported no test files. |
| `cd backend && go test -count=1 ./...` | 0 | `cmd/controlplane` and all backend control-plane packages passed; bootstrap and `testkit` reported no test files. |
| `cd backend && go build -a ./cmd/controlplane ./cmd/controlplane-bootstrap` | 0 | Completed with no output. A final status-capture run printed `RC=0`; build log size was 0 bytes. |
| `cd backend && go vet ./...` | 0 | No diagnostics. |
| `git diff --check` | 0 | No whitespace errors before report creation. |
| `rg -n 'rock/internal/(service|repository|middleware|model)|rock/pkg/response|cmd/server' backend/cmd/controlplane backend/cmd/controlplane-bootstrap backend/internal/controlplane` | 1 | No output, which is the required isolation result. |
| `rg -n 'applications|pipelines|environments|k8s_clusters|artifact' backend/controlplane/migrations backend/internal/controlplane/persistence` | 1 | No output, which is the required isolation result. |
| `git status --short && git log --oneline --decorate -8` | 0 | Status was clean; HEAD was `615914f chore: record phase1 task6 review`. |
| `find backend -maxdepth 1 -type f -printf '%f\\n' \| sort && git ls-files -o --exclude-standard` | 0 | Only `README.md`, `go.mod`, and `go.sum` at backend root; no untracked files. |
| `git diff --check` (after adding this report) | 0 | Report has no whitespace errors. |

The build was also invoked once through the command wrapper without a returned
numeric status field, but it produced no diagnostics. The explicit final run
above is the authoritative build result.

## Acceptance Criteria Evidence

- **Exactly one Operation and Outbox message per successful mutation:**
  `command/service_test.go:21-36` covers Team creation; lines 38-57 cover a
  successful Membership grant; `service_integration_test.go:20-51` verifies
  concurrent replay persists one Operation, one Team, and one Outbox message;
  lines 194-213 verify revoke writes its event.
- **Expected failures have no mutation and no Outbox:**
  `command/service_test.go:75-91` covers stale revoke; lines 128-160 cover
  duplicate membership and unknown user. Repository-backed cases are covered
  in `service_integration_test.go:96-156`, including persisted failed
  Operations with zero membership and Outbox rows.
- **Infrastructure failures roll back:**
  `command/service_test.go:162-173` injects an Outbox failure and asserts no
  Operation, Team, or Outbox remains.
- **Idempotency is actor- and payload-sensitive:**
  `command/service_test.go:93-125` covers normalized replay, actor scoping, and
  payload conflict. `service_integration_test.go:20-94` covers concurrent
  equivalent replay and concurrent different-payload conflict, including row
  counts.
- **Platform admin does not receive implicit Membership:**
  `command/service_test.go:59-73` and
  `httpapi/command_router_test.go:141-155` assert platform scope with nil
  active-team and membership fields. Authorization implementation enforces
  this in `authorization/service.go:85-103`.
- **Team admin requires matching scope:**
  `authorization/service_test.go:38-73` covers matching, viewer, expired,
  revoked, and mismatched scopes. HTTP routing coverage is in
  `httpapi/command_router_test.go:110-139`; authorization logic is in
  `authorization/service.go:63-82`.
- **Revoke preserves history and increments version:**
  `service_integration_test.go:194-213` asserts `revoked` status, version 2,
  retained membership row, and canonical Outbox aggregate payload. Stale
  version behavior is covered at `service_test.go:75-91`.
- **Transactional failure semantics and race handling:**
  `persistence/repository.go:122-196` performs transaction-scoped idempotency
  lookup, savepoint rollback for expected failures, and unique-key race
  resolution. Transaction-local target resolution is asserted by
  `service_integration_test.go:158-180`.

## Isolation Results

The legacy package/entrypoint scan produced no output. The legacy schema/model
scan produced no output. The tracked-file scan found no legacy server,
application, pipeline, environment, Kubernetes-cluster, or artifact files, and
the backend root contains no generated binaries. `git ls-files -o
--exclude-standard` produced no output before this report was created.

## Final State And Log

Before report creation, `git status --short --untracked-files=all` was empty.
The final pre-commit log was:

```text
615914f (HEAD -> codex/phase1-team-commands) chore: record phase1 task6 review
851edbb feat: wire control plane command runtime
d73ee0b chore: record phase1 task5 review
24e6bb9 fix: tighten command idempotency validation
82cdc41 feat: expose team membership command API
a660038 chore: record phase1 task4 review
50035b8 fix: preserve resolved user on team failure
f988540 fix: resolve membership targets transactionally
```

The report itself was the sole Task 7 documentation change. After committing,
`git status --short --untracked-files=all` was empty and the final log started
with the Task 7 verification commit.

## Corrections And Commits

No code corrections were necessary. Commit created by Task 7:

```text
test: verify control plane command phase
```

## Remaining Concerns

No acceptance or isolation concerns remain from the required verification.
Outbox dispatch remains intentionally out of scope for Phase 1, as documented
by the Phase 1 architecture and control-plane README.

## Fix-Round Evidence

This focused review fix round changed only the ignored SDD ledger and this
report. No implementation code was changed, and broad tests were not rerun.

- Updated `progress.md` to mark Task 7 complete with verification commit
  `24f4c4e`.
- Reconciled the brief's prescribed `git add backend docs Makefile` wording
  with repository reality: that command did not stage implementation changes;
  the actual `24f4c4e` commit was report-only. Because the report and ledger
  are under the ignored SDD workspace, they require explicit `git add -f`.
- Focused checks run for this fix round:
  - `git check-ignore -v .superpowers/sdd/2026-08-19-control-plane-phase1-team-membership-operations-outbox/progress.md .superpowers/sdd/2026-08-19-control-plane-phase1-team-membership-operations-outbox/task-7-report.md` exited 0 and confirmed the ignore rule.
  - `git diff --check` before staging exited 0.
  - `git add -f ... && git diff --cached --check` exited 0 before commit.
  - `git show --format= --name-status 24f4c4e` confirmed the prior commit
    contains only `task-7-report.md`.

The fix-round commit is intentionally separate and contains only the ledger
and report updates. Final status and log after the ledger update:

```text
git status --short --untracked-files=all
# no output (clean worktree)

357675e (HEAD -> codex/phase1-team-commands) docs: reconcile phase1 task7 ledger
24f4c4e test: verify control plane command phase
615914f chore: record phase1 task6 review
851edbb feat: wire control plane command runtime
d73ee0b chore: record phase1 task5 review
```

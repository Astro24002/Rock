# User Login and Team Administration

## Scope

Rock provides email/password self-registration, administrator-provisioned accounts, browser login, logout, password changes, a user directory, team creation, membership assignment and membership revocation. A user may belong to multiple teams with independent viewer, developer or admin roles. Creating an account does not create a membership or grant a platform role. Newly registered users wait for an administrator to assign teams.

The running API accepts browser login sessions and rejects identity Bearer headers. The Web UI has no identity Token entry or restoration path, and the runtime no longer requires JWT configuration or an external identity provider. This extends the standalone identity model. Email ownership verification, invitation email, password recovery and OIDC integration are outside this iteration; registration uses an email address and password without sending an email code.

## Authority and Storage

The existing `users`, `teams`, `team_memberships` and `platform_role_bindings` tables remain authoritative. Migration 18 adds `login_accounts` and `browser_sessions`.

- Passwords use bcrypt with the library default cost. Inputs must contain 6 to 72 UTF-8 bytes; no silent truncation occurs.
- Browser sessions use 32 random bytes, an eight-hour expiry, and a host-only HttpOnly, SameSite=Strict cookie. HTTPS public origins set Secure. The database stores a SHA-256 hash of the secret; the public session UUID is only an identity-change marker for the frontend.
- Sessions are persistent across API restarts. Expiry, logout, inactive users and password-version changes reject the credential. Password changes atomically increment the credential version and delete all of that user's browser sessions. A login racing with a password change cannot save a session for an old credential version.
- Cookie-authenticated mutations require an exact Origin match and `X-Rock-CSRF: 1`. The public origin is configured with `ROCK_CONTROL_PLANE_PUBLIC_ORIGIN`; direct deployments without that value use the request scheme and Host. No proxy-provided forwarding headers are trusted for this fallback.
- Login and registration each accept ten attempts per direct peer address per five minutes, with bounded process-local bookkeeping. Attempts for unknown or inactive accounts return the same error as an incorrect password. Deployments with multiple API replicas or a reverse proxy should add an ingress limiter with the intended client-address policy.

Administrator user creation uses an idempotent platform Operation and Outbox event. The user and password record are written in the same transaction. Audit payloads contain identity metadata and a keyed password commitment using the existing credential keyring, never a password or bcrypt hash. Replays return the original user; a changed password with the same key conflicts. This administrator command requires the credential keyring. Public registration writes only a user and password record atomically, accepts no role or team input, normalizes the email and returns 409 for duplicate email. Registration needs no credential keyring and creates no authenticated session; the user logs in afterward.

## API

| Route | Access |
| --- | --- |
| `POST /v1/auth/login` | Public, Origin/CSRF checked, rate limited |
| `POST /v1/auth/register` | Public, Origin/CSRF checked, rate limited; email, display_name, password only |
| `GET /v1/auth/session` | Valid browser cookie |
| `POST /v1/auth/logout` | Origin/CSRF checked; revokes the presented browser session |
| `POST /v1/me/password` | Authenticated; verifies the current local password |
| `GET /v1/admin/users?q=&offset=` | Platform admin; 50 results and `has_more` |
| `POST /v1/admin/users` | Platform admin, Idempotency-Key, no team scope |
| `GET /v1/admin/teams` | Platform admin; active teams, including teams the admin has not joined |
| `GET /v1/admin/teams/:team_id/memberships` | Platform admin; includes membership history |

`GET /v1/me` reports the current effective `platform_admin` capability for navigation. The backend rechecks permissions on every administration request. Existing team creation, membership grant/revoke and team-scoped resource APIs perform the writes and permission enforcement. A platform role does not implicitly create team membership or add teams to `/v1/me/teams`.

## Web

The root opens `/login`, with a link to `/register`. Registration includes password confirmation and returns to login on success. Successful login opens `/projects`; a restored valid session skips the login form. The workbench header shows the signed-in user's name; its dropdown contains their name, email, profile link and logout. Platform administrators also see a link to `/admin` in this menu; ordinary users cannot access its content. Administration opens in the existing workbench with its sidebar unchanged. Its centered top navigation includes system status, teams, users and system settings. `/admin` opens system status by default and displays the existing API health and database readiness checks; `/admin/settings` is an empty state until system configuration APIs are implemented. Administration includes:

- `/admin/users` provides a searchable, paginated user list and an account creation dialog.
- `/admin/teams` provides a team list and a team creation dialog. Selecting a team opens its membership history, member search, role selection and membership revocation below the list. Member search lists up to 50 active users and asks the administrator to narrow the search when there are more matches.

User management does not fetch the team directory. Each administration page keeps its own search conditions and operation feedback during sidebar navigation and browser back/forward. Team selection and member assignment stay on the team management page. `/settings/identity` contains the user's profile, team memberships and password change form. Logout returns to `/login`. Direct workbench links without a valid session return to login.

`/`, `/login` and `/register` serve standalone authentication documents. They load the shared authentication script, without workbench markup, sidebar, top bar, team selector or workbench scripts. Login, registration, logout, password changes and session expiry cross the document boundary; workbench views retain their existing client-side navigation. Old root section-anchor links still resolve to the corresponding workbench routes. Non-secret registration, password-change and expiry notices pass once through tab session storage.

Browser session secrets are never exposed to JavaScript or saved to Web Storage. The request helper uses same-origin cookies. Old tab identity tokens are removed without being read or sent. Authentication changes invalidate stale asynchronous responses. Password fields clear after submission and page exit; cookie-session expiry clears frontend identity state.

## Initial Account and Verification

`controlplane-dev init` creates a random initial password in `.local/controlplane-dev/login-password.txt` with mode 0600. The seed process runs as the host owner and provisions the existing development administrator's password only if no local credential exists. Repeated seed runs preserve changed passwords, memberships and platform roles. An explicit `controlplane-dev configure-admin -dir /config` reads the configured manifest and password file, updates the existing administrator atomically and revokes old sessions while preserving resources and memberships. It requires the manifest user to already hold an effective platform administrator role. Production bootstrap takes `-manifest` and `-password-file`, creating the first governance identity and login credential in one transaction.

Backend tests cover six-byte passwords, registration validation and duplicate email, token rejection, administrator provisioning, account creation and replay, permissions, team isolation, expiry, logout and password-change revocation. `dev/controlplane/check-accounts.cjs` uses an isolated MariaDB schema and real browser to verify migrations and rollback guards, standalone registration/login, password confirmation, unassigned new users, invalid credentials, session restoration, multiple teams and roles, administration denial, API restart, membership revocation, password changes, session expiry, secret-free audit data and desktop/mobile layouts. Its test users and teams never enter the normal development database. Other isolated resource checks use database-backed browser-session fixtures instead of signing identity tokens.

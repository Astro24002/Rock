# Project CI with Argo Workflows

## Scope

Project integration is single-repository CI. Rock submits fixed commits to an existing Argo Workflows service, then collects execution states, steps, logs and optional artifact outputs. Argo owns scheduling, containers, build/test commands and cleanup. This does not test a user's Workspace, provide a CI engine, or implement multi-project environment validation.

The initial trigger is manual. Push webhooks, schedules, artifact promotion and multi-project integration remain separate work.

## Configuration and credentials

Platform administrators configure the shared Argo Workflows connection in Administration / System configuration: HTTPS Argo Server URL (optional path prefix), default namespace, Bearer Token, enabled state and connection check. This configuration does not depend on selecting a team. Project / Project integration / CI configuration contains only the WorkflowTemplate and project CI switch. Team administrators cannot override platform connection settings. A trusted TLS certificate and Argo Server Bearer-token authentication are required. Custom CAs must be installed in the API process's trust store.

The platform Token is encrypted by the existing vault in a separate `rock.system-argo.v1` encryption domain bound to its endpoint. It is never returned by HTTP. Leaving Token empty retains the existing value; changing the server URL requires a new Token. Updates use version checks and command idempotency; the audit contains a keyed commitment instead of the Token. Disabling Argo blocks new dispatches while permitting observation and cancellation of existing Workflows. Rotation at the same endpoint applies the current Token to existing executions. Changing the endpoint prevents requests for older runs from using the new endpoint's Token; older records remain visible. Git clone credentials belong to Kubernetes Secrets referenced by the WorkflowTemplate and are managed by the Argo operator.

New `argo_token` registrations through team/personal service-credential APIs are rejected. Migration 23 preserves existing project configurations, encrypted team credentials and run history. Old project configurations must be saved against the platform connection before submitting new runs. Existing runs retain their legacy credential authorization path until completion; no team credential is automatically promoted to platform scope.

Argo authorization must permit listing/reading WorkflowTemplates, creating/getting Workflows, terminating them and reading their logs in the configured namespace. System connection checks list templates; project checks read the selected template. Kubernetes and Argo RBAC must be configured for the deployment's auth mode. The Workflow's own service account needs the executor permissions required by that cluster. Rock does not install or mutate Kubernetes RBAC. This initial shared service permits team administrators to select templates from the platform namespace; operators must provide templates suitable for those teams.

## Execution contract

Each run freezes repository URL, branch, full 40-character Commit SHA, requester, project configuration version and current platform connection version/address/namespace. The commit must exist in the platform's locally synchronized history for that branch; refreshing that history remains the repository module's responsibility.

The WorkflowTemplate receives four reserved string parameters:

| Name | Value |
| --- | --- |
| `repository` | Registered project repository URL |
| `commit` | Full immutable Commit SHA |
| `branch` | Selected source branch, for context |
| `run_id` | Rock CI run UUID |

Templates must check out `commit` and verify HEAD, rather than building a moving branch tip. Repository values must enter shell commands through environment variables or arguments, not direct interpolation into scripts.

At first dispatch Rock reads the template and copies its specification into a Workflow, preserving custom parameters, artifacts, service account, volumes and execution policy. The copied specification fixes the template content for that Workflow; Rock records template UID/resourceVersion when available. External mutable references (images, ConfigMaps, referenced templates, etc.) still require operator pinning for complete reproducibility.

Project template checks and dispatch validate the entrypoint and required input parameters. Templates must supply a valid `spec.entrypoint` and values or defaults for business parameters; Rock only supplies the four reserved parameters above. Missing configuration produces an actionable `CI_TEMPLATE_INVALID` message. Argo HTTP 400/422 validation rejections use the same error code without persisting raw provider responses.

On a successful Workflow Rock reads exactly one `artifact_reference` and one `artifact_digest` from `status.outputs.parameters`. See the [image example](../../../dev/argo/project-image.example.yaml) for `globalName` and the [checks-only example](../../../dev/argo/project-ci.example.yaml). A trusted builder must report the actual manifest digest even on a cache hit, or omit both outputs. Never infer it from a tag, log, or Commit.

`artifact_status` is `none` (no pair requested or no successful terminal state), `invalid` (only a safe `artifact_error_code` is kept), or `candidate`. A candidate must match the run's frozen registry host, port and team namespace, include a lowercase `sha256:` digest with 64 hex digits, and agree with any digest in the reference. A candidate does not imply registry availability, verification, or deployment. Historical results without this field remain historical. CI status and artifact classification are independent.

## Persistence and reconciliation

Migration 22 adds CI configurations/runs. Migration 23 adds encrypted platform Argo configuration, project platform-version tracking and system configuration audit types. Both migrations refuse rollback when their data or operations exist. Configuration uses version checks; submissions and cancellations use the existing idempotency command contract.

A persisted requested event is reconciled by the API process. Its one-minute lease fences stale writes; the controller uses a 45-second request deadline. `rock-ci-<run UUID without hyphens>` is the deterministic Workflow name. Before creating a Workflow, reconciliation checks for an existing instance and verifies run/project/team labels plus all four immutable parameters. An HTTP 409 creation race observes that same Workflow. This permits recovery after API restart or an uncertain creation response.

States are `pending`, `running`, `succeeded`, `failed`, and `canceled`. Provider outages retain the last known state, record a sanitized error and retry after 30 seconds; normal polling is every five seconds. Local authorization/configuration failure prevents queued dispatch. Cancellation terminates an existing Workflow or marks a never-submitted run canceled. A cancellation request is not confirmation until Argo reports a terminal state.

Invalid templates and rejected submissions before a Workflow has been observed finish the run as `failed`, complete its outbox event and do not retry automatically. The user corrects the template and explicitly starts a new run. Template validation errors are distinct from connectivity failures in the UI.

The last 50 runs are listed. Logs are read on demand, non-following, from the `main` container, last 200 lines per stream, with a 512 KiB response cap. Provider log retention remains Argo's responsibility. Tokens are redacted from returned text; templates must avoid logging any other credentials.

## API

All paths are under `/v1/teams/:team_id/projects/:project_id/ci` and require an authenticated active team scope.

| Method | Path | Access |
| --- | --- | --- |
| GET | `/configuration` | Team member |
| PATCH | `/configuration` | Team admin; expected_version required |
| POST | `/check` | Team member; reads template connectivity |
| GET | `/runs` | Team member |
| POST | `/runs` | Developer/admin; branch and commit |
| POST | `/runs/:run_id/cancel` | Developer/admin |
| GET | `/runs/:run_id/logs` | Team member; current credential authorization required |

Mutating requests require the existing CSRF and Idempotency-Key headers. Configure/run/cancel return command operation IDs; a run's ID equals its submission operation ID.

Platform administrators use `GET/PATCH /v1/admin/settings/argo` and `POST /v1/admin/settings/argo/check`. The PATCH accepts `expected_version`, `server_url`, `namespace`, `enabled` and optional `token`. The GET returns only metadata and `has_token`. Project configuration PATCH accepts only `expected_version`, `workflow_template` and `enabled`; connection/credential fields are rejected. Its GET also returns `platform_available` without granting access to the administrator configuration endpoint.

## Validation

Go tests cover the adapter, credential grants, fixed input snapshots, command idempotency, role restrictions, lease fencing, outage behavior and cancellation. `dev/controlplane/check-project-ci.cjs` exercises the real API, MariaDB migrations and browser against an isolated TLS Argo REST fixture. It does not run pods or claim compatibility with an unconfigured live cluster. A real Argo endpoint/token/template must be configured before an actual build can run.

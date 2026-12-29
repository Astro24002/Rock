-- PostgreSQL 18 baseline equivalent to the final MariaDB schema at version 71.
-- Preserve JSON bytes for signed payloads; only offline imports defer foreign keys.
CREATE TABLE account_admin_guards (
    id integer NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE account_events (
    id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    action varchar(40) NOT NULL,
    result varchar(20) NOT NULL,
    ip varchar(45) NOT NULL,
    device varchar(100) NOT NULL,
    request_id varchar(255) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    key_hash bytea CHECK (octet_length(key_hash) = 32),
    command_hash bytea CHECK (octet_length(command_hash) = 32),
    version integer NOT NULL DEFAULT 0,
    PRIMARY KEY (id),
    UNIQUE (actor_id, key_hash)
);

CREATE TABLE applications (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    slug varchar(63) NOT NULL,
    name varchar(128) NOT NULL,
    version integer NOT NULL,
    archived boolean NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (version > 0),
    PRIMARY KEY (id),
    CONSTRAINT uk_app_slug UNIQUE (team_id, slug),
    UNIQUE (team_id, id)
);

CREATE TABLE application_bindings (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    target_id varchar(36) NOT NULL,
    cluster_uid varchar(36) NOT NULL,
    namespace_uid varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL,
    mode varchar(16) NOT NULL,
    version integer NOT NULL,
    generation bigint NOT NULL DEFAULT 0,
    CHECK (mode = 'direct'),
    PRIMARY KEY (id),
    UNIQUE (team_id, application_id, environment_id),
    UNIQUE (team_id, id)
);

CREATE TABLE application_versions (
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    version integer NOT NULL,
    name varchar(128) NOT NULL,
    archived boolean NOT NULL,
    operation_id varchar(36) NOT NULL,
    UNIQUE (operation_id),
    PRIMARY KEY (team_id, application_id, version)
);

CREATE TABLE approval_policies (
    team_id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    version integer NOT NULL,
    operation_id varchar(36) NOT NULL,
    publisher varchar(36) NOT NULL,
    reviewer varchar(36) NOT NULL,
    publisher_membership varchar(36) NOT NULL,
    reviewer_membership varchar(36) NOT NULL,
    publisher_version integer NOT NULL DEFAULT 0,
    reviewer_version integer NOT NULL DEFAULT 0,
    CHECK (publisher <> reviewer or publisher = '00000000-0000-0000-0000-000000000000'),
    CHECK (version > 0),
    UNIQUE (operation_id),
    PRIMARY KEY (team_id, environment_id, version)
);

CREATE TABLE artifacts (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    registry_host varchar(253) NOT NULL,
    repository varchar(255) NOT NULL,
    digest varchar(71) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (digest ~ '^sha256:[0-9a-f]{64}$'),
    PRIMARY KEY (id),
    UNIQUE (team_id, registry_host, repository, digest),
    UNIQUE (team_id, id)
);

CREATE TABLE artifact_origins (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    artifact_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    run_id varchar(36) NOT NULL,
    output_name varchar(64) NOT NULL,
    commit_sha varchar(40) NOT NULL,
    branch varchar(255) NOT NULL,
    workflow_template varchar(128) NOT NULL,
    definition_version integer NOT NULL,
    registry_key varchar(63) NOT NULL,
    registry_version integer NOT NULL,
    registry_namespace varchar(253) NOT NULL,
    image_reference varchar(2048) NOT NULL,
    availability varchar(16) NOT NULL,
    reason varchar(64) NOT NULL DEFAULT '',
    checked_at timestamptz(6),
    created_at timestamptz(6) NOT NULL,
    CHECK (availability in ('pending','available','rejected','unavailable')),
    CHECK (definition_version > 0),
    CHECK (registry_version > 0),
    PRIMARY KEY (id),
    UNIQUE (team_id, run_id, output_name),
    UNIQUE (team_id, id)
);

CREATE TABLE binding_claims (
    cluster_uid varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL,
    kind varchar(32) NOT NULL,
    name varchar(253) NOT NULL,
    team_id varchar(36) NOT NULL,
    binding_id varchar(36),
    component_id varchar(36),
    handover_id varchar(36),
    CHECK (handover_id is null and binding_id is not null and component_id is not null and char_length(name) <= 63 or handover_id is not null and binding_id is null and component_id is null and kind = 'Deployment'),
    UNIQUE (handover_id),
    PRIMARY KEY (cluster_uid, namespace, kind, name)
);

CREATE TABLE brand_images (
    kind varchar(8) NOT NULL,
    width integer NOT NULL CHECK (width >= 0),
    height integer NOT NULL CHECK (height >= 0),
    content bytea NOT NULL,
    PRIMARY KEY (kind)
);

CREATE TABLE browser_sessions (
    id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32),
    credential_version integer NOT NULL,
    created_at timestamptz(6) NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    device varchar(100) NOT NULL DEFAULT '',
    ip varchar(45) NOT NULL DEFAULT '',
    last_active_at timestamptz(6),
    CHECK (expires_at > created_at),
    PRIMARY KEY (id),
    UNIQUE (token_hash)
);

CREATE TABLE components (
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    version integer NOT NULL,
    id varchar(36) NOT NULL,
    component_key varchar(63) NOT NULL,
    project_id varchar(36) NOT NULL,
    template_version integer NOT NULL,
    port integer NOT NULL,
    CHECK (port between 1 and 65535),
    CHECK (template_version > 0),
    PRIMARY KEY (team_id, application_id, version, id),
    UNIQUE (team_id, application_id, version, component_key)
);

CREATE TABLE component_dependencies (
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    version integer NOT NULL,
    component_id varchar(36) NOT NULL,
    depends_on varchar(36) NOT NULL,
    CHECK (component_id <> depends_on),
    PRIMARY KEY (team_id, application_id, version, component_id, depends_on)
);

CREATE TABLE credentials (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    owner_user_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    kind varchar(20) NOT NULL,
    endpoint varchar(2048) NOT NULL,
    username varchar(200) NOT NULL,
    status varchar(20) NOT NULL,
    key_id varchar(64) NOT NULL,
    ciphertext bytea,
    created_at timestamptz(6) NOT NULL,
    revoked_at timestamptz(6),
    ownership varchar(16) NOT NULL DEFAULT 'personal',
    CHECK (kind in ('git_https','registry','model_api_key','argo_token')),
    CHECK (ownership in ('personal','team')),
    CHECK (status = 'active' and revoked_at is null and key_id <> '' and ciphertext is not null or status = 'revoked' and revoked_at is not null and key_id = '' and ciphertext is null),
    PRIMARY KEY (id),
    UNIQUE (operation_id),
    CONSTRAINT uk_credentials_owner_name UNIQUE (team_id, owner_user_id, name)
);

CREATE TABLE deployments (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    generation bigint NOT NULL,
    config_version integer NOT NULL,
    release_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    plan_hash varchar(71) NOT NULL,
    snapshot json NOT NULL,
    reason varchar(256) NOT NULL,
    status varchar(24) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    restore_from varchar(36),
    rollback_safety varchar(16) NOT NULL DEFAULT 'unknown',
    exit_plan varchar(512) NOT NULL DEFAULT '',
    CHECK (generation > 0),
    CHECK (rollback_safety in ('unknown','reversible','irreversible')),
    CHECK (status in ('queued','applying','observing','uncertain','succeeded','failed')),
    PRIMARY KEY (id),
    UNIQUE (team_id, id),
    UNIQUE (team_id, binding_id, generation)
);

CREATE TABLE deployment_events (
    id bigint GENERATED BY DEFAULT AS IDENTITY NOT NULL,
    deployment_id varchar(36) NOT NULL,
    status varchar(24) NOT NULL,
    component varchar(63) NOT NULL,
    kind varchar(20) NOT NULL,
    code varchar(64) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE deployment_keys (
    id varchar(36) NOT NULL,
    created_by_user_id varchar(36) NOT NULL,
    name varchar(100) NOT NULL,
    public_key text NOT NULL,
    fingerprint varchar(100) NOT NULL,
    status varchar(20) NOT NULL,
    key_id varchar(64),
    ciphertext bytea,
    created_at timestamptz(6) NOT NULL,
    revoked_at timestamptz(6),
    CHECK (status = 'active' and revoked_at is null and key_id is not null and ciphertext is not null or status = 'revoked' and revoked_at is not null and key_id is null and ciphertext is null),
    UNIQUE (fingerprint),
    PRIMARY KEY (id)
);

CREATE TABLE development_environments (
    id varchar(36) NOT NULL,
    team_id varchar(36),
    owner_user_id varchar(36),
    scope varchar(20) NOT NULL,
    catalog_key varchar(36) NOT NULL,
    slug varchar(63) NOT NULL,
    name varchar(200) NOT NULL,
    description varchar(500) NOT NULL DEFAULT '',
    created_at timestamptz(6) NOT NULL,
    CHECK (scope = 'platform' and team_id is null and owner_user_id is null and catalog_key = 'platform' or scope = 'user' and team_id is not null and owner_user_id is not null and catalog_key = team_id),
    PRIMARY KEY (id),
    CONSTRAINT uk_dev_environments_catalog_slug UNIQUE (catalog_key, slug)
);

CREATE TABLE development_environment_builds (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    active_environment_id varchar(36),
    source_version_id varchar(36) NOT NULL,
    version_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    script text NOT NULL,
    requested_by_user_id varchar(36) NOT NULL,
    status varchar(20) NOT NULL,
    phase varchar(40) NOT NULL,
    image_reference varchar(2048) NOT NULL DEFAULT '',
    error_code varchar(100) NOT NULL DEFAULT '',
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    publish_credential_id varchar(36),
    registry_prefix varchar(512) NOT NULL DEFAULT '',
    CHECK (status in ('pending','running') and active_environment_id = environment_id and active_environment_id is not null or status in ('succeeded','failed') and active_environment_id is null),
    CHECK (publish_credential_id is null or registry_prefix <> ''),
    CHECK (status in ('pending','running','succeeded','failed')),
    PRIMARY KEY (id),
    CONSTRAINT uk_env_builds_active UNIQUE (active_environment_id),
    UNIQUE (operation_id),
    UNIQUE (version_id)
);

CREATE TABLE development_environment_checks (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    version_id varchar(36) NOT NULL,
    active_version_id varchar(36),
    requested_by_user_id varchar(36) NOT NULL,
    image_reference varchar(2048) NOT NULL,
    status varchar(20) NOT NULL,
    phase varchar(40) NOT NULL,
    error_code varchar(100) NOT NULL DEFAULT '',
    result json NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (status in ('pending','running') and active_version_id = version_id and active_version_id is not null or status in ('passed','failed') and active_version_id is null),
    CHECK (status in ('pending','running','passed','failed')),
    PRIMARY KEY (id),
    CONSTRAINT uk_env_checks_active UNIQUE (active_version_id),
    UNIQUE (operation_id)
);

CREATE TABLE development_environment_versions (
    id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    image_reference varchar(2048) NOT NULL,
    ide_port integer NOT NULL,
    ide_path varchar(1024) NOT NULL,
    healthcheck_path varchar(1024) NOT NULL,
    ssh_port integer NOT NULL,
    run_user varchar(65) NOT NULL,
    startup_command json NOT NULL,
    ai_tools json NOT NULL,
    created_by_user_id varchar(36) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    ssh_user varchar(32) NOT NULL DEFAULT '',
    registry_credential_id varchar(36),
    CHECK (ide_port between 1 and 65535 and ssh_port between 1 and 65535 and ide_port <> ssh_port),
    PRIMARY KEY (id),
    CONSTRAINT uk_dev_env_versions_name UNIQUE (environment_id, name)
);

CREATE TABLE discovery_handovers (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    import_id varchar(36) NOT NULL,
    uid varchar(36) NOT NULL,
    plan_hash varchar(71) NOT NULL,
    images json NOT NULL,
    requested_by varchar(36) NOT NULL,
    requester_membership varchar(36) NOT NULL,
    requester_version integer NOT NULL,
    requested_at timestamptz(6) NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    approved_by varchar(36),
    approved_at timestamptz(6),
    key_id varchar(64) NOT NULL,
    ciphertext bytea NOT NULL,
    CHECK (approved_by is null and approved_at is null or approved_by is not null and approved_by <> requested_by and approved_at is not null and approved_at < expires_at),
    UNIQUE (plan_hash),
    PRIMARY KEY (id),
    UNIQUE (team_id, id)
);

CREATE TABLE discovery_imports (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    target_id varchar(36) NOT NULL,
    target_version integer NOT NULL,
    read_only boolean NOT NULL,
    cluster_uid varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL,
    namespace_uid varchar(36) NOT NULL,
    name varchar(253) NOT NULL,
    uid varchar(36) NOT NULL,
    manager varchar(16) NOT NULL,
    images json NOT NULL,
    config_digest varchar(71) NOT NULL,
    created_by varchar(36) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (read_only),
    CHECK (target_version > 0),
    PRIMARY KEY (id),
    UNIQUE (cluster_uid, namespace, name),
    UNIQUE (cluster_uid, uid)
);

CREATE TABLE discovery_receipts (
    team_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    key_hash varchar(71) NOT NULL,
    request_hash varchar(71) NOT NULL,
    action varchar(8) NOT NULL,
    import_id varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    target_id varchar(36) NOT NULL,
    target_version integer NOT NULL,
    cluster_uid varchar(36) NOT NULL,
    namespace_uid varchar(36) NOT NULL,
    uid varchar(36) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    handover_id varchar(36),
    CHECK (action in ('import','remove','handover','approve')),
    PRIMARY KEY (team_id, actor_id, key_hash)
);

CREATE TABLE environment_commands (
    id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    team_id varchar(36),
    action varchar(40) NOT NULL,
    object_id varchar(36) NOT NULL,
    request_id varchar(128) NOT NULL,
    key_hash varchar(64) NOT NULL,
    request_hash varchar(64) NOT NULL,
    status varchar(24) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    UNIQUE (key_hash),
    PRIMARY KEY (id)
);

CREATE TABLE environment_config_versions (
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    version integer NOT NULL,
    operation_id varchar(36) NOT NULL,
    target_version integer NOT NULL,
    app_version integer NOT NULL,
    replicas integer NOT NULL,
    cpu_milli integer NOT NULL,
    memory_mi integer NOT NULL,
    content_hash varchar(71) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (replicas between 1 and 100),
    UNIQUE (operation_id),
    PRIMARY KEY (team_id, binding_id, version)
);

CREATE TABLE environment_events (
    operation_id varchar(36) NOT NULL,
    phase varchar(32) NOT NULL,
    actor_id varchar(36) NOT NULL,
    team_id varchar(36),
    action varchar(40) NOT NULL,
    object_id varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL DEFAULT '',
    namespace_uid varchar(36),
    request_id varchar(128) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (operation_id, phase)
);

CREATE TABLE environment_plans (
    id varchar(36) NOT NULL,
    lifecycle_id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    version integer NOT NULL,
    name varchar(63) NOT NULL,
    uid varchar(36) NOT NULL,
    digest varchar(64) NOT NULL,
    counts text NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    consumed_at timestamptz(6),
    PRIMARY KEY (id)
);

CREATE TABLE environment_types (
    id varchar(36) NOT NULL,
    slug varchar(63) NOT NULL,
    name varchar(80) NOT NULL,
    scope varchar(12) NOT NULL,
    builtin boolean NOT NULL DEFAULT false,
    note varchar(500) NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    CHECK (scope in ('global','teams')),
    CHECK (version > 0),
    PRIMARY KEY (id),
    UNIQUE (slug)
);

CREATE TABLE environment_type_teams (
    type_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    PRIMARY KEY (type_id, team_id)
);

CREATE TABLE git_snapshots (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    repository_hash bytea NOT NULL CHECK (octet_length(repository_hash) = 32),
    branch varchar(255) NOT NULL,
    commit_sha varchar(40) NOT NULL,
    tree_digest varchar(71) NOT NULL,
    file_count integer NOT NULL CHECK (file_count >= 0),
    size bigint NOT NULL CHECK (size >= 0),
    archive_hash bytea NOT NULL CHECK (octet_length(archive_hash) = 32),
    manifest_hash bytea NOT NULL CHECK (octet_length(manifest_hash) = 32),
    created_by varchar(36) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (team_id, project_id, repository_hash, branch, commit_sha)
);

CREATE TABLE history_settings (
    id integer NOT NULL,
    versions integer NOT NULL,
    days integer NOT NULL,
    deleted_days integer NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE login_accounts (
    user_id varchar(36) NOT NULL,
    password_hash varchar(100) NOT NULL,
    version integer NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    failed_attempts integer NOT NULL DEFAULT 0,
    locked_until timestamptz(6),
    CHECK (version > 0),
    PRIMARY KEY (user_id)
);

CREATE TABLE model_bindings (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    owner_user_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    provider_id varchar(36) NOT NULL,
    environment_version_id varchar(36) NOT NULL,
    data json NOT NULL,
    UNIQUE (operation_id),
    PRIMARY KEY (id),
    CONSTRAINT uk_model_bindings_name UNIQUE (team_id, owner_user_id, name)
);

CREATE TABLE model_checks (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    active_binding_id varchar(36),
    requested_by_user_id varchar(36) NOT NULL,
    status varchar(20) NOT NULL,
    phase varchar(40) NOT NULL,
    error_code varchar(100) NOT NULL DEFAULT '',
    result json NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (status in ('pending','running') and active_binding_id = binding_id and active_binding_id is not null or status in ('passed','failed') and active_binding_id is null),
    CHECK (status in ('pending','running','passed','failed')),
    UNIQUE (operation_id),
    PRIMARY KEY (id),
    CONSTRAINT uk_model_checks_active UNIQUE (active_binding_id)
);

CREATE TABLE model_providers (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    owner_user_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    credential_id varchar(36) NOT NULL,
    data json NOT NULL,
    UNIQUE (operation_id),
    PRIMARY KEY (id),
    CONSTRAINT uk_model_providers_name UNIQUE (team_id, owner_user_id, name)
);

CREATE TABLE namespace_grants (
    namespace varchar(63) NOT NULL,
    uid varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    environment_id varchar(36),
    logs boolean NOT NULL DEFAULT false,
    secret_metadata boolean NOT NULL DEFAULT false,
    revision varchar(36) NOT NULL,
    allow_create boolean NOT NULL DEFAULT false,
    PRIMARY KEY (namespace, team_id),
    UNIQUE (environment_id),
    UNIQUE (revision),
    UNIQUE (uid, team_id)
);

CREATE TABLE namespace_grant_events (
    id varchar(36) NOT NULL,
    actor_id varchar(36),
    namespace varchar(63) NOT NULL,
    previous_grant text NOT NULL,
    next_grant text NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE namespace_lifecycle (
    id varchar(36) NOT NULL,
    operation_id varchar(36),
    team_id varchar(36) NOT NULL,
    environment_id varchar(36),
    name varchar(63) NOT NULL,
    uid varchar(36),
    source varchar(8) NOT NULL,
    status varchar(16) NOT NULL,
    version integer NOT NULL DEFAULT 1,
    active_marker smallint,
    created_by varchar(36),
    created_at timestamptz(6) NOT NULL,
    deleted_by varchar(36),
    deleted_at timestamptz(6),
    updated_at timestamptz(6) NOT NULL,
    reclaim_id varchar(36),
    legacy_revision varchar(36),
    legacy_logs boolean,
    legacy_secret_metadata boolean,
    legacy_allow_create boolean,
    CHECK (active_marker is null or active_marker = 1),
    CHECK (source = 'legacy' or operation_id is not null and environment_id is not null and created_by is not null),
    CHECK (status not in ('active','pending','reclaiming','completed') or uid is not null),
    CHECK (source in ('rock','legacy')),
    CHECK (status in ('legacy','creating','active','pending','reclaiming','completed','exception','conflict')),
    UNIQUE (environment_id),
    UNIQUE (operation_id),
    PRIMARY KEY (id),
    UNIQUE (reclaim_id),
    UNIQUE (uid),
    UNIQUE (name, active_marker)
);

CREATE TABLE namespace_policy_imports (
    id integer NOT NULL,
    completed boolean NOT NULL DEFAULT false,
    PRIMARY KEY (id)
);

CREATE TABLE operations (
    id varchar(36) NOT NULL,
    type varchar(40) NOT NULL,
    status varchar(20) NOT NULL,
    actor_user_id varchar(36) NOT NULL,
    scope_type varchar(20) NOT NULL,
    team_id varchar(36),
    target_user_id varchar(36),
    request_id varchar(255) NOT NULL,
    idempotency_key varchar(255) NOT NULL,
    command_hash bytea NOT NULL CHECK (octet_length(command_hash) = 32),
    command_payload json NOT NULL,
    error_code varchar(100),
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (scope_type in ('platform','team')),
    CHECK (status in ('pending','succeeded','failed')),
    CHECK (type in ('promotion.approval','deployment.verify','deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create')),
    PRIMARY KEY (id),
    CONSTRAINT uk_operations_actor_key UNIQUE (actor_user_id, idempotency_key)
);

CREATE TABLE outbox_messages (
    id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    event_type varchar(40) NOT NULL,
    aggregate_type varchar(20) NOT NULL,
    aggregate_id varchar(36) NOT NULL,
    payload json NOT NULL,
    status varchar(20) NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz(6) NOT NULL,
    last_error varchar(1000),
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    lease_token varchar(36),
    lease_until timestamptz(6),
    CHECK (aggregate_type in ('deployment','system_config','project_ci','deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version')),
    CHECK (attempts >= 0),
    CHECK (event_type in ('deployment.requested','artifact.discovered','system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created')),
    CHECK (status in ('pending','processing','published','failed')),
    PRIMARY KEY (id),
    UNIQUE (operation_id, event_type)
);

CREATE TABLE platform_audit_events (
    id varchar(36) NOT NULL,
    team_id varchar(36),
    actor_id varchar(36),
    action varchar(160) NOT NULL,
    target_id varchar(36),
    result varchar(16) NOT NULL,
    request_id varchar(36) NOT NULL,
    operation_id varchar(36),
    phase varchar(16) NOT NULL,
    ip varchar(45) NOT NULL,
    http_status integer NOT NULL,
    safe_before text NOT NULL,
    safe_after text NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (result in ('succeeded','failed','denied','pending')),
    PRIMARY KEY (id),
    UNIQUE (operation_id, phase)
);

CREATE TABLE platform_image_copies (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    request_key_hash varchar(64) NOT NULL,
    retry_of varchar(36) NOT NULL DEFAULT '',
    source_grant_id varchar(36) NOT NULL,
    target_grant_id varchar(36) NOT NULL,
    source_version integer NOT NULL,
    target_version integer NOT NULL,
    allow_overwrite boolean NOT NULL DEFAULT false,
    previous_digest varchar(80) NOT NULL DEFAULT '',
    active_target varchar(64),
    lease_until timestamptz(6),
    source_registry_key varchar(63) NOT NULL,
    source_image varchar(512) NOT NULL,
    source_digest varchar(80) NOT NULL DEFAULT '',
    target_registry_key varchar(63) NOT NULL,
    target_image varchar(512) NOT NULL,
    status varchar(16) NOT NULL,
    digest varchar(80) NOT NULL DEFAULT '',
    size_bytes bigint NOT NULL DEFAULT 0,
    error_code varchar(64) NOT NULL DEFAULT '',
    created_at timestamptz(6) NOT NULL,
    started_at timestamptz(6),
    finished_at timestamptz(6),
    UNIQUE (active_target),
    PRIMARY KEY (id),
    UNIQUE (team_id, request_key_hash)
);

CREATE TABLE platform_registries (
    registry_key varchar(63) NOT NULL,
    display_name varchar(128) NOT NULL,
    endpoint varchar(253) NOT NULL,
    username varchar(128) NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    key_id varchar(64) NOT NULL DEFAULT '',
    ciphertext bytea,
    health_status varchar(16) NOT NULL DEFAULT 'unknown',
    health_code varchar(64) NOT NULL DEFAULT '',
    checked_at timestamptz(6),
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    unhealthy_since timestamptz(6),
    synced_at timestamptz(6),
    sync_due_at timestamptz(6),
    sync_token varchar(36) NOT NULL DEFAULT '',
    sync_until timestamptz(6),
    sync_error varchar(64) NOT NULL DEFAULT '',
    sync_namespaces text,
    category text NOT NULL DEFAULT 'image' CHECK (category IN ('image','helm')),
    PRIMARY KEY (registry_key),
    UNIQUE (endpoint, category)
);

CREATE TABLE platform_registry_grants (
    id varchar(36) NOT NULL,
    registry_key varchar(63) NOT NULL,
    team_id varchar(36) NOT NULL,
    namespace varchar(200) NOT NULL,
    writable boolean NOT NULL DEFAULT false,
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (registry_key, namespace, team_id)
);

CREATE TABLE platform_registry_images (
    registry_key varchar(63) NOT NULL,
    repository varchar(255) NOT NULL,
    tags bytea NOT NULL,
    PRIMARY KEY (registry_key, repository)
);

CREATE TABLE platform_role_bindings (
    id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    role varchar(30) NOT NULL,
    scope varchar(20) NOT NULL,
    effective_at timestamptz(6) NOT NULL,
    expires_at timestamptz(6),
    grant_reference varchar(255) NOT NULL,
    status varchar(20) NOT NULL,
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (expires_at is null or expires_at > effective_at),
    CHECK (role in ('platform_admin','asset_operator','auditor')),
    CHECK (scope = 'platform'),
    CHECK (status in ('active','revoked','expired')),
    CHECK (version > 0),
    PRIMARY KEY (id)
);

CREATE TABLE platform_settings (
    section varchar(16) NOT NULL,
    version bigint NOT NULL CHECK (version >= 0),
    payload text NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    PRIMARY KEY (section)
);

CREATE TABLE platform_setting_changes (
    operation_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    section varchar(16) NOT NULL,
    key_hash varchar(64) NOT NULL,
    body_hash varchar(64) NOT NULL,
    version bigint NOT NULL CHECK (version >= 0),
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (operation_id),
    UNIQUE (actor_id, section, key_hash)
);

CREATE TABLE projects (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    slug varchar(63) NOT NULL,
    name varchar(200) NOT NULL,
    description varchar(500) NOT NULL DEFAULT '',
    repository_url varchar(2048) NOT NULL,
    repository_hash bytea NOT NULL CHECK (octet_length(repository_hash) = 32),
    default_branch varchar(255) NOT NULL,
    status varchar(20) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    config_version integer NOT NULL DEFAULT 1,
    default_environment_version_id varchar(36),
    repository_credential_id varchar(36),
    project_number varchar(6) NOT NULL,
    CHECK (config_version > 0),
    CHECK (status = 'active'),
    PRIMARY KEY (id),
    UNIQUE (team_id, id),
    CONSTRAINT uk_projects_team_repository UNIQUE (team_id, repository_hash),
    CONSTRAINT uk_projects_team_slug UNIQUE (team_id, slug),
    UNIQUE (project_number)
);

CREATE TABLE project_build_plans (
    id varchar(36) NOT NULL,
    version integer NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    operation_id varchar(36) NOT NULL,
    name varchar(64) NOT NULL,
    current_name varchar(64),
    context varchar(512) NOT NULL,
    image varchar(100) NOT NULL,
    grant_id varchar(36) NOT NULL,
    target varchar(1024) NOT NULL,
    enabled boolean NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (version > 0),
    UNIQUE (operation_id),
    PRIMARY KEY (id, version),
    CONSTRAINT uk_current_plan UNIQUE (project_id, current_name)
);

CREATE TABLE project_ci_configs (
    project_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    version integer NOT NULL,
    server_url varchar(2048) NOT NULL,
    namespace varchar(63) NOT NULL,
    template varchar(258) NOT NULL,
    credential_id varchar(36) NOT NULL,
    enabled boolean NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    platform_version integer NOT NULL DEFAULT 0,
    environment_parameters bytea,
    registry_key varchar(63) NOT NULL DEFAULT 'default',
    secret_mode varchar(10) NOT NULL DEFAULT '',
    PRIMARY KEY (project_id)
);

CREATE TABLE project_ci_runs (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    requested_by varchar(36) NOT NULL,
    configuration bytea NOT NULL,
    repository_url varchar(2048) NOT NULL,
    branch varchar(255) NOT NULL,
    commit_sha varchar(40) NOT NULL,
    workflow_name varchar(63) NOT NULL,
    status varchar(20) NOT NULL,
    cancel_requested boolean NOT NULL DEFAULT false,
    result bytea NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (status in ('pending','running','succeeded','failed','canceled')),
    PRIMARY KEY (id),
    UNIQUE (id, team_id, project_id)
);

CREATE TABLE project_year_sequences (
    year_key integer NOT NULL,
    last_number integer NOT NULL,
    CHECK (last_number between 0 and 999),
    PRIMARY KEY (year_key)
);

CREATE TABLE promotion_approvals (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    deployment_id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    policy_version integer NOT NULL,
    plan_hash varchar(71) NOT NULL,
    snapshot json NOT NULL,
    requested_by varchar(36) NOT NULL,
    reason varchar(256) NOT NULL,
    recovery varchar(512) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    status varchar(16) NOT NULL,
    decided_by varchar(36),
    decision_id varchar(36),
    decided_at timestamptz(6),
    comment varchar(256) NOT NULL,
    consumed_by varchar(36),
    CHECK (consumed_by is null or status = 'approved' and decision_id is not null and decided_by is not null and decided_at is not null),
    CHECK (decided_by is null or decided_by <> requested_by),
    CHECK (status in ('pending','approved','rejected','superseded')),
    UNIQUE (decision_id),
    PRIMARY KEY (id),
    UNIQUE (consumed_by)
);

CREATE TABLE releases (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    application_version integer NOT NULL,
    revision integer NOT NULL,
    baseline integer NOT NULL,
    content_hash varchar(71) NOT NULL,
    created_by varchar(36) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (baseline = revision - 1),
    CHECK (revision > 0),
    PRIMARY KEY (id),
    UNIQUE (team_id, id),
    UNIQUE (team_id, application_id, application_version, id),
    CONSTRAINT uk_revision UNIQUE (team_id, application_id, revision)
);

CREATE TABLE release_components (
    team_id varchar(36) NOT NULL,
    application_id varchar(36) NOT NULL,
    application_version integer NOT NULL,
    release_id varchar(36) NOT NULL,
    component_id varchar(36) NOT NULL,
    origin_id varchar(36) NOT NULL,
    verification_id varchar(36) NOT NULL,
    image varchar(512) NOT NULL,
    PRIMARY KEY (team_id, release_id, component_id)
);

CREATE TABLE repository_caches (
    project_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    config_key varchar(64) NOT NULL,
    data bytea NOT NULL,
    synced_at timestamptz(6) NOT NULL,
    attempted_at timestamptz(6) NOT NULL,
    last_error varchar(64) NOT NULL DEFAULT '',
    PRIMARY KEY (project_id)
);

CREATE TABLE resource_heads (
    scope varchar(64) NOT NULL,
    team_id varchar(36) NOT NULL,
    namespace_uid varchar(36) NOT NULL,
    uid varchar(36) NOT NULL,
    kind varchar(40) NOT NULL,
    digest varchar(64) NOT NULL,
    removed_at timestamptz(6),
    PRIMARY KEY (scope)
);

CREATE TABLE resource_log_access (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL,
    pod_uid varchar(36) NOT NULL,
    container varchar(63) NOT NULL,
    outcome varchar(16) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    CHECK (outcome in ('requested','read','denied')),
    PRIMARY KEY (id)
);

CREATE TABLE resource_snapshots (
    id bigint GENERATED BY DEFAULT AS IDENTITY NOT NULL CHECK (id >= 0),
    scope varchar(64) NOT NULL,
    digest varchar(64) NOT NULL,
    resource_version varchar(128) NOT NULL,
    observed_at timestamptz(6) NOT NULL,
    manager varchar(128) NOT NULL,
    origin varchar(16) NOT NULL,
    key_id varchar(64) NOT NULL,
    ciphertext bytea,
    PRIMARY KEY (id)
);

CREATE TABLE resource_submissions (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    namespace varchar(63) NOT NULL,
    namespace_uid varchar(36) NOT NULL,
    revision varchar(36) NOT NULL,
    digest varchar(64) NOT NULL,
    status varchar(24) NOT NULL,
    items text NOT NULL,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE runtime_events (
    id bigint GENERATED BY DEFAULT AS IDENTITY NOT NULL,
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    generation bigint NOT NULL,
    health varchar(24) NOT NULL,
    reason varchar(48) NOT NULL,
    sampled_at timestamptz(6) NOT NULL,
    snapshot json,
    PRIMARY KEY (id)
);

CREATE TABLE runtime_log_access (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    generation bigint NOT NULL,
    actor_id varchar(36) NOT NULL,
    pod_uid varchar(36) NOT NULL,
    outcome varchar(16) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE runtime_observations (
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    generation bigint NOT NULL,
    sampled_at timestamptz(6) NOT NULL,
    next_attempt timestamptz(6) NOT NULL,
    failures integer NOT NULL,
    sample json NOT NULL,
    PRIMARY KEY (team_id, binding_id, generation)
);

CREATE TABLE system_argo_configs (
    id varchar(16) NOT NULL,
    version integer NOT NULL,
    server_url varchar(2048) NOT NULL,
    namespace varchar(63) NOT NULL,
    enabled boolean NOT NULL,
    key_id varchar(64) NOT NULL,
    ciphertext bytea NOT NULL,
    updated_by varchar(36) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    CHECK (id = 'argo'),
    CHECK (version > 0),
    PRIMARY KEY (id)
);

CREATE TABLE teams (
    id varchar(36) NOT NULL,
    slug varchar(63) NOT NULL,
    name varchar(200) NOT NULL,
    status varchar(20) NOT NULL,
    config_version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    platform_marker smallint,
    note varchar(500) NOT NULL DEFAULT '',
    deleted_at timestamptz(6),
    CHECK (platform_marker is null or platform_marker = 1),
    CHECK (config_version > 0),
    CHECK (deleted_at is null or status = 'disabled'),
    CHECK (status in ('active','suspended','disabled')),
    PRIMARY KEY (id),
    UNIQUE (platform_marker),
    CONSTRAINT uk_teams_slug UNIQUE (slug)
);

CREATE TABLE team_changes (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    request_id varchar(255) NOT NULL,
    key_hash varchar(64) NOT NULL,
    command_hash varchar(64) NOT NULL,
    action varchar(24) NOT NULL,
    version integer NOT NULL,
    created_at timestamptz(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (actor_id, key_hash),
    UNIQUE (team_id, version)
);

CREATE TABLE team_ci_secret_refs (
    team_id varchar(36) NOT NULL,
    kind varchar(16) NOT NULL,
    name varchar(253) NOT NULL,
    PRIMARY KEY (team_id, kind, name)
);

CREATE TABLE team_delivery_environments (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    name varchar(80) NOT NULL,
    protection varchar(16) NOT NULL DEFAULT 'unknown',
    access_level varchar(16) NOT NULL DEFAULT 'normal',
    type_id varchar(36),
    status varchar(16) NOT NULL DEFAULT 'legacy',
    note varchar(500) NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    deleted_at timestamptz(6),
    active_marker smallint DEFAULT 1,
    CHECK (access_level in ('normal','protected','approval')),
    CHECK (active_marker is null or active_marker = 1),
    CHECK (protection in ('unknown','development','test','staging','production')),
    CHECK (status in ('legacy','creating','active','deleted','exception','conflict')),
    CHECK (version > 0),
    PRIMARY KEY (id),
    UNIQUE (team_id, id),
    UNIQUE (team_id, name, active_marker),
    UNIQUE (team_id, type_id, active_marker)
);

CREATE TABLE team_deployment_targets (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    environment_id varchar(36) NOT NULL,
    name varchar(80) NOT NULL,
    kind varchar(16) NOT NULL,
    version integer NOT NULL,
    endpoint varchar(2048) NOT NULL,
    namespace varchar(63) NOT NULL,
    ca_pem text NOT NULL,
    key_id varchar(64) NOT NULL,
    ciphertext bytea NOT NULL,
    PRIMARY KEY (id),
    UNIQUE (team_id, kind, name),
    UNIQUE (team_id, id),
    UNIQUE (team_id, environment_id, id)
);

CREATE TABLE team_dispatch_holds (
    operation_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    PRIMARY KEY (operation_id)
);

CREATE TABLE team_memberships (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    role varchar(40) NOT NULL,
    status varchar(20) NOT NULL,
    effective_at timestamptz(6) NOT NULL,
    expires_at timestamptz(6),
    source varchar(100) NOT NULL,
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    active_membership_marker smallint GENERATED ALWAYS AS (CASE WHEN status = 'active' THEN 1 END) STORED,
    CHECK (expires_at is null or expires_at > effective_at),
    CHECK (role in ('viewer','admin','developer','release_manager','admin,developer','admin,release_manager','developer,release_manager','admin,developer,release_manager')),
    CHECK (status in ('active','revoked','expired')),
    CHECK (version > 0),
    PRIMARY KEY (id),
    CONSTRAINT uk_memberships_one_active UNIQUE (user_id, team_id, active_membership_marker)
);

CREATE TABLE team_project_quotas (
    team_id varchar(36) NOT NULL,
    total_limit integer NOT NULL CHECK (total_limit >= 0),
    daily_limit integer NOT NULL CHECK (daily_limit >= 0),
    monthly_limit integer NOT NULL CHECK (monthly_limit >= 0),
    PRIMARY KEY (team_id)
);

CREATE TABLE team_registries (
    team_id varchar(36) NOT NULL,
    endpoint varchar(255) NOT NULL,
    namespace varchar(200) NOT NULL,
    username varchar(200) NOT NULL,
    key_id varchar(64) NOT NULL,
    ciphertext bytea,
    version integer NOT NULL,
    registry_key varchar(63) NOT NULL DEFAULT 'default',
    category text NOT NULL DEFAULT 'image' CHECK (category IN ('image','other','helm')),
    PRIMARY KEY (team_id, registry_key)
);

CREATE TABLE team_workflow_definitions (
    team_id varchar(36) NOT NULL,
    name varchar(253) NOT NULL,
    entrypoint varchar(253) NOT NULL,
    manifest text NOT NULL,
    created_at timestamptz(6) NOT NULL,
    version integer NOT NULL DEFAULT 1,
    PRIMARY KEY (team_id, name)
);

CREATE TABLE telemetry_log_access (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    binding_id varchar(36) NOT NULL,
    actor_id varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    window_start timestamptz(6) NOT NULL,
    window_end timestamptz(6) NOT NULL,
    outcome varchar(24) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE users (
    id varchar(36) NOT NULL,
    email varchar(320) NOT NULL,
    display_name varchar(200) NOT NULL,
    resource_username varchar(32) NOT NULL DEFAULT '',
    status varchar(20) NOT NULL,
    profile_version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    default_membership_id varchar(36),
    CHECK (profile_version > 0),
    CHECK (status in ('active','suspended','disabled')),
    PRIMARY KEY (id),
    CONSTRAINT uk_users_email UNIQUE (email),
    CONSTRAINT uk_users_resource_username UNIQUE (resource_username)
);

CREATE TABLE user_ssh_keys (
    id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    name varchar(100) NOT NULL,
    public_key text NOT NULL,
    fingerprint varchar(100) NOT NULL,
    status varchar(20) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    revoked_at timestamptz(6),
    CHECK (status in ('active','revoked')),
    PRIMARY KEY (id),
    CONSTRAINT uk_ssh_keys_fingerprint UNIQUE (fingerprint)
);

CREATE TABLE verifications (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36),
    origin_id varchar(36),
    requested_by varchar(36) NOT NULL,
    membership_id varchar(36) NOT NULL,
    image varchar(512) NOT NULL,
    policy_version integer NOT NULL,
    policy_hash varchar(64) NOT NULL,
    verifier varchar(512) NOT NULL,
    valid_hours integer NOT NULL,
    platform_version integer NOT NULL,
    namespace varchar(63) NOT NULL,
    workflow_name varchar(63) NOT NULL,
    workflow_uid varchar(64) NOT NULL,
    status varchar(16) NOT NULL,
    step varchar(32) NOT NULL,
    reason varchar(64) NOT NULL,
    created_at timestamptz(6) NOT NULL,
    finished_at timestamptz(6),
    expires_at timestamptz(6),
    next_check timestamptz(6) NOT NULL,
    lease varchar(36) NOT NULL,
    deployment_id varchar(36),
    plan_hash varchar(71),
    subject text,
    CHECK (deployment_id is null and plan_hash is null and subject is null and origin_id is not null and project_id is not null and image <> '' or deployment_id is not null and plan_hash is not null and subject is not null and subject IS JSON and origin_id is null and project_id is null and image = ''),
    CHECK (policy_version > 0),
    CHECK (status in ('pending','running','passed','failed','inconclusive','canceled')),
    CHECK (valid_hours between 1 and 720),
    PRIMARY KEY (id),
    UNIQUE (team_id, origin_id, id),
    UNIQUE (workflow_name)
);

CREATE TABLE workspaces (
    id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    owner_user_id varchar(36) NOT NULL,
    name varchar(63) NOT NULL,
    note varchar(500) NOT NULL DEFAULT '',
    source_branch varchar(255) NOT NULL,
    source_commit varchar(64) NOT NULL,
    work_branch varchar(255) NOT NULL,
    image_reference varchar(2048) NOT NULL,
    environment_version_id varchar(36),
    status varchar(20) NOT NULL,
    active_branch_marker smallint GENERATED ALWAYS AS (CASE WHEN status <> 'recycled' THEN 1 END) STORED,
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz(6) NOT NULL,
    updated_at timestamptz(6) NOT NULL,
    runtime_details json NOT NULL DEFAULT '{}',
    repository_credential_id varchar(36),
    model_binding_id varchar(36),
    CHECK (status in ('requested','provisioning','ready','pausing','resuming','recycling','paused','recycled','failed')),
    CHECK (version > 0),
    PRIMARY KEY (id),
    CONSTRAINT uk_workspaces_name UNIQUE (name),
    CONSTRAINT uk_workspaces_project_active_branch UNIQUE (project_id, work_branch, active_branch_marker)
);

CREATE TABLE workspace_access_sessions (
    hash varchar(64) NOT NULL,
    user_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    workspace_id varchar(36) NOT NULL,
    instance_id varchar(64) NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    session_expires_at timestamptz(6) NOT NULL,
    access_generation varchar(36) NOT NULL DEFAULT '',
    PRIMARY KEY (hash)
);

CREATE TABLE workspace_access_tickets (
    hash varchar(64) NOT NULL,
    user_id varchar(36) NOT NULL,
    team_id varchar(36) NOT NULL,
    project_id varchar(36) NOT NULL,
    workspace_id varchar(36) NOT NULL,
    instance_id varchar(64) NOT NULL,
    expires_at timestamptz(6) NOT NULL,
    session_expires_at timestamptz(6) NOT NULL,
    access_generation varchar(36) NOT NULL DEFAULT '',
    PRIMARY KEY (hash)
);

CREATE INDEX ON account_events (action, created_at, id);
CREATE INDEX ON account_events (actor_id, created_at, id);
CREATE INDEX ON account_events (user_id, created_at, id);
CREATE INDEX ON account_events (created_at, id);
CREATE INDEX ON applications (team_id, created_at, id);
CREATE INDEX ON application_bindings (team_id, environment_id, target_id);
CREATE INDEX ON artifacts (team_id, created_at, id);
CREATE INDEX ON artifact_origins (team_id, artifact_id, created_at, id);
CREATE INDEX ON artifact_origins (team_id, project_id, created_at, id);
CREATE INDEX ON artifact_origins (run_id, team_id, project_id);
CREATE INDEX ON binding_claims (team_id, handover_id);
CREATE INDEX ON binding_claims (team_id, binding_id);
CREATE INDEX ON browser_sessions (expires_at);
CREATE INDEX ON browser_sessions (user_id);
CREATE INDEX ON browser_sessions (user_id, last_active_at);
CREATE INDEX ON components (team_id, project_id);
CREATE INDEX ON component_dependencies (team_id, application_id, version, depends_on);
CREATE INDEX ON credentials (owner_user_id);
CREATE INDEX ON deployments (actor_id);
CREATE INDEX ON deployments (team_id, restore_from);
CREATE INDEX ON deployments (team_id, created_at, id);
CREATE INDEX ON deployments (membership_id);
CREATE INDEX ON deployments (team_id, release_id);
CREATE INDEX ON deployments (team_id, binding_id, config_version);
CREATE INDEX ON deployment_events (deployment_id, id);
CREATE INDEX ON deployment_keys (created_by_user_id);
CREATE INDEX ON development_environments (owner_user_id);
CREATE INDEX ON development_environments (team_id, created_at);
CREATE INDEX ON development_environment_builds (source_version_id);
CREATE INDEX ON development_environment_builds (requested_by_user_id);
CREATE INDEX ON development_environment_builds (environment_id, created_at);
CREATE INDEX ON development_environment_builds (publish_credential_id);
CREATE INDEX ON development_environment_checks (requested_by_user_id);
CREATE INDEX ON development_environment_checks (version_id, created_at);
CREATE INDEX ON development_environment_versions (created_by_user_id);
CREATE INDEX ON development_environment_versions (environment_id, created_at);
CREATE INDEX ON development_environment_versions (registry_credential_id);
CREATE INDEX ON discovery_handovers (approved_by);
CREATE INDEX ON discovery_handovers (team_id, import_id, requested_at);
CREATE INDEX ON discovery_handovers (requested_by);
CREATE INDEX ON discovery_imports (created_by);
CREATE INDEX ON discovery_imports (team_id, application_id);
CREATE INDEX ON discovery_imports (team_id, target_id);
CREATE INDEX ON discovery_receipts (actor_id);
CREATE INDEX ON discovery_receipts (handover_id);
CREATE INDEX ON environment_commands (status, updated_at);
CREATE INDEX ON environment_events (actor_id, created_at);
CREATE INDEX ON environment_events (created_at, operation_id, phase);
CREATE INDEX ON environment_events (team_id, created_at);
CREATE INDEX ON environment_plans (lifecycle_id);
CREATE INDEX ON environment_type_teams (team_id);
CREATE INDEX ON git_snapshots (project_id);
CREATE INDEX ON git_snapshots (created_by);
CREATE INDEX ON git_snapshots (team_id, project_id, repository_hash, created_at, id);
CREATE INDEX ON model_bindings (owner_user_id);
CREATE INDEX ON model_bindings (provider_id);
CREATE INDEX ON model_bindings (environment_version_id);
CREATE INDEX ON model_checks (requested_by_user_id);
CREATE INDEX ON model_checks (binding_id, created_at);
CREATE INDEX ON model_providers (credential_id);
CREATE INDEX ON model_providers (owner_user_id);
CREATE INDEX ON namespace_grants (team_id, environment_id);
CREATE INDEX ON namespace_grant_events (namespace, created_at);
CREATE INDEX ON namespace_lifecycle (team_id, environment_id);
CREATE INDEX ON namespace_lifecycle (team_id, status);
CREATE INDEX ON operations (target_user_id);
CREATE INDEX ON operations (team_id);
CREATE INDEX ON operations (status, created_at);
CREATE INDEX ON outbox_messages (status, available_at);
CREATE INDEX ON platform_audit_events (action, created_at, id);
CREATE INDEX ON platform_audit_events (actor_id, created_at, id);
CREATE INDEX ON platform_audit_events (team_id, created_at, id);
CREATE INDEX ON platform_audit_events (created_at, id);
CREATE INDEX ON platform_image_copies (status, created_at);
CREATE INDEX ON platform_image_copies (team_id, created_at);
CREATE INDEX ON platform_registry_grants (team_id, registry_key);
CREATE INDEX ON platform_role_bindings (user_id, status);
CREATE INDEX ON projects (default_environment_version_id);
CREATE INDEX ON projects (repository_credential_id);
CREATE INDEX ON projects (team_id, created_at);
CREATE INDEX ON project_build_plans (team_id, project_id, id, version);
CREATE INDEX ON project_ci_configs (credential_id);
CREATE INDEX ON project_ci_configs (team_id);
CREATE INDEX ON project_ci_runs (team_id);
CREATE INDEX ON project_ci_runs (requested_by);
CREATE INDEX ON project_ci_runs (project_id, created_at);
CREATE INDEX ON promotion_approvals (decided_by);
CREATE INDEX ON promotion_approvals (team_id, consumed_by);
CREATE INDEX ON promotion_approvals (team_id, status, expires_at);
CREATE INDEX ON promotion_approvals (team_id, deployment_id, created_at, id);
CREATE INDEX ON promotion_approvals (requested_by);
CREATE INDEX ON promotion_approvals (team_id, environment_id, policy_version);
CREATE INDEX ON releases (created_by);
CREATE INDEX ON release_components (team_id, application_id, application_version, release_id);
CREATE INDEX ON release_components (team_id, application_id, application_version, component_id);
CREATE INDEX ON release_components (team_id, origin_id, verification_id);
CREATE INDEX ON repository_caches (team_id);
CREATE INDEX ON repository_caches (attempted_at);
CREATE INDEX ON resource_heads (removed_at);
CREATE INDEX ON resource_heads (team_id, namespace_uid, kind, uid);
CREATE INDEX ON resource_log_access (actor_id);
CREATE INDEX ON resource_log_access (created_at, id);
CREATE INDEX ON resource_log_access (team_id, created_at);
CREATE INDEX ON resource_log_access (membership_id);
CREATE INDEX ON resource_snapshots (observed_at);
CREATE INDEX ON resource_snapshots (scope, id);
CREATE INDEX ON resource_submissions (team_id, created_at);
CREATE INDEX ON runtime_events (team_id, binding_id, id);
CREATE INDEX ON runtime_events (team_id, binding_id, generation);
CREATE INDEX ON runtime_log_access (actor_id);
CREATE INDEX ON runtime_log_access (created_at, id);
CREATE INDEX ON runtime_log_access (team_id, binding_id, generation);
CREATE INDEX ON system_argo_configs (updated_by);
CREATE INDEX ON teams (status);
CREATE INDEX ON team_changes (created_at, id);
CREATE INDEX ON team_delivery_environments (type_id);
CREATE INDEX ON team_dispatch_holds (team_id);
CREATE INDEX ON team_memberships (team_id, status);
CREATE INDEX ON team_memberships (user_id, status, effective_at, expires_at);
CREATE INDEX ON telemetry_log_access (actor_id);
CREATE INDEX ON telemetry_log_access (window_end, id);
CREATE INDEX ON telemetry_log_access (team_id, window_end);
CREATE INDEX ON telemetry_log_access (membership_id);
CREATE INDEX ON telemetry_log_access (team_id, binding_id);
CREATE INDEX ON users (status);
CREATE INDEX ON user_ssh_keys (user_id);
CREATE INDEX ON verifications (team_id, deployment_id, created_at, id);
CREATE INDEX ON verifications (team_id, origin_id, created_at, id);
CREATE INDEX ON verifications (status, next_check);
CREATE INDEX ON verifications (membership_id);
CREATE INDEX ON verifications (requested_by);
CREATE INDEX ON verifications (team_id, project_id);
CREATE INDEX ON workspaces (environment_version_id);
CREATE INDEX ON workspaces (model_binding_id);
CREATE INDEX ON workspaces (owner_user_id, created_at);
CREATE INDEX ON workspaces (repository_credential_id);
CREATE INDEX ON workspaces (status);
CREATE INDEX ON workspaces (team_id, project_id, created_at);
CREATE INDEX ON workspace_access_sessions (user_id);
CREATE INDEX ON workspace_access_sessions (workspace_id);
CREATE INDEX ON workspace_access_sessions (expires_at);
CREATE INDEX ON workspace_access_tickets (expires_at);
CREATE INDEX ON workspace_access_tickets (user_id);
CREATE INDEX ON workspace_access_tickets (workspace_id);

ALTER TABLE applications ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE application_bindings ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE application_bindings ADD FOREIGN KEY (team_id, application_id) REFERENCES applications (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE application_bindings ADD FOREIGN KEY (team_id, environment_id, target_id) REFERENCES team_deployment_targets (team_id, environment_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE application_versions ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE application_versions ADD FOREIGN KEY (team_id, application_id) REFERENCES applications (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE approval_policies ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE artifacts ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE artifact_origins ADD FOREIGN KEY (team_id, artifact_id) REFERENCES artifacts (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE artifact_origins ADD FOREIGN KEY (team_id, project_id) REFERENCES projects (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE artifact_origins ADD FOREIGN KEY (run_id, team_id, project_id) REFERENCES project_ci_runs (id, team_id, project_id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE binding_claims ADD FOREIGN KEY (team_id, binding_id) REFERENCES application_bindings (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE binding_claims ADD FOREIGN KEY (team_id, handover_id) REFERENCES discovery_handovers (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE browser_sessions ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE components ADD FOREIGN KEY (team_id, application_id, version) REFERENCES application_versions (team_id, application_id, version) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE components ADD FOREIGN KEY (team_id, project_id) REFERENCES projects (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE component_dependencies ADD FOREIGN KEY (team_id, application_id, version, component_id) REFERENCES components (team_id, application_id, version, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE component_dependencies ADD FOREIGN KEY (team_id, application_id, version, depends_on) REFERENCES components (team_id, application_id, version, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE credentials ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE credentials ADD FOREIGN KEY (owner_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE credentials ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (membership_id) REFERENCES team_memberships (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (team_id, release_id) REFERENCES releases (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (team_id, binding_id, config_version) REFERENCES environment_config_versions (team_id, binding_id, version) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployments ADD FOREIGN KEY (team_id, restore_from) REFERENCES deployments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployment_events ADD FOREIGN KEY (deployment_id) REFERENCES deployments (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE deployment_keys ADD FOREIGN KEY (created_by_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environments ADD FOREIGN KEY (owner_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environments ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_builds ADD FOREIGN KEY (environment_id) REFERENCES development_environments (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_builds ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_builds ADD FOREIGN KEY (publish_credential_id) REFERENCES credentials (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_builds ADD FOREIGN KEY (source_version_id) REFERENCES development_environment_versions (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_builds ADD FOREIGN KEY (requested_by_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_checks ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_checks ADD FOREIGN KEY (requested_by_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_checks ADD FOREIGN KEY (version_id) REFERENCES development_environment_versions (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_versions ADD FOREIGN KEY (created_by_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_versions ADD FOREIGN KEY (environment_id) REFERENCES development_environments (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE development_environment_versions ADD FOREIGN KEY (registry_credential_id) REFERENCES credentials (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_handovers ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_handovers ADD FOREIGN KEY (requested_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_handovers ADD FOREIGN KEY (approved_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_imports ADD FOREIGN KEY (created_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_imports ADD FOREIGN KEY (team_id, application_id) REFERENCES applications (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_imports ADD FOREIGN KEY (team_id, target_id) REFERENCES team_deployment_targets (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_receipts ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_receipts ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE discovery_receipts ADD FOREIGN KEY (handover_id) REFERENCES discovery_handovers (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE environment_config_versions ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE environment_config_versions ADD FOREIGN KEY (team_id, binding_id) REFERENCES application_bindings (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE environment_plans ADD FOREIGN KEY (lifecycle_id) REFERENCES namespace_lifecycle (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE environment_type_teams ADD FOREIGN KEY (type_id) REFERENCES environment_types (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE environment_type_teams ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE git_snapshots ADD FOREIGN KEY (project_id) REFERENCES projects (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE git_snapshots ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE git_snapshots ADD FOREIGN KEY (created_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE login_accounts ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_bindings ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_bindings ADD FOREIGN KEY (owner_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_bindings ADD FOREIGN KEY (provider_id) REFERENCES model_providers (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_bindings ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_bindings ADD FOREIGN KEY (environment_version_id) REFERENCES development_environment_versions (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_checks ADD FOREIGN KEY (binding_id) REFERENCES model_bindings (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_checks ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_checks ADD FOREIGN KEY (requested_by_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_providers ADD FOREIGN KEY (credential_id) REFERENCES credentials (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_providers ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_providers ADD FOREIGN KEY (owner_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE model_providers ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE namespace_grants ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE namespace_grants ADD FOREIGN KEY (team_id, environment_id) REFERENCES team_delivery_environments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE namespace_lifecycle ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE namespace_lifecycle ADD FOREIGN KEY (team_id, environment_id) REFERENCES team_delivery_environments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE operations ADD FOREIGN KEY (actor_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE operations ADD FOREIGN KEY (target_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE operations ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE outbox_messages ADD FOREIGN KEY (operation_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE platform_registry_images ADD FOREIGN KEY (registry_key) REFERENCES platform_registries (registry_key) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE platform_role_bindings ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE projects ADD FOREIGN KEY (default_environment_version_id) REFERENCES development_environment_versions (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE projects ADD FOREIGN KEY (repository_credential_id) REFERENCES credentials (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE projects ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_configs ADD FOREIGN KEY (project_id) REFERENCES projects (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_configs ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_runs ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_runs ADD FOREIGN KEY (project_id) REFERENCES projects (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_runs ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE project_ci_runs ADD FOREIGN KEY (requested_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (team_id, consumed_by) REFERENCES deployments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (requested_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (decided_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (decision_id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (team_id, deployment_id) REFERENCES deployments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE promotion_approvals ADD FOREIGN KEY (team_id, environment_id, policy_version) REFERENCES approval_policies (team_id, environment_id, version) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE releases ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE releases ADD FOREIGN KEY (created_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE releases ADD FOREIGN KEY (team_id, application_id, application_version) REFERENCES application_versions (team_id, application_id, version) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE release_components ADD FOREIGN KEY (team_id, application_id, application_version, release_id) REFERENCES releases (team_id, application_id, application_version, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE release_components ADD FOREIGN KEY (team_id, application_id, application_version, component_id) REFERENCES components (team_id, application_id, version, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE release_components ADD FOREIGN KEY (team_id, origin_id, verification_id) REFERENCES verifications (team_id, origin_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE repository_caches ADD FOREIGN KEY (project_id) REFERENCES projects (id) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE repository_caches ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE resource_log_access ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE resource_log_access ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE resource_log_access ADD FOREIGN KEY (membership_id) REFERENCES team_memberships (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE runtime_events ADD FOREIGN KEY (team_id, binding_id, generation) REFERENCES deployments (team_id, binding_id, generation) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE runtime_log_access ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE runtime_log_access ADD FOREIGN KEY (team_id, binding_id, generation) REFERENCES deployments (team_id, binding_id, generation) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE runtime_observations ADD FOREIGN KEY (team_id, binding_id, generation) REFERENCES deployments (team_id, binding_id, generation) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE system_argo_configs ADD FOREIGN KEY (updated_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_changes ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_changes ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_ci_secret_refs ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_delivery_environments ADD FOREIGN KEY (type_id) REFERENCES environment_types (id) ON DELETE SET NULL DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_delivery_environments ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_deployment_targets ADD FOREIGN KEY (team_id, environment_id) REFERENCES team_delivery_environments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_dispatch_holds ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_memberships ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_memberships ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_project_quotas ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_registries ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE team_workflow_definitions ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE telemetry_log_access ADD FOREIGN KEY (actor_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE telemetry_log_access ADD FOREIGN KEY (membership_id) REFERENCES team_memberships (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE telemetry_log_access ADD FOREIGN KEY (team_id, binding_id) REFERENCES application_bindings (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE user_ssh_keys ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (team_id, deployment_id) REFERENCES deployments (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (id) REFERENCES operations (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (requested_by) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (membership_id) REFERENCES team_memberships (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (team_id, origin_id) REFERENCES artifact_origins (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE verifications ADD FOREIGN KEY (team_id, project_id) REFERENCES projects (team_id, id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (environment_version_id) REFERENCES development_environment_versions (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (model_binding_id) REFERENCES model_bindings (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (owner_user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (project_id) REFERENCES projects (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (repository_credential_id) REFERENCES credentials (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspaces ADD FOREIGN KEY (team_id) REFERENCES teams (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspace_access_sessions ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspace_access_sessions ADD FOREIGN KEY (workspace_id) REFERENCES workspaces (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspace_access_tickets ADD FOREIGN KEY (user_id) REFERENCES users (id) DEFERRABLE INITIALLY IMMEDIATE;
ALTER TABLE workspace_access_tickets ADD FOREIGN KEY (workspace_id) REFERENCES workspaces (id) DEFERRABLE INITIALLY IMMEDIATE;

INSERT INTO account_admin_guards (id) VALUES (1);
INSERT INTO history_settings (id, versions, days, deleted_days) VALUES (1, 10, 14, 7);
INSERT INTO namespace_policy_imports (id, completed) VALUES (1, true);
INSERT INTO environment_types (id, slug, name, scope, builtin) VALUES
    ('00000000-0000-4000-8000-000000000001', 'dev', '开发', 'global', true),
    ('00000000-0000-4000-8000-000000000002', 'test', '测试', 'global', true),
    ('00000000-0000-4000-8000-000000000003', 'staging', '预发布', 'global', true),
    ('00000000-0000-4000-8000-000000000004', 'prod', '生产', 'global', true);

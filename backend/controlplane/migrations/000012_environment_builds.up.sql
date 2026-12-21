CREATE TABLE development_environment_builds (
    id CHAR(36) NOT NULL PRIMARY KEY,
    operation_id CHAR(36) NOT NULL,
    environment_id CHAR(36) NOT NULL,
    active_environment_id CHAR(36) NULL,
    source_version_id CHAR(36) NOT NULL,
    version_id CHAR(36) NOT NULL,
    name VARCHAR(64) NOT NULL,
    script TEXT NOT NULL,
    requested_by_user_id CHAR(36) NOT NULL,
    status VARCHAR(20) NOT NULL,
    phase VARCHAR(40) NOT NULL,
    image_reference VARCHAR(2048) NOT NULL DEFAULT '',
    error_code VARCHAR(100) NOT NULL DEFAULT '',
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_env_builds_operation (operation_id),
    UNIQUE KEY uk_env_builds_active (active_environment_id),
    UNIQUE KEY uk_env_builds_version (version_id),
    KEY idx_env_builds_created (environment_id, created_at),
    CONSTRAINT chk_env_builds_status CHECK (status IN ('pending','running','succeeded','failed')),
    CONSTRAINT chk_env_builds_active CHECK ((status IN ('pending','running') AND active_environment_id = environment_id AND active_environment_id IS NOT NULL) OR (status IN ('succeeded','failed') AND active_environment_id IS NULL)),
    CONSTRAINT fk_env_builds_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_env_builds_environment FOREIGN KEY (environment_id) REFERENCES development_environments(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_env_builds_source FOREIGN KEY (source_version_id) REFERENCES development_environment_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_env_builds_user FOREIGN KEY (requested_by_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

CREATE TABLE development_environment_checks (
    id CHAR(36) NOT NULL PRIMARY KEY,
    operation_id CHAR(36) NOT NULL,
    version_id CHAR(36) NOT NULL,
    active_version_id CHAR(36) NULL,
    requested_by_user_id CHAR(36) NOT NULL,
    image_reference VARCHAR(2048) NOT NULL,
    status VARCHAR(20) NOT NULL,
    phase VARCHAR(40) NOT NULL,
    error_code VARCHAR(100) NOT NULL DEFAULT '',
    result JSON NOT NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_env_checks_active (active_version_id),
    UNIQUE KEY uk_env_checks_operation (operation_id),
    KEY idx_env_checks_version_created (version_id, created_at),
    CONSTRAINT chk_env_checks_status CHECK (status IN ('pending','running','passed','failed')),
    CONSTRAINT chk_env_checks_active CHECK ((status IN ('pending','running') AND active_version_id = version_id AND active_version_id IS NOT NULL) OR (status IN ('passed','failed') AND active_version_id IS NULL)),
    CONSTRAINT fk_env_checks_version FOREIGN KEY (version_id) REFERENCES development_environment_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_env_checks_user FOREIGN KEY (requested_by_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_env_checks_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

CREATE TABLE credentials (
    id CHAR(36) NOT NULL PRIMARY KEY,
    operation_id CHAR(36) NOT NULL,
    team_id CHAR(36) NOT NULL,
    owner_user_id CHAR(36) NOT NULL,
    name VARCHAR(64) NOT NULL,
    kind VARCHAR(20) NOT NULL,
    endpoint VARCHAR(2048) NOT NULL,
    username VARCHAR(200) NOT NULL,
    status VARCHAR(20) NOT NULL,
    key_id VARCHAR(64) NOT NULL,
    ciphertext BLOB NULL,
    created_at DATETIME(6) NOT NULL,
    revoked_at DATETIME(6) NULL,
    UNIQUE KEY uk_credentials_operation (operation_id),
    UNIQUE KEY uk_credentials_owner_name (team_id, owner_user_id, name),
    CONSTRAINT chk_credentials_kind CHECK (kind IN ('git_https','registry','model_api_key')),
    CONSTRAINT chk_credentials_state CHECK ((status = 'active' AND revoked_at IS NULL AND key_id <> '' AND ciphertext IS NOT NULL) OR (status = 'revoked' AND revoked_at IS NOT NULL AND key_id = '' AND ciphertext IS NULL)),
    CONSTRAINT fk_credentials_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_credentials_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_credentials_owner FOREIGN KEY (owner_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

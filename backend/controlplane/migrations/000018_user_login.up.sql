CREATE TABLE login_accounts (
 user_id CHAR(36) NOT NULL PRIMARY KEY,
 password_hash VARCHAR(100) NOT NULL,
 version INT NOT NULL,
 created_at DATETIME(6) NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 CONSTRAINT chk_login_accounts_version CHECK (version > 0),
 CONSTRAINT fk_login_accounts_user FOREIGN KEY (user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
CREATE TABLE browser_sessions (
 id CHAR(36) NOT NULL PRIMARY KEY,
 user_id CHAR(36) NOT NULL,
 token_hash BINARY(32) NOT NULL UNIQUE,
 credential_version INT NOT NULL,
 created_at DATETIME(6) NOT NULL,
 expires_at DATETIME(6) NOT NULL,
 KEY idx_browser_sessions_user (user_id),
 KEY idx_browser_sessions_expiry (expires_at),
 CONSTRAINT chk_browser_sessions_expiry CHECK (expires_at > created_at),
 CONSTRAINT fk_browser_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

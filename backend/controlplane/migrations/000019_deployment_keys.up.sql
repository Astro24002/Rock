CREATE TABLE deployment_keys (
 id CHAR(36) NOT NULL PRIMARY KEY,
 created_by_user_id CHAR(36) NOT NULL,
 name VARCHAR(100) NOT NULL,
 public_key TEXT NOT NULL,
 fingerprint VARCHAR(100) NOT NULL UNIQUE,
 status VARCHAR(20) NOT NULL,
 key_id VARCHAR(64) NULL,
 ciphertext VARBINARY(256) NULL,
 created_at DATETIME(6) NOT NULL,
 revoked_at DATETIME(6) NULL,
 CONSTRAINT fk_deployment_keys_user FOREIGN KEY (created_by_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT chk_deployment_keys_status CHECK ((status = 'active' AND revoked_at IS NULL AND key_id IS NOT NULL AND ciphertext IS NOT NULL) OR (status = 'revoked' AND revoked_at IS NOT NULL AND key_id IS NULL AND ciphertext IS NULL))
);
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

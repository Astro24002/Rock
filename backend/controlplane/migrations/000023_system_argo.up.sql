ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('system_config','project_ci','deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

CREATE TABLE system_argo_configs (
 id VARCHAR(16) PRIMARY KEY,
 version INT NOT NULL,
 server_url VARCHAR(2048) NOT NULL,
 namespace VARCHAR(63) NOT NULL,
 enabled BOOLEAN NOT NULL,
 key_id VARCHAR(64) NOT NULL,
 ciphertext BLOB NOT NULL,
 updated_by CHAR(36) NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 CONSTRAINT fk_system_argo_user FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE RESTRICT,
 CONSTRAINT chk_system_argo_singleton CHECK (id = 'argo'),
 CONSTRAINT chk_system_argo_version CHECK (version > 0)
);
ALTER TABLE project_ci_configs DROP FOREIGN KEY fk_ci_config_credential;
ALTER TABLE project_ci_configs ADD COLUMN platform_version INT NOT NULL DEFAULT 0;

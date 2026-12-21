CREATE TABLE model_providers (
 id CHAR(36) NOT NULL PRIMARY KEY,
 operation_id CHAR(36) NOT NULL UNIQUE,
 team_id CHAR(36) NOT NULL,
 owner_user_id CHAR(36) NOT NULL,
 name VARCHAR(64) NOT NULL,
 credential_id CHAR(36) NOT NULL,
 data JSON NOT NULL,
 UNIQUE KEY uk_model_providers_name (team_id,owner_user_id,name),
 CONSTRAINT fk_model_providers_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_providers_owner FOREIGN KEY (owner_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_providers_credential FOREIGN KEY (credential_id) REFERENCES credentials(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_providers_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
CREATE TABLE model_bindings (
 id CHAR(36) NOT NULL PRIMARY KEY,
 operation_id CHAR(36) NOT NULL UNIQUE,
 team_id CHAR(36) NOT NULL,
 owner_user_id CHAR(36) NOT NULL,
 name VARCHAR(64) NOT NULL,
 provider_id CHAR(36) NOT NULL,
 environment_version_id CHAR(36) NOT NULL,
 data JSON NOT NULL,
 UNIQUE KEY uk_model_bindings_name (team_id,owner_user_id,name),
 CONSTRAINT fk_model_bindings_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_bindings_owner FOREIGN KEY (owner_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_bindings_provider FOREIGN KEY (provider_id) REFERENCES model_providers(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_bindings_version FOREIGN KEY (environment_version_id) REFERENCES development_environment_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_bindings_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
CREATE TABLE model_checks (
 id CHAR(36) NOT NULL PRIMARY KEY,
 operation_id CHAR(36) NOT NULL UNIQUE,
 binding_id CHAR(36) NOT NULL,
 active_binding_id CHAR(36) NULL,
 requested_by_user_id CHAR(36) NOT NULL,
 status VARCHAR(20) NOT NULL,
 phase VARCHAR(40) NOT NULL,
 error_code VARCHAR(100) NOT NULL DEFAULT '',
 result JSON NOT NULL,
 created_at DATETIME(6) NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 KEY idx_model_checks_binding (binding_id,created_at),
 UNIQUE KEY uk_model_checks_active (active_binding_id),
 CONSTRAINT chk_model_checks_status CHECK (status IN ('pending','running','passed','failed')),
 CONSTRAINT chk_model_checks_active CHECK ((status IN ('pending','running') AND active_binding_id = binding_id AND active_binding_id IS NOT NULL) OR (status IN ('passed','failed') AND active_binding_id IS NULL)),
 CONSTRAINT fk_model_checks_binding FOREIGN KEY (binding_id) REFERENCES model_bindings(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_checks_requester FOREIGN KEY (requested_by_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
 CONSTRAINT fk_model_checks_operation FOREIGN KEY (operation_id) REFERENCES operations(id) ON UPDATE RESTRICT ON DELETE RESTRICT
);
ALTER TABLE workspaces ADD COLUMN model_binding_id CHAR(36) NULL,
 ADD CONSTRAINT fk_workspaces_model_binding FOREIGN KEY (model_binding_id) REFERENCES model_bindings(id) ON UPDATE RESTRICT ON DELETE RESTRICT;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

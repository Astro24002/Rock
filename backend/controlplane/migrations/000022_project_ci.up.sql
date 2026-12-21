ALTER TABLE credentials DROP CONSTRAINT chk_credentials_kind,
 ADD CONSTRAINT chk_credentials_kind CHECK (kind IN ('git_https','registry','model_api_key','argo_token'));
ALTER TABLE credentials DROP CONSTRAINT chk_credentials_ownership,
 ADD CONSTRAINT chk_credentials_ownership CHECK (ownership = 'personal' OR (ownership = 'team' AND kind IN ('git_https','argo_token')));
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('project_ci','deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

CREATE TABLE project_ci_configs (
 project_id CHAR(36) PRIMARY KEY,
 team_id CHAR(36) NOT NULL,
 version INT NOT NULL,
 server_url VARCHAR(2048) NOT NULL,
 namespace VARCHAR(63) NOT NULL,
 template VARCHAR(63) NOT NULL,
 credential_id CHAR(36) NOT NULL,
 enabled BOOLEAN NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 CONSTRAINT fk_ci_config_project FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT,
 CONSTRAINT fk_ci_config_team FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE RESTRICT,
 CONSTRAINT fk_ci_config_credential FOREIGN KEY (credential_id) REFERENCES credentials(id) ON DELETE RESTRICT
);
CREATE TABLE project_ci_runs (
 id CHAR(36) PRIMARY KEY,
 team_id CHAR(36) NOT NULL,
 project_id CHAR(36) NOT NULL,
 requested_by CHAR(36) NOT NULL,
 configuration BLOB NOT NULL,
 repository_url VARCHAR(2048) NOT NULL,
 branch VARCHAR(255) NOT NULL,
 commit_sha CHAR(40) NOT NULL,
 workflow_name VARCHAR(63) NOT NULL,
 status VARCHAR(20) NOT NULL,
 cancel_requested BOOLEAN NOT NULL DEFAULT FALSE,
 result LONGBLOB NOT NULL,
 created_at DATETIME(6) NOT NULL,
 updated_at DATETIME(6) NOT NULL,
 CONSTRAINT fk_ci_run_operation FOREIGN KEY (id) REFERENCES operations(id) ON DELETE RESTRICT,
 CONSTRAINT fk_ci_run_project FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE RESTRICT,
 CONSTRAINT fk_ci_run_team FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE RESTRICT,
 CONSTRAINT fk_ci_run_user FOREIGN KEY (requested_by) REFERENCES users(id) ON DELETE RESTRICT,
 CONSTRAINT chk_project_ci_status CHECK (status IN ('pending','running','succeeded','failed','canceled')),
 KEY idx_project_ci_created (project_id, created_at)
);

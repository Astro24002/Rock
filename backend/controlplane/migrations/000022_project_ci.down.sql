CREATE TEMPORARY TABLE project_ci_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO project_ci_rollback_guard
 SELECT (SELECT COUNT(*) FROM project_ci_configs) + (SELECT COUNT(*) FROM project_ci_runs)
 + (SELECT COUNT(*) FROM credentials WHERE kind = 'argo_token')
 + (SELECT COUNT(*) FROM operations WHERE type LIKE 'project.ci.%');
DROP TABLE project_ci_rollback_guard;
DROP TABLE project_ci_runs;
DROP TABLE project_ci_configs;
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE credentials DROP CONSTRAINT chk_credentials_ownership,
 ADD CONSTRAINT chk_credentials_ownership CHECK (ownership = 'personal' OR (ownership = 'team' AND kind = 'git_https'));
ALTER TABLE credentials DROP CONSTRAINT chk_credentials_kind,
 ADD CONSTRAINT chk_credentials_kind CHECK (kind IN ('git_https','registry','model_api_key'));

CREATE TEMPORARY TABLE binding_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO binding_rollback_guard SELECT (SELECT COUNT(*) FROM application_bindings)+(SELECT COUNT(*) FROM operations WHERE type='binding.configure')+(SELECT COUNT(*) FROM team_delivery_environments WHERE protection<>'unknown');
DROP TEMPORARY TABLE binding_rollback_guard;
DROP TABLE binding_claims;
DROP TABLE environment_config_versions;
DROP TABLE application_bindings;
ALTER TABLE team_deployment_targets ADD INDEX IF NOT EXISTS idx_target_environment (team_id,environment_id), DROP INDEX uk_target_environment;
ALTER TABLE team_delivery_environments DROP COLUMN protection;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));

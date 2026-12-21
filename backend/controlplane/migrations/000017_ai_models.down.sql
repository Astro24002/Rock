-- Refuse rollback before any destructive DDL if model configuration/audit is present.
CREATE TEMPORARY TABLE model_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO model_rollback_guard SELECT
 (SELECT COUNT(*) FROM model_providers) + (SELECT COUNT(*) FROM model_bindings) +
 (SELECT COUNT(*) FROM model_checks) + (SELECT COUNT(*) FROM workspaces WHERE model_binding_id IS NOT NULL) +
 (SELECT COUNT(*) FROM operations WHERE type IN ('model_provider.create','model_binding.create','model_binding.check')) +
 (SELECT COUNT(*) FROM outbox_messages WHERE aggregate_type IN ('model_provider','model_binding','model_check'));
DROP TABLE model_rollback_guard;
ALTER TABLE workspaces DROP FOREIGN KEY fk_workspaces_model_binding, DROP COLUMN model_binding_id;
DROP TABLE model_checks;
DROP TABLE model_bindings;
DROP TABLE model_providers;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));

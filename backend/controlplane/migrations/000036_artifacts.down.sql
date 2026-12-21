CREATE TEMPORARY TABLE artifact_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO artifact_rollback_guard SELECT (SELECT COUNT(*) FROM artifacts) + (SELECT COUNT(*) FROM artifact_origins) + (SELECT COUNT(*) FROM outbox_messages WHERE event_type='artifact.discovered');
DROP TEMPORARY TABLE artifact_rollback_guard;
DROP TABLE artifact_origins;
DROP TABLE artifacts;
ALTER TABLE projects DROP INDEX uk_artifact_project;
ALTER TABLE project_ci_runs DROP INDEX uk_ci_run_origin;
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));

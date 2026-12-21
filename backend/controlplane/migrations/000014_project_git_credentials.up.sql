ALTER TABLE projects ADD COLUMN repository_credential_id CHAR(36) NULL,
    ADD KEY idx_projects_repository_credential (repository_credential_id),
    ADD CONSTRAINT fk_projects_repository_credential FOREIGN KEY (repository_credential_id) REFERENCES credentials(id) ON UPDATE RESTRICT ON DELETE RESTRICT;
ALTER TABLE workspaces ADD COLUMN repository_credential_id CHAR(36) NULL,
    ADD KEY idx_workspaces_repository_credential (repository_credential_id),
    ADD CONSTRAINT fk_workspaces_repository_credential FOREIGN KEY (repository_credential_id) REFERENCES credentials(id) ON UPDATE RESTRICT ON DELETE RESTRICT;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));

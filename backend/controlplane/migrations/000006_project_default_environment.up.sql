ALTER TABLE projects
    ADD COLUMN config_version INT NOT NULL DEFAULT 1,
    ADD COLUMN default_environment_version_id CHAR(36) NULL,
    ADD CONSTRAINT chk_projects_config_version CHECK (config_version > 0),
    ADD CONSTRAINT fk_projects_default_environment_version FOREIGN KEY (default_environment_version_id) REFERENCES development_environment_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT;

ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'project.default_environment.update', 'workspace.create', 'workspace.note.update', 'development_environment.create', 'development_environment.version.create'));
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created', 'project.default_environment_updated', 'workspace.requested', 'workspace.note_updated', 'development_environment.created', 'development_environment.version_created'));

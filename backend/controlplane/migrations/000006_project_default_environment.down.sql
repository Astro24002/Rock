-- Refuse to narrow the event checks while new-format history still exists.
ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'workspace.create', 'workspace.note.update', 'development_environment.create', 'development_environment.version.create'));
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created', 'workspace.requested', 'workspace.note_updated', 'development_environment.created', 'development_environment.version_created'));
ALTER TABLE projects
    DROP FOREIGN KEY fk_projects_default_environment_version,
    DROP CONSTRAINT chk_projects_config_version,
    DROP COLUMN default_environment_version_id,
    DROP COLUMN config_version;

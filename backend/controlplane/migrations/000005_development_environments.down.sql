ALTER TABLE workspaces DROP FOREIGN KEY fk_workspaces_environment_version, DROP COLUMN environment_version_id;
DROP TABLE development_environment_versions;
DROP TABLE development_environments;
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('team', 'membership', 'project', 'workspace'));
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created', 'workspace.requested', 'workspace.note_updated'));
ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'workspace.create', 'workspace.note.update'));

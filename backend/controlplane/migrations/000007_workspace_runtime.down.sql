ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'project.default_environment.update', 'workspace.create', 'workspace.note.update', 'development_environment.create', 'development_environment.version.create'));
ALTER TABLE outbox_messages DROP COLUMN lease_until, DROP COLUMN lease_token;
ALTER TABLE workspaces DROP COLUMN runtime_details;

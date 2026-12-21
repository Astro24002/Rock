ALTER TABLE workspaces ADD COLUMN runtime_details JSON NOT NULL DEFAULT '{}';
ALTER TABLE outbox_messages
    ADD COLUMN lease_token CHAR(36) NULL,
    ADD COLUMN lease_until DATETIME(6) NULL;
ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'project.default_environment.update', 'workspace.create', 'workspace.note.update', 'workspace.provision.retry', 'development_environment.create', 'development_environment.version.create'));

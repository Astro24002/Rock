ALTER TABLE workspaces DROP CONSTRAINT chk_workspaces_status,
    ADD CONSTRAINT chk_workspaces_status CHECK (status IN ('requested','provisioning','ready','pausing','resuming','recycling','paused','recycled','failed'));
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE workspace_access_tickets ADD COLUMN access_generation VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE workspace_access_sessions ADD COLUMN access_generation VARCHAR(36) NOT NULL DEFAULT '';

-- Supported only before credential audit records exist.
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));
DROP TABLE credentials;

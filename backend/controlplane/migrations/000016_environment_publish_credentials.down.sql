-- Never silently remove an explicit publication authorization or queued target.
ALTER TABLE development_environment_builds
    ADD CONSTRAINT chk_env_builds_publish_rollback CHECK (publish_credential_id IS NULL AND (registry_prefix = '' OR status IN ('succeeded','failed')));
ALTER TABLE development_environment_builds
    DROP CONSTRAINT chk_env_builds_publish_rollback,
    DROP CONSTRAINT chk_env_builds_publish_target,
    DROP FOREIGN KEY fk_env_builds_publish_credential,
    DROP INDEX idx_env_builds_publish_credential,
    DROP COLUMN publish_credential_id,
    DROP COLUMN registry_prefix;

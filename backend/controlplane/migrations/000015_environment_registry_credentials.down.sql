-- A downgrade must not silently discard an active image authorization binding.
ALTER TABLE development_environment_versions
    ADD CONSTRAINT chk_registry_rollback_unused CHECK (registry_credential_id IS NULL);
ALTER TABLE development_environment_versions
    DROP CONSTRAINT chk_registry_rollback_unused,
    DROP FOREIGN KEY fk_dev_env_versions_registry_credential,
    DROP KEY idx_dev_env_versions_registry_credential,
    DROP COLUMN registry_credential_id;

ALTER TABLE development_environment_versions
    ADD COLUMN registry_credential_id CHAR(36) NULL,
    ADD KEY idx_dev_env_versions_registry_credential (registry_credential_id),
    ADD CONSTRAINT fk_dev_env_versions_registry_credential FOREIGN KEY (registry_credential_id) REFERENCES credentials(id) ON UPDATE RESTRICT ON DELETE RESTRICT;

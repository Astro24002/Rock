ALTER TABLE development_environment_builds
    ADD COLUMN publish_credential_id CHAR(36) NULL,
    ADD COLUMN registry_prefix VARCHAR(512) NOT NULL DEFAULT '',
    ADD KEY idx_env_builds_publish_credential (publish_credential_id),
    ADD CONSTRAINT fk_env_builds_publish_credential FOREIGN KEY (publish_credential_id) REFERENCES credentials(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    ADD CONSTRAINT chk_env_builds_publish_target CHECK (publish_credential_id IS NULL OR registry_prefix <> '');

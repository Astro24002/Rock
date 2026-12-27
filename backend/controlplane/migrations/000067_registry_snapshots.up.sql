ALTER TABLE platform_registries
  ADD COLUMN unhealthy_since DATETIME(6) NULL,
  ADD COLUMN synced_at DATETIME(6) NULL,
  ADD COLUMN sync_due_at DATETIME(6) NULL,
  ADD COLUMN sync_token CHAR(36) NOT NULL DEFAULT '',
  ADD COLUMN sync_until DATETIME(6) NULL,
  ADD COLUMN sync_error VARCHAR(64) NOT NULL DEFAULT '';

UPDATE platform_registries SET unhealthy_since = checked_at WHERE health_status = 'unhealthy';

CREATE TABLE platform_registry_images (
  registry_key VARCHAR(63) NOT NULL,
  repository VARCHAR(255) NOT NULL,
  tags MEDIUMBLOB NOT NULL,
  PRIMARY KEY (registry_key, repository),
  CONSTRAINT fk_platform_image_registry FOREIGN KEY (registry_key)
    REFERENCES platform_registries (registry_key) ON DELETE CASCADE
);

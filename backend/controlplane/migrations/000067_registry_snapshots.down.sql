DROP TABLE platform_registry_images;
ALTER TABLE platform_registries
  DROP COLUMN sync_error,
  DROP COLUMN sync_until,
  DROP COLUMN sync_token,
  DROP COLUMN sync_due_at,
  DROP COLUMN synced_at,
  DROP COLUMN unhealthy_since;

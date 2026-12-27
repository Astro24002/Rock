ALTER TABLE platform_registries
  ADD COLUMN category ENUM('image','helm') NOT NULL DEFAULT 'image',
  DROP INDEX endpoint,
  ADD UNIQUE KEY uk_platform_registry_endpoint_category (endpoint, category);
ALTER TABLE team_registries MODIFY COLUMN category ENUM('image','other','helm') NOT NULL DEFAULT 'image';

-- Old snapshots contain unclassified tags. Never expose those as images.
DELETE FROM platform_registry_images;
UPDATE platform_registries SET synced_at=NULL, sync_due_at=NULL, sync_until=NULL, sync_token='', sync_error='';

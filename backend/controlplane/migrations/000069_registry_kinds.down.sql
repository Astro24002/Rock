CREATE TEMPORARY TABLE registry_kind_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO registry_kind_guard SELECT COUNT(*) FROM platform_registries WHERE category='helm';
INSERT INTO registry_kind_guard SELECT COUNT(*) FROM team_registries WHERE category='helm';
DROP TABLE registry_kind_guard;
ALTER TABLE team_registries MODIFY COLUMN category ENUM('image','other') NOT NULL DEFAULT 'image';
ALTER TABLE platform_registries DROP INDEX uk_platform_registry_endpoint_category,
  DROP COLUMN category, ADD UNIQUE KEY endpoint (endpoint);

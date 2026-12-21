CREATE TEMPORARY TABLE registry_category_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO registry_category_guard SELECT COUNT(*) FROM team_registries WHERE category = 'other';
DROP TABLE registry_category_guard;
ALTER TABLE team_registries DROP COLUMN category;

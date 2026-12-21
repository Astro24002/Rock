CREATE TEMPORARY TABLE registry_rollback_guard (n BIGINT NOT NULL CHECK (n=0));
INSERT INTO registry_rollback_guard SELECT COUNT(*) FROM team_registries;
DROP TABLE registry_rollback_guard;
DROP TABLE team_registries;

CREATE TEMPORARY TABLE multi_registry_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO multi_registry_guard SELECT COUNT(*) FROM team_registries WHERE registry_key <> 'default';
INSERT INTO multi_registry_guard SELECT COUNT(*) FROM project_ci_configs WHERE registry_key <> 'default';
DROP TABLE multi_registry_guard;
ALTER TABLE project_ci_configs DROP COLUMN registry_key;
ALTER TABLE team_registries DROP PRIMARY KEY, ADD PRIMARY KEY (team_id), DROP COLUMN registry_key;

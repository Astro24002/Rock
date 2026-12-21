ALTER TABLE team_registries
 ADD COLUMN registry_key VARCHAR(63) NOT NULL DEFAULT 'default',
 DROP PRIMARY KEY, ADD PRIMARY KEY (team_id, registry_key);
ALTER TABLE project_ci_configs ADD COLUMN registry_key VARCHAR(63) NOT NULL DEFAULT 'default';

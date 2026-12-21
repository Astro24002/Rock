ALTER TABLE project_ci_configs MODIFY template VARCHAR(258) NOT NULL;
ALTER TABLE project_ci_runs MODIFY configuration MEDIUMBLOB NOT NULL;

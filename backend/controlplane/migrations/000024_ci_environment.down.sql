CREATE TEMPORARY TABLE ci_environment_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO ci_environment_rollback_guard SELECT COUNT(*) FROM project_ci_configs WHERE environment_parameters IS NOT NULL;
DROP TABLE ci_environment_rollback_guard;
ALTER TABLE project_ci_configs DROP COLUMN environment_parameters;

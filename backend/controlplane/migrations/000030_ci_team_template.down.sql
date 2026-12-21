CREATE TEMPORARY TABLE ci_template_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO ci_template_guard SELECT COUNT(*) FROM project_ci_configs WHERE template LIKE 'team/%';
INSERT INTO ci_template_guard SELECT COUNT(*) FROM project_ci_runs WHERE OCTET_LENGTH(configuration) > 65535;
DROP TABLE ci_template_guard;
ALTER TABLE project_ci_configs MODIFY template VARCHAR(63) NOT NULL;
ALTER TABLE project_ci_runs MODIFY configuration BLOB NOT NULL;

DROP TABLE team_project_quotas;
ALTER TABLE projects DROP INDEX uk_project_number, DROP COLUMN project_number;
DROP TABLE project_year_sequences;

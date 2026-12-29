ALTER TABLE project_build_plans ADD COLUMN pipeline_template VARCHAR(96) NOT NULL DEFAULT '', ADD COLUMN pipeline_digest VARCHAR(71) NOT NULL DEFAULT '';

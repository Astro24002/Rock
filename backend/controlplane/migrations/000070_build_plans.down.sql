CREATE TEMPORARY TABLE build_plan_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO build_plan_guard SELECT COUNT(*) FROM project_build_plans;
DROP TABLE build_plan_guard;
DROP TABLE project_build_plans;

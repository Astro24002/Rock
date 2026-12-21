CREATE TEMPORARY TABLE workflow_definition_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO workflow_definition_guard SELECT COUNT(*) FROM team_workflow_definitions;
DROP TABLE workflow_definition_guard;
DROP TABLE team_workflow_definitions;

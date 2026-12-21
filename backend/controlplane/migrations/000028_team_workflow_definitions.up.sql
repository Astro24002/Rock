CREATE TABLE team_workflow_definitions (
  team_id CHAR(36) NOT NULL,
  name VARCHAR(253) NOT NULL,
  entrypoint VARCHAR(253) NOT NULL,
  manifest MEDIUMTEXT NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (team_id, name),
  FOREIGN KEY (team_id) REFERENCES teams(id)
);

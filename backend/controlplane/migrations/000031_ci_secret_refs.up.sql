CREATE TABLE team_ci_secret_refs (
  team_id CHAR(36) NOT NULL,
  kind VARCHAR(16) NOT NULL,
  name VARCHAR(253) NOT NULL,
  PRIMARY KEY (team_id, kind, name),
  FOREIGN KEY (team_id) REFERENCES teams(id)
);

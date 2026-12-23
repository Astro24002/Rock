CREATE TABLE namespace_grants (
  namespace VARCHAR(63) PRIMARY KEY,
  uid CHAR(36) NOT NULL UNIQUE,
  team_id CHAR(36) NOT NULL,
  environment_id CHAR(36),
  logs BOOLEAN NOT NULL DEFAULT FALSE,
  secret_metadata BOOLEAN NOT NULL DEFAULT FALSE,
  revision CHAR(36) NOT NULL,
  FOREIGN KEY (team_id) REFERENCES teams(id),
  FOREIGN KEY (team_id,environment_id) REFERENCES team_delivery_environments(team_id,id)
);

CREATE TABLE namespace_grant_events (
  id CHAR(36) PRIMARY KEY,
  actor_id CHAR(36),
  namespace VARCHAR(63) NOT NULL,
  previous_grant TEXT NOT NULL,
  next_grant TEXT NOT NULL,
  created_at DATETIME(6) NOT NULL,
  INDEX (namespace,created_at)
);

CREATE TABLE namespace_policy_imports (
  id INT PRIMARY KEY,
  completed BOOLEAN NOT NULL DEFAULT FALSE
);
INSERT INTO namespace_policy_imports (id) VALUES (1);

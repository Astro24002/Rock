CREATE TABLE team_delivery_environments (
  id CHAR(36) PRIMARY KEY,
  team_id CHAR(36) NOT NULL,
  name VARCHAR(80) NOT NULL,
  UNIQUE (team_id,name), UNIQUE(team_id,id),
  FOREIGN KEY (team_id) REFERENCES teams(id)
);
CREATE TABLE team_deployment_targets (
  id CHAR(36) PRIMARY KEY,
  team_id CHAR(36) NOT NULL,
  environment_id CHAR(36) NOT NULL,
  name VARCHAR(80) NOT NULL,
  kind VARCHAR(16) NOT NULL,
  version INT NOT NULL,
  endpoint VARCHAR(2048) NOT NULL,
  namespace VARCHAR(63) NOT NULL,
  ca_pem TEXT NOT NULL,
  key_id VARCHAR(64) NOT NULL,
  ciphertext BLOB NOT NULL,
  UNIQUE(team_id,kind,name),
  FOREIGN KEY (team_id,environment_id) REFERENCES team_delivery_environments(team_id,id)
);

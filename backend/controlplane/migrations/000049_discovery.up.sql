ALTER TABLE team_deployment_targets ADD UNIQUE KEY uk_discovery_target (team_id,id);

CREATE TABLE discovery_imports (
  id CHAR(36) PRIMARY KEY,
  team_id CHAR(36) NOT NULL,
  application_id CHAR(36) NOT NULL,
  target_id CHAR(36) NOT NULL,
  target_version INT NOT NULL CHECK (target_version > 0),
  `read_only` BOOLEAN NOT NULL CHECK (`read_only` = 1),
  cluster_uid CHAR(36) NOT NULL,
  namespace VARCHAR(63) NOT NULL,
  namespace_uid CHAR(36) NOT NULL,
  name VARCHAR(253) NOT NULL,
  uid CHAR(36) NOT NULL,
  manager VARCHAR(16) NOT NULL,
  images JSON NOT NULL,
  config_digest CHAR(71) NOT NULL,
  created_by CHAR(36) NOT NULL REFERENCES users(id),
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_discovery_name (cluster_uid,namespace,name),
  UNIQUE KEY uk_discovery_uid (cluster_uid,uid),
  FOREIGN KEY (team_id,application_id) REFERENCES applications(team_id,id),
  FOREIGN KEY (team_id,target_id) REFERENCES team_deployment_targets(team_id,id)
);

-- Receipts outlive unlink. They contain neither credentials nor cluster payloads.
CREATE TABLE discovery_receipts (
  team_id CHAR(36) NOT NULL REFERENCES teams(id),
  actor_id CHAR(36) NOT NULL REFERENCES users(id),
  key_hash CHAR(71) NOT NULL,
  request_hash CHAR(71) NOT NULL,
  action VARCHAR(8) NOT NULL CHECK (action IN ('import','remove')),
  import_id CHAR(36) NOT NULL,
  membership_id CHAR(36) NOT NULL,
  application_id CHAR(36) NOT NULL,
  target_id CHAR(36) NOT NULL,
  target_version INT NOT NULL,
  cluster_uid CHAR(36) NOT NULL,
  namespace_uid CHAR(36) NOT NULL,
  uid CHAR(36) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (team_id,actor_id,key_hash)
);

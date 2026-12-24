CREATE TABLE history_settings (
  id INT PRIMARY KEY, versions INT NOT NULL, days INT NOT NULL, deleted_days INT NOT NULL
);
INSERT INTO history_settings (id, versions, days, deleted_days) VALUES (1,5,14,7);
CREATE TABLE resource_heads (
  scope CHAR(64) PRIMARY KEY,
  team_id CHAR(36) NOT NULL, namespace_uid CHAR(36) NOT NULL, uid CHAR(36) NOT NULL,
  kind VARCHAR(40) NOT NULL, digest CHAR(64) NOT NULL, removed_at DATETIME(6),
  INDEX (team_id,namespace_uid,kind,uid), INDEX (removed_at)
);
CREATE TABLE resource_snapshots (
  id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  scope CHAR(64) NOT NULL, digest CHAR(64) NOT NULL, resource_version VARCHAR(128) NOT NULL,
  observed_at DATETIME(6) NOT NULL, manager VARCHAR(128) NOT NULL, origin VARCHAR(16) NOT NULL,
  key_id VARCHAR(64) NOT NULL, ciphertext MEDIUMBLOB,
  INDEX (scope,id), INDEX (observed_at)
);

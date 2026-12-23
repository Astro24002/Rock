ALTER TABLE namespace_grants ADD COLUMN allow_create BOOLEAN NOT NULL DEFAULT FALSE;
CREATE TABLE resource_submissions (
  id CHAR(36) PRIMARY KEY,
  team_id CHAR(36) NOT NULL,
  actor_id CHAR(36) NOT NULL,
  membership_id CHAR(36) NOT NULL,
  namespace VARCHAR(63) NOT NULL,
  namespace_uid CHAR(36) NOT NULL,
  revision CHAR(36) NOT NULL,
  digest CHAR(64) NOT NULL,
  status VARCHAR(24) NOT NULL,
  items TEXT NOT NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  INDEX (team_id,created_at)
);

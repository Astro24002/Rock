CREATE TABLE environment_types (
  id CHAR(36) PRIMARY KEY,
  slug VARCHAR(63) NOT NULL UNIQUE,
  name VARCHAR(80) NOT NULL,
  scope VARCHAR(12) NOT NULL CHECK (scope IN ('global','teams')),
  builtin BOOLEAN NOT NULL DEFAULT FALSE,
  note VARCHAR(500) NOT NULL DEFAULT '',
  version INT NOT NULL DEFAULT 1 CHECK (version > 0)
);
INSERT INTO environment_types (id,slug,name,scope,builtin) VALUES
  ('00000000-0000-4000-8000-000000000001','dev','开发','global',1),
  ('00000000-0000-4000-8000-000000000002','test','测试','global',1),
  ('00000000-0000-4000-8000-000000000003','staging','预发布','global',1),
  ('00000000-0000-4000-8000-000000000004','prod','生产','global',1);
CREATE TABLE environment_type_teams (
  type_id CHAR(36) NOT NULL REFERENCES environment_types(id),
  team_id CHAR(36) NOT NULL REFERENCES teams(id),
  PRIMARY KEY (type_id,team_id)
);

-- The command row is also a single-dispatch outbox. No request bodies or raw keys.
CREATE TABLE environment_commands (
  id CHAR(36) PRIMARY KEY,
  actor_id CHAR(36) NOT NULL,
  team_id CHAR(36),
  action VARCHAR(40) NOT NULL,
  object_id CHAR(36) NOT NULL,
  request_id VARCHAR(128) NOT NULL,
  key_hash CHAR(64) NOT NULL UNIQUE,
  request_hash CHAR(64) NOT NULL,
  status VARCHAR(24) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  INDEX (status,updated_at)
);
CREATE TABLE environment_events (
  operation_id CHAR(36) NOT NULL,
  phase VARCHAR(32) NOT NULL,
  actor_id CHAR(36) NOT NULL,
  team_id CHAR(36),
  action VARCHAR(40) NOT NULL,
  object_id CHAR(36) NOT NULL,
  namespace VARCHAR(63) NOT NULL DEFAULT '',
  namespace_uid CHAR(36),
  request_id VARCHAR(128) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (operation_id,phase),
  INDEX (team_id,created_at), INDEX (actor_id,created_at)
);

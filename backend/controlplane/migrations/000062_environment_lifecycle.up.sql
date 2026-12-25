-- 000033's first unnamed UNIQUE(team_id,name) is named team_id by MariaDB.
-- Install the replacement indexes first to retain FK coverage throughout.
ALTER TABLE team_delivery_environments
  ADD type_id CHAR(36),
  ADD CONSTRAINT fk_delivery_type FOREIGN KEY(type_id) REFERENCES environment_types(id) ON DELETE SET NULL,
  ADD status VARCHAR(16) NOT NULL DEFAULT 'legacy' CHECK(status IN ('legacy','creating','active','deleted','exception','conflict')),
  ADD note VARCHAR(500) NOT NULL DEFAULT '',
  ADD version INT NOT NULL DEFAULT 1 CHECK(version > 0),
  ADD deleted_at DATETIME(6),
  ADD active_marker TINYINT DEFAULT 1 CHECK(active_marker IS NULL OR active_marker=1),
  ADD UNIQUE KEY uk_env_active_type(team_id,type_id,active_marker),
  ADD UNIQUE KEY uk_env_active_name(team_id,name,active_marker);
ALTER TABLE team_delivery_environments DROP INDEX team_id;
ALTER TABLE namespace_grants ADD UNIQUE KEY uk_grant_environment(environment_id);
-- A freshly upgraded installation must not import a policy on its first boot.
UPDATE namespace_policy_imports SET completed=TRUE WHERE id=1;
CREATE TABLE namespace_lifecycle (
  id CHAR(36) PRIMARY KEY,
  operation_id CHAR(36) UNIQUE,
  team_id CHAR(36) NOT NULL REFERENCES teams(id),
  environment_id CHAR(36) UNIQUE,
  name VARCHAR(63) NOT NULL,
  uid CHAR(36) UNIQUE,
  source VARCHAR(8) NOT NULL CHECK(source IN ('rock','legacy')),
  status VARCHAR(16) NOT NULL CHECK(status IN ('legacy','creating','active','pending','reclaiming','completed','exception','conflict')),
  version INT NOT NULL DEFAULT 1,
  active_marker TINYINT CHECK(active_marker IS NULL OR active_marker=1),
  created_by CHAR(36), created_at DATETIME(6) NOT NULL,
  deleted_by CHAR(36), deleted_at DATETIME(6), updated_at DATETIME(6) NOT NULL,
  reclaim_id CHAR(36) UNIQUE,
  legacy_revision CHAR(36), legacy_logs BOOLEAN, legacy_secret_metadata BOOLEAN, legacy_allow_create BOOLEAN,
  FOREIGN KEY(team_id,environment_id) REFERENCES team_delivery_environments(team_id,id),
  UNIQUE KEY uk_namespace_live(name,active_marker), INDEX(team_id,status),
  CHECK(source='legacy' OR (operation_id IS NOT NULL AND environment_id IS NOT NULL AND created_by IS NOT NULL)),
  CHECK(status NOT IN ('active','pending','reclaiming','completed') OR uid IS NOT NULL)
);
-- Never infer a type, cluster or creation receipt from a name or old grant.
-- Preserve all legacy grant fields for offline review, outside the live
-- projection (also read by native resource submission and watch paths).
START TRANSACTION;
INSERT INTO namespace_lifecycle (id,team_id,environment_id,name,uid,source,status,active_marker,created_at,updated_at,
  legacy_revision,legacy_logs,legacy_secret_metadata,legacy_allow_create)
 SELECT UUID(),team_id,environment_id,namespace,uid,'legacy','legacy',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),
  revision,logs,secret_metadata,allow_create FROM namespace_grants;
DELETE g FROM namespace_grants g JOIN namespace_lifecycle l ON l.name=g.namespace AND l.uid=g.uid
  AND l.legacy_revision=g.revision AND l.source='legacy';
COMMIT;
CREATE TABLE environment_plans (
  id CHAR(36) PRIMARY KEY,
  lifecycle_id CHAR(36) NOT NULL REFERENCES namespace_lifecycle(id),
  operation_id CHAR(36) NOT NULL,
  actor_id CHAR(36) NOT NULL,
  version INT NOT NULL,
  name VARCHAR(63) NOT NULL,
  uid CHAR(36) NOT NULL,
  digest CHAR(64) NOT NULL,
  counts TEXT NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  consumed_at DATETIME(6)
);

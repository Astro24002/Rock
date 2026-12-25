-- Only before starting lifecycle writes; never discard ownership evidence.
CREATE TEMPORARY TABLE lifecycle_rollback_guard (n INT CHECK(n=0));
INSERT INTO lifecycle_rollback_guard SELECT COUNT(*) FROM namespace_lifecycle WHERE source='rock';
DROP TEMPORARY TABLE lifecycle_rollback_guard;
ALTER TABLE team_delivery_environments ADD UNIQUE KEY team_id(team_id,name);
INSERT INTO namespace_grants(namespace,uid,team_id,environment_id,revision,logs,secret_metadata,allow_create)
 SELECT name,uid,team_id,environment_id,legacy_revision,legacy_logs,legacy_secret_metadata,legacy_allow_create
 FROM namespace_lifecycle WHERE source='legacy';
DROP TABLE environment_plans;
DROP TABLE namespace_lifecycle;
ALTER TABLE namespace_grants DROP INDEX uk_grant_environment;
ALTER TABLE team_delivery_environments DROP FOREIGN KEY fk_delivery_type,
  DROP INDEX uk_env_active_type, DROP INDEX uk_env_active_name,
  DROP COLUMN type_id, DROP COLUMN status, DROP COLUMN note, DROP COLUMN version,
  DROP COLUMN deleted_at, DROP COLUMN active_marker;

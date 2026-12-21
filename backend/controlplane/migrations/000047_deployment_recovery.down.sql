CREATE TEMPORARY TABLE recovery_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO recovery_guard SELECT COUNT(*) FROM deployments WHERE restore_from IS NOT NULL OR rollback_safety<>'unknown' OR exit_plan<>'';
DROP TEMPORARY TABLE recovery_guard;
ALTER TABLE deployments DROP FOREIGN KEY fk_restore_source, DROP INDEX idx_deployments_feed,
 DROP COLUMN restore_from, DROP COLUMN rollback_safety, DROP COLUMN exit_plan;

CREATE TEMPORARY TABLE runtime_snapshot_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO runtime_snapshot_guard SELECT COUNT(*) FROM runtime_events WHERE snapshot IS NOT NULL;
DROP TEMPORARY TABLE runtime_snapshot_guard;
ALTER TABLE runtime_events DROP COLUMN snapshot;

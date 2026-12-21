CREATE TEMPORARY TABLE observation_rollback_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO observation_rollback_guard SELECT (SELECT COUNT(*) FROM runtime_observations)+(SELECT COUNT(*) FROM runtime_events);
DROP TEMPORARY TABLE observation_rollback_guard;
DROP TABLE runtime_events;
DROP TABLE runtime_observations;

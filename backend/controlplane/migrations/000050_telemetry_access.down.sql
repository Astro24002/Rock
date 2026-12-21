CREATE TEMPORARY TABLE telemetry_log_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO telemetry_log_guard SELECT COUNT(*) FROM telemetry_log_access;
DROP TEMPORARY TABLE telemetry_log_guard;
DROP TABLE telemetry_log_access;

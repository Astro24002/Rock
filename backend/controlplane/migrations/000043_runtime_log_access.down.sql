CREATE TEMPORARY TABLE runtime_log_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO runtime_log_guard SELECT COUNT(*) FROM runtime_log_access;
DROP TEMPORARY TABLE runtime_log_guard;
DROP TABLE runtime_log_access;

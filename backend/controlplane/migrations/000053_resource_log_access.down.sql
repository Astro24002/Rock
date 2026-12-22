CREATE TEMPORARY TABLE resource_log_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO resource_log_guard SELECT COUNT(*) FROM resource_log_access;
DROP TEMPORARY TABLE resource_log_guard;
DROP TABLE resource_log_access;

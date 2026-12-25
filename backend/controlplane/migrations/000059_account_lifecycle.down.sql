CREATE TEMPORARY TABLE account_rollback_guard (n BIGINT CHECK (n = 0));
INSERT INTO account_rollback_guard SELECT COUNT(*) FROM account_events;
DROP TEMPORARY TABLE account_rollback_guard;
DROP TABLE account_events;
DROP TABLE account_admin_guards;
ALTER TABLE browser_sessions DROP INDEX idx_session_activity, DROP COLUMN last_active_at, DROP COLUMN ip, DROP COLUMN device;
ALTER TABLE login_accounts DROP COLUMN locked_until, DROP COLUMN failed_attempts;

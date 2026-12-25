ALTER TABLE login_accounts
 ADD COLUMN failed_attempts INT NOT NULL DEFAULT 0,
 ADD COLUMN locked_until DATETIME(6) NULL;

-- The existing random primary key is already a non-credential device/session ID.
ALTER TABLE browser_sessions
 ADD COLUMN device VARCHAR(100) NOT NULL DEFAULT '',
 ADD COLUMN ip VARCHAR(45) NOT NULL DEFAULT '',
 ADD COLUMN last_active_at DATETIME(6) NULL,
 ADD INDEX idx_session_activity (user_id, last_active_at);
UPDATE browser_sessions SET last_active_at = created_at WHERE last_active_at IS NULL;

CREATE TABLE account_admin_guards (id INT PRIMARY KEY);
INSERT INTO account_admin_guards (id) VALUES (1);

CREATE TABLE account_events (
 id CHAR(36) PRIMARY KEY,
 actor_id CHAR(36) NOT NULL,
 user_id CHAR(36) NOT NULL,
 action VARCHAR(40) NOT NULL,
 result VARCHAR(20) NOT NULL,
 ip VARCHAR(45) NOT NULL,
 device VARCHAR(100) NOT NULL,
 request_id VARCHAR(255) NOT NULL,
 created_at DATETIME(6) NOT NULL,
 key_hash BINARY(32) NULL,
 command_hash BINARY(32) NULL,
 version INT NOT NULL DEFAULT 0,
 UNIQUE KEY uk_account_command (actor_id,key_hash),
 KEY idx_account_events_user (user_id,created_at,id),
 KEY idx_account_events_actor (actor_id,created_at,id),
 KEY idx_account_events_action (action,created_at,id)
);

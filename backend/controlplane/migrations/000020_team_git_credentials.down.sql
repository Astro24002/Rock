CREATE TEMPORARY TABLE team_git_credentials_rollback_guard (n BIGINT NOT NULL CHECK (n = 0));
INSERT INTO team_git_credentials_rollback_guard SELECT COUNT(*) FROM credentials WHERE ownership = 'team';
DROP TABLE team_git_credentials_rollback_guard;
ALTER TABLE credentials DROP CONSTRAINT chk_credentials_ownership;
ALTER TABLE credentials DROP COLUMN ownership;

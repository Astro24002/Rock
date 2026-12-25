-- Never silently reactivate deleted identities or dispatch paused work on downgrade.
CREATE TEMPORARY TABLE team_rollback_guard (n BIGINT CHECK (n = 0));
INSERT INTO team_rollback_guard SELECT COUNT(*) FROM teams WHERE deleted_at IS NOT NULL OR note <> '';
INSERT INTO team_rollback_guard SELECT COUNT(*) FROM team_dispatch_holds;
INSERT INTO team_rollback_guard SELECT COUNT(*) FROM team_changes;
DROP TEMPORARY TABLE team_rollback_guard;
DROP TABLE team_dispatch_holds;
DROP TABLE team_changes;
ALTER TABLE teams DROP CONSTRAINT chk_teams_deleted,
    DROP COLUMN deleted_at, DROP COLUMN note;

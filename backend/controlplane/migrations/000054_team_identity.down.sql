ALTER TABLE teams DROP INDEX uk_platform_team, DROP CONSTRAINT chk_platform_marker, DROP COLUMN platform_marker;
ALTER TABLE users DROP COLUMN default_membership_id;

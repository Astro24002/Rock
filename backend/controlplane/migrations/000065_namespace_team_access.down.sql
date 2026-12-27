-- Fail rather than silently dropping teams when shared grants still exist.
ALTER TABLE namespace_grants
  DROP PRIMARY KEY,
  DROP INDEX uk_grant_uid_team,
  DROP INDEX uk_grant_revision,
  ADD PRIMARY KEY (namespace),
  ADD UNIQUE KEY uid (uid);

-- Preserve every existing grant and its revision. The environment_id
-- uniqueness constraint stays in place; NULL is independent access.
ALTER TABLE namespace_grants
  DROP PRIMARY KEY,
  DROP INDEX uid,
  ADD PRIMARY KEY (namespace, team_id),
  ADD UNIQUE KEY uk_grant_uid_team (uid, team_id),
  ADD UNIQUE KEY uk_grant_revision (revision);

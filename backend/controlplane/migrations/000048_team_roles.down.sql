-- Refuse a lossy downgrade while new role combinations or protection rules exist.
BEGIN NOT ATOMIC
 IF EXISTS (SELECT 1 FROM team_memberships WHERE role NOT IN ('viewer','developer','admin'))
 OR EXISTS (SELECT 1 FROM team_delivery_environments WHERE NOT ((access_level='normal' AND protection<>'production') OR (access_level='approval' AND protection='production'))) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Resolve incompatible team roles or environment access levels before downgrade';
 END IF;
END;
ALTER TABLE team_memberships DROP CONSTRAINT chk_memberships_roles, MODIFY role VARCHAR(20) NOT NULL, ADD CONSTRAINT chk_memberships_role CHECK(role IN ('viewer','developer','admin'));
ALTER TABLE team_delivery_environments DROP COLUMN access_level;
ALTER TABLE approval_policies DROP COLUMN publisher_version, DROP COLUMN reviewer_version;

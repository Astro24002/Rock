ALTER TABLE team_memberships DROP CONSTRAINT chk_memberships_role,
 MODIFY role VARCHAR(40) NOT NULL,
 ADD CONSTRAINT chk_memberships_roles CHECK (role IN ('viewer','admin','developer','release_manager','admin,developer','admin,release_manager','developer,release_manager','admin,developer,release_manager'));
ALTER TABLE team_delivery_environments ADD access_level VARCHAR(16) NOT NULL DEFAULT 'normal' CHECK(access_level IN ('normal','protected','approval'));
UPDATE team_delivery_environments SET access_level='approval' WHERE protection='production';
ALTER TABLE approval_policies ADD publisher_version INT NOT NULL DEFAULT 0, ADD reviewer_version INT NOT NULL DEFAULT 0;

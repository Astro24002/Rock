ALTER TABLE credentials DROP CONSTRAINT chk_credentials_ownership,
 ADD CONSTRAINT chk_credentials_ownership CHECK (ownership IN ('personal','team'));

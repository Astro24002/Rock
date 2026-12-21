ALTER TABLE credentials DROP CONSTRAINT chk_credentials_ownership,
 ADD CONSTRAINT chk_credentials_ownership CHECK (ownership = 'personal' OR (ownership = 'team' AND kind IN ('git_https','argo_token')));

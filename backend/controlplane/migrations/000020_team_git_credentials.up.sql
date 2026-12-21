ALTER TABLE credentials ADD COLUMN ownership VARCHAR(16) NOT NULL DEFAULT 'personal';
ALTER TABLE credentials ADD CONSTRAINT chk_credentials_ownership CHECK (ownership = 'personal' OR (ownership = 'team' AND kind = 'git_https'));

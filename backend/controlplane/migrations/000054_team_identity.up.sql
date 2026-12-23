ALTER TABLE users ADD default_membership_id CHAR(36) NULL;
ALTER TABLE teams ADD platform_marker TINYINT NULL,
    ADD CONSTRAINT chk_platform_marker CHECK (platform_marker IS NULL OR platform_marker = 1),
    ADD UNIQUE KEY uk_platform_team (platform_marker);

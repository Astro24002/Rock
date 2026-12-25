CREATE TABLE platform_settings (
    section VARCHAR(16) PRIMARY KEY,
    version BIGINT UNSIGNED NOT NULL,
    payload TEXT NOT NULL,
    updated_at DATETIME(6) NOT NULL
);

CREATE TABLE platform_setting_changes (
    operation_id CHAR(36) PRIMARY KEY,
    actor_id CHAR(36) NOT NULL,
    section VARCHAR(16) NOT NULL,
    key_hash CHAR(64) NOT NULL,
    body_hash CHAR(64) NOT NULL,
    version BIGINT UNSIGNED NOT NULL,
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_setting_command (actor_id, section, key_hash)
);

CREATE TABLE brand_images (
    kind VARCHAR(8) PRIMARY KEY,
    width INT UNSIGNED NOT NULL,
    height INT UNSIGNED NOT NULL,
    content MEDIUMBLOB NOT NULL
);

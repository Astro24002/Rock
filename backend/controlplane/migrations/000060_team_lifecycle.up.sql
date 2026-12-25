ALTER TABLE teams
    ADD COLUMN note VARCHAR(500) NOT NULL DEFAULT '',
    ADD COLUMN deleted_at DATETIME(6) NULL,
    ADD CONSTRAINT chk_teams_deleted CHECK (deleted_at IS NULL OR status = 'disabled');

CREATE TABLE team_changes (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL REFERENCES teams(id),
    actor_id CHAR(36) NOT NULL REFERENCES users(id),
    request_id VARCHAR(255) NOT NULL,
    key_hash CHAR(64) NOT NULL,
    command_hash CHAR(64) NOT NULL,
    action VARCHAR(24) NOT NULL,
    version INT NOT NULL,
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_team_change_key (actor_id, key_hash),
    UNIQUE KEY uk_team_change_version (team_id, version)
);

CREATE TABLE team_dispatch_holds (
    operation_id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL REFERENCES teams(id),
    INDEX idx_team_dispatch_holds_team (team_id)
);

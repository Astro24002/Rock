CREATE TABLE repository_caches (
    project_id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    config_key CHAR(64) NOT NULL,
    data LONGBLOB NOT NULL,
    synced_at DATETIME(6) NOT NULL,
    attempted_at DATETIME(6) NOT NULL,
    last_error VARCHAR(64) NOT NULL DEFAULT '',
    CONSTRAINT fk_repository_cache_project FOREIGN KEY (project_id) REFERENCES projects(id) ON UPDATE RESTRICT ON DELETE CASCADE,
    CONSTRAINT fk_repository_cache_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    KEY idx_repository_cache_due (attempted_at)
);

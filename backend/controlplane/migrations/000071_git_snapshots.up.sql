-- Only committed rows are visible. The immutable directory is named by id.
CREATE TABLE git_snapshots (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    project_id CHAR(36) NOT NULL,
    repository_hash BINARY(32) NOT NULL,
    branch VARBINARY(255) NOT NULL,
    commit_sha CHAR(40) NOT NULL,
    tree_digest CHAR(71) NOT NULL,
    file_count INT UNSIGNED NOT NULL,
    size BIGINT UNSIGNED NOT NULL,
    archive_hash BINARY(32) NOT NULL,
    manifest_hash BINARY(32) NOT NULL,
    created_by CHAR(36) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_git_snapshots_team FOREIGN KEY (team_id) REFERENCES teams(id),
    CONSTRAINT fk_git_snapshots_project FOREIGN KEY (project_id) REFERENCES projects(id),
    CONSTRAINT fk_git_snapshots_user FOREIGN KEY (created_by) REFERENCES users(id),
    UNIQUE KEY uk_git_snapshot_source (team_id, project_id, repository_hash, branch, commit_sha),
    KEY idx_git_snapshot_recent (team_id, project_id, repository_hash, created_at, id)
);

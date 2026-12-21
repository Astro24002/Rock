ALTER TABLE users
    ADD COLUMN resource_username VARCHAR(32) NULL AFTER display_name;

UPDATE users
SET resource_username = LOWER(REPLACE(id, '-', ''))
WHERE resource_username IS NULL;

ALTER TABLE users
    MODIFY resource_username VARCHAR(32) NOT NULL DEFAULT '',
    ADD UNIQUE KEY uk_users_resource_username (resource_username);

ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'workspace.create', 'workspace.note.update'));

ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created', 'workspace.requested', 'workspace.note_updated'));

ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('team', 'membership', 'project', 'workspace'));

CREATE TABLE workspaces (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    project_id CHAR(36) NOT NULL,
    owner_user_id CHAR(36) NOT NULL,
    name VARCHAR(63) NOT NULL,
    note VARCHAR(500) NOT NULL DEFAULT '',
    source_branch VARCHAR(255) NOT NULL,
    source_commit VARCHAR(64) NOT NULL,
    work_branch VARCHAR(255) NOT NULL,
    image_reference VARCHAR(2048) NOT NULL,
    status VARCHAR(20) NOT NULL,
    active_branch_marker TINYINT GENERATED ALWAYS AS (CASE WHEN status <> 'recycled' THEN 1 ELSE NULL END) STORED,
    version INT NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_workspaces_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_workspaces_project FOREIGN KEY (project_id) REFERENCES projects(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_workspaces_owner FOREIGN KEY (owner_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT chk_workspaces_status CHECK (status IN ('requested', 'provisioning', 'ready', 'paused', 'recycled', 'failed')),
    CONSTRAINT chk_workspaces_version CHECK (version > 0),
    UNIQUE KEY uk_workspaces_name (name),
    UNIQUE KEY uk_workspaces_project_active_branch (project_id, work_branch, active_branch_marker),
    KEY idx_workspaces_team_project_created (team_id, project_id, created_at),
    KEY idx_workspaces_owner_created (owner_user_id, created_at),
    KEY idx_workspaces_status (status)
);

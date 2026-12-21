ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create'));

ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created'));

ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('team', 'membership', 'project'));

CREATE TABLE projects (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    slug VARCHAR(63) NOT NULL,
    name VARCHAR(200) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    repository_url VARCHAR(2048) NOT NULL,
    repository_hash BINARY(32) NOT NULL,
    default_branch VARCHAR(255) NOT NULL,
    status VARCHAR(20) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_projects_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT chk_projects_status CHECK (status = 'active'),
    UNIQUE KEY uk_projects_team_slug (team_id, slug),
    UNIQUE KEY uk_projects_team_repository (team_id, repository_hash),
    KEY idx_projects_team_created (team_id, created_at)
);

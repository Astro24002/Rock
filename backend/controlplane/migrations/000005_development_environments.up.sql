ALTER TABLE operations
    DROP CONSTRAINT chk_operations_type,
    ADD CONSTRAINT chk_operations_type CHECK (type IN ('team.create', 'membership.grant', 'membership.revoke', 'project.create', 'workspace.create', 'workspace.note.update', 'development_environment.create', 'development_environment.version.create'));
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_event_type,
    ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('team.created', 'membership.granted', 'membership.revoked', 'project.created', 'workspace.requested', 'workspace.note_updated', 'development_environment.created', 'development_environment.version_created'));
ALTER TABLE outbox_messages
    DROP CONSTRAINT chk_outbox_aggregate_type,
    ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('team', 'membership', 'project', 'workspace', 'dev_environment', 'dev_env_version'));

CREATE TABLE development_environments (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36),
    owner_user_id CHAR(36),
    scope VARCHAR(20) NOT NULL,
    catalog_key VARCHAR(36) NOT NULL,
    slug VARCHAR(63) NOT NULL,
    name VARCHAR(200) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    created_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_dev_environments_team FOREIGN KEY (team_id) REFERENCES teams(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_dev_environments_owner FOREIGN KEY (owner_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT chk_dev_environments_scope CHECK ((scope = 'platform' AND team_id IS NULL AND owner_user_id IS NULL AND catalog_key = 'platform') OR (scope = 'user' AND team_id IS NOT NULL AND owner_user_id IS NOT NULL AND catalog_key = team_id)),
    UNIQUE KEY uk_dev_environments_catalog_slug (catalog_key, slug),
    KEY idx_dev_environments_team_created (team_id, created_at)
);

CREATE TABLE development_environment_versions (
    id CHAR(36) PRIMARY KEY,
    environment_id CHAR(36) NOT NULL,
    name VARCHAR(64) NOT NULL,
    image_reference VARCHAR(2048) NOT NULL,
    ide_port INT NOT NULL,
    ide_path VARCHAR(1024) NOT NULL,
    healthcheck_path VARCHAR(1024) NOT NULL,
    ssh_port INT NOT NULL,
    run_user VARCHAR(65) NOT NULL,
    startup_command JSON NOT NULL,
    ai_tools JSON NOT NULL,
    created_by_user_id CHAR(36) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_dev_env_versions_environment FOREIGN KEY (environment_id) REFERENCES development_environments(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT fk_dev_env_versions_creator FOREIGN KEY (created_by_user_id) REFERENCES users(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    CONSTRAINT chk_dev_env_versions_ports CHECK (ide_port BETWEEN 1 AND 65535 AND ssh_port BETWEEN 1 AND 65535 AND ide_port <> ssh_port),
    UNIQUE KEY uk_dev_env_versions_name (environment_id, name),
    KEY idx_dev_env_versions_created (environment_id, created_at)
);

ALTER TABLE workspaces
    ADD COLUMN environment_version_id CHAR(36) NULL AFTER image_reference,
    ADD CONSTRAINT fk_workspaces_environment_version FOREIGN KEY (environment_version_id) REFERENCES development_environment_versions(id) ON UPDATE RESTRICT ON DELETE RESTRICT;

CREATE TABLE workspace_access_tickets (
    hash CHAR(64) NOT NULL PRIMARY KEY,
    user_id CHAR(36) NOT NULL,
    team_id CHAR(36) NOT NULL,
    project_id CHAR(36) NOT NULL,
    workspace_id CHAR(36) NOT NULL,
    instance_id CHAR(64) NOT NULL,
    expires_at DATETIME(6) NOT NULL,
    session_expires_at DATETIME(6) NOT NULL,
    INDEX idx_workspace_tickets_expiry (expires_at),
    FOREIGN KEY (user_id) REFERENCES users(id),
    FOREIGN KEY (workspace_id) REFERENCES workspaces(id)
);

CREATE TABLE workspace_access_sessions LIKE workspace_access_tickets;
ALTER TABLE workspace_access_sessions
    ADD CONSTRAINT fk_workspace_sessions_user FOREIGN KEY (user_id) REFERENCES users(id),
    ADD CONSTRAINT fk_workspace_sessions_workspace FOREIGN KEY (workspace_id) REFERENCES workspaces(id);

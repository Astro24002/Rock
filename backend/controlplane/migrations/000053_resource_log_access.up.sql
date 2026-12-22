CREATE TABLE resource_log_access (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL REFERENCES teams(id),
    actor_id CHAR(36) NOT NULL REFERENCES users(id),
    membership_id CHAR(36) NOT NULL REFERENCES team_memberships(id),
    namespace VARCHAR(63) NOT NULL,
    pod_uid CHAR(36) NOT NULL,
    container VARCHAR(63) NOT NULL,
    outcome VARCHAR(16) NOT NULL CHECK (outcome IN ('requested','read','denied')),
    created_at DATETIME(6) NOT NULL,
    KEY idx_resource_log_team_time (team_id,created_at)
);

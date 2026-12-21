CREATE TABLE telemetry_log_access (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    actor_id CHAR(36) NOT NULL REFERENCES users(id),
    membership_id CHAR(36) NOT NULL REFERENCES team_memberships(id),
    window_start DATETIME(6) NOT NULL,
    window_end DATETIME(6) NOT NULL,
    outcome VARCHAR(24) NOT NULL,
    FOREIGN KEY(team_id,binding_id) REFERENCES application_bindings(team_id,id),
    INDEX idx_telemetry_log_team(team_id,window_end)
);

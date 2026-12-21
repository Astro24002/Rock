CREATE TABLE runtime_log_access (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    generation BIGINT NOT NULL,
    actor_id CHAR(36) NOT NULL REFERENCES users(id),
    pod_uid CHAR(36) NOT NULL,
    outcome VARCHAR(16) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    FOREIGN KEY(team_id,binding_id,generation) REFERENCES deployments(team_id,binding_id,generation)
);

CREATE TABLE runtime_observations (
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    generation BIGINT NOT NULL,
    sampled_at DATETIME(6) NOT NULL,
    next_attempt DATETIME(6) NOT NULL,
    failures INT NOT NULL,
    sample JSON NOT NULL,
    PRIMARY KEY(team_id,binding_id,generation),
    FOREIGN KEY(team_id,binding_id,generation) REFERENCES deployments(team_id,binding_id,generation)
);
CREATE TABLE runtime_events (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    generation BIGINT NOT NULL,
    health VARCHAR(24) NOT NULL,
    reason VARCHAR(48) NOT NULL,
    sampled_at DATETIME(6) NOT NULL,
    INDEX idx_runtime_events(team_id,binding_id,id),
    FOREIGN KEY(team_id,binding_id,generation) REFERENCES deployments(team_id,binding_id,generation)
);

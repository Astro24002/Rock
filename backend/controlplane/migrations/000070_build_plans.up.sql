CREATE TABLE project_build_plans (
    id CHAR(36) NOT NULL,
    version INT NOT NULL CHECK (version > 0),
    team_id CHAR(36) NOT NULL,
    project_id CHAR(36) NOT NULL,
    operation_id CHAR(36) NOT NULL UNIQUE,
    name VARCHAR(64) NOT NULL,
    current_name VARCHAR(64) NULL,
    context VARCHAR(512) NOT NULL,
    image VARCHAR(100) NOT NULL,
    grant_id CHAR(36) NOT NULL,
    target VARCHAR(1024) NOT NULL,
    enabled BOOLEAN NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id,version),
    UNIQUE KEY uk_current_plan (project_id,current_name),
    KEY idx_plan_history (team_id,project_id,id,version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

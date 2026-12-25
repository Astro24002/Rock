-- Expirable projections only. Command receipts and lifecycle ledgers remain independent.
CREATE TABLE platform_audit_events (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36),
    actor_id CHAR(36),
    action VARCHAR(160) NOT NULL,
    target_id CHAR(36),
    result VARCHAR(16) NOT NULL CHECK (result IN ('succeeded','failed','denied','pending')),
    request_id CHAR(36) NOT NULL,
    operation_id CHAR(36),
    phase VARCHAR(16) NOT NULL,
    ip VARCHAR(45) NOT NULL,
    http_status INT NOT NULL,
    safe_before TEXT NOT NULL,
    safe_after TEXT NOT NULL,
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_audit_phase (operation_id, phase),
    KEY idx_audit_time (created_at, id),
    KEY idx_audit_team (team_id, created_at, id),
    KEY idx_audit_actor (actor_id, created_at, id),
    KEY idx_audit_action (action, created_at, id)
);
CREATE INDEX idx_audit_runtime ON runtime_log_access (created_at, id);
CREATE INDEX idx_audit_resource ON resource_log_access (created_at, id);
CREATE INDEX idx_audit_telemetry ON telemetry_log_access (window_end, id);
CREATE INDEX idx_audit_changes ON team_changes (created_at, id);
CREATE INDEX idx_audit_environment ON environment_events (created_at, operation_id, phase);
CREATE INDEX idx_audit_accounts ON account_events (created_at, id);

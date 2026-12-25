DROP INDEX idx_audit_accounts ON account_events;
DROP INDEX idx_audit_environment ON environment_events;
DROP INDEX idx_audit_changes ON team_changes;
DROP INDEX idx_audit_telemetry ON telemetry_log_access;
DROP INDEX idx_audit_resource ON resource_log_access;
DROP INDEX idx_audit_runtime ON runtime_log_access;
DROP TABLE platform_audit_events;

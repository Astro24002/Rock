ALTER TABLE deployments
 ADD restore_from CHAR(36) NULL,
 ADD rollback_safety VARCHAR(16) NOT NULL DEFAULT 'unknown' CHECK(rollback_safety IN ('unknown','reversible','irreversible')),
 ADD exit_plan VARCHAR(512) NOT NULL DEFAULT '',
 ADD CONSTRAINT fk_restore_source FOREIGN KEY(team_id,restore_from) REFERENCES deployments(team_id,id),
 ADD INDEX idx_deployments_feed(team_id,created_at,id);

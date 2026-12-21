ALTER TABLE promotion_approvals
  ADD COLUMN consumed_by CHAR(36) NULL,
  ADD UNIQUE KEY uk_approval_consumption (consumed_by),
  ADD CONSTRAINT fk_approval_consumption FOREIGN KEY (team_id,consumed_by) REFERENCES deployments(team_id,id),
  ADD CONSTRAINT chk_approval_consumption CHECK (consumed_by IS NULL OR (status='approved' AND decision_id IS NOT NULL AND decided_by IS NOT NULL AND decided_at IS NOT NULL));

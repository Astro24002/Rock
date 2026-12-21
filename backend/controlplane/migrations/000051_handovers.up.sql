CREATE TABLE discovery_handovers (
  id CHAR(36) PRIMARY KEY,
  team_id CHAR(36) NOT NULL REFERENCES teams(id),
  import_id CHAR(36) NOT NULL,
  uid CHAR(36) NOT NULL,
  plan_hash CHAR(71) NOT NULL UNIQUE,
  images JSON NOT NULL,
  requested_by CHAR(36) NOT NULL REFERENCES users(id),
  requester_membership CHAR(36) NOT NULL,
  requester_version INT NOT NULL,
  requested_at DATETIME(6) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  approved_by CHAR(36) REFERENCES users(id),
  approved_at DATETIME(6),
  key_id VARCHAR(64) NOT NULL,
  ciphertext MEDIUMBLOB NOT NULL,
  UNIQUE KEY uk_team_handover (team_id,id),
  KEY ix_import_plan (team_id,import_id,requested_at),
  CHECK ((approved_by IS NULL AND approved_at IS NULL) OR
    (approved_by IS NOT NULL AND approved_by<>requested_by AND approved_at IS NOT NULL AND approved_at<expires_at))
);

ALTER TABLE discovery_receipts ADD handover_id CHAR(36),
  ADD CONSTRAINT fk_receipt_handover FOREIGN KEY (handover_id) REFERENCES discovery_handovers(id),
  MODIFY action VARCHAR(8) NOT NULL CHECK (action IN ('import','remove','handover','approve'));

-- One physical resource key for both Direct and imported workloads.
ALTER TABLE binding_claims MODIFY name VARCHAR(253) NOT NULL,
  MODIFY binding_id CHAR(36) NULL, MODIFY component_id CHAR(36) NULL,
  ADD handover_id CHAR(36) NULL UNIQUE,
  ADD CONSTRAINT fk_handover FOREIGN KEY (team_id,handover_id) REFERENCES discovery_handovers(team_id,id),
  ADD CONSTRAINT chk_writer CHECK (
    (handover_id IS NULL AND binding_id IS NOT NULL AND component_id IS NOT NULL AND CHAR_LENGTH(name)<=63) OR
    (handover_id IS NOT NULL AND binding_id IS NULL AND component_id IS NULL AND kind='Deployment'));

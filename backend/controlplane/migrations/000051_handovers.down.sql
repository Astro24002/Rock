CREATE TEMPORARY TABLE handover_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO handover_guard SELECT COUNT(*) FROM discovery_handovers;
DROP TEMPORARY TABLE handover_guard;
ALTER TABLE binding_claims DROP FOREIGN KEY fk_handover, DROP CONSTRAINT chk_writer,
  DROP COLUMN handover_id, MODIFY name VARCHAR(63) NOT NULL,
  MODIFY binding_id CHAR(36) NOT NULL, MODIFY component_id CHAR(36) NOT NULL;
ALTER TABLE discovery_receipts DROP FOREIGN KEY fk_receipt_handover, DROP COLUMN handover_id,
  MODIFY action VARCHAR(8) NOT NULL CHECK (action IN ('import','remove'));
DROP TABLE discovery_handovers;

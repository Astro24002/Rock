CREATE TEMPORARY TABLE approval_consumption_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO approval_consumption_guard SELECT COUNT(*) FROM promotion_approvals WHERE consumed_by IS NOT NULL;
DROP TEMPORARY TABLE approval_consumption_guard;
ALTER TABLE promotion_approvals DROP FOREIGN KEY fk_approval_consumption,
  DROP CONSTRAINT chk_approval_consumption, DROP INDEX uk_approval_consumption, DROP COLUMN consumed_by;

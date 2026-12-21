BEGIN NOT ATOMIC
 IF EXISTS (SELECT 1 FROM discovery_imports) OR EXISTS (SELECT 1 FROM discovery_receipts) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Back up and resolve discovery imports and receipts before downgrade';
 END IF;
END;
DROP TABLE discovery_receipts;
DROP TABLE discovery_imports;
ALTER TABLE team_deployment_targets DROP INDEX uk_discovery_target;

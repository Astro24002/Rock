CREATE TEMPORARY TABLE joint_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO joint_guard SELECT COUNT(*) FROM operations WHERE type='deployment.verify';
INSERT INTO joint_guard SELECT COUNT(*) FROM verifications WHERE deployment_id IS NOT NULL;
DROP TEMPORARY TABLE joint_guard;
ALTER TABLE verifications
 DROP CONSTRAINT chk_verify_subject,
 DROP FOREIGN KEY fk_verify_deployment,
 DROP INDEX idx_verify_deployment,
 DROP COLUMN subject, DROP COLUMN plan_hash, DROP COLUMN deployment_id,
 MODIFY project_id CHAR(36) NOT NULL,
 MODIFY origin_id CHAR(36) NOT NULL;
ALTER TABLE deployments DROP INDEX uk_deployment_team;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));

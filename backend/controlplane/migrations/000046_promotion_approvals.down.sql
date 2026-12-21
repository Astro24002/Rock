CREATE TEMPORARY TABLE approval_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO approval_guard SELECT COUNT(*) FROM operations WHERE type='promotion.approval';
DROP TEMPORARY TABLE approval_guard;
DROP TABLE promotion_approvals;
DROP TABLE approval_policies;
ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment.verify','deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));

ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment.verify','deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));

ALTER TABLE deployments ADD UNIQUE KEY uk_deployment_team(team_id,id);
ALTER TABLE verifications
 MODIFY project_id CHAR(36) NULL,
 MODIFY origin_id CHAR(36) NULL,
 ADD deployment_id CHAR(36) NULL,
 ADD plan_hash CHAR(71) NULL,
 ADD subject TEXT NULL,
 ADD INDEX idx_verify_deployment(team_id,deployment_id,created_at,id),
 ADD CONSTRAINT fk_verify_deployment FOREIGN KEY(team_id,deployment_id) REFERENCES deployments(team_id,id),
 ADD CONSTRAINT chk_verify_subject CHECK (
   (deployment_id IS NULL AND plan_hash IS NULL AND subject IS NULL AND origin_id IS NOT NULL AND project_id IS NOT NULL AND image <> '')
   OR
   (deployment_id IS NOT NULL AND plan_hash IS NOT NULL AND subject IS NOT NULL AND JSON_VALID(subject) AND origin_id IS NULL AND project_id IS NULL AND image = '')
 );

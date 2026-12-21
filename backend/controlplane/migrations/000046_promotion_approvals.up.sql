ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('promotion.approval','deployment.verify','deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));

CREATE TABLE approval_policies (
  team_id CHAR(36) NOT NULL,
  environment_id CHAR(36) NOT NULL,
  version INT NOT NULL CHECK(version > 0),
  operation_id CHAR(36) NOT NULL UNIQUE REFERENCES operations(id),
  publisher CHAR(36) NOT NULL,
  reviewer CHAR(36) NOT NULL,
  publisher_membership CHAR(36) NOT NULL,
  reviewer_membership CHAR(36) NOT NULL,
  PRIMARY KEY(team_id,environment_id,version),
  CHECK(publisher <> reviewer OR publisher='00000000-0000-0000-0000-000000000000')
);
CREATE TABLE promotion_approvals (
  id CHAR(36) PRIMARY KEY REFERENCES operations(id),
  team_id CHAR(36) NOT NULL,
  deployment_id CHAR(36) NOT NULL,
  environment_id CHAR(36) NOT NULL,
  policy_version INT NOT NULL,
  plan_hash CHAR(71) NOT NULL,
  snapshot JSON NOT NULL,
  requested_by CHAR(36) NOT NULL REFERENCES users(id),
  reason VARCHAR(256) NOT NULL,
  recovery VARCHAR(512) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  status VARCHAR(16) NOT NULL CHECK(status IN ('pending','approved','rejected','superseded')),
  decided_by CHAR(36) NULL REFERENCES users(id),
  decision_id CHAR(36) NULL UNIQUE REFERENCES operations(id),
  decided_at DATETIME(6) NULL,
  comment VARCHAR(256) NOT NULL,
  CHECK(decided_by IS NULL OR decided_by <> requested_by),
  FOREIGN KEY(team_id,deployment_id) REFERENCES deployments(team_id,id),
  FOREIGN KEY(team_id,environment_id,policy_version) REFERENCES approval_policies(team_id,environment_id,version),
  INDEX idx_approval_source(team_id,deployment_id,created_at,id),
  INDEX idx_approval_pending(team_id,status,expires_at)
);

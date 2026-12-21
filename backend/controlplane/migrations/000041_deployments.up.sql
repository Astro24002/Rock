ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('deployment.requested','artifact.discovered','system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_aggregate_type,
 ADD CONSTRAINT chk_outbox_aggregate_type CHECK (aggregate_type IN ('deployment','system_config','project_ci','deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version'));
ALTER TABLE releases ADD UNIQUE KEY uk_release_team(team_id,id);
CREATE TABLE deployments (
  id CHAR(36) PRIMARY KEY REFERENCES operations(id),
  team_id CHAR(36) NOT NULL,
  binding_id CHAR(36) NOT NULL,
  generation BIGINT NOT NULL CHECK(generation>0),
  config_version INT NOT NULL,
  release_id CHAR(36) NOT NULL,
  actor_id CHAR(36) NOT NULL REFERENCES users(id),
  membership_id CHAR(36) NOT NULL REFERENCES team_memberships(id),
  plan_hash CHAR(71) NOT NULL,
  snapshot JSON NOT NULL,
  reason VARCHAR(256) NOT NULL,
  status VARCHAR(24) NOT NULL CHECK(status IN ('queued','applying','observing','uncertain','succeeded','failed')),
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_generation(team_id,binding_id,generation),
  FOREIGN KEY(team_id,release_id) REFERENCES releases(team_id,id),
  FOREIGN KEY(team_id,binding_id,config_version) REFERENCES environment_config_versions(team_id,binding_id,version)
);
CREATE TABLE deployment_events (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  deployment_id CHAR(36) NOT NULL REFERENCES deployments(id),
  status VARCHAR(24) NOT NULL,
  component VARCHAR(63) NOT NULL,
  kind VARCHAR(20) NOT NULL,
  code VARCHAR(64) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  INDEX idx_deployment_events(deployment_id,id)
);

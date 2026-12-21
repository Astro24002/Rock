ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE team_delivery_environments ADD protection VARCHAR(16) NOT NULL DEFAULT 'unknown' CHECK(protection IN ('unknown','development','test','staging','production'));
ALTER TABLE team_deployment_targets ADD UNIQUE KEY uk_target_environment (team_id,environment_id,id);
CREATE TABLE application_bindings (
    id CHAR(36) PRIMARY KEY REFERENCES operations(id),
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    environment_id CHAR(36) NOT NULL,
    target_id CHAR(36) NOT NULL,
    cluster_uid CHAR(36) NOT NULL,
    namespace_uid CHAR(36) NOT NULL,
    namespace VARCHAR(63) NOT NULL,
    mode VARCHAR(16) NOT NULL CHECK(mode='direct'),
    version INT NOT NULL,
    generation BIGINT NOT NULL DEFAULT 0,
    UNIQUE KEY uk_binding (team_id,application_id,environment_id),
    UNIQUE KEY uk_team_binding (team_id,id),
    FOREIGN KEY (team_id,application_id) REFERENCES applications(team_id,id),
    FOREIGN KEY (team_id,environment_id,target_id) REFERENCES team_deployment_targets(team_id,environment_id,id)
);
CREATE TABLE environment_config_versions (
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    version INT NOT NULL,
    operation_id CHAR(36) NOT NULL UNIQUE REFERENCES operations(id),
    target_version INT NOT NULL,
    app_version INT NOT NULL,
    replicas INT NOT NULL CHECK(replicas BETWEEN 1 AND 100),
    cpu_milli INT NOT NULL,
    memory_mi INT NOT NULL,
    content_hash CHAR(71) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY(team_id,binding_id,version),
    FOREIGN KEY (team_id,binding_id) REFERENCES application_bindings(team_id,id)
);
CREATE TABLE binding_claims (
    cluster_uid CHAR(36) NOT NULL,
    namespace VARCHAR(63) NOT NULL,
    kind VARCHAR(32) NOT NULL,
    name VARCHAR(63) NOT NULL,
    team_id CHAR(36) NOT NULL,
    binding_id CHAR(36) NOT NULL,
    component_id CHAR(36) NOT NULL,
    PRIMARY KEY(cluster_uid,namespace,kind,name),
    FOREIGN KEY (team_id,binding_id) REFERENCES application_bindings(team_id,id)
);

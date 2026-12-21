ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
ALTER TABLE verifications ADD UNIQUE KEY uk_verify_origin (team_id,origin_id,id);
CREATE TABLE releases (
    id CHAR(36) PRIMARY KEY REFERENCES operations(id),
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    application_version INT NOT NULL,
    revision INT NOT NULL CHECK(revision>0),
    baseline INT NOT NULL CHECK(baseline=revision-1),
    content_hash CHAR(71) NOT NULL,
    created_by CHAR(36) NOT NULL REFERENCES users(id),
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_revision (team_id,application_id,revision),
    UNIQUE KEY uk_release_version (team_id,application_id,application_version,id),
    FOREIGN KEY (team_id,application_id,application_version) REFERENCES application_versions(team_id,application_id,version)
);
CREATE TABLE release_components (
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    application_version INT NOT NULL,
    release_id CHAR(36) NOT NULL,
    component_id CHAR(36) NOT NULL,
    origin_id CHAR(36) NOT NULL,
    verification_id CHAR(36) NOT NULL,
    image VARCHAR(512) NOT NULL,
    PRIMARY KEY (team_id,release_id,component_id),
    FOREIGN KEY (team_id,application_id,application_version,release_id) REFERENCES releases(team_id,application_id,application_version,id),
    FOREIGN KEY (team_id,application_id,application_version,component_id) REFERENCES components(team_id,application_id,version,id),
    FOREIGN KEY (team_id,origin_id,verification_id) REFERENCES verifications(team_id,origin_id,id)
);

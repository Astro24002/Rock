ALTER TABLE operations DROP CONSTRAINT chk_operations_type,
 ADD CONSTRAINT chk_operations_type CHECK (type IN ('application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','project.repository_credential.update','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create'));
CREATE TABLE applications (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL REFERENCES teams(id),
    slug VARCHAR(63) NOT NULL,
    name VARCHAR(128) NOT NULL,
    version INT NOT NULL CHECK(version>0),
    archived BOOLEAN NOT NULL,
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_app_team (team_id,id),
    UNIQUE KEY uk_app_slug (team_id,slug),
    KEY idx_app_created (team_id,created_at,id)
);
CREATE TABLE application_versions (
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    version INT NOT NULL,
    name VARCHAR(128) NOT NULL,
    archived BOOLEAN NOT NULL,
    operation_id CHAR(36) NOT NULL UNIQUE REFERENCES operations(id),
    PRIMARY KEY (team_id,application_id,version),
    FOREIGN KEY (team_id,application_id) REFERENCES applications(team_id,id)
);
CREATE TABLE components (
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    version INT NOT NULL,
    id CHAR(36) NOT NULL,
    component_key VARCHAR(63) NOT NULL,
    project_id CHAR(36) NOT NULL,
    template_version INT NOT NULL CHECK(template_version>0),
    port INT NOT NULL CHECK(port BETWEEN 1 AND 65535),
    PRIMARY KEY (team_id,application_id,version,id),
    UNIQUE KEY uk_component_key (team_id,application_id,version,component_key),
    FOREIGN KEY (team_id,application_id,version) REFERENCES application_versions(team_id,application_id,version),
    FOREIGN KEY (team_id,project_id) REFERENCES projects(team_id,id)
);
CREATE TABLE component_dependencies (
    team_id CHAR(36) NOT NULL,
    application_id CHAR(36) NOT NULL,
    version INT NOT NULL,
    component_id CHAR(36) NOT NULL,
    depends_on CHAR(36) NOT NULL,
    PRIMARY KEY (team_id,application_id,version,component_id,depends_on),
    FOREIGN KEY (team_id,application_id,version,component_id) REFERENCES components(team_id,application_id,version,id),
    FOREIGN KEY (team_id,application_id,version,depends_on) REFERENCES components(team_id,application_id,version,id),
    CHECK(component_id<>depends_on)
);

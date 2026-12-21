ALTER TABLE project_ci_runs ADD UNIQUE KEY uk_ci_run_origin (id, team_id, project_id);
ALTER TABLE projects ADD UNIQUE KEY uk_artifact_project (team_id, id);
CREATE TABLE artifacts (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL REFERENCES teams(id),
    registry_host VARCHAR(253) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    repository VARCHAR(255) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    digest CHAR(71) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (digest REGEXP '^sha256:[0-9a-f]{64}$'),
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_artifact_identity (team_id, registry_host, repository, digest),
    UNIQUE KEY uk_artifact_team (team_id, id),
    KEY idx_artifact_created (team_id, created_at, id)
);
ALTER TABLE outbox_messages DROP CONSTRAINT chk_outbox_event_type,
 ADD CONSTRAINT chk_outbox_event_type CHECK (event_type IN ('artifact.discovered','system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','project.repository_credential_updated','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created'));
CREATE TABLE artifact_origins (
    id CHAR(36) PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    artifact_id CHAR(36) NOT NULL,
    project_id CHAR(36) NOT NULL,
    run_id CHAR(36) NOT NULL,
    output_name VARCHAR(64) NOT NULL,
    commit_sha CHAR(40) NOT NULL,
    branch VARCHAR(255) NOT NULL,
    workflow_template VARCHAR(128) NOT NULL,
    definition_version INT NOT NULL CHECK (definition_version > 0),
    registry_key VARCHAR(63) NOT NULL,
    registry_version INT NOT NULL CHECK (registry_version > 0),
    registry_namespace VARCHAR(253) NOT NULL,
    image_reference VARCHAR(2048) NOT NULL,
    availability VARCHAR(16) NOT NULL CHECK (availability IN ('pending','available','rejected','unavailable')),
    reason VARCHAR(64) NOT NULL DEFAULT '',
    checked_at DATETIME(6),
    created_at DATETIME(6) NOT NULL,
    UNIQUE KEY uk_origin_run (team_id, run_id, output_name),
    UNIQUE KEY uk_origin_team (team_id, id),
    KEY idx_origin_artifact (team_id, artifact_id, created_at, id),
    KEY idx_origin_project (team_id, project_id, created_at, id),
    FOREIGN KEY (team_id, artifact_id) REFERENCES artifacts(team_id, id),
    FOREIGN KEY (team_id, project_id) REFERENCES projects(team_id, id),
    FOREIGN KEY (run_id, team_id, project_id) REFERENCES project_ci_runs(id, team_id, project_id)
);

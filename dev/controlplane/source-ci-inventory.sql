-- Read-only R5 inventory. Output only totals, never Git URLs, YAML or credentials.
START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY;
SELECT version, dirty FROM schema_migrations;
SELECT
    (SELECT COUNT(*) FROM projects) AS git_projects,
    (SELECT COUNT(*) FROM projects WHERE repository_credential_id IS NOT NULL) AS credential_links,
    (SELECT COUNT(*) FROM team_workflow_definitions) AS legacy_definitions,
    (SELECT COUNT(*) FROM project_ci_configs) AS legacy_configs,
    (SELECT COUNT(*) FROM team_registries) AS team_registries,
    (SELECT COUNT(*) FROM platform_registries) AS platform_registries,
    (SELECT COUNT(*) FROM project_ci_runs) AS legacy_runs,
    (SELECT COUNT(*) FROM artifact_origins) AS legacy_origins;
SELECT
    (SELECT COUNT(*) FROM project_ci_runs WHERE status IN ('pending','running')) AS active_builds,
    (SELECT COUNT(*) FROM verifications WHERE status IN ('pending','running')) AS active_verifications,
    (SELECT COUNT(*) FROM project_ci_runs r LEFT JOIN projects p
       ON p.team_id=r.team_id AND p.id=r.project_id WHERE p.id IS NULL) AS unmatched_projects,
    (SELECT COUNT(*) FROM artifact_origins o JOIN project_ci_runs r ON r.id=o.run_id
       WHERE o.commit_sha<>r.commit_sha OR o.branch<>r.branch) AS inconsistent_origins;
COMMIT;

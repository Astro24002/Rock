CREATE TABLE platform_registries (
  registry_key VARCHAR(63) NOT NULL PRIMARY KEY,
  display_name VARCHAR(128) NOT NULL,
  endpoint VARCHAR(253) NOT NULL UNIQUE,
  username VARCHAR(128) NOT NULL DEFAULT '',
  version INT NOT NULL DEFAULT 1,
  key_id VARCHAR(64) NOT NULL DEFAULT '',
  ciphertext BLOB NULL,
  health_status VARCHAR(16) NOT NULL DEFAULT 'unknown',
  health_code VARCHAR(64) NOT NULL DEFAULT '',
  checked_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL
);

CREATE TABLE platform_registry_grants (
  id CHAR(36) NOT NULL PRIMARY KEY,
  registry_key VARCHAR(63) NOT NULL,
  team_id CHAR(36) NOT NULL,
  namespace VARCHAR(200) NOT NULL,
  writable BOOLEAN NOT NULL DEFAULT FALSE,
  version INT NOT NULL DEFAULT 1,
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_platform_registry_namespace_team (registry_key, namespace, team_id),
  KEY ix_platform_registry_grants_team (team_id, registry_key)
);

CREATE TABLE platform_image_copies (
  id CHAR(36) NOT NULL PRIMARY KEY,
  team_id CHAR(36) NOT NULL,
  actor_id CHAR(36) NOT NULL,
  request_key_hash CHAR(64) NOT NULL,
  retry_of CHAR(36) NOT NULL DEFAULT '',
  source_grant_id CHAR(36) NOT NULL,
  target_grant_id CHAR(36) NOT NULL,
  source_version INT NOT NULL,
  target_version INT NOT NULL,
  allow_overwrite BOOLEAN NOT NULL DEFAULT FALSE,
  previous_digest VARCHAR(80) NOT NULL DEFAULT '',
  active_target CHAR(64) NULL UNIQUE,
  lease_until DATETIME(6) NULL,
  source_registry_key VARCHAR(63) NOT NULL,
  source_image VARCHAR(512) NOT NULL,
  source_digest VARCHAR(80) NOT NULL DEFAULT '',
  target_registry_key VARCHAR(63) NOT NULL,
  target_image VARCHAR(512) NOT NULL,
  status VARCHAR(16) NOT NULL,
  digest VARCHAR(80) NOT NULL DEFAULT '',
  size_bytes BIGINT NOT NULL DEFAULT 0,
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL,
  started_at DATETIME(6) NULL,
  finished_at DATETIME(6) NULL,
  KEY ix_platform_image_copies_team_created (team_id, created_at),
  KEY ix_platform_image_copies_queue (status, created_at),
  UNIQUE KEY uk_platform_image_copy_request (team_id, request_key_hash)
);

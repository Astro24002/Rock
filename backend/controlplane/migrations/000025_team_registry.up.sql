CREATE TABLE team_registries (
 team_id CHAR(36) PRIMARY KEY REFERENCES teams(id),
 endpoint VARCHAR(255) NOT NULL,
 namespace VARCHAR(200) NOT NULL,
 username VARCHAR(200) NOT NULL,
 key_id VARCHAR(64) NOT NULL,
 ciphertext BLOB,
 version INT NOT NULL
);

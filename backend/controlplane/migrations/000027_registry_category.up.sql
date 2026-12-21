ALTER TABLE team_registries ADD COLUMN category ENUM('image','other') NOT NULL DEFAULT 'image';

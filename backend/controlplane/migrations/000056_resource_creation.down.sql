CREATE TEMPORARY TABLE resource_submission_guard (n BIGINT NOT NULL CHECK(n=0));
INSERT INTO resource_submission_guard SELECT COUNT(*) FROM resource_submissions;
DROP TEMPORARY TABLE resource_submission_guard;
DROP TABLE resource_submissions;
ALTER TABLE namespace_grants DROP COLUMN allow_create;

CREATE TABLE project_year_sequences (
    year_key INT PRIMARY KEY,
    last_number INT NOT NULL CHECK (last_number BETWEEN 0 AND 999)
);
INSERT INTO project_year_sequences(year_key, last_number)
SELECT YEAR(created_at), COUNT(*) FROM projects GROUP BY YEAR(created_at);

ALTER TABLE projects ADD COLUMN project_number CHAR(6) NULL;
UPDATE projects p JOIN (
    SELECT id, DATE_FORMAT(created_at,'%y') AS yy,
           ROW_NUMBER() OVER (PARTITION BY YEAR(created_at) ORDER BY created_at,id) AS seq
    FROM projects
) n ON n.id=p.id
SET p.project_number=CONCAT('R',n.yy,LPAD(n.seq,3,'0'));
ALTER TABLE projects MODIFY project_number CHAR(6) NOT NULL,
    ADD UNIQUE KEY uk_project_number(project_number);

CREATE TABLE team_project_quotas (
    team_id CHAR(36) PRIMARY KEY,
    total_limit INT UNSIGNED NOT NULL,
    daily_limit INT UNSIGNED NOT NULL,
    monthly_limit INT UNSIGNED NOT NULL,
    FOREIGN KEY (team_id) REFERENCES teams(id)
);

ALTER TABLE jobs ADD COLUMN priority INTEGER NOT NULL DEFAULT 0 CHECK (priority BETWEEN 0 AND 100);
CREATE INDEX jobs_scoped_ready ON jobs(project_id,job_type,state,next_attempt_at,job_id);

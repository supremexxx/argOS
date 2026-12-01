ALTER TABLE metric_rollups ADD COLUMN minimum DOUBLE PRECISION;
ALTER TABLE metric_rollups ADD COLUMN maximum DOUBLE PRECISION;
CREATE INDEX metric_samples_age ON metric_samples(project_id,observed_at);
CREATE INDEX metric_rollups_age ON metric_rollups(project_id,window_us,window_start);

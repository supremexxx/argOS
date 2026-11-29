ALTER TABLE logs ADD COLUMN reported_trace_id TEXT CHECK (reported_trace_id IS NULL OR (reported_trace_id ~ '^[0-9a-f]{32}$' AND reported_trace_id<>'00000000000000000000000000000000'));
UPDATE logs SET reported_trace_id=(SELECT p.body::jsonb->>'trace_id' FROM event_payloads p WHERE p.project_id=logs.project_id AND p.event_id=logs.log_id AND jsonb_typeof(p.body::jsonb->'trace_id')='string' AND p.body::jsonb->>'trace_id' ~ '^[0-9a-f]{32}$' AND p.body::jsonb->>'trace_id'<>'00000000000000000000000000000000') WHERE EXISTS (SELECT 1 FROM events e WHERE e.project_id=logs.project_id AND e.event_id=logs.log_id AND e.event_type='log.entry');
UPDATE logs SET trace_id=reported_trace_id WHERE trace_id IS NULL AND reported_trace_id IS NOT NULL AND EXISTS (SELECT 1 FROM traces t WHERE t.project_id=logs.project_id AND t.trace_id=logs.reported_trace_id);
CREATE INDEX logs_reported_trace ON logs(project_id,reported_trace_id) WHERE trace_id IS NULL AND reported_trace_id IS NOT NULL;
CREATE FUNCTION resolve_log_traces() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE logs SET trace_id=NEW.trace_id WHERE project_id=NEW.project_id AND trace_id IS NULL AND reported_trace_id=NEW.trace_id;
 RETURN NEW;
END;
$$;
CREATE TRIGGER resolve_log_traces AFTER INSERT ON traces FOR EACH ROW EXECUTE FUNCTION resolve_log_traces();

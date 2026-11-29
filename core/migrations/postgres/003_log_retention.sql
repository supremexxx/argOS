CREATE FUNCTION delete_event_log() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM logs WHERE project_id=OLD.project_id AND log_id=OLD.event_id;
  RETURN OLD;
END;
$$;
CREATE TRIGGER delete_event_log AFTER DELETE ON events FOR EACH ROW WHEN (OLD.event_type='log.entry') EXECUTE FUNCTION delete_event_log();

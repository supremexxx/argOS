CREATE TRIGGER delete_event_log AFTER DELETE ON events WHEN OLD.event_type='log.entry' BEGIN
  DELETE FROM logs WHERE project_id=OLD.project_id AND log_id=OLD.event_id;
END;

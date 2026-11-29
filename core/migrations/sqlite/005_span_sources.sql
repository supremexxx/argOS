CREATE TABLE span_sources (
 project_id TEXT NOT NULL,
 event_id TEXT NOT NULL,
 trace_id TEXT NOT NULL,
 span_id TEXT NOT NULL,
 PRIMARY KEY(project_id,event_id),
 UNIQUE(project_id,trace_id,span_id),
 FOREIGN KEY(project_id,event_id) REFERENCES events(project_id,event_id) ON DELETE CASCADE,
 FOREIGN KEY(project_id,trace_id,span_id) REFERENCES spans(project_id,trace_id,span_id) ON DELETE RESTRICT
) STRICT;
CREATE INDEX span_sources_identity ON span_sources(project_id,trace_id,span_id);
CREATE TRIGGER remove_expired_span AFTER DELETE ON span_sources WHEN NOT EXISTS (SELECT 1 FROM span_sources WHERE project_id=OLD.project_id AND trace_id=OLD.trace_id AND span_id=OLD.span_id) BEGIN
 UPDATE spans SET parent_span_id=NULL WHERE project_id=OLD.project_id AND trace_id=OLD.trace_id AND parent_span_id=OLD.span_id;
 DELETE FROM spans WHERE project_id=OLD.project_id AND trace_id=OLD.trace_id AND span_id=OLD.span_id;
END;

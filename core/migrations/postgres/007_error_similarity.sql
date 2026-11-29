CREATE INDEX error_payload_type ON event_payloads(project_id,((body::jsonb #>> '{payload,type}')));

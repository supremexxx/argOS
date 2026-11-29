CREATE INDEX error_payload_type ON event_payloads(project_id,json_extract(body,'$.payload.type'));

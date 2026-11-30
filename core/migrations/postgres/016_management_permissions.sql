ALTER TABLE token_permissions DROP CONSTRAINT token_permissions_permission_check;
ALTER TABLE token_permissions ADD CONSTRAINT token_permissions_permission_check CHECK (permission IN ('events.read','issues.read','jobs.cancel','jobs.replay','issues.triage','events.export'));

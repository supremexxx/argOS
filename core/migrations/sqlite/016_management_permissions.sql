ALTER TABLE token_permissions RENAME TO token_permissions_old;
CREATE TABLE token_permissions (
 org_id TEXT NOT NULL,
 credential_id TEXT NOT NULL,
 permission TEXT NOT NULL CHECK (permission IN ('events.read','issues.read','jobs.cancel','jobs.replay','issues.triage','events.export')),
 PRIMARY KEY(org_id,credential_id,permission),
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE
) STRICT;
INSERT INTO token_permissions SELECT org_id,credential_id,permission FROM token_permissions_old;
DROP TABLE token_permissions_old;

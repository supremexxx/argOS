CREATE TABLE token_permissions (
 org_id TEXT NOT NULL,
 credential_id TEXT NOT NULL,
 permission TEXT NOT NULL CHECK (permission IN ('events.read','issues.read')),
 PRIMARY KEY(org_id,credential_id,permission),
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE
) STRICT;

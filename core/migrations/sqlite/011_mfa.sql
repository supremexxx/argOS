CREATE TABLE mfa_totp (
 org_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 encrypted_secret BLOB NOT NULL,
 last_step INTEGER NOT NULL DEFAULT -1,
 failures INTEGER NOT NULL DEFAULT 0 CHECK (failures BETWEEN 0 AND 5),
 blocked_until INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(org_id,user_id),
 FOREIGN KEY(org_id,user_id) REFERENCES memberships(org_id,user_id) ON DELETE RESTRICT
) STRICT;
CREATE TABLE mfa_evidence (
 org_id TEXT NOT NULL,
 credential_id TEXT NOT NULL,
 verified_until INTEGER NOT NULL,
 PRIMARY KEY(org_id,credential_id),
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE
) STRICT;

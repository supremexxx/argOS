CREATE TABLE mfa_totp (
 org_id UUID NOT NULL,
 user_id UUID NOT NULL,
 encrypted_secret BYTEA NOT NULL,
 last_step BIGINT NOT NULL DEFAULT -1,
 failures INTEGER NOT NULL DEFAULT 0 CHECK (failures BETWEEN 0 AND 5),
 blocked_until BIGINT NOT NULL DEFAULT 0,
 PRIMARY KEY(org_id,user_id),
 FOREIGN KEY(org_id,user_id) REFERENCES memberships(org_id,user_id) ON DELETE RESTRICT
);
CREATE TABLE mfa_evidence (
 org_id UUID NOT NULL,
 credential_id UUID NOT NULL,
 verified_until BIGINT NOT NULL,
 PRIMARY KEY(org_id,credential_id),
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE
);

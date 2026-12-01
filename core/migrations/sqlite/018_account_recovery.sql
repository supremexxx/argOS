CREATE TABLE mfa_recovery_codes (
 org_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 used_at INTEGER,
 PRIMARY KEY(org_id,user_id,digest),
 FOREIGN KEY(org_id,user_id) REFERENCES mfa_totp(org_id,user_id) ON DELETE CASCADE
) STRICT;
CREATE TABLE passkeys (
 org_id TEXT NOT NULL,
 passkey_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 handle BLOB NOT NULL CHECK(length(handle) BETWEEN 1 AND 1023),
 record TEXT NOT NULL CHECK(json_valid(record)),
 label TEXT NOT NULL CHECK(length(CAST(label AS BLOB)) BETWEEN 1 AND 256),
 second_factor INTEGER NOT NULL CHECK(second_factor IN (0,1)),
 created_at INTEGER NOT NULL,
 used_at INTEGER,
 revoked_at INTEGER,
 PRIMARY KEY(org_id,passkey_id),
 UNIQUE(handle),
 FOREIGN KEY(org_id,user_id) REFERENCES memberships(org_id,user_id) ON DELETE RESTRICT
) STRICT;
CREATE TABLE passkey_ceremonies (
 digest BLOB PRIMARY KEY CHECK(length(digest)=32),
 kind TEXT NOT NULL CHECK(kind IN ('register','sign_in')),
 org_id TEXT,
 credential_id TEXT,
 second_factor INTEGER NOT NULL DEFAULT 0 CHECK(second_factor IN (0,1)),
 state TEXT NOT NULL CHECK(json_valid(state)),
 expires_at INTEGER NOT NULL,
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE,
 CHECK((kind='register')=(org_id IS NOT NULL AND credential_id IS NOT NULL))
) STRICT;
CREATE INDEX passkey_ceremonies_expiry ON passkey_ceremonies(expires_at);
CREATE TABLE bootstrap_tokens (
 digest BLOB PRIMARY KEY CHECK(length(digest)=32),
 expires_at INTEGER NOT NULL,
 used_at INTEGER
) STRICT;

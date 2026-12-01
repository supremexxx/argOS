CREATE TABLE mfa_recovery_codes (
 org_id UUID NOT NULL,
 user_id UUID NOT NULL,
 digest BYTEA NOT NULL CHECK(length(digest)=32),
 used_at BIGINT,
 PRIMARY KEY(org_id,user_id,digest),
 FOREIGN KEY(org_id,user_id) REFERENCES mfa_totp(org_id,user_id) ON DELETE CASCADE
);
CREATE TABLE passkeys (
 org_id UUID NOT NULL,
 passkey_id UUID NOT NULL,
 user_id UUID NOT NULL,
 handle BYTEA NOT NULL CHECK(length(handle) BETWEEN 1 AND 1023),
 record TEXT NOT NULL CHECK(jsonb_typeof(record::jsonb)='object'),
 label TEXT NOT NULL CHECK(octet_length(label) BETWEEN 1 AND 256),
 second_factor INTEGER NOT NULL CHECK(second_factor IN (0,1)),
 created_at BIGINT NOT NULL,
 used_at BIGINT,
 revoked_at BIGINT,
 PRIMARY KEY(org_id,passkey_id),
 UNIQUE(handle),
 FOREIGN KEY(org_id,user_id) REFERENCES memberships(org_id,user_id) ON DELETE RESTRICT
);
CREATE TABLE passkey_ceremonies (
 digest BYTEA PRIMARY KEY CHECK(length(digest)=32),
 kind TEXT NOT NULL CHECK(kind IN ('register','sign_in')),
 org_id UUID,
 credential_id UUID,
 second_factor INTEGER NOT NULL DEFAULT 0 CHECK(second_factor IN (0,1)),
 state TEXT NOT NULL CHECK(jsonb_typeof(state::jsonb)='object'),
 expires_at BIGINT NOT NULL,
 FOREIGN KEY(org_id,credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE CASCADE,
 CHECK((kind='register')=(org_id IS NOT NULL AND credential_id IS NOT NULL))
);
CREATE INDEX passkey_ceremonies_expiry ON passkey_ceremonies(expires_at);
CREATE TABLE bootstrap_tokens (
 digest BYTEA PRIMARY KEY CHECK(length(digest)=32),
 expires_at BIGINT NOT NULL,
 used_at BIGINT
);

CREATE TABLE management_sessions (
 org_id TEXT NOT NULL,
 session_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 project_id TEXT NOT NULL,
 source_credential_id TEXT NOT NULL,
 fingerprint BLOB NOT NULL CHECK(length(fingerprint)=32),
 csrf_digest BLOB NOT NULL CHECK(length(csrf_digest)=32),
 created_at INTEGER NOT NULL,
 idle_until INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 revoked_at INTEGER,
 PRIMARY KEY(org_id,session_id),
 UNIQUE(fingerprint),
 FOREIGN KEY(org_id,user_id) REFERENCES memberships(org_id,user_id) ON DELETE RESTRICT,
 FOREIGN KEY(org_id,project_id) REFERENCES projects(org_id,project_id) ON DELETE RESTRICT,
 FOREIGN KEY(org_id,source_credential_id) REFERENCES credentials(org_id,credential_id) ON DELETE RESTRICT,
 CHECK(created_at<expires_at AND idle_until<=expires_at)
) STRICT;

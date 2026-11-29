-- FND-007 initial relational schema. Applied inside one transaction.

-- Organization tenancy root.
CREATE TABLE organizations (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  name TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id)
) STRICT;

-- Project tenancy root; slugs belong to an organization.
CREATE TABLE projects (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  slug TEXT NOT NULL CHECK (length(CAST(slug AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  UNIQUE (org_id, slug),
  UNIQUE (org_id, project_id)
) STRICT;

-- Server identity; normalized login identifier is unique.
CREATE TABLE users (
  user_id TEXT NOT NULL CHECK (length(user_id)=36 AND length(replace(user_id,'-',''))=32 AND replace(user_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(user_id,9,1)||substr(user_id,14,1)||substr(user_id,19,1)||substr(user_id,24,1)='----'),
  identity_key TEXT NOT NULL CHECK (length(CAST(identity_key AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (user_id),
  UNIQUE (identity_key)
) STRICT;

-- One membership per organization and user.
CREATE TABLE memberships (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  user_id TEXT NOT NULL CHECK (length(user_id)=36 AND length(replace(user_id,'-',''))=32 AND replace(user_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(user_id,9,1)||substr(user_id,14,1)||substr(user_id,19,1)||substr(user_id,24,1)='----'),
  PRIMARY KEY (org_id, user_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  FOREIGN KEY (user_id) REFERENCES users (user_id) ON DELETE RESTRICT
) STRICT;

-- Named authorization role within an organization.
CREATE TABLE roles (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  role_id TEXT NOT NULL CHECK (length(role_id)=36 AND length(replace(role_id,'-',''))=32 AND replace(role_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(role_id,9,1)||substr(role_id,14,1)||substr(role_id,19,1)||substr(role_id,24,1)='----'),
  name TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id, role_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  UNIQUE (org_id, name)
) STRICT;

-- Append-only record of a server action. Actor may be a system principal.
CREATE TABLE audit_logs (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  audit_id TEXT NOT NULL CHECK (length(audit_id)=36 AND length(replace(audit_id,'-',''))=32 AND replace(audit_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(audit_id,9,1)||substr(audit_id,14,1)||substr(audit_id,19,1)||substr(audit_id,24,1)='----'),
  actor TEXT NOT NULL CHECK (length(CAST(actor AS BLOB)) BETWEEN 1 AND 256),
  action TEXT NOT NULL CHECK (length(CAST(action AS BLOB)) BETWEEN 1 AND 256),
  result TEXT NOT NULL CHECK (length(CAST(result AS BLOB)) BETWEEN 1 AND 256),
  resource TEXT NOT NULL CHECK (length(CAST(resource AS BLOB)) BETWEEN 1 AND 256),
  recorded_at INTEGER NOT NULL,
  PRIMARY KEY (org_id, audit_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT
) STRICT;

-- Append-only security observation linked to an audit entry.
CREATE TABLE security_events (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  security_id TEXT NOT NULL CHECK (length(security_id)=36 AND length(replace(security_id,'-',''))=32 AND replace(security_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(security_id,9,1)||substr(security_id,14,1)||substr(security_id,19,1)||substr(security_id,24,1)='----'),
  audit_id TEXT NOT NULL CHECK (length(audit_id)=36 AND length(replace(audit_id,'-',''))=32 AND replace(audit_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(audit_id,9,1)||substr(audit_id,14,1)||substr(audit_id,19,1)||substr(audit_id,24,1)='----'),
  category TEXT NOT NULL CHECK (length(CAST(category AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id, security_id),
  FOREIGN KEY (org_id, audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
) STRICT;

-- Project-scoped role permission; revocation references an audit entry.
CREATE TABLE grants (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  user_id TEXT NOT NULL CHECK (length(user_id)=36 AND length(replace(user_id,'-',''))=32 AND replace(user_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(user_id,9,1)||substr(user_id,14,1)||substr(user_id,19,1)||substr(user_id,24,1)='----'),
  role_id TEXT NOT NULL CHECK (length(role_id)=36 AND length(replace(role_id,'-',''))=32 AND replace(role_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(role_id,9,1)||substr(role_id,14,1)||substr(role_id,19,1)||substr(role_id,24,1)='----'),
  permission TEXT NOT NULL CHECK (length(CAST(permission AS BLOB)) BETWEEN 1 AND 256),
  revoked_audit_id TEXT CHECK (length(revoked_audit_id)=36 AND length(replace(revoked_audit_id,'-',''))=32 AND replace(revoked_audit_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(revoked_audit_id,9,1)||substr(revoked_audit_id,14,1)||substr(revoked_audit_id,19,1)||substr(revoked_audit_id,24,1)='----'),
  PRIMARY KEY (project_id, user_id, role_id, permission),
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, role_id) REFERENCES roles (org_id, role_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, revoked_audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
) STRICT;

-- Deployment environment.
CREATE TABLE environments (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  environment_id TEXT NOT NULL CHECK (length(environment_id)=36 AND length(replace(environment_id,'-',''))=32 AND replace(environment_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(environment_id,9,1)||substr(environment_id,14,1)||substr(environment_id,19,1)||substr(environment_id,24,1)='----'),
  name TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, environment_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, name)
) STRICT;

-- Release label in a project.
CREATE TABLE releases (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  release_id TEXT NOT NULL CHECK (length(release_id)=36 AND length(replace(release_id,'-',''))=32 AND replace(release_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(release_id,9,1)||substr(release_id,14,1)||substr(release_id,19,1)||substr(release_id,24,1)='----'),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, release_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, version)
) STRICT;

-- Exact binary build identity; multiple builds may share a release.
CREATE TABLE builds (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  build_id TEXT NOT NULL CHECK (length(build_id)=36 AND length(replace(build_id,'-',''))=32 AND replace(build_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(build_id,9,1)||substr(build_id,14,1)||substr(build_id,19,1)||substr(build_id,24,1)='----'),
  release_id TEXT NOT NULL CHECK (length(release_id)=36 AND length(replace(release_id,'-',''))=32 AND replace(release_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(release_id,9,1)||substr(release_id,14,1)||substr(release_id,19,1)||substr(release_id,24,1)='----'),
  binary_identity TEXT NOT NULL CHECK (length(CAST(binary_identity AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, build_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, release_id) REFERENCES releases (project_id, release_id) ON DELETE RESTRICT,
  UNIQUE (project_id, binary_identity)
) STRICT;

-- Fingerprints only for ingestion keys, management tokens and login sessions. Project and user ownership are checked in organization scope.
CREATE TABLE credentials (
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  credential_id TEXT NOT NULL CHECK (length(credential_id)=36 AND length(replace(credential_id,'-',''))=32 AND replace(credential_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(credential_id,9,1)||substr(credential_id,14,1)||substr(credential_id,19,1)||substr(credential_id,24,1)='----'),
  project_id TEXT CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  user_id TEXT CHECK (length(user_id)=36 AND length(replace(user_id,'-',''))=32 AND replace(user_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(user_id,9,1)||substr(user_id,14,1)||substr(user_id,19,1)||substr(user_id,24,1)='----'),
  kind TEXT NOT NULL CHECK (length(CAST(kind AS BLOB)) BETWEEN 1 AND 256),
  fingerprint BLOB NOT NULL CHECK (length(fingerprint)=32),
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER,
  PRIMARY KEY (org_id, credential_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE RESTRICT,
  UNIQUE (fingerprint),
  CHECK ((kind='ingestion' AND project_id IS NOT NULL AND user_id IS NULL) OR (kind IN ('token','user_session') AND user_id IS NOT NULL))
) STRICT;

-- Observed session; an unknown end remains nullable.
CREATE TABLE sessions (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  session_id TEXT NOT NULL CHECK (length(session_id)=36 AND length(replace(session_id,'-',''))=32 AND replace(session_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(session_id,9,1)||substr(session_id,14,1)||substr(session_id,19,1)||substr(session_id,24,1)='----'),
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  state TEXT NOT NULL CHECK (length(CAST(state AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, session_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (ended_at IS NULL OR ended_at >= started_at),
  CHECK (state IN ('started','active','background','resumed','ended','crashed','unknown'))
) STRICT;

-- Project-scoped W3C trace.
CREATE TABLE traces (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  trace_key TEXT NOT NULL CHECK (length(trace_key)=36 AND length(replace(trace_key,'-',''))=32 AND replace(trace_key,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(trace_key,9,1)||substr(trace_key,14,1)||substr(trace_key,19,1)||substr(trace_key,24,1)='----'),
  trace_id TEXT NOT NULL CHECK (length(trace_id)=32 AND trace_id NOT GLOB '*[^0-9a-f]*' AND trace_id<>'00000000000000000000000000000000'),
  started_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, trace_key),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, trace_id)
) STRICT;

-- Immutable list metadata. Exactly one filtered body per event at commit.
CREATE TABLE events (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  wire_id TEXT NOT NULL CHECK (length(CAST(wire_id AS BLOB)) BETWEEN 1 AND 256),
  event_type TEXT NOT NULL CHECK (length(CAST(event_type AS BLOB)) BETWEEN 1 AND 256),
  schema_version TEXT NOT NULL CHECK (length(CAST(schema_version AS BLOB)) BETWEEN 1 AND 256),
  sdk_name TEXT NOT NULL CHECK (length(CAST(sdk_name AS BLOB)) BETWEEN 1 AND 256),
  occurred_at INTEGER NOT NULL,
  received_at INTEGER NOT NULL,
  processed_at INTEGER,
  environment_id TEXT CHECK (length(environment_id)=36 AND length(replace(environment_id,'-',''))=32 AND replace(environment_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(environment_id,9,1)||substr(environment_id,14,1)||substr(environment_id,19,1)||substr(environment_id,24,1)='----'),
  release_id TEXT CHECK (length(release_id)=36 AND length(replace(release_id,'-',''))=32 AND replace(release_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(release_id,9,1)||substr(release_id,14,1)||substr(release_id,19,1)||substr(release_id,24,1)='----'),
  session_id TEXT CHECK (length(session_id)=36 AND length(replace(session_id,'-',''))=32 AND replace(session_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(session_id,9,1)||substr(session_id,14,1)||substr(session_id,19,1)||substr(session_id,24,1)='----'),
  trace_id TEXT CHECK (length(trace_id)=32 AND trace_id NOT GLOB '*[^0-9a-f]*' AND trace_id<>'00000000000000000000000000000000'),
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (lower(wire_id)=CAST(event_id AS TEXT)),
  FOREIGN KEY (project_id, environment_id) REFERENCES environments (project_id, environment_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, release_id) REFERENCES releases (project_id, release_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, session_id) REFERENCES sessions (project_id, session_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, event_id) REFERENCES event_payloads (project_id, event_id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Canonical filtered event JSON; removed with its metadata.
CREATE TABLE event_payloads (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  body TEXT NOT NULL CHECK (length(CAST(body AS BLOB)) <= 262144 AND json_valid(body) AND json_type(body)='object'),
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE
) STRICT;

-- Canonical receipt retained independently from event storage.
CREATE TABLE event_dedup (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  digest BLOB NOT NULL CHECK (length(digest)=32),
  received_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (expires_at > received_at)
) STRICT;

-- Project-local durable processing intent; lease times use storage time.
CREATE TABLE jobs (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  job_id TEXT NOT NULL CHECK (length(job_id)=36 AND length(replace(job_id,'-',''))=32 AND replace(job_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(job_id,9,1)||substr(job_id,14,1)||substr(job_id,19,1)||substr(job_id,24,1)='----'),
  job_type TEXT NOT NULL CHECK (length(CAST(job_type AS BLOB)) BETWEEN 1 AND 256),
  idempotency_key TEXT NOT NULL CHECK (length(CAST(idempotency_key AS BLOB)) BETWEEN 1 AND 256),
  state TEXT NOT NULL CHECK (length(CAST(state AS BLOB)) BETWEEN 1 AND 256),
  lease_until INTEGER,
  lease_owner TEXT CHECK (length(CAST(lease_owner AS BLOB)) BETWEEN 1 AND 256),
  fencing_token INTEGER NOT NULL CHECK (fencing_token >= 0),
  next_attempt_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, job_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, job_type, idempotency_key),
  CHECK (state IN ('pending','running','retry_wait','succeeded','dead_letter','cancelled','cancel_requested')),
  CHECK ((lease_until IS NULL)=(lease_owner IS NULL)),
  CHECK ((state IN ('running','cancel_requested'))=(lease_until IS NOT NULL)),
  CHECK (lease_until IS NULL OR fencing_token > 0)
) STRICT;

-- Stable incident identity; status timeline is indexed.
CREATE TABLE issues (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  issue_id TEXT NOT NULL CHECK (length(issue_id)=36 AND length(replace(issue_id,'-',''))=32 AND replace(issue_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(issue_id,9,1)||substr(issue_id,14,1)||substr(issue_id,19,1)||substr(issue_id,24,1)='----'),
  status TEXT NOT NULL CHECK (length(CAST(status AS BLOB)) BETWEEN 1 AND 256),
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, issue_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
) STRICT;

-- Versioned strategy/signature mapping. Reconciliation references an audit entry from the same organization.
CREATE TABLE issue_fingerprints (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  strategy TEXT NOT NULL CHECK (length(CAST(strategy AS BLOB)) BETWEEN 1 AND 256),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  signature TEXT NOT NULL CHECK (length(CAST(signature AS BLOB)) BETWEEN 1 AND 256),
  issue_id TEXT NOT NULL CHECK (length(issue_id)=36 AND length(replace(issue_id,'-',''))=32 AND replace(issue_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(issue_id,9,1)||substr(issue_id,14,1)||substr(issue_id,19,1)||substr(issue_id,24,1)='----'),
  org_id TEXT NOT NULL CHECK (length(org_id)=36 AND length(replace(org_id,'-',''))=32 AND replace(org_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(org_id,9,1)||substr(org_id,14,1)||substr(org_id,19,1)||substr(org_id,24,1)='----'),
  audit_id TEXT NOT NULL CHECK (length(audit_id)=36 AND length(replace(audit_id,'-',''))=32 AND replace(audit_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(audit_id,9,1)||substr(audit_id,14,1)||substr(audit_id,19,1)||substr(audit_id,24,1)='----'),
  PRIMARY KEY (project_id, strategy, version, signature),
  FOREIGN KEY (project_id, issue_id) REFERENCES issues (project_id, issue_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
) STRICT;

-- One active issue association per event.
CREATE TABLE issue_occurrences (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  issue_id TEXT NOT NULL CHECK (length(issue_id)=36 AND length(replace(issue_id,'-',''))=32 AND replace(issue_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(issue_id,9,1)||substr(issue_id,14,1)||substr(issue_id,19,1)||substr(issue_id,24,1)='----'),
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, issue_id) REFERENCES issues (project_id, issue_id) ON DELETE RESTRICT
) STRICT;

-- Content-addressed verified object metadata.
CREATE TABLE artifacts (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  artifact_id TEXT NOT NULL CHECK (length(artifact_id)=36 AND length(replace(artifact_id,'-',''))=32 AND replace(artifact_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(artifact_id,9,1)||substr(artifact_id,14,1)||substr(artifact_id,19,1)||substr(artifact_id,24,1)='----'),
  digest BLOB NOT NULL CHECK (length(digest)=32),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  status TEXT NOT NULL CHECK (length(CAST(status AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, artifact_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, digest),
  CHECK (status IN ('staged','verified','rejected')),
  UNIQUE (project_id, artifact_id, status)
) STRICT;

-- Maps an exact build and module identity/architecture to a verified artifact.
CREATE TABLE build_modules (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  build_id TEXT NOT NULL CHECK (length(build_id)=36 AND length(replace(build_id,'-',''))=32 AND replace(build_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(build_id,9,1)||substr(build_id,14,1)||substr(build_id,19,1)||substr(build_id,24,1)='----'),
  module_id TEXT NOT NULL CHECK (length(module_id)=36 AND length(replace(module_id,'-',''))=32 AND replace(module_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(module_id,9,1)||substr(module_id,14,1)||substr(module_id,19,1)||substr(module_id,24,1)='----'),
  binary_identity TEXT NOT NULL CHECK (length(CAST(binary_identity AS BLOB)) BETWEEN 1 AND 256),
  architecture TEXT NOT NULL CHECK (length(CAST(architecture AS BLOB)) BETWEEN 1 AND 256),
  artifact_id TEXT NOT NULL CHECK (length(artifact_id)=36 AND length(replace(artifact_id,'-',''))=32 AND replace(artifact_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(artifact_id,9,1)||substr(artifact_id,14,1)||substr(artifact_id,19,1)||substr(artifact_id,24,1)='----'),
  artifact_status TEXT NOT NULL CHECK (length(CAST(artifact_status AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, build_id, module_id),
  UNIQUE (project_id, build_id, binary_identity, architecture),
  UNIQUE (project_id, build_id, module_id, artifact_id),
  FOREIGN KEY (project_id, build_id) REFERENCES builds (project_id, build_id) ON DELETE RESTRICT,
  CHECK (artifact_status='verified'),
  FOREIGN KEY (project_id, artifact_id, artifact_status) REFERENCES artifacts (project_id, artifact_id, status) ON DELETE RESTRICT
) STRICT;

-- Original filtered frame in report order, associated with the exact module.
CREATE TABLE stack_frames (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  frame_no INTEGER NOT NULL CHECK (frame_no >= 0),
  build_id TEXT CHECK (length(build_id)=36 AND length(replace(build_id,'-',''))=32 AND replace(build_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(build_id,9,1)||substr(build_id,14,1)||substr(build_id,19,1)||substr(build_id,24,1)='----'),
  module_id TEXT CHECK (length(module_id)=36 AND length(replace(module_id,'-',''))=32 AND replace(module_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(module_id,9,1)||substr(module_id,14,1)||substr(module_id,19,1)||substr(module_id,24,1)='----'),
  raw_frame TEXT NOT NULL CHECK (length(CAST(raw_frame AS BLOB)) <= 262144 AND json_valid(raw_frame) AND json_type(raw_frame)='object'),
  PRIMARY KEY (project_id, event_id, frame_no),
  CHECK (frame_no < 256),
  UNIQUE (project_id, event_id, frame_no, build_id, module_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, build_id, module_id) REFERENCES build_modules (project_id, build_id, module_id) ON DELETE RESTRICT,
  CHECK ((build_id IS NULL)=(module_id IS NULL))
) STRICT;

-- Append versioned derived frames without replacing the original.
CREATE TABLE symbolication_results (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  event_id TEXT NOT NULL CHECK (length(event_id)=36 AND length(replace(event_id,'-',''))=32 AND replace(event_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(event_id,9,1)||substr(event_id,14,1)||substr(event_id,19,1)||substr(event_id,24,1)='----'),
  frame_no INTEGER NOT NULL CHECK (frame_no >= 0),
  build_id TEXT NOT NULL CHECK (length(build_id)=36 AND length(replace(build_id,'-',''))=32 AND replace(build_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(build_id,9,1)||substr(build_id,14,1)||substr(build_id,19,1)||substr(build_id,24,1)='----'),
  module_id TEXT NOT NULL CHECK (length(module_id)=36 AND length(replace(module_id,'-',''))=32 AND replace(module_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(module_id,9,1)||substr(module_id,14,1)||substr(module_id,19,1)||substr(module_id,24,1)='----'),
  artifact_id TEXT NOT NULL CHECK (length(artifact_id)=36 AND length(replace(artifact_id,'-',''))=32 AND replace(artifact_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(artifact_id,9,1)||substr(artifact_id,14,1)||substr(artifact_id,19,1)||substr(artifact_id,24,1)='----'),
  adapter_version TEXT NOT NULL CHECK (length(CAST(adapter_version AS BLOB)) BETWEEN 1 AND 256),
  resolved_frame TEXT NOT NULL CHECK (length(CAST(resolved_frame AS BLOB)) <= 262144 AND json_valid(resolved_frame) AND json_type(resolved_frame)='object'),
  PRIMARY KEY (project_id, event_id, frame_no, adapter_version),
  FOREIGN KEY (project_id, event_id, frame_no, build_id, module_id) REFERENCES stack_frames (project_id, event_id, frame_no, build_id, module_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, build_id, module_id, artifact_id) REFERENCES build_modules (project_id, build_id, module_id, artifact_id) ON DELETE RESTRICT
) STRICT;

-- Versioned flow definition.
CREATE TABLE flow_definitions (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  definition_id TEXT NOT NULL CHECK (length(definition_id)=36 AND length(replace(definition_id,'-',''))=32 AND replace(definition_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(definition_id,9,1)||substr(definition_id,14,1)||substr(definition_id,19,1)||substr(definition_id,24,1)='----'),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, definition_id, version),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
) STRICT;

-- Flow execution pinned to definition version.
CREATE TABLE flow_instances (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  flow_id TEXT NOT NULL CHECK (length(flow_id)=36 AND length(replace(flow_id,'-',''))=32 AND replace(flow_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(flow_id,9,1)||substr(flow_id,14,1)||substr(flow_id,19,1)||substr(flow_id,24,1)='----'),
  definition_id TEXT NOT NULL CHECK (length(definition_id)=36 AND length(replace(definition_id,'-',''))=32 AND replace(definition_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(definition_id,9,1)||substr(definition_id,14,1)||substr(definition_id,19,1)||substr(definition_id,24,1)='----'),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  session_id TEXT CHECK (length(session_id)=36 AND length(replace(session_id,'-',''))=32 AND replace(session_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(session_id,9,1)||substr(session_id,14,1)||substr(session_id,19,1)||substr(session_id,24,1)='----'),
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  PRIMARY KEY (project_id, flow_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, definition_id, version) REFERENCES flow_definitions (project_id, definition_id, version) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, session_id) REFERENCES sessions (project_id, session_id) ON DELETE RESTRICT,
  CHECK (ended_at IS NULL OR ended_at >= started_at)
) STRICT;

-- Ordered transitions in a flow instance.
CREATE TABLE flow_steps (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  flow_id TEXT NOT NULL CHECK (length(flow_id)=36 AND length(replace(flow_id,'-',''))=32 AND replace(flow_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(flow_id,9,1)||substr(flow_id,14,1)||substr(flow_id,19,1)||substr(flow_id,24,1)='----'),
  step_no INTEGER NOT NULL CHECK (step_no >= 0),
  step_name TEXT NOT NULL CHECK (length(CAST(step_name AS BLOB)) BETWEEN 1 AND 256),
  occurred_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, flow_id, step_no),
  FOREIGN KEY (project_id, flow_id) REFERENCES flow_instances (project_id, flow_id) ON DELETE CASCADE
) STRICT;

-- Metric, normalized dimensions and unit identify a series.
CREATE TABLE metric_series (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  series_id TEXT NOT NULL CHECK (length(series_id)=36 AND length(replace(series_id,'-',''))=32 AND replace(series_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(series_id,9,1)||substr(series_id,14,1)||substr(series_id,19,1)||substr(series_id,24,1)='----'),
  metric TEXT NOT NULL CHECK (length(CAST(metric AS BLOB)) BETWEEN 1 AND 256),
  dimensions TEXT NOT NULL CHECK (length(CAST(dimensions AS BLOB)) <= 1024 AND json_valid(dimensions) AND json_type(dimensions)='object'),
  unit TEXT NOT NULL CHECK (length(CAST(unit AS BLOB)) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, series_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, metric, dimensions, unit)
) STRICT;

-- Replay-safe sample contribution to a scoped series.
CREATE TABLE metric_samples (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  series_id TEXT NOT NULL CHECK (length(series_id)=36 AND length(replace(series_id,'-',''))=32 AND replace(series_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(series_id,9,1)||substr(series_id,14,1)||substr(series_id,19,1)||substr(series_id,24,1)='----'),
  sample_key TEXT NOT NULL CHECK (length(CAST(sample_key AS BLOB)) BETWEEN 1 AND 256),
  observed_at INTEGER NOT NULL,
  value REAL NOT NULL CHECK (value BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
  population INTEGER NOT NULL CHECK (population >= 0),
  PRIMARY KEY (project_id, series_id, sample_key),
  FOREIGN KEY (project_id, series_id) REFERENCES metric_series (project_id, series_id) ON DELETE RESTRICT
) STRICT;

-- One mergeable histogram per series, resolution and UTC window.
CREATE TABLE metric_rollups (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  series_id TEXT NOT NULL CHECK (length(series_id)=36 AND length(replace(series_id,'-',''))=32 AND replace(series_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(series_id,9,1)||substr(series_id,14,1)||substr(series_id,19,1)||substr(series_id,24,1)='----'),
  window_start INTEGER NOT NULL,
  window_us INTEGER NOT NULL CHECK (window_us > 0),
  population INTEGER NOT NULL CHECK (population >= 0),
  total REAL NOT NULL CHECK (total BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
  PRIMARY KEY (project_id, series_id, window_us, window_start),
  FOREIGN KEY (project_id, series_id) REFERENCES metric_series (project_id, series_id) ON DELETE RESTRICT
) STRICT;

-- Span identity and optional parent belong to the same trace.
CREATE TABLE spans (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  trace_id TEXT NOT NULL CHECK (length(trace_id)=32 AND trace_id NOT GLOB '*[^0-9a-f]*' AND trace_id<>'00000000000000000000000000000000'),
  span_id TEXT NOT NULL CHECK (length(span_id)=16 AND span_id NOT GLOB '*[^0-9a-f]*' AND span_id<>'0000000000000000'),
  parent_span_id TEXT CHECK (length(parent_span_id)=16 AND parent_span_id NOT GLOB '*[^0-9a-f]*' AND parent_span_id<>'0000000000000000'),
  started_at INTEGER NOT NULL,
  duration_us INTEGER NOT NULL CHECK (duration_us >= 0),
  reported_parent TEXT CHECK (length(reported_parent)=16 AND reported_parent NOT GLOB '*[^0-9a-f]*' AND reported_parent<>'0000000000000000'),
  PRIMARY KEY (project_id, trace_id, span_id),
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT,
  CHECK (parent_span_id IS NULL OR parent_span_id <> span_id),
  FOREIGN KEY (project_id, trace_id, parent_span_id) REFERENCES spans (project_id, trace_id, span_id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- Filtered log record with optional trace correlation.
CREATE TABLE logs (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  log_id TEXT NOT NULL CHECK (length(log_id)=36 AND length(replace(log_id,'-',''))=32 AND replace(log_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(log_id,9,1)||substr(log_id,14,1)||substr(log_id,19,1)||substr(log_id,24,1)='----'),
  trace_id TEXT CHECK (length(trace_id)=32 AND trace_id NOT GLOB '*[^0-9a-f]*' AND trace_id<>'00000000000000000000000000000000'),
  occurred_at INTEGER NOT NULL,
  severity TEXT NOT NULL CHECK (length(CAST(severity AS BLOB)) BETWEEN 1 AND 256),
  body TEXT NOT NULL CHECK (length(CAST(body AS BLOB)) <= 262144 AND json_valid(body) AND json_type(body)='object'),
  PRIMARY KEY (project_id, log_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT
) STRICT;

-- Versioned rule definition.
CREATE TABLE alert_rules (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  rule_id TEXT NOT NULL CHECK (length(rule_id)=36 AND length(replace(rule_id,'-',''))=32 AND replace(rule_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(rule_id,9,1)||substr(rule_id,14,1)||substr(rule_id,19,1)||substr(rule_id,24,1)='----'),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  definition TEXT NOT NULL CHECK (length(CAST(definition AS BLOB)) <= 262144 AND json_valid(definition) AND json_type(definition)='object'),
  PRIMARY KEY (project_id, rule_id, version),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
) STRICT;

-- Single active incident per rule/condition; closure allows reopening.
CREATE TABLE alert_incidents (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  incident_id TEXT NOT NULL CHECK (length(incident_id)=36 AND length(replace(incident_id,'-',''))=32 AND replace(incident_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(incident_id,9,1)||substr(incident_id,14,1)||substr(incident_id,19,1)||substr(incident_id,24,1)='----'),
  rule_id TEXT NOT NULL CHECK (length(rule_id)=36 AND length(replace(rule_id,'-',''))=32 AND replace(rule_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(rule_id,9,1)||substr(rule_id,14,1)||substr(rule_id,19,1)||substr(rule_id,24,1)='----'),
  version TEXT NOT NULL CHECK (length(CAST(version AS BLOB)) BETWEEN 1 AND 256),
  condition_key TEXT NOT NULL CHECK (length(CAST(condition_key AS BLOB)) BETWEEN 1 AND 256),
  opened_at INTEGER NOT NULL,
  closed_at INTEGER,
  PRIMARY KEY (project_id, incident_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, rule_id, version) REFERENCES alert_rules (project_id, rule_id, version) ON DELETE RESTRICT,
  CHECK (closed_at IS NULL OR closed_at >= opened_at)
) STRICT;

-- Unique delivery intent written in the transition transaction.
CREATE TABLE outbox (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  outbox_id TEXT NOT NULL CHECK (length(outbox_id)=36 AND length(replace(outbox_id,'-',''))=32 AND replace(outbox_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(outbox_id,9,1)||substr(outbox_id,14,1)||substr(outbox_id,19,1)||substr(outbox_id,24,1)='----'),
  incident_id TEXT NOT NULL CHECK (length(incident_id)=36 AND length(replace(incident_id,'-',''))=32 AND replace(incident_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(incident_id,9,1)||substr(incident_id,14,1)||substr(incident_id,19,1)||substr(incident_id,24,1)='----'),
  transition_key TEXT NOT NULL CHECK (length(CAST(transition_key AS BLOB)) BETWEEN 1 AND 256),
  created_at INTEGER NOT NULL,
  payload TEXT NOT NULL CHECK (length(CAST(payload AS BLOB)) <= 262144 AND json_valid(payload) AND json_type(payload)='object'),
  PRIMARY KEY (project_id, outbox_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, incident_id) REFERENCES alert_incidents (project_id, incident_id) ON DELETE RESTRICT,
  UNIQUE (project_id, transition_key)
) STRICT;

-- Mergeable signed base-two bins for one rollup window. Bin zero represents zero.
CREATE TABLE metric_buckets (
  project_id TEXT NOT NULL CHECK (length(project_id)=36 AND length(replace(project_id,'-',''))=32 AND replace(project_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(project_id,9,1)||substr(project_id,14,1)||substr(project_id,19,1)||substr(project_id,24,1)='----'),
  series_id TEXT NOT NULL CHECK (length(series_id)=36 AND length(replace(series_id,'-',''))=32 AND replace(series_id,'-','') NOT GLOB '*[^0-9a-f]*' AND substr(series_id,9,1)||substr(series_id,14,1)||substr(series_id,19,1)||substr(series_id,24,1)='----'),
  window_us INTEGER NOT NULL CHECK (window_us > 0),
  window_start INTEGER NOT NULL,
  bin INTEGER NOT NULL,
  population INTEGER NOT NULL CHECK (population >= 0),
  PRIMARY KEY (project_id, series_id, window_us, window_start, bin),
  FOREIGN KEY (project_id, series_id, window_us, window_start) REFERENCES metric_rollups (project_id, series_id, window_us, window_start) ON DELETE CASCADE
) STRICT;

CREATE INDEX events_received ON events (project_id, received_at, event_id);
CREATE INDEX events_type_time ON events (project_id, event_type, occurred_at);
CREATE INDEX events_session ON events (project_id, session_id, occurred_at);
CREATE INDEX events_trace ON events (project_id, trace_id);
CREATE INDEX dedup_expiry ON event_dedup (project_id, expires_at);
CREATE INDEX issues_status ON issues (project_id, status, updated_at, issue_id);
CREATE INDEX jobs_ready ON jobs (state, next_attempt_at);
CREATE INDEX jobs_lease ON jobs (state, lease_until);
CREATE INDEX samples_time ON metric_samples (project_id, series_id, observed_at);
CREATE INDEX logs_trace ON logs (project_id, trace_id, occurred_at);
CREATE INDEX logs_time ON logs (project_id, severity, occurred_at);
CREATE INDEX spans_time ON spans (project_id, started_at);
CREATE INDEX audit_time ON audit_logs (org_id, recorded_at);
CREATE UNIQUE INDEX active_incident ON alert_incidents(project_id, rule_id, condition_key) WHERE closed_at IS NULL;
CREATE TRIGGER audit_logs_update BEFORE UPDATE ON audit_logs BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER audit_logs_delete BEFORE DELETE ON audit_logs BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER security_events_update BEFORE UPDATE ON security_events BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER security_events_delete BEFORE DELETE ON security_events BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER event_payloads_update BEFORE UPDATE ON event_payloads BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER events_update BEFORE UPDATE OF project_id,event_id,wire_id,event_type,schema_version,sdk_name,occurred_at,received_at ON events BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER stack_frames_update BEFORE UPDATE OF raw_frame ON stack_frames BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER symbolication_results_update BEFORE UPDATE ON symbolication_results BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER audit_logs_no_replace BEFORE INSERT ON audit_logs WHEN (EXISTS (SELECT 1 FROM audit_logs WHERE org_id=NEW.org_id AND audit_id=NEW.audit_id)) BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER security_events_no_replace BEFORE INSERT ON security_events WHEN (EXISTS (SELECT 1 FROM security_events WHERE org_id=NEW.org_id AND security_id=NEW.security_id)) BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER grant_revoke_only BEFORE UPDATE ON grants WHEN (OLD.revoked_audit_id IS NOT NULL OR NEW.revoked_audit_id IS NULL OR OLD.org_id<>NEW.org_id OR OLD.project_id<>NEW.project_id OR OLD.user_id<>NEW.user_id OR OLD.role_id<>NEW.role_id OR OLD.permission<>NEW.permission) BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER grant_no_delete BEFORE DELETE ON grants BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER fingerprint_reconcile BEFORE UPDATE ON issue_fingerprints WHEN (NEW.audit_id=OLD.audit_id OR NEW.project_id<>OLD.project_id OR NEW.strategy<>OLD.strategy OR NEW.version<>OLD.version OR NEW.signature<>OLD.signature) BEGIN SELECT RAISE(ABORT,'immutable record'); END;
CREATE TRIGGER series_dimensions_insert BEFORE INSERT ON metric_series
WHEN EXISTS (SELECT 1 FROM metric_series m WHERE m.project_id=NEW.project_id
  AND m.metric=NEW.metric AND m.unit=NEW.unit 
  AND NOT EXISTS (SELECT key,type,value FROM json_each(m.dimensions) EXCEPT SELECT key,type,value FROM json_each(NEW.dimensions))
  AND NOT EXISTS (SELECT key,type,value FROM json_each(NEW.dimensions) EXCEPT SELECT key,type,value FROM json_each(m.dimensions)))
BEGIN SELECT RAISE(ABORT,'duplicate dimension set'); END;
CREATE TRIGGER series_dimensions_update BEFORE UPDATE ON metric_series
WHEN EXISTS (SELECT 1 FROM metric_series m WHERE m.project_id=NEW.project_id
  AND m.metric=NEW.metric AND m.unit=NEW.unit AND m.series_id<>OLD.series_id
  AND NOT EXISTS (SELECT key,type,value FROM json_each(m.dimensions) EXCEPT SELECT key,type,value FROM json_each(NEW.dimensions))
  AND NOT EXISTS (SELECT key,type,value FROM json_each(NEW.dimensions) EXCEPT SELECT key,type,value FROM json_each(m.dimensions)))
BEGIN SELECT RAISE(ABORT,'duplicate dimension set'); END;

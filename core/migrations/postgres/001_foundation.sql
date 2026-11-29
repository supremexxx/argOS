-- FND-007 initial relational schema. Applied inside one transaction.

-- Organization tenancy root.
CREATE TABLE organizations (
  org_id UUID NOT NULL,
  name TEXT NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id)
);

-- Project tenancy root; slugs belong to an organization.
CREATE TABLE projects (
  project_id UUID NOT NULL,
  org_id UUID NOT NULL,
  slug TEXT NOT NULL CHECK (octet_length(slug) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  UNIQUE (org_id, slug),
  UNIQUE (org_id, project_id)
);

-- Server identity; normalized login identifier is unique.
CREATE TABLE users (
  user_id UUID NOT NULL,
  identity_key TEXT NOT NULL CHECK (octet_length(identity_key) BETWEEN 1 AND 256),
  PRIMARY KEY (user_id),
  UNIQUE (identity_key)
);

-- One membership per organization and user.
CREATE TABLE memberships (
  org_id UUID NOT NULL,
  user_id UUID NOT NULL,
  PRIMARY KEY (org_id, user_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  FOREIGN KEY (user_id) REFERENCES users (user_id) ON DELETE RESTRICT
);

-- Named authorization role within an organization.
CREATE TABLE roles (
  org_id UUID NOT NULL,
  role_id UUID NOT NULL,
  name TEXT NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id, role_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  UNIQUE (org_id, name)
);

-- Append-only record of a server action. Actor may be a system principal.
CREATE TABLE audit_logs (
  org_id UUID NOT NULL,
  audit_id UUID NOT NULL,
  actor TEXT NOT NULL CHECK (octet_length(actor) BETWEEN 1 AND 256),
  action TEXT NOT NULL CHECK (octet_length(action) BETWEEN 1 AND 256),
  result TEXT NOT NULL CHECK (octet_length(result) BETWEEN 1 AND 256),
  resource TEXT NOT NULL CHECK (octet_length(resource) BETWEEN 1 AND 256),
  recorded_at BIGINT NOT NULL,
  PRIMARY KEY (org_id, audit_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT
);

-- Append-only security observation linked to an audit entry.
CREATE TABLE security_events (
  org_id UUID NOT NULL,
  security_id UUID NOT NULL,
  audit_id UUID NOT NULL,
  category TEXT NOT NULL CHECK (octet_length(category) BETWEEN 1 AND 256),
  PRIMARY KEY (org_id, security_id),
  FOREIGN KEY (org_id, audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
);

-- Project-scoped role permission; revocation references an audit entry.
CREATE TABLE grants (
  org_id UUID NOT NULL,
  project_id UUID NOT NULL,
  user_id UUID NOT NULL,
  role_id UUID NOT NULL,
  permission TEXT NOT NULL CHECK (octet_length(permission) BETWEEN 1 AND 256),
  revoked_audit_id UUID,
  PRIMARY KEY (project_id, user_id, role_id, permission),
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, role_id) REFERENCES roles (org_id, role_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, revoked_audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
);

-- Deployment environment.
CREATE TABLE environments (
  project_id UUID NOT NULL,
  environment_id UUID NOT NULL,
  name TEXT NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, environment_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, name)
);

-- Release label in a project.
CREATE TABLE releases (
  project_id UUID NOT NULL,
  release_id UUID NOT NULL,
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, release_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, version)
);

-- Exact binary build identity; multiple builds may share a release.
CREATE TABLE builds (
  project_id UUID NOT NULL,
  build_id UUID NOT NULL,
  release_id UUID NOT NULL,
  binary_identity TEXT NOT NULL CHECK (octet_length(binary_identity) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, build_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, release_id) REFERENCES releases (project_id, release_id) ON DELETE RESTRICT,
  UNIQUE (project_id, binary_identity)
);

-- Fingerprints only for ingestion keys, management tokens and login sessions. Project and user ownership are checked in organization scope.
CREATE TABLE credentials (
  org_id UUID NOT NULL,
  credential_id UUID NOT NULL,
  project_id UUID,
  user_id UUID,
  kind TEXT NOT NULL CHECK (octet_length(kind) BETWEEN 1 AND 256),
  fingerprint BYTEA NOT NULL CHECK (length(fingerprint)=32),
  expires_at BIGINT NOT NULL,
  revoked_at BIGINT,
  PRIMARY KEY (org_id, credential_id),
  FOREIGN KEY (org_id) REFERENCES organizations (org_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE RESTRICT,
  UNIQUE (fingerprint),
  CHECK ((kind='ingestion' AND project_id IS NOT NULL AND user_id IS NULL) OR (kind IN ('token','user_session') AND user_id IS NOT NULL))
);

-- Observed session; an unknown end remains nullable.
CREATE TABLE sessions (
  project_id UUID NOT NULL,
  session_id UUID NOT NULL,
  started_at BIGINT NOT NULL,
  ended_at BIGINT,
  state TEXT NOT NULL CHECK (octet_length(state) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, session_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (ended_at IS NULL OR ended_at >= started_at),
  CHECK (state IN ('started','active','background','resumed','ended','crashed','unknown'))
);

-- Project-scoped W3C trace.
CREATE TABLE traces (
  project_id UUID NOT NULL,
  trace_key UUID NOT NULL,
  trace_id TEXT NOT NULL CHECK (trace_id ~ '^[0-9a-f]{32}$' AND trace_id<>'00000000000000000000000000000000'),
  started_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, trace_key),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, trace_id)
);

-- Immutable list metadata. Exactly one filtered body per event at commit.
CREATE TABLE events (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  wire_id TEXT NOT NULL CHECK (octet_length(wire_id) BETWEEN 1 AND 256),
  event_type TEXT NOT NULL CHECK (octet_length(event_type) BETWEEN 1 AND 256),
  schema_version TEXT NOT NULL CHECK (octet_length(schema_version) BETWEEN 1 AND 256),
  sdk_name TEXT NOT NULL CHECK (octet_length(sdk_name) BETWEEN 1 AND 256),
  occurred_at BIGINT NOT NULL,
  received_at BIGINT NOT NULL,
  processed_at BIGINT,
  environment_id UUID,
  release_id UUID,
  session_id UUID,
  trace_id TEXT CHECK (trace_id ~ '^[0-9a-f]{32}$' AND trace_id<>'00000000000000000000000000000000'),
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (lower(wire_id)=CAST(event_id AS TEXT)),
  FOREIGN KEY (project_id, environment_id) REFERENCES environments (project_id, environment_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, release_id) REFERENCES releases (project_id, release_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, session_id) REFERENCES sessions (project_id, session_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT
);

-- Canonical filtered event JSON; removed with its metadata.
CREATE TABLE event_payloads (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  body TEXT NOT NULL CHECK (octet_length(body) <= 262144 AND jsonb_typeof(body::jsonb)='object'),
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE
);

-- Canonical receipt retained independently from event storage.
CREATE TABLE event_dedup (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  digest BYTEA NOT NULL CHECK (length(digest)=32),
  received_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  CHECK (expires_at > received_at)
);

-- Project-local durable processing intent; lease times use storage time.
CREATE TABLE jobs (
  project_id UUID NOT NULL,
  job_id UUID NOT NULL,
  job_type TEXT NOT NULL CHECK (octet_length(job_type) BETWEEN 1 AND 256),
  idempotency_key TEXT NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 256),
  state TEXT NOT NULL CHECK (octet_length(state) BETWEEN 1 AND 256),
  lease_until BIGINT,
  lease_owner TEXT CHECK (octet_length(lease_owner) BETWEEN 1 AND 256),
  fencing_token BIGINT NOT NULL CHECK (fencing_token >= 0),
  next_attempt_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, job_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, job_type, idempotency_key),
  CHECK (state IN ('pending','running','retry_wait','succeeded','dead_letter','cancelled','cancel_requested')),
  CHECK ((lease_until IS NULL)=(lease_owner IS NULL)),
  CHECK ((state IN ('running','cancel_requested'))=(lease_until IS NOT NULL)),
  CHECK (lease_until IS NULL OR fencing_token > 0)
);

-- Stable incident identity; status timeline is indexed.
CREATE TABLE issues (
  project_id UUID NOT NULL,
  issue_id UUID NOT NULL,
  status TEXT NOT NULL CHECK (octet_length(status) BETWEEN 1 AND 256),
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, issue_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
);

-- Versioned strategy/signature mapping. Reconciliation references an audit entry from the same organization.
CREATE TABLE issue_fingerprints (
  project_id UUID NOT NULL,
  strategy TEXT NOT NULL CHECK (octet_length(strategy) BETWEEN 1 AND 256),
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  signature TEXT NOT NULL CHECK (octet_length(signature) BETWEEN 1 AND 256),
  issue_id UUID NOT NULL,
  org_id UUID NOT NULL,
  audit_id UUID NOT NULL,
  PRIMARY KEY (project_id, strategy, version, signature),
  FOREIGN KEY (project_id, issue_id) REFERENCES issues (project_id, issue_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, project_id) ON DELETE RESTRICT,
  FOREIGN KEY (org_id, audit_id) REFERENCES audit_logs (org_id, audit_id) ON DELETE RESTRICT
);

-- One active issue association per event.
CREATE TABLE issue_occurrences (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  issue_id UUID NOT NULL,
  PRIMARY KEY (project_id, event_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, issue_id) REFERENCES issues (project_id, issue_id) ON DELETE RESTRICT
);

-- Content-addressed verified object metadata.
CREATE TABLE artifacts (
  project_id UUID NOT NULL,
  artifact_id UUID NOT NULL,
  digest BYTEA NOT NULL CHECK (length(digest)=32),
  size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
  status TEXT NOT NULL CHECK (octet_length(status) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, artifact_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, digest),
  CHECK (status IN ('staged','verified','rejected')),
  UNIQUE (project_id, artifact_id, status)
);

-- Maps an exact build and module identity/architecture to a verified artifact.
CREATE TABLE build_modules (
  project_id UUID NOT NULL,
  build_id UUID NOT NULL,
  module_id UUID NOT NULL,
  binary_identity TEXT NOT NULL CHECK (octet_length(binary_identity) BETWEEN 1 AND 256),
  architecture TEXT NOT NULL CHECK (octet_length(architecture) BETWEEN 1 AND 256),
  artifact_id UUID NOT NULL,
  artifact_status TEXT NOT NULL CHECK (octet_length(artifact_status) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, build_id, module_id),
  UNIQUE (project_id, build_id, binary_identity, architecture),
  UNIQUE (project_id, build_id, module_id, artifact_id),
  FOREIGN KEY (project_id, build_id) REFERENCES builds (project_id, build_id) ON DELETE RESTRICT,
  CHECK (artifact_status='verified'),
  FOREIGN KEY (project_id, artifact_id, artifact_status) REFERENCES artifacts (project_id, artifact_id, status) ON DELETE RESTRICT
);

-- Original filtered frame in report order, associated with the exact module.
CREATE TABLE stack_frames (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  frame_no BIGINT NOT NULL CHECK (frame_no >= 0),
  build_id UUID,
  module_id UUID,
  raw_frame TEXT NOT NULL CHECK (octet_length(raw_frame) <= 262144 AND jsonb_typeof(raw_frame::jsonb)='object'),
  PRIMARY KEY (project_id, event_id, frame_no),
  CHECK (frame_no < 256),
  UNIQUE (project_id, event_id, frame_no, build_id, module_id),
  FOREIGN KEY (project_id, event_id) REFERENCES events (project_id, event_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, build_id, module_id) REFERENCES build_modules (project_id, build_id, module_id) ON DELETE RESTRICT,
  CHECK ((build_id IS NULL)=(module_id IS NULL))
);

-- Append versioned derived frames without replacing the original.
CREATE TABLE symbolication_results (
  project_id UUID NOT NULL,
  event_id UUID NOT NULL,
  frame_no BIGINT NOT NULL CHECK (frame_no >= 0),
  build_id UUID NOT NULL,
  module_id UUID NOT NULL,
  artifact_id UUID NOT NULL,
  adapter_version TEXT NOT NULL CHECK (octet_length(adapter_version) BETWEEN 1 AND 256),
  resolved_frame TEXT NOT NULL CHECK (octet_length(resolved_frame) <= 262144 AND jsonb_typeof(resolved_frame::jsonb)='object'),
  PRIMARY KEY (project_id, event_id, frame_no, adapter_version),
  FOREIGN KEY (project_id, event_id, frame_no, build_id, module_id) REFERENCES stack_frames (project_id, event_id, frame_no, build_id, module_id) ON DELETE CASCADE,
  FOREIGN KEY (project_id, build_id, module_id, artifact_id) REFERENCES build_modules (project_id, build_id, module_id, artifact_id) ON DELETE RESTRICT
);

-- Versioned flow definition.
CREATE TABLE flow_definitions (
  project_id UUID NOT NULL,
  definition_id UUID NOT NULL,
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, definition_id, version),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
);

-- Flow execution pinned to definition version.
CREATE TABLE flow_instances (
  project_id UUID NOT NULL,
  flow_id UUID NOT NULL,
  definition_id UUID NOT NULL,
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  session_id UUID,
  started_at BIGINT NOT NULL,
  ended_at BIGINT,
  PRIMARY KEY (project_id, flow_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, definition_id, version) REFERENCES flow_definitions (project_id, definition_id, version) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, session_id) REFERENCES sessions (project_id, session_id) ON DELETE RESTRICT,
  CHECK (ended_at IS NULL OR ended_at >= started_at)
);

-- Ordered transitions in a flow instance.
CREATE TABLE flow_steps (
  project_id UUID NOT NULL,
  flow_id UUID NOT NULL,
  step_no BIGINT NOT NULL CHECK (step_no >= 0),
  step_name TEXT NOT NULL CHECK (octet_length(step_name) BETWEEN 1 AND 256),
  occurred_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, flow_id, step_no),
  FOREIGN KEY (project_id, flow_id) REFERENCES flow_instances (project_id, flow_id) ON DELETE CASCADE
);

-- Metric, normalized dimensions and unit identify a series.
CREATE TABLE metric_series (
  project_id UUID NOT NULL,
  series_id UUID NOT NULL,
  metric TEXT NOT NULL CHECK (octet_length(metric) BETWEEN 1 AND 256),
  dimensions TEXT NOT NULL CHECK (octet_length(dimensions) <= 1024 AND jsonb_typeof(dimensions::jsonb)='object'),
  unit TEXT NOT NULL CHECK (octet_length(unit) BETWEEN 1 AND 256),
  PRIMARY KEY (project_id, series_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  UNIQUE (project_id, metric, dimensions, unit)
);

-- Replay-safe sample contribution to a scoped series.
CREATE TABLE metric_samples (
  project_id UUID NOT NULL,
  series_id UUID NOT NULL,
  sample_key TEXT NOT NULL CHECK (octet_length(sample_key) BETWEEN 1 AND 256),
  observed_at BIGINT NOT NULL,
  value DOUBLE PRECISION NOT NULL CHECK (value BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
  population BIGINT NOT NULL CHECK (population >= 0),
  PRIMARY KEY (project_id, series_id, sample_key),
  FOREIGN KEY (project_id, series_id) REFERENCES metric_series (project_id, series_id) ON DELETE RESTRICT
);

-- One mergeable histogram per series, resolution and UTC window.
CREATE TABLE metric_rollups (
  project_id UUID NOT NULL,
  series_id UUID NOT NULL,
  window_start BIGINT NOT NULL,
  window_us BIGINT NOT NULL CHECK (window_us > 0),
  population BIGINT NOT NULL CHECK (population >= 0),
  total DOUBLE PRECISION NOT NULL CHECK (total BETWEEN -1.7976931348623157e308 AND 1.7976931348623157e308),
  PRIMARY KEY (project_id, series_id, window_us, window_start),
  FOREIGN KEY (project_id, series_id) REFERENCES metric_series (project_id, series_id) ON DELETE RESTRICT
);

-- Span identity and optional parent belong to the same trace.
CREATE TABLE spans (
  project_id UUID NOT NULL,
  trace_id TEXT NOT NULL CHECK (trace_id ~ '^[0-9a-f]{32}$' AND trace_id<>'00000000000000000000000000000000'),
  span_id TEXT NOT NULL CHECK (span_id ~ '^[0-9a-f]{16}$' AND span_id<>'0000000000000000'),
  parent_span_id TEXT CHECK (parent_span_id ~ '^[0-9a-f]{16}$' AND parent_span_id<>'0000000000000000'),
  started_at BIGINT NOT NULL,
  duration_us BIGINT NOT NULL CHECK (duration_us >= 0),
  reported_parent TEXT CHECK (reported_parent ~ '^[0-9a-f]{16}$' AND reported_parent<>'0000000000000000'),
  PRIMARY KEY (project_id, trace_id, span_id),
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT,
  CHECK (parent_span_id IS NULL OR parent_span_id <> span_id),
  FOREIGN KEY (project_id, trace_id, parent_span_id) REFERENCES spans (project_id, trace_id, span_id) DEFERRABLE INITIALLY DEFERRED
);

-- Filtered log record with optional trace correlation.
CREATE TABLE logs (
  project_id UUID NOT NULL,
  log_id UUID NOT NULL,
  trace_id TEXT CHECK (trace_id ~ '^[0-9a-f]{32}$' AND trace_id<>'00000000000000000000000000000000'),
  occurred_at BIGINT NOT NULL,
  severity TEXT NOT NULL CHECK (octet_length(severity) BETWEEN 1 AND 256),
  body TEXT NOT NULL CHECK (octet_length(body) <= 262144 AND jsonb_typeof(body::jsonb)='object'),
  PRIMARY KEY (project_id, log_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id) ON DELETE RESTRICT
);

-- Versioned rule definition.
CREATE TABLE alert_rules (
  project_id UUID NOT NULL,
  rule_id UUID NOT NULL,
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  definition TEXT NOT NULL CHECK (octet_length(definition) <= 262144 AND jsonb_typeof(definition::jsonb)='object'),
  PRIMARY KEY (project_id, rule_id, version),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT
);

-- Single active incident per rule/condition; closure allows reopening.
CREATE TABLE alert_incidents (
  project_id UUID NOT NULL,
  incident_id UUID NOT NULL,
  rule_id UUID NOT NULL,
  version TEXT NOT NULL CHECK (octet_length(version) BETWEEN 1 AND 256),
  condition_key TEXT NOT NULL CHECK (octet_length(condition_key) BETWEEN 1 AND 256),
  opened_at BIGINT NOT NULL,
  closed_at BIGINT,
  PRIMARY KEY (project_id, incident_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, rule_id, version) REFERENCES alert_rules (project_id, rule_id, version) ON DELETE RESTRICT,
  CHECK (closed_at IS NULL OR closed_at >= opened_at)
);

-- Unique delivery intent written in the transition transaction.
CREATE TABLE outbox (
  project_id UUID NOT NULL,
  outbox_id UUID NOT NULL,
  incident_id UUID NOT NULL,
  transition_key TEXT NOT NULL CHECK (octet_length(transition_key) BETWEEN 1 AND 256),
  created_at BIGINT NOT NULL,
  payload TEXT NOT NULL CHECK (octet_length(payload) <= 262144 AND jsonb_typeof(payload::jsonb)='object'),
  PRIMARY KEY (project_id, outbox_id),
  FOREIGN KEY (project_id) REFERENCES projects (project_id) ON DELETE RESTRICT,
  FOREIGN KEY (project_id, incident_id) REFERENCES alert_incidents (project_id, incident_id) ON DELETE RESTRICT,
  UNIQUE (project_id, transition_key)
);

-- Mergeable signed base-two bins for one rollup window. Bin zero represents zero.
CREATE TABLE metric_buckets (
  project_id UUID NOT NULL,
  series_id UUID NOT NULL,
  window_us BIGINT NOT NULL CHECK (window_us > 0),
  window_start BIGINT NOT NULL,
  bin BIGINT NOT NULL,
  population BIGINT NOT NULL CHECK (population >= 0),
  PRIMARY KEY (project_id, series_id, window_us, window_start, bin),
  FOREIGN KEY (project_id, series_id, window_us, window_start) REFERENCES metric_rollups (project_id, series_id, window_us, window_start) ON DELETE CASCADE
);

ALTER TABLE events ADD FOREIGN KEY (project_id, event_id) REFERENCES event_payloads (project_id, event_id) DEFERRABLE INITIALLY DEFERRED;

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

CREATE FUNCTION reject_history_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'immutable record'; END $$;
CREATE TRIGGER audit_logs_update BEFORE UPDATE ON audit_logs FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER audit_logs_delete BEFORE DELETE ON audit_logs FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER security_events_update BEFORE UPDATE ON security_events FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER security_events_delete BEFORE DELETE ON security_events FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER event_payloads_update BEFORE UPDATE ON event_payloads FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER events_update BEFORE UPDATE OF project_id,event_id,wire_id,event_type,schema_version,sdk_name,occurred_at,received_at ON events FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER stack_frames_update BEFORE UPDATE OF raw_frame ON stack_frames FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER symbolication_results_update BEFORE UPDATE ON symbolication_results FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER grant_revoke_only BEFORE UPDATE ON grants FOR EACH ROW WHEN (OLD.revoked_audit_id IS NOT NULL OR NEW.revoked_audit_id IS NULL OR OLD.org_id<>NEW.org_id OR OLD.project_id<>NEW.project_id OR OLD.user_id<>NEW.user_id OR OLD.role_id<>NEW.role_id OR OLD.permission<>NEW.permission) EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER grant_no_delete BEFORE DELETE ON grants FOR EACH ROW EXECUTE FUNCTION reject_history_change();
CREATE TRIGGER fingerprint_reconcile BEFORE UPDATE ON issue_fingerprints FOR EACH ROW WHEN (NEW.audit_id=OLD.audit_id OR NEW.project_id<>OLD.project_id OR NEW.strategy<>OLD.strategy OR NEW.version<>OLD.version OR NEW.signature<>OLD.signature) EXECUTE FUNCTION reject_history_change();
CREATE UNIQUE INDEX series_dimensions_semantic ON metric_series(project_id,metric,(dimensions::jsonb),unit);

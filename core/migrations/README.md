# FND-007 relational foundation

Version 1 defines 37 domain tables plus the migration ledger. The [SQLite DDL](sqlite/001_foundation.sql) and [PostgreSQL DDL](postgres/001_foundation.sql) are the executable references for keys, indexes, checks, triggers and referential actions. Apply the matching embedded script with `migrations.Apply(ctx, db, driverName)` against a dedicated argOS database. Every connection in a SQLite pool needs foreign keys enabled; use a local WAL volume and FULL synchronization. PostgreSQL requires durable commit settings.

The initial migration is for a new database. Version and engine-specific SHA-256 are recorded in the same transaction as the DDL; replay verifies the ledger. An existing unrelated or unversioned schema needs a separately planned import. Before an operational cutover, take a coherent snapshot, verify a restore in an isolated database, compare row counts, receipt digests and constraints, and keep the previous database available until writes resume. A rollback after new writes requires reconciliation.

## Column dictionary

Each entry lists every physical column in definition order. A question mark means nullable; all other domain columns are required. Logical UUIDs use PostgreSQL UUID or checked lowercase text in SQLite STRICT tables. UTC timestamps and intervals are signed 64-bit microseconds; counts are nonnegative and positive intervals exceed zero. Digests are exactly 32 binary bytes. Trace and span IDs use nonzero lowercase hexadecimal. Labels occupy 1–256 UTF-8 bytes. JSON objects use validated text up to 256 KiB to preserve canonical event bytes. Series dimensions use a 1 KiB bounded object; emit canonical scalar labels in sorted key order. Real values must be finite.

| Table | Purpose | Columns and logical types |
|---|---|---|
| schema_migrations | Applied version and SHA-256 of the embedded SQL. | `version:integer`, `checksum:text` |
| organizations | Organization tenancy root. | `org_id:uuid`, `name:label` |
| projects | Project tenancy root; slugs belong to an organization. | `project_id:uuid`, `org_id:uuid`, `slug:label` |
| users | Server identity; normalized login identifier is unique. | `user_id:uuid`, `identity_key:label` |
| memberships | One membership per organization and user. | `org_id:uuid`, `user_id:uuid` |
| roles | Named authorization role within an organization. | `org_id:uuid`, `role_id:uuid`, `name:label` |
| audit_logs | Append-only record of a server action. Actor may be a system principal. | `org_id:uuid`, `audit_id:uuid`, `actor:label`, `action:label`, `result:label`, `resource:label`, `recorded_at:time` |
| security_events | Append-only security observation linked to an audit entry. | `org_id:uuid`, `security_id:uuid`, `audit_id:uuid`, `category:label` |
| grants | Project-scoped role permission; revocation references an audit entry. | `org_id:uuid`, `project_id:uuid`, `user_id:uuid`, `role_id:uuid`, `permission:label`, `revoked_audit_id:uuid?`, `grant_id:integer` |
| environments | Deployment environment. | `project_id:uuid`, `environment_id:uuid`, `name:label` |
| releases | Release label in a project. | `project_id:uuid`, `release_id:uuid`, `version:label` |
| builds | Exact binary build identity; multiple builds may share a release. | `project_id:uuid`, `build_id:uuid`, `release_id:uuid`, `binary_identity:label` |
| credentials | Fingerprints only for ingestion keys, management tokens and login sessions. Project and user ownership are checked in organization scope. | `org_id:uuid`, `credential_id:uuid`, `project_id:uuid?`, `user_id:uuid?`, `kind:label`, `fingerprint:digest`, `expires_at:time`, `revoked_at:time?` |
| sessions | Observed session; an unknown end remains nullable. | `project_id:uuid`, `session_id:uuid`, `started_at:time`, `ended_at:time?`, `state:label` |
| traces | Project-scoped W3C trace. | `project_id:uuid`, `trace_key:uuid`, `trace_id:trace`, `started_at:time` |
| events | Immutable list metadata. Exactly one filtered body per event at commit. | `project_id:uuid`, `event_id:uuid`, `wire_id:label`, `event_type:label`, `schema_version:label`, `sdk_name:label`, `occurred_at:time`, `received_at:time`, `processed_at:time?`, `environment_id:uuid?`, `release_id:uuid?`, `session_id:uuid?`, `trace_id:trace?` |
| event_payloads | Canonical filtered event JSON; removed with its metadata. | `project_id:uuid`, `event_id:uuid`, `body:json` |
| event_dedup | Canonical receipt retained independently from event storage. | `project_id:uuid`, `event_id:uuid`, `digest:digest`, `received_at:time`, `expires_at:time` |
| jobs | Project-local durable processing intent; lease times use storage time. | `project_id:uuid`, `job_id:uuid`, `job_type:label`, `idempotency_key:label`, `state:label`, `lease_until:time?`, `lease_owner:label?`, `fencing_token:count`, `next_attempt_at:time`, `attempt:count`, `priority:integer`, `last_error:label?` |
| issues | Stable incident identity; status timeline is indexed. | `project_id:uuid`, `issue_id:uuid`, `status:label`, `updated_at:time` |
| issue_fingerprints | Versioned strategy/signature mapping. Reconciliation references an audit entry from the same organization. | `project_id:uuid`, `strategy:label`, `version:label`, `signature:label`, `issue_id:uuid`, `org_id:uuid`, `audit_id:uuid` |
| issue_occurrences | One active issue association per event. | `project_id:uuid`, `event_id:uuid`, `issue_id:uuid` |
| artifacts | Content-addressed verified object metadata. | `project_id:uuid`, `artifact_id:uuid`, `digest:digest`, `size_bytes:count`, `status:label` |
| build_modules | Maps an exact build and module identity/architecture to a verified artifact. | `project_id:uuid`, `build_id:uuid`, `module_id:uuid`, `binary_identity:label`, `architecture:label`, `artifact_id:uuid`, `artifact_status:label` |
| stack_frames | Original filtered frame in report order, associated with the exact module. | `project_id:uuid`, `event_id:uuid`, `frame_no:count`, `build_id:uuid?`, `module_id:uuid?`, `raw_frame:json` |
| symbolication_results | Append versioned derived frames without replacing the original. | `project_id:uuid`, `event_id:uuid`, `frame_no:count`, `build_id:uuid`, `module_id:uuid`, `artifact_id:uuid`, `adapter_version:label`, `resolved_frame:json` |
| flow_definitions | Versioned flow definition. | `project_id:uuid`, `definition_id:uuid`, `version:label` |
| flow_instances | Flow execution pinned to definition version. | `project_id:uuid`, `flow_id:uuid`, `definition_id:uuid`, `version:label`, `session_id:uuid?`, `started_at:time`, `ended_at:time?` |
| flow_steps | Ordered transitions in a flow instance. | `project_id:uuid`, `flow_id:uuid`, `step_no:count`, `step_name:label`, `occurred_at:time` |
| metric_series | Metric, normalized dimensions and unit identify a series. | `project_id:uuid`, `series_id:uuid`, `metric:label`, `dimensions:dimensions`, `unit:label` |
| metric_samples | Replay-safe sample contribution to a scoped series. | `project_id:uuid`, `series_id:uuid`, `sample_key:label`, `observed_at:time`, `value:real`, `population:count` |
| metric_rollups | One mergeable histogram per series, resolution and UTC window. | `project_id:uuid`, `series_id:uuid`, `window_start:time`, `window_us:positive`, `population:count`, `total:real` |
| span_sources | Associates a source event with one span projection. | `project_id:uuid`, `event_id:uuid`, `trace_id:trace`, `span_id:span` |
| spans | Span identity and optional parent belong to the same trace. | `project_id:uuid`, `trace_id:trace`, `span_id:span`, `parent_span_id:span?`, `started_at:time`, `duration_us:count`, `reported_parent:span?` |
| logs | Filtered log record with optional trace correlation. | `project_id:uuid`, `log_id:uuid`, `trace_id:trace?`, `occurred_at:time`, `severity:label`, `body:json`, `reported_trace_id:trace?`, `reported_span_id:span?` |
| alert_rules | Versioned rule definition. | `project_id:uuid`, `rule_id:uuid`, `version:label`, `definition:json` |
| alert_incidents | Single active incident per rule/condition; closure allows reopening. | `project_id:uuid`, `incident_id:uuid`, `rule_id:uuid`, `version:label`, `condition_key:label`, `opened_at:time`, `closed_at:time?` |
| outbox | Unique delivery intent written in the transition transaction. | `project_id:uuid`, `outbox_id:uuid`, `incident_id:uuid`, `transition_key:label`, `created_at:time`, `payload:json` |
| metric_buckets | Mergeable signed base-two bins for one rollup window. Bin zero represents zero. | `project_id:uuid`, `series_id:uuid`, `window_us:positive`, `window_start:time`, `bin:time`, `population:count` |

## Operational choices

- Event metadata and filtered JSON have reciprocal scoped keys. The reverse key is checked at commit. Deleting raw metadata removes its payload and dependent occurrence/frames. The receipt has its own expiry. The initial Go adapter keeps receipts for eight days (seven-day SDK retry horizon plus one day of margin). Pruning operations have a project scope and bounded batch size; active processing jobs protect raw events. A finished processing job is removed once its event is gone and its receipt has expired, which releases the receipt.
- Ingestion records the declared event time separately from server receipt time. Optional normalized environment, release, session and trace relationships can be populated when resolved. Unresolved correlations survive in the filtered source JSON. `reported_parent` can identify an absent remote parent; `parent_span_id` identifies a local parent in the same trace.
- A metric sample is keyed independently of its observation time. A transaction inserts it once, then updates the minute rollup and its histogram bins. A conflicting retry fails. The reference writer counts one observation per sample; counts from unsampled population streams require their own contributions. Histogram bin zero holds zero, other bins encode the sign and base-two exponent. Merge matching bins and counts across compatible windows.
- Opening or closing an incident and recording its notification intent must use the same transaction. An active condition and an outbox transition each have a scoped unique key. Audit and security history reject ordinary updates and deletes. Authentication credentials share a table with typed ownership and only their fingerprints.
- Run `go test -race -count=1 -tags=integration ./...` from `core/`. Tests use disposable databases. SQLite restores a coherent VACUUM snapshot; PostgreSQL restores a custom-format dump to a second private cluster. Query-plan tests check eligibility of the chronological events index (sequential scans are disabled for the tiny PostgreSQL fixture). Production scale and partition thresholds require measurements.

Migration 2 adds the attempt counter with a zero default for existing jobs. Job leases use the database clock. The job retry policy provides bounded exponential equal jitter and a default budget of ten attempts. The initial default spans 2 to 300 seconds and can be configured per job type. A trusted Retry-After is a minimum up to 30 days. Failed tasks use the fenced attempt and the storage clock. Expired-lease recovery applies the policy independently per task in bounded batches scoped by project and type. Each conditional update commits separately, and the returned count includes successful updates if a later update fails. Worker scheduling and external effects remain open.

Migration 3 removes a log projection when its source log event is deleted. Existing event and log rows are preserved during migration.

Migration 4 retains the reported trace identifier for log projections, restores correlations for existing projected events, and resolves matching traces within the same project. A bounded reconciliation pass also repairs concurrent insert races.

Migration 5 records the source event of each span and removes its projection when the source is deleted. Migration 6 retains reported log span IDs and exposes `logs_with_span` for project- and trace-scoped correlation, including late-arriving spans.

Migration 7 adds a project-scoped index on the filtered error type in event payloads for similarity candidate selection.

Migration 8 adds explicit permission scopes for management tokens. A scope is effective only alongside the token owner’s matching unrevoked project grant.

Migration 9 adds a priority from 0 to 100 with default 0 for existing jobs. Ready jobs gain one priority point per minute since their next-attempt time within their project and job type.

Migration 10 adds a bounded public error classification to failed jobs. Raw error text is not stored.

Migration 11 adds encrypted TOTP factors, replay and rate-limit state, and credential-bound MFA evidence. The encryption key is supplied outside the database.

Migration 12 adds token scopes for job cancellation and replay and preserves existing token permissions.

Migration 13 adds server-side management session records with hashed session and CSRF secrets, inactivity and absolute expiry, and a scoped source credential.

Migration 14 adds per-user password hashes, random salts and bounded failed-attempt state.

Migration 15 associates collection keys with one server-selected project and environment. Its composite foreign keys prevent a scope from referring to another project's credential or environment. The deduplication receipt retains the environment after raw-event retention, so retries cannot silently cross environment boundaries.

Migration 17 keeps revoked grants as history under a surrogate key and allows only one active grant per project, member, role and permission, so that access can be granted again.

Migration 16 adds explicit `issues.triage` and `events.export` credential permissions while preserving existing permissions.

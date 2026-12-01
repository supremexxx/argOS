# Changelog

## Unreleased

No version has been released.

- Version 1 telemetry envelope, acknowledgment and privacy contracts, with JavaScript, Swift and JVM wire fixtures.
- Relational schema for SQLite and PostgreSQL, durable job queue with fenced leases and retries.
- HTTPS ingestion server with collection keys and a per-project privacy catalog.
- Local administration: instance initialization, projects, environments, keys, tokens, passwords and MFA.
- Worker for logs, spans, and exact grouping of errors and crashes.
- TLS management API with resource authorization, browser sessions, triage and audited export.
- Retention command, liveness and readiness probes, end-to-end pipeline test.
- Draft JavaScript SDK for Node and browsers: error capture and delivery.
- Draft public SDK contract and shared conformance vectors for privacy and delivery.
- Draft Swift SDK for iOS: consent, error, exception and log capture, privacy filter, persistent queue, delivery and a test application.
- Draft Android SDK with the same scope, and a test application.
- Breadcrumbs, screens, attributes, lifecycle events and sessions in the Swift and Android SDKs, with shared session vectors.
- Opt-in device context (system, version, model) in the privacy contract and ingestion filter.
- Opt-in system diagnostics and hang detection in the Swift and Android SDKs: MetricKit, Android exit reasons and main-thread watchdogs.
- Crash grouping by module build and offset when no name is known, and opt-in build identifiers in the privacy contract.
- Opt-in network capture by route template and performance measures in the Swift and Android SDKs, with shared route vectors.
- SDK queues drop measures before other events, and crashes and errors last.
- Traces with W3C identifiers and consistent sampling, flows with inferred abandonment, and named events in the Swift and Android SDKs, with shared vectors.
- Opt-in remote configuration that can only switch modules off and lower limits, read from a new ingestion route fed by a per-project file.
- Opt-in counters of the SDK itself (`sdk.diagnostic`) in the Swift and Android SDKs, a benchmark harness comparing the Test Lab with and without the SDK, an end-to-end scenario that kills the app in the middle of its writes, a compatibility table, and CI jobs for the Swift and Android unit tests.
- Draft dashboard for sign-in, incidents and triage.
- Project roles, request limits, session replacement at sign-in, further organizations.
- Credential rotation with overlap, secrets from files, MFA re-encryption, audit reading, project export and deletion.
- Single-use web bootstrap, MFA recovery codes and passkey sign-in.
- Ingestion gateway in Go, single server executable with versioned configuration, trusted proxies and internal metrics.
- Processing of every event type, normalized measurements and minute, hour and day aggregates with their retention.
- Authorization matrix over every resource operation, linting and dependency analysis in CI.
- Administration of members, environments, collection keys, projects and audit through the API.
- Sign-in limits shared between replicas and cursor key replacement.
- No published SDK packages or production distributions yet.

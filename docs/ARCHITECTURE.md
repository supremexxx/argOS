# Architecture reference

Design baseline: v2.0.1. LOT-01 now includes executable protocol and [Go domain contracts](../core/README.md). Design decisions remain subject to approval and experimental validation.

## Runtime

SDK → HTTPS gateway → validation and privacy filtering → atomic durable event, deduplication and job transaction → asynchronous processing → query API → dashboard. ACK only after durable commit. Native JSON/GZIP protocol and separate OTLP endpoints.

Go modular monolith; isolated symbolication workers. SQLite/WAL standalone on local disk; PostgreSQL advanced with shared artifact storage. Domain repositories and common contract tests. React/TypeScript/Vite dashboard bundled with server. No required external service.

## Invariants

Project-scoped authorization on every resource; public ingestion keys cannot read data. Stable event IDs and bounded deduplication. No secrets in telemetry; filter before local persistence and server storage. Preserve raw frames and version symbolication results. Preliminary grouping must not await symbols; audited reconciliation. Separate unbiased counters from sampled detail. Explicit event/received/processed time. Persistent alert outbox and bounded retries. No production claims before release gates.

## Planned modules

Core: identity, authorization, projects, gateway, ingestion, jobs, storage, processing, privacy, artifacts, releases, symbolication, grouping, metrics, sessions, flows, network, tracing, logs, devices, alerting, notifications, retention, audit, health, management.

SDKs: Android, Swift, JavaScript, React Native, Flutter, Go, Python, .NET, JVM. Dedicated synthetic Test Labs only.

## Open decisions

License and name clearance, formal ADR approval, toolchain versions, executable schema/API contracts, database migrations, platform capability matrix, measured performance and security validation.

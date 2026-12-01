# Repository structure

What exists today. The design baseline proposes further directories (`cli/`, `deployments/`, `benchmarks/`, `examples/`, `tools/`); they are created when they have content.

| Path | Responsibility |
|---|---|
| `core/cmd/` | Executables: `argos-server`, and the separate `argos-management`, `argos-worker`, `argos-retention` and `argos-token` |
| `core/internal/` | Go modules listed below |
| `core/migrations/` | Versioned SQLite and PostgreSQL schema |
| `core/contracttest/` | Dependency-boundary and decision tests |
| `protocol/` | Versioned JSON schemas, JavaScript reference contracts, OpenAPI description and fixtures |
| `dashboard/` | React and TypeScript web interface |
| `sdks/javascript/` | JavaScript SDK draft |
| `sdks/swift/` | Swift SDK draft, a Swift package |
| `sdks/android/` | Android SDK draft, a Gradle project with its test application |
| `ingestion/` | Node reference of the gateway, used for comparison only |
| `tests/` | Cross-component tests: conformance, durability, ingestion, SDK, end to end |
| `docs/` | Architecture, decision records and progress |
| `scripts/`, `.github/` | Local checks, templates and CI |

## Core modules

Domain packages declare contracts and rules and import no transport, SQL or driver. `bootstrap` assembles; `transport` handles HTTP; `storage` implements persistence. `core/contracttest` fails when a domain package imports the database, the network or the HTTP packages, or an adapter.

| Package in `internal/` | Responsibility |
|---|---|
| `platform` | Error codes, clock, secrets from files |
| `config` | Server settings and their priority |
| `identity`, `authorization` | Principals, passwords, second factors, role policy |
| `contract`, `privacy`, `ingestion` | Schema validation, filtering, envelope decoding and acknowledgment |
| `events`, `jobs`, `grouping`, `normalize` | Event repository, queue state machine, signatures, measurements |
| `metrics`, `alerting`, `artifacts`, `symbolication` | Contracts for later lots |
| `telemetry` | Internal counters of the running process |
| `transport` | HTTP handlers, sessions, rate limits, dashboard files |
| `storage/sqlstore`, `storage/processing`, `storage/worker` | SQL for both engines, projections, job execution |
| `bootstrap` | Composition of handlers and of the server |

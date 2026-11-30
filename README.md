# argOS

**Your applications. Your infrastructure. Your data.**

argOS is an independent, planned open-source, self-hosted application observability platform and cross-platform SDK ecosystem.

## Project status

Technical foundations are in progress. The repository contains a versioned telemetry-envelope contract and its checks; no runtime, SDK or production-ready distribution exists yet.

The [Core contracts](core/README.md) include Go interfaces and an executable ingestion and repository reference for SQLite and PostgreSQL.

## Development checks

To run the foundation checks, use the Node version in `.nvmrc`, then run `npm ci --ignore-scripts`, `npm test` and `npm run check`.

Run `npm run test:interop` on macOS for the JavaScript, Swift and JVM wire-format matrix. See the [conformance suite](tests/conformance/README.md) for prerequisites and offline use.

Run `npm run test:durability` for the native ACK storage contract. It uses Node SQLite and a private temporary PostgreSQL cluster. Run as a non-root user with PostgreSQL server tools accessible through `pg_config --bindir`.

Run `npm run test:e2e` for the path from instance initialization through ingestion, the error worker and an authorized incident read, on SQLite and PostgreSQL. It needs the Go version in `core/go.mod` with a C compiler, OpenSSL and the same PostgreSQL server tools.

## Planned capabilities

- Crash reporting, error grouping and symbolication
- Performance, network, traces, logs, sessions and flows
- Local anomaly detection and alerting
- Project-scoped dashboards and access control
- Standalone SQLite and Advanced PostgreSQL deployments
- Native and cross-platform SDKs

## Architecture

Go modular core, React/TypeScript dashboard, versioned JSON/GZIP telemetry over HTTPS, separate OTLP interoperability. No mandatory external cloud service.

See [architecture](docs/ARCHITECTURE.md), [roadmap](ROADMAP.md), [contribution guidelines](CONTRIBUTING.md) and [security policy](SECURITY.md).

## License

Apache-2.0 is proposed but not yet formally adopted. This repository does not currently grant an open-source license. Do not assume redistribution rights before a license is published.

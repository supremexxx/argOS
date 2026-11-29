# argOS

**Your applications. Your infrastructure. Your data.**

argOS is an independent, planned open-source, self-hosted application observability platform and cross-platform SDK ecosystem.

## Project status

Pre-development architecture and planning. No runtime, SDK or production-ready distribution exists yet.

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

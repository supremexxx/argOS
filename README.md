# argOS

**Your applications. Your infrastructure. Your data.**

argOS is an independent, planned open-source, self-hosted application observability platform and cross-platform SDK ecosystem.

## Project status

Pre-release, under active development. There is no supported version, published SDK or packaged distribution, and no security audit. Do not use it in production.

What runs from source today, on SQLite and PostgreSQL:

| Component | Current scope |
|---|---|
| `argos-server` (Go) | One process with the ingestion gateway, management API, event processing, retention and internal metrics, configured by flags, environment or file |
| Ingestion gateway | Authenticated native JSON/GZIP envelopes over HTTPS, per-project privacy catalog, per-event acknowledgment after a durable commit |
| `argos-token` (Go) | First initialization or single-use web bootstrap, organizations, projects, roles, keys, tokens, passwords, MFA and recovery codes, audit, export and deletion |
| `argos-worker` (Go) | Logs, spans, exact grouping of errors and crashes, aggregates of every event type |
| `argos-management` (Go) | TLS API for events, incidents, triage, similar errors, job actions, project administration, browser sessions with TOTP or passkeys and audited single-event export |
| [Dashboard](dashboard/README.md) (draft) | Sign-in, incident list and detail, triage |
| `argos-retention` (Go) | Purge of expired raw events, finished jobs, deduplication receipts and aggregates |
| [JavaScript SDK](sdks/javascript/README.md) (draft, Node and browser) | Error capture, filtering before a bounded local queue, delivery with retries |
| [Swift SDK](sdks/swift/README.md) (draft, iOS) | Consent, error, exception and log capture, breadcrumbs, sessions, filtering before a bounded persistent queue, delivery with retries |
| [Android SDK](sdks/android/README.md) (draft, Android 6 and later) | The same scope as the Swift SDK, with full stacks for exceptions |

Not available yet, among others: published SDK packages, native crash capture, alerting, symbolication, metric queries, session views, flows, OTLP and deployment packages.

All labels are redacted unless a project supplies a [privacy catalog](protocol/contracts/v1/PRIVACY.md#native-ingestion-configuration), and grouping depends on it. Commands and their limits are described in the [Core documentation](core/README.md).

## Development checks

To run the foundation checks, use the Node version in `.nvmrc`, then run `npm ci --ignore-scripts`, `npm test` and `npm run check`.

Run `npm run test:interop` on macOS for the JavaScript, Swift and JVM wire-format matrix. See the [conformance suite](tests/conformance/README.md) for prerequisites and offline use.

Run `npm run test:durability` for the native ACK storage contract. It uses Node SQLite and a private temporary PostgreSQL cluster. Run as a non-root user with PostgreSQL server tools accessible through `pg_config --bindir`.

Run `npm run test:e2e` for the path from instance initialization through ingestion, the error worker and an authorized incident read, on SQLite and PostgreSQL, and for the comparison of the Go gateway with its JavaScript reference. It needs the Go version in `core/go.mod` with a C compiler, OpenSSL and the same PostgreSQL server tools.

Run `npm run test:sdk` for the JavaScript SDK; it needs OpenSSL.

Run `npm run test:swift` on macOS with Xcode for the [Swift SDK](sdks/swift/README.md#tests) on an iOS simulator, and `npm run test:ios-e2e` to drive its test application against the server. The latter crashes that application on purpose.

The [Android SDK](sdks/android/README.md#build-and-tests) needs a JDK and the Android SDK: `npm run test:android` for tests and lint, and `npm run test:android-e2e` on a booted emulator, which also crashes its test application on purpose.

Run `npm run lint` for the JavaScript linter. See [contributing](CONTRIBUTING.md#development-standards) for the standards and [repository structure](docs/STRUCTURE.md) for the layout.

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

# Architecture decision records

The design baseline v2.0.1 proposes ADR-001 to ADR-074. The files here record decisions taken while building. On 2026-12-01 the owner delegated technical decisions for lots 01 to 03; a record marked **accepted (delegated)** was taken under that delegation and can be reopened by the owner, and one marked **accepted (owner)** was chosen by the owner. Licensing, naming and publication are not delegated.

| Record | Decision | Status |
|---|---|---|
| [0001](0001-baseline-decisions.md) | Status of the baseline proposals | accepted (delegated) |
| [0002](0002-roles-and-permissions.md) | Project roles and the permissions they grant | accepted (delegated) |
| [0003](0003-sign-in-and-rate-limits.md) | Sign-in over an existing session, request limits | accepted (delegated) |
| [0004](0004-credentials-secrets-and-data.md) | Rotation, secrets, audit, export and deletion | accepted (delegated) |
| [0005](0005-first-owner-recovery-and-passkeys.md) | First owner, recovery codes and passkeys | accepted (delegated) |
| [0006](0006-gateway-in-go.md) | Native ingestion in Go, checked against the JavaScript reference | accepted (delegated) |
| [0007](0007-server-configuration-and-aggregates.md) | Single server, configuration, normalization, aggregates and metrics | accepted (delegated) |
| [0008](0008-administration-api.md) | Administration through the management API | accepted (delegated) |
| [0009](0009-sdk-order-and-conformance.md) | SDK order, minimum versions and shared conformance | accepted (owner) |
| [0010](0010-swift-queue-and-error-reports.md) | Swift queue, delivery pauses and error reports | accepted (owner) |
| [0011](0011-android-sdk.md) | Android SDK structure and error reports | accepted (owner) |
| [0012](0012-context-and-sessions.md) | Device context, breadcrumbs and sessions | accepted (owner) |
| [0013](0013-crashes-and-hangs.md) | Crash and hang reports | accepted (owner) |
| [0014](0014-network-and-performance.md) | Network capture, performance measures and queue priority | accepted (owner) |
| [0015](0015-traces-flows-and-remote-configuration.md) | Traces, flows and remote configuration | accepted (owner) |
| [0016](0016-test-labs-measurements-and-ci.md) | Test Labs, measurements and continuous integration | accepted (owner) |

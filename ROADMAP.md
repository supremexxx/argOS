# Engineering roadmap

Goal: complete production-quality 1.0.0. Technical foundations are in progress. Design baseline v2.0.1 describes 167 initial tasks and 74 proposed ADRs.

| Lot | Scope | Exit evidence |
|---|---|---|
| 01 | Technical foundations | Approved contracts, reproducible builds and CI |
| 02 | Core infrastructure | Durable ingestion and replay tests |
| 03 | Identity and security | Authorization and isolation tests |
| 04 | SDK engineering | Android, Apple and JS conformance |
| 05 | Intelligence engines | Symbolication and grouping validation |
| 06 | Observability | Correct metrics, sessions, traces and flows |
| 07 | Alerting | Persistent detection and notifications |
| 08 | Dashboard | Complete accessible investigation workflows |
| 09 | Platform expansion | Supported SDK capability matrix |
| 10 | Deployment | Installation, upgrade and restore tests |
| 11 | Production validation | Security, load and synthetic Test Labs |
| 12 | Public release | All release gates and signed packages |

Security, testing and documentation are transversal. No dates or performance guarantees are established.

## Lots 01 to 03

Their 37 tasks are tracked in [docs/LOTS-01-03.md](docs/LOTS-01-03.md), which supersedes the older progress paragraphs below where they differ. Decisions are recorded in [docs/adr](docs/adr/README.md).

## LOT-08 progress

A first [dashboard](dashboard/README.md) covers sign-in, the incident list and detail and triage, served by the management server under a restrictive content policy. Project selection, other screens, design system, accessibility audit and embedding in the binary remain open.

## LOT-04 progress

SDK-017 has started with a Node draft of the [JavaScript SDK](sdks/javascript/README.md): consent, pre-persistence filtering, a bounded file queue, per-event delivery decisions and fatal error capture, exercised through the ingestion server and worker. A browser bundle with precompiled validators, a Web Storage queue and same-origin delivery is checked in Chromium. Cross-origin delivery is opt-in through an exact origin list on the ingestion server. Log capture and bounded breadcrumbs are included. Packaging, other browsers, other collectors and measurements remain open.

SDK-001 has a draft [public contract](protocol/contracts/v1/SDK.md) and SDK-002 shared [vectors](protocol/fixtures/v1/sdk) for privacy filtering and delivery decisions, which `npm test` holds to the JavaScript reference. Following [ADR 0009](docs/adr/0009-sdk-order-and-conformance.md), a first [Swift SDK](sdks/swift/README.md) block covers consent, lifecycle, the privacy filter for errors and logs (SDK-008 on iOS) and the delivery decisions, tested on the iOS 27.2 simulator and macOS. A second block adds the persistent queue (SDK-009), transport and retries (SDK-010), Swift errors and uncaught Objective-C exceptions (SDK-004) and a first Test Lab application, driven on that simulator against the server on SQLite and PostgreSQL. [ADR 0010](docs/adr/0010-swift-queue-and-error-reports.md) records the choices made for it. A third block gives the [Android SDK](sdks/android/README.md) the same scope (SDK-003, 004, 008, 009 and 010), tested on Android 6 and Android 16 emulators against the same vectors and server scenarios; [ADR 0011](docs/adr/0011-android-sdk.md) records its choices. A fourth block adds context, breadcrumbs (SDK-007) and the session part of SDK-013 on both platforms, with opt-in device context in the privacy contract and server filter; [ADR 0012](docs/adr/0012-context-and-sessions.md) records its choices. A fifth block adds crash and hang reports (SDK-005 and SDK-006) from the diagnostics of each system and from main-thread watchdogs, and groups unnamed native crashes by build and offset; [ADR 0013](docs/adr/0013-crashes-and-hangs.md) records its choices. It captures no crash with code of its own. Crash delivery by MetricKit was checked by hand on one iPhone with iOS 27.3 (beta); its hang reports and earlier iOS versions are not verified. A sixth block adds network capture (SDK-012) and performance measures (SDK-011) on both platforms, and makes full queues give up the least important events first; [ADR 0014](docs/adr/0014-network-and-performance.md) records its choices. A seventh block adds traces, flows and named events (SDK-013) and remote configuration (SDK-014), with a configuration route on the ingestion server fed by a per-project file; [ADR 0015](docs/adr/0015-traces-flows-and-remote-configuration.md) records its choices. Only traces are sampled. An eighth block adds opt-in counters of the SDK itself (`sdk.diagnostic`), a [benchmark harness](benchmarks) with a first series of measurements on an Android 16 and an Android 6 emulator and an iOS 27 simulator (none on a phone), an end-to-end scenario that kills the app in the middle of its writes, a [compatibility table](sdks/COMPATIBILITY.md), and CI jobs for the Swift and Android unit tests that had not yet run on GitHub; [ADR 0016](docs/adr/0016-test-labs-measurements-and-ci.md) records its choices. The JavaScript SDK comes next.

## LOT-01 progress

FND-002/003/010: the first protocol package uses a pinned Node environment, locked development dependencies, a local test command and a read-only CI workflow. The initial hosted CI passed for commit fe5329f. The remaining toolchains and current local changes still need hosted CI evidence.

FND-004: the draft schema checks common fields and payloads for all 27 native event types in TPS-001. The wire validator accepts UTF-8 JSON and GZIP and applies the size, count and depth limits before schema validation. The SDK queue and server storage boundaries exercise the privacy contract with synthetic data. JavaScript, Swift and JVM reference codecs exchange the shared fixtures in both directions with semantic and rejection checks at every hop. Production SDK integration, device execution and contract approval remain open.

Call `inspectWireBatch(bytesOrAsyncByteStream, encoding)` in `protocol/contracts/v1/wire-envelope.mjs` for a native body. The default encoding is `identity`. For `gzip`, the proposed transmitted cap is 5 MiB + 64 KiB to allow framing overhead. All GZIP members share one 5 MiB decoded budget. The decoder verifies member integrity and rejects trailing junk. The full decoded byte count includes whitespace.

Within the envelope, each of at most 100 events has a 256 KiB UTF-8 budget, from its first token through its last, including internal whitespace and escapes. Duplicate decoded keys, keys with unpaired surrogates, numeric overflow and excess bytes in an individual event yield errors at its batch index. Invalid framing, syntax, UTF-8, envelope-level ambiguity or excessive nesting reject the batch. The proposed depth convention counts each nested object or array, with the envelope root and each event root starting at one and an inclusive ceiling of ten. The result reports validation errors and grants no acknowledgment of persistence.

Wire choices for review include the major.minor version string, application and payload field names, durations in milliseconds, coverage as a fraction and a 128-byte UTF-8 budget for logical names. The validator checks the custom formats `uint64-decimal` and `name-128-bytes` and rejects a span that names itself as parent. Event timestamps, session and trace identifiers, log severity and optional scalar context use the common event fields. The flow event type identifies the transition. Native SDKs must supply normalized routes and filtered text before local persistence.

FND-005: the proposed [native ACK and retry contract](protocol/contracts/v1/ACK.md) has per-ID fixtures, SDK decision tests and isolated SQLite/PostgreSQL transaction tests. Production queue integration, measured deduplication retention and owner approval remain open.

FND-006: the [internal Core contracts](core/README.md) define the 13 domain boundaries in Go, with shared transaction, read and cancellation tests against SQLite and PostgreSQL. The Go ingestion service consumes typed FND-004 inputs and produces domain outcomes for the FND-005 transport adapter. Runtime wiring and business engine implementations remain open. FND-001, FND-008 and FND-009 remain open.

FND-007: the [relational schema and column dictionary](core/migrations/README.md) cover the foundation domains. The Go repository uses the versioned migration on both engines. Shared integration checks exercise tenant isolation, retention, concurrent replay, transaction rollback, restore and index eligibility. Partitioning and operational cutover remain deployment decisions.

FND-008: database-backed claims, fenced leases, attempts, expiry recovery and transactional database completion are implemented. Configurable exponential retry with equal jitter is available for explicit failures, with bounded diagnostic categories and permanent handling for validation failures. Expired-lease recovery also supports per-task jitter in bounded project/type batches. Audited cancellation and replay are implemented at the storage boundary. A scoped single-job worker integrates recovery, renewal, completion and cooperative shutdown. The worker bootstrap validates configuration, checks the database, applies migrations and runs a supplied handler. The worker executable processes log.entry, trace.span, error.exception, error.handled and crash.* events with idempotent projections, project-scoped correlation and initial exact error and crash grouping, leaving other event families queued. One worker can process all of these types for a project. Within each project and job type, ready jobs use priority and age-based scheduling. Other event processors, complete authorization enforcement and external-effect handling remain open. An end-to-end test covers instance initialization, native ingestion, the error worker and an authorized incident read on both engines. A per-project retention command purges expired raw events, finished jobs and receipts in audited batches; aggregate, trace and incident retention remain open. A draft OpenAPI description of the management routes is checked against the handler. The management and ingestion servers expose liveness and readiness probes; disk capacity checks and internal metrics remain open.

Initial similarity search provides bounded, project-scoped, explainable suggestions from existing grouped errors. Technical context includes platform and SDK name; candidate calibration and UI integration remain open. The TLS management server exposes read-only suggestions with project-scoped tokens and intersected member grants. Local audited creation, listing and revocation of scoped tokens are available. A local audited command initializes an empty instance with its first owner, organization, project and environment, and further local commands create and list projects and environments. Remote token management, web bootstrap and the broader authorization model remain open.

Collection credentials are generated and revoked through audited local commands. Database-backed resolution binds each key to a project and environment, rejects expired or revoked credentials, and the scoped event write rechecks the credential transactionally. The HTTPS ingestion endpoint uses the shared wire validator and privacy policy, rechecks credentials in the durable transaction, and returns per-event ACKs. Broader resource authorization and production operational validation remain open.

A single-event export now requires an owner browser session, a freshly verified password, MFA, explicit `events.export` authorization, and a committed audit entry. Bulk export and deletion remain open.

Incident status changes now require scoped `issues.triage` authorization and commit with an audit entry; notification and regression semantics remain open.

Management event and issue detail reads share one database-backed resource authorization path; event listing rechecks project access before returning signed pages. The server enforces live token permissions, grants, MFA and sessions for these routes.

FND-009: a deny-by-default role, scope, token, MFA and reauthentication policy contract has matrix tests. The live management endpoint enforces token scopes, active grants and resource existence. The management read path now derives role and token context from the database and requires credential-bound TOTP proof for administrator and owner grants. Other identity flows, resource APIs, sensitive-action audit, stream revocation, MFA key rotation and passkeys remain open.

Job cancellation and replay are exposed through the management server with transactional token, grant, role, MFA and audit checks. Other resource operations, full browser identity lifecycle, passkeys and the full FND-009 acceptance matrix remain open.

Management session storage supports hashed secrets, inactivity and absolute expiry, CSRF verification, rotation and revocation. Password login, cookie transport, Origin checks and management-route integration are implemented. Browser MFA renewal rotates the session; the full identity lifecycle and other authorization operations remain open.

Password storage and verification now use bounded Argon2id hashing, per-account failed-attempt limits and session revocation on password changes. Password login, cookie transport, Origin checks and management-route integration are implemented. Browser MFA renewal rotates the session; the full identity lifecycle and other authorization operations remain open.

# Internal Core contracts

FND-006 defines the interfaces owned by the domains. The transport validates and bounds incoming bytes using FND-004. A trusted resolver and authorizer establish project scope. The ingestion service invokes privacy filtering before a local unit of work. A future HTTP adapter maps the resulting per-event outcomes to the FND-005 wire response. Bootstrap will assemble the runtime in LOT-02.

| Owner in `internal/` | Contract and invariant |
|---|---|
| identity | KeyResolver looks up the fingerprint of a high-entropy collection key and checks revocation and expiry against the injected clock. The principal carries the resolved project and key ID. |
| authorization | Authorizer checks an authenticated principal against an action and server-resolved resource. CollectionAccess permits ingestion only for the matching project. Management and membership rules belong to FND-009. |
| ingestion | IngestionService receives schema-validated events, filters each independently and matches status to its exact ID. A missing commit result, failed write or uncertain outcome leaves that event retryable. |
| ingestion | UnitOfWork commits filtered event, scoped deduplication receipt and durable job together. Its narrow API keeps external calls and worker execution outside the transaction. |
| events | Repository reads filtered, immutable content by project and ID. List uses a bounded limit and an optional type filter. The signed continuation binds project, filter, received time and stable ID. The caller authorizes reads before consulting the repository. |
| jobs | Repository requires the current lease for renew, complete and fail. The adapter must check the fence against the storage clock in the same transaction as publishing effects. FND-008 owns scheduling and retry transitions. |
| privacy | Policy returns deterministic, filtered canonical JSON or a classified error. FND-004 supplies the wire fixtures and privacy reference. The Go service requires an injected policy. |
| grouping | One active association per project and occurrence. Reconciliation identifies replays and requires a fresh audit ID for a change. The adapter persists association and audit together. |
| symbolication | An immutable raw report is distinct from its derived result. Result provenance binds project, report, exact build and resolver version. |
| metrics | An idempotency key identifies an aggregate contribution in its project. Value, unit, coverage and observed population are explicit. The engine owns deduplication and aggregation. |
| alerting | Evaluation takes a versioned rule, closed window, previous state and aggregate. The outbox key is deterministic on a transition. The adapter applies the transition and outbox atomically. |
| artifacts | Publisher streams bounded input to private staging, verifies the full SHA-256 digest, then commits the reference. Stage resources are released on every exit. Source and stage adapters must interrupt blocking I/O when the context is cancelled. |
| platform | Clock supports wall time and elapsed monotonic duration (use a stamp from the same clock). IDSource and Logger are injectable. Public diagnostics use the eight FND-006 codes; cancellation and expired deadlines map to deadline. |

The SQL reference uses one query set for both engines. Bootstrap supplies a database configured for durable commits, a clock, and a private cursor signing key of at least 32 bytes. Feed it only canonical output of the trusted privacy policy. Stable JSON serialization is part of that upstream contract. The cursor is a signed continuation token, not an authorization credential or a snapshot of future inserts. The repository and integration suite use the [FND-007 versioned schema and column dictionary](migrations/README.md).

## Verification

From this directory, use Go 1.26.11 and run `go test ./...` for unit and dependency-boundary tests. For the full check, run `go vet -tags=integration ./...` and `go test -race -count=1 -tags=integration ./...`. The full suite needs a C compiler and PostgreSQL server tools discoverable via `pg_config --bindir`. Run as a non-root user.

The integration suite creates a temporary SQLite WAL database with FULL synchronization and a private PostgreSQL cluster with fsync and synchronous commit. The same assertions cover concurrent duplicate writes, immutable canonical content, project isolation, filtered pagination, tie ordering, cursor tampering, injected transaction failure, cancellation while waiting for a connection, cancellation during SQL execution, and reuse of the pool afterward. Production authorization, worker scheduling, engine adapters and deployment-specific guarantees have separate release gates.

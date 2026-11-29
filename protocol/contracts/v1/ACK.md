# FND-005 native acknowledgments and retry

The proposed HTTP 200 body contains the submitted envelope UUID and up to 100 results. Each row names an exact event UUID. See the [schema](../../schemas/v1/acknowledgment.schema.json) and [mixed response fixture](../../fixtures/v1/partial-ack.json). OTLP uses its own response semantics.

## Server

`ingestForAck(bytes, {projectId, policy, commitEvent})` uses the scope supplied by the authenticated request handler. Validate or revoke the collection key before calling this boundary. The storage adapter receives only a filtered event. It atomically writes the canonical event, its scoped deduplication receipt and a job. Its promise may resolve to `committed` only after durable commit, or `already_committed` after confirming the same canonical content in that project. Unknown commit outcome or temporary storage failure yields `retryable`. A conflicting digest yields a permanent `id_conflict` and preserves the original. Permanent validation errors use bounded diagnostic codes. Missing or ambiguous IDs are omitted.

## SDK

Associate the authenticated HTTP exchange with its original project, key and queue snapshot. Disable automatic redirects when sending collection credentials. Pass the HTTP status and decoded response bytes to `planDelivery`. The proposed SDK response cap is 64 KiB; transport adapters must also bound their reads. A truncated response, duplicate JSON keys, malformed header or different envelope ID leaves all eligible entries pending. Missing rows, repeated IDs, unknown statuses and invalid rows retain the affected entries. Out-of-snapshot IDs have no effect.

| Result or status | Pending queue operation |
|---|---|
| 200, exact accepted or duplicate row with durable confirmation | Acknowledge that ID |
| 200, permanent rejection | Remove that ID and increment a bounded loss counter |
| 200, retryable or unresolved | Retain and schedule the original ID |
| 400 / 422 | Isolate and inspect; resume after correcting the format or identifying a valid subset |
| 401 / 403 | Suspend sending for this key until valid configuration is restored |
| 413 | Split and resend smaller groups with the original event IDs; retire a rejected singleton as oversize |
| 415 | Hold for encoding negotiation |
| 429 / 503 | Back off and honor a valid longer Retry-After |
| Other 5xx / network failure / timeout | Retry the same IDs |
| Other statuses, including redirects | Hold for explicit handling at the authorized destination |

Attempt zero starts at a nominal two seconds. Double on successive attempts up to 300 seconds. The reference uses equal jitter between half and all of the nominal delay. Retry-After accepts delta seconds or an IMF-fixdate and may exceed the cap. Schedule against the entry's original enqueue time: a delay beyond the seven-day retention window schedules expiry, never an early retransmission. Timeout and nominal flush interval are 15 and 30 seconds. Adapters must enforce expiry while suspended or offline. Keep deduplication receipts for the supported retry window plus a clock margin, independently of event data retention.

Apply terminal decisions with `settleTerminalDecisions(plan, withQueueTransaction)` on the original project queue. Removal and loss accounting must commit together. A replay that finds an already-removed row counts nothing. Scope temporary decisions to the still-current request attempt before scheduling a new send.

## Evidence

`npm test` exercises the wire decisions. `npm run test:interop` reserializes the partial response in JavaScript, Swift and JVM. `npm run test:durability` uses isolated on-disk databases, independent connections, SQLite WAL with FULL synchronization, and local PostgreSQL with fsync and synchronous commit. It checks rollback, an unknown outcome after commit, replay after reopening/restarting, concurrent duplicate delivery, scope isolation and content conflicts. Storage pressure uses a real SQLite page quota and an injected PostgreSQL disk-full SQLSTATE. The test tables and digest over sorted, filtered JSON serve as a reference for the future Core adapter. Deployment-specific failover guarantees and retention sizing require additional evidence.
